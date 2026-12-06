// Package server implements the workreg REST API on top of the store and the
// shared git working tree.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/config"
	"github.com/evesfect/cfas/workreg/internal/git"
	"github.com/evesfect/cfas/workreg/internal/scope"
	"github.com/evesfect/cfas/workreg/internal/store"
	"github.com/evesfect/cfas/workreg/internal/task"
)

// Server serves the workreg API for one game repository.
type Server struct {
	store *store.Store
	cfg   config.Config
	repo  *git.Repo
	now   func() time.Time
	// outcome serializes approve, reject and release, so a task's state cannot change
	// between checking it and committing or reverting its files.
	outcome sync.Mutex
	// WaitWindow is how long a wait request is held open before it answers "no change yet".
	WaitWindow time.Duration
	// SaveApproval writes a switched approval mode to cfas.yaml; nil keeps it in memory.
	SaveApproval func(mode string) error
	// approval guards cfg.Workreg.Approval.Mode, which a human may switch at runtime.
	approval sync.Mutex
}

// New returns a server. now supplies the time for every change.
func New(s *store.Store, cfg config.Config, repo *git.Repo, now func() time.Time) *Server {
	return &Server{store: s, cfg: cfg, repo: repo, now: now, WaitWindow: time.Minute}
}

// Handler returns the HTTP handler for the API.
func (s *Server) Handler() http.Handler {
	strict := api.NewStrictHandlerWithOptions(s, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: badRequest,
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		},
	})
	return s.refuseUnregistered(api.HandlerWithOptions(strict, api.StdHTTPServerOptions{ErrorHandlerFunc: badRequest}))
}

func badRequest(w http.ResponseWriter, _ *http.Request, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(apiError(api.ErrorErrorCodeBadRequest, err.Error()))
}

func apiError(code api.ErrorErrorCode, msg string) api.Error {
	var e api.Error
	e.Error.Code, e.Error.Message = code, msg
	return e
}

func bad(msg string) api.BadRequestJSONResponse {
	return api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, msg))
}

func notFound(what string) api.NotFoundJSONResponse {
	return api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNotFound, "no "+what))
}

func stateError(err error) api.StateErrorJSONResponse {
	code := api.ErrorErrorCodeInvalidTransition
	if errors.Is(err, task.ErrCommitInfoRequired) {
		code = api.ErrorErrorCodeCommitInfoRequired
	}
	return api.StateErrorJSONResponse(apiError(code, err.Error()))
}

func scopeConflict(c *store.ConflictError) api.ScopeConflictJSONResponse {
	var e api.ConflictError
	e.Error.Code, e.Error.Message, e.Conflicts = api.ConflictErrorErrorCodeConflict, c.Error(), c.Conflicts
	return api.ScopeConflictJSONResponse(e)
}

// participant checks the caller's ID; humanOnly also requires a human (§5.2, §5.8, §5.10).
func participant(id string, humanOnly bool, action string) error {
	if !task.ValidParticipant(id) {
		return fmt.Errorf("participant %q is not of the form human|claude|codex|agent|service:<name>", id)
	}
	if humanOnly && !strings.HasPrefix(id, "human:") {
		return fmt.Errorf("only a human may %s", action)
	}
	return nil
}

// isState reports whether err is a state rule violation.
func isState(err error) bool {
	return errors.Is(err, task.ErrInvalidTransition) || errors.Is(err, task.ErrCommitInfoRequired)
}

// rel makes a path relative to the repository root with forward slashes.
func (s *Server) rel(path string) string {
	if filepath.IsAbs(path) {
		if r, err := filepath.Rel(s.repo.Dir, path); err == nil {
			path = r
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(path), "./")
}

// entries turns requested systems and paths into scope entries; exclusive patterns force exclusive mode.
func (s *Server) entries(systems, paths []string, mode api.ScopeMode) ([]api.ScopeEntry, error) {
	var out []api.ScopeEntry
	add := func(glob string, system *string) {
		m := scope.ModeFor(glob, scope.Mode(mode), s.cfg.Workreg.Exclusive)
		out = append(out, api.ScopeEntry{Glob: glob, Mode: api.ScopeMode(m), System: system})
	}
	for _, name := range systems {
		globs, ok := s.cfg.Workreg.Systems[name]
		if !ok {
			return nil, fmt.Errorf("unknown system %q", name)
		}
		for _, g := range globs {
			add(g, &name)
		}
	}
	for _, p := range paths {
		add(s.rel(p), nil)
	}
	return out, nil
}

// ownerOf returns the active task whose write scope contains path, if any.
func ownerOf(path string, entries []store.Owned) *api.TaskRef {
	for _, o := range entries {
		if o.Entry.Mode != api.Read && scope.Contains(o.Entry.Glob, path) {
			ref := o.Task
			return &ref
		}
	}
	return nil
}

func (s *Server) ListProjects(ctx context.Context, _ api.ListProjectsRequestObject) (api.ListProjectsResponseObject, error) {
	p, err := s.project(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListProjects200JSONResponse{p}, nil
}

func (s *Server) project(ctx context.Context) (api.Project, error) {
	return api.Project{Name: s.cfg.Project, Repo: s.repo.Dir,
		Approval: &api.ApprovalPolicy{Mode: api.ApprovalMode(s.approvalMode()), Rule: optional(s.cfg.Workreg.Approval.Rule)}}, nil
}

func (s *Server) approvalMode() string {
	s.approval.Lock()
	defer s.approval.Unlock()
	return s.cfg.Workreg.Approval.Mode
}

// SetApproval switches the approval mode (§5.8); custom needs cfas.yaml's rule.
func (s *Server) SetApproval(ctx context.Context, r api.SetApprovalRequestObject) (api.SetApprovalResponseObject, error) {
	mode := r.Body.Mode
	if err := participant(string(r.Params.XCfasParticipant), true, "set the approval mode"); err != nil {
		return api.SetApproval400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	switch {
	case !slices.Contains([]api.ApprovalMode{api.Manual, api.Balanced, api.Auto, api.Custom}, mode):
		return api.SetApproval400JSONResponse{BadRequestJSONResponse: bad("approval is manual, balanced, auto or custom")}, nil
	case mode == api.Custom && s.cfg.Workreg.Approval.Rule == "":
		return api.SetApproval400JSONResponse{BadRequestJSONResponse: bad("custom needs workreg.approval.rule in cfas.yaml")}, nil
	}
	s.approval.Lock()
	changed := s.cfg.Workreg.Approval.Mode != string(mode)
	if changed && s.SaveApproval != nil {
		if err := s.SaveApproval(string(mode)); err != nil {
			s.approval.Unlock()
			return nil, err
		}
	}
	s.cfg.Workreg.Approval.Mode = string(mode)
	s.approval.Unlock()
	if changed {
		if err := s.store.ApprovalChanged(ctx, s.cfg.Project, string(mode), s.now()); err != nil {
			return nil, err
		}
	}
	p, err := s.project(ctx)
	if err != nil {
		return nil, err
	}
	return api.SetApproval200JSONResponse(p), nil
}

func (s *Server) ListTasks(ctx context.Context, r api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	owner := ""
	if r.Params.Mine != nil && *r.Params.Mine {
		if r.Params.XCfasParticipant == nil || participant(string(*r.Params.XCfasParticipant), false, "") != nil {
			return api.ListTasks400JSONResponse{BadRequestJSONResponse: bad("mine needs a valid X-Cfas-Participant header")}, nil
		}
		owner = string(*r.Params.XCfasParticipant)
	}
	tasks, err := s.store.Tasks(ctx, r.Params.Active != nil && *r.Params.Active, owner)
	if err != nil {
		return nil, err
	}
	return api.ListTasks200JSONResponse(tasks), nil
}

func (s *Server) ClaimTask(ctx context.Context, r api.ClaimTaskRequestObject) (api.ClaimTaskResponseObject, error) {
	by, force := string(r.Params.XCfasParticipant), deref(r.Body.Force)
	if err := participant(by, force, "force a claim"); err != nil {
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	title := strings.TrimSpace(deref(r.Body.Title))
	switch issue := r.Body.Issue; {
	case issue != nil && *issue < 1:
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: bad("issue must be a positive number")}, nil
	case issue == nil && s.cfg.Workreg.Issues == "required":
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: bad("an issue number is required (workreg.issues is required)")}, nil
	case issue == nil && title == "":
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: bad("a task without an issue needs a title")}, nil
	}
	entries, err := s.entries(deref(r.Body.Systems), deref(r.Body.Paths), or(r.Body.Mode, api.Write))
	if err == nil && len(entries) == 0 {
		err = errors.New("a claim needs systems or paths")
	}
	if err != nil {
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	t, err := s.store.Claim(ctx, s.cfg.Project, by, r.Body.Issue, title, entries, force, s.now())
	var conflict *store.ConflictError
	if errors.As(err, &conflict) {
		return api.ClaimTask409JSONResponse{ScopeConflictJSONResponse: scopeConflict(conflict)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.ClaimTask201JSONResponse(t), nil
}

func (s *Server) CheckConflicts(ctx context.Context, r api.CheckConflictsRequestObject) (api.CheckConflictsResponseObject, error) {
	entries, err := s.entries(deref(r.Body.Systems), deref(r.Body.Paths), or(r.Body.Mode, api.Write))
	if err != nil {
		return api.CheckConflicts400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	conflicts, err := s.store.Conflicts(ctx, entries)
	if err != nil {
		return nil, err
	}
	return api.CheckConflicts200JSONResponse{Conflicts: conflicts}, nil
}

func (s *Server) GetTask(ctx context.Context, r api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	t, err := s.store.Task(ctx, r.Id)
	if errors.Is(err, store.ErrNotFound) {
		return api.GetTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetTask200JSONResponse(t), nil
}

func (s *Server) ChangeScope(ctx context.Context, r api.ChangeScopeRequestObject) (api.ChangeScopeResponseObject, error) {
	by, force := string(r.Params.XCfasParticipant), deref(r.Body.Force)
	if err := participant(by, force, "force a scope change"); err != nil {
		return api.ChangeScope400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	add, err := s.entries(deref(r.Body.AddSystems), nil, api.Write)
	if err != nil {
		return api.ChangeScope400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	for _, e := range deref(r.Body.Add) {
		e.Glob = s.rel(e.Glob)
		e.Mode = api.ScopeMode(scope.ModeFor(e.Glob, scope.Mode(e.Mode), s.cfg.Workreg.Exclusive))
		add = append(add, e)
	}
	t, err := s.store.ChangeScope(ctx, r.Id, add, deref(r.Body.Remove), force, by, s.now())
	var conflict *store.ConflictError
	switch {
	case errors.As(err, &conflict):
		return api.ChangeScope409JSONResponse{ScopeConflictJSONResponse: scopeConflict(conflict)}, nil
	case errors.Is(err, store.ErrNotFound):
		return api.ChangeScope404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.ChangeScope400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	case err != nil:
		return nil, err
	}
	return api.ChangeScope200JSONResponse(t), nil
}

func (s *Server) ChangeState(ctx context.Context, r api.ChangeStateRequestObject) (api.ChangeStateResponseObject, error) {
	by, to := string(r.Params.XCfasParticipant), task.State(r.Body.State)
	if err := participant(by, false, ""); err != nil || !to.Valid() {
		return api.ChangeState400JSONResponse{BadRequestJSONResponse: bad("needs a valid participant and state")}, nil
	}
	if (r.Body.TurnPublication != nil || r.Body.RetryGrant != nil || r.Body.RetryBudgetGeneration != nil || r.Body.SkipApproval != nil) && by != "service:validator" {
		return api.ChangeState403JSONResponse{ForbiddenJSONResponse: api.ForbiddenJSONResponse(apiError(api.ErrorErrorCodeForbidden, "only validator may publish turns, gate retries, consume retry grants or pass on an approval choice"))}, nil
	}
	ask := asksApproval(s.approvalMode(), deref(r.Body.SkipApproval))
	t, err := s.store.ChangeState(ctx, r.Id, *r.Body, by, ask, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.ChangeState404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case errors.Is(err, store.ErrValidatorTransition):
		return api.ChangeState403JSONResponse{ForbiddenJSONResponse: api.ForbiddenJSONResponse(apiError(api.ErrorErrorCodeForbidden, err.Error()))}, nil
	case isState(err):
		return api.ChangeState409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	if to == task.AwaitingApproval && !ask && t.State == api.TaskStateAwaitingApproval {
		if t, err = s.commitWithoutUser(ctx, t.Id); err != nil {
			return nil, err
		}
	}
	return api.ChangeState200JSONResponse(t), nil
}

// asksApproval applies the approval mode (§5.8) to the agent's choice on a pass:
// a non-empty skip reason commits without the user under balanced and custom.
func asksApproval(mode, skip string) bool {
	switch mode {
	case "auto":
		return false
	case "balanced", "custom":
		return strings.TrimSpace(skip) == ""
	}
	return true
}

// commitWithoutUser commits a passed task the approval mode lets through. A failed
// commit leaves the task awaiting approval, with an attention event.
func (s *Server) commitWithoutUser(ctx context.Context, id string) (api.Task, error) {
	s.outcome.Lock()
	defer s.outcome.Unlock()
	t, err := s.store.Task(ctx, id)
	if err != nil || t.State != api.TaskStateAwaitingApproval {
		return t, err // changed since: someone else decided
	}
	committed, err := s.commit(ctx, t, self)
	if err != nil {
		return s.store.CommitFailed(ctx, id, err.Error(), self, s.now())
	}
	return committed, nil
}

// self is workreg acting on its own, as the approver of commits made without the user.
const self = "service:workreg"

func (s *Server) DescribeTask(ctx context.Context, r api.DescribeTaskRequestObject) (api.DescribeTaskResponseObject, error) {
	by, info := string(r.Params.XCfasParticipant), *r.Body
	if err := participant(by, false, ""); err != nil {
		return api.DescribeTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	t, err := s.store.SetCommitInfo(ctx, r.Id, info, by, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.DescribeTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.DescribeTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	case err != nil:
		return nil, err
	}
	report, _, err := s.audit(ctx, t.Id)
	if err != nil {
		return nil, err
	}
	return api.DescribeTask200JSONResponse{Task: t, Audit: report}, nil
}

func (s *Server) Block(ctx context.Context, r api.BlockRequestObject) (api.BlockResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	err := participant(by, false, "")
	b := api.Blocker{Kind: api.Reason, Text: deref(r.Body.Reason)}
	if q := deref(r.Body.Question); q != "" {
		b = api.Blocker{Kind: api.Question, Text: q}
	}
	if err == nil && (b.Text == "" || (r.Body.Reason != nil && r.Body.Question != nil)) {
		err = errors.New("give exactly one of reason or question")
	}
	if err != nil {
		return api.Block400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	if budget := r.Body.RetryBudget; budget != nil {
		if by != "service:validator" {
			return api.Block403JSONResponse{ForbiddenJSONResponse: api.ForbiddenJSONResponse(apiError(api.ErrorErrorCodeForbidden, "only validator may issue retry budget questions"))}, nil
		}
		if b.Kind != api.Question || budget.Id == "" || budget.Generation <= 0 {
			return api.Block400JSONResponse{BadRequestJSONResponse: bad("retry budget requires a question, ID and positive generation")}, nil
		}
		b.RetryBudget = budget
	}
	t, err := s.store.Block(ctx, r.Id, b, by, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.Block404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.Block409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.Block200JSONResponse(t), nil
}

func (s *Server) Unblock(ctx context.Context, r api.UnblockRequestObject) (api.UnblockResponseObject, error) {
	by, answer := string(r.Params.XCfasParticipant), ""
	if r.Body != nil {
		answer = deref(r.Body.Answer)
	}
	if err := participant(by, answer != "", "answer a question"); err != nil {
		return api.Unblock400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	var budget *api.RetryBudget
	if r.Body != nil {
		budget = r.Body.RetryBudget
	}
	t, err := s.store.Unblock(ctx, r.Id, answer, budget, by, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.Unblock404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.Unblock409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.Unblock200JSONResponse(t), nil
}

func (s *Server) RecordEdit(ctx context.Context, r api.RecordEditRequestObject) (api.RecordEditResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	if err := participant(by, false, ""); err != nil || r.Body.Path == "" {
		return api.RecordEdit400JSONResponse{BadRequestJSONResponse: bad("needs a valid participant and a path")}, nil
	}
	if err := s.store.RecordEdit(ctx, s.cfg.Project, s.rel(r.Body.Path), by, s.now()); err != nil {
		return nil, err
	}
	return api.RecordEdit204Response{}, nil
}

func (s *Server) Audit(ctx context.Context, r api.AuditRequestObject) (api.AuditResponseObject, error) {
	id := deref(r.Params.Task)
	if id != "" {
		if _, err := s.store.Task(ctx, id); errors.Is(err, store.ErrNotFound) {
			return api.Audit404JSONResponse{NotFoundJSONResponse: notFound("task " + id)}, nil
		} else if err != nil {
			return nil, err
		}
	}
	report, _, err := s.audit(ctx, id)
	if err != nil {
		return nil, err
	}
	return api.Audit200JSONResponse(report), nil
}

// audit matches changed files against active scopes (§5.2). For one task it reports
// the task's own files (owned), files it edited in other tasks' scopes (foreign) and
// files nobody can be attributed (unattributed), and returns the task's own changes.
// Without a task it reports every changed file.
func (s *Server) audit(ctx context.Context, taskID string) (api.AuditReport, []git.Change, error) {
	changes, err := s.repo.Status(ctx)
	if err != nil {
		return api.AuditReport{}, nil, err
	}
	entries, err := s.store.ActiveEntries(ctx)
	if err != nil {
		return api.AuditReport{}, nil, err
	}
	var owner api.ParticipantId
	if taskID != "" {
		t, err := s.store.Task(ctx, taskID)
		if err != nil {
			return api.AuditReport{}, nil, err
		}
		owner = t.Owner
	}
	report := api.AuditReport{Files: []api.AuditFile{}}
	var own []git.Change
	for _, c := range changes {
		f := api.AuditFile{Path: c.Path, Task: ownerOf(c.Path, entries)}
		editor, err := s.store.LastEditor(ctx, c.Path)
		if err != nil {
			return api.AuditReport{}, nil, err
		}
		if editor != "" {
			p := api.ParticipantId(editor)
			f.EditedBy = &p
		}
		if f.Task == nil && editor != "" {
			f.Task, err = s.onlyTaskOf(ctx, editor)
			if err != nil {
				return api.AuditReport{}, nil, err
			}
		}
		switch {
		case f.Task == nil:
			f.Status = api.Unattributed
		case taskID == "" || f.Task.Id == taskID:
			f.Status = api.Owned
		case editor != "" && api.ParticipantId(editor) == owner:
			f.Status = api.Foreign
		default:
			continue // another task's own work
		}
		if f.Status == api.Owned && f.Task.Id == taskID {
			own = append(own, c)
		}
		report.Files = append(report.Files, f)
	}
	return report, own, nil
}

// onlyTaskOf returns a participant's active task when it has exactly one.
func (s *Server) onlyTaskOf(ctx context.Context, participant string) (*api.TaskRef, error) {
	tasks, err := s.store.Tasks(ctx, true, participant)
	if err != nil || len(tasks) != 1 {
		return nil, err
	}
	return &api.TaskRef{Id: tasks[0].Id, Issue: tasks[0].Issue, Title: tasks[0].Title, Owner: tasks[0].Owner}, nil
}

func (s *Server) GetOwner(ctx context.Context, r api.GetOwnerRequestObject) (api.GetOwnerResponseObject, error) {
	path := s.rel(r.Params.Path)
	entries, err := s.store.ActiveEntries(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetOwner200JSONResponse{Path: path, Owner: ownerOf(path, entries)}, nil
}

func (s *Server) ListHolds(ctx context.Context, _ api.ListHoldsRequestObject) (api.ListHoldsResponseObject, error) {
	holds, err := s.store.Holds(ctx, s.now())
	if err != nil {
		return nil, err
	}
	return api.ListHolds200JSONResponse(holds), nil
}

func (s *Server) PlaceHold(ctx context.Context, r api.PlaceHoldRequestObject) (api.PlaceHoldResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	if err := participant(by, false, ""); err != nil || len(r.Body.Paths) == 0 || r.Body.Reason == "" || (r.Body.ExpiresAt != nil && !r.Body.ExpiresAt.After(s.now())) {
		return api.PlaceHold400JSONResponse{BadRequestJSONResponse: bad("needs a valid participant, paths, a reason, and an expiry in the future if any")}, nil
	}
	h, err := s.store.PlaceHold(ctx, s.cfg.Project, *r.Body, by, s.now())
	if err != nil {
		return nil, err
	}
	return api.PlaceHold201JSONResponse(h), nil
}

func (s *Server) CheckHold(ctx context.Context, r api.CheckHoldRequestObject) (api.CheckHoldResponseObject, error) {
	path := s.rel(r.Params.Path)
	entries, err := s.store.ActiveEntries(ctx)
	if err != nil {
		return nil, err
	}
	holds, err := s.store.Holds(ctx, s.now())
	if err != nil {
		return nil, err
	}
	owner, ownerID := ownerOf(path, entries), ""
	if owner != nil {
		ownerID = owner.Id
	}
	byID := map[string]api.Hold{}
	var rules []scope.Hold
	for _, h := range holds {
		byID[h.Id] = h
		rules = append(rules, scope.Hold{ID: h.Id, Paths: h.Paths, Exempt: deref(h.ExemptTasks)})
	}
	result := api.HoldCheck{Path: path, Allowed: true, Owner: owner}
	if blocking, held := scope.Blocking(path, ownerID, rules); held {
		h := byID[blocking.ID]
		result.Allowed, result.Hold = false, &h
	}
	return api.CheckHold200JSONResponse(result), nil
}

func (s *Server) LiftHold(ctx context.Context, r api.LiftHoldRequestObject) (api.LiftHoldResponseObject, error) {
	err := s.store.LiftHold(ctx, s.cfg.Project, r.HoldId, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return api.LiftHold404JSONResponse{NotFoundJSONResponse: notFound("hold " + r.HoldId)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.LiftHold204Response{}, nil
}

func (s *Server) ApproveTask(ctx context.Context, r api.ApproveTaskRequestObject) (api.ApproveTaskResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	if err := participant(by, true, "approve a task"); err != nil {
		return api.ApproveTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	s.outcome.Lock()
	defer s.outcome.Unlock()
	t, err := s.store.Task(ctx, r.Id)
	if errors.Is(err, store.ErrNotFound) {
		return api.ApproveTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	} else if err != nil {
		return nil, err
	}
	t, err = s.commit(ctx, t, by)
	switch {
	case isState(err):
		return api.ApproveTask409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.ApproveTask200JSONResponse(t), nil
}

// commit commits exactly the task's changed files with its message as written, and
// moves it to done (§5.8). The caller holds s.outcome.
func (s *Server) commit(ctx context.Context, t api.Task, by string) (api.Task, error) {
	if err := task.Transition(task.State(t.State), task.Done, t.CommitInfo != nil); err != nil {
		return t, err
	}
	if t.CommitInfo == nil {
		return t, task.ErrCommitInfoRequired
	}
	_, own, err := s.audit(ctx, t.Id)
	if err != nil {
		return t, err
	}
	if len(own) == 0 {
		return t, fmt.Errorf("%w: task %s has no changed files to commit", task.ErrInvalidTransition, t.Id)
	}
	paths := make([]string, len(own))
	for i, c := range own {
		paths[i] = c.Path
	}
	hash, err := s.repo.Commit(ctx, paths, t.CommitInfo.Message)
	if err != nil {
		return t, err
	}
	return s.store.Approve(ctx, t.Id, hash, by, s.now())
}

func (s *Server) RejectTask(ctx context.Context, r api.RejectTaskRequestObject) (api.RejectTaskResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	err := participant(by, true, "reject a task")
	if err == nil && r.Body.Feedback == "" {
		err = errors.New("feedback is required")
	}
	if err != nil {
		return api.RejectTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	s.outcome.Lock()
	t, err := s.store.Reject(ctx, r.Id, r.Body.Feedback, by, s.now())
	s.outcome.Unlock()
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.RejectTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.RejectTask409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.RejectTask200JSONResponse(t), nil
}

// release reverts the task's changed files unless keepFiles, then releases it.
func (s *Server) release(ctx context.Context, id, by string, keepFiles bool) (api.Task, error) {
	s.outcome.Lock()
	defer s.outcome.Unlock()
	t, err := s.store.Task(ctx, id)
	if err != nil {
		return api.Task{}, err
	}
	if err := task.Transition(task.State(t.State), task.Released, t.CommitInfo != nil); err != nil {
		return api.Task{}, err
	}
	if !keepFiles {
		_, own, err := s.audit(ctx, id)
		if err != nil {
			return api.Task{}, err
		}
		if err := s.repo.Revert(ctx, own); err != nil {
			return api.Task{}, err
		}
	}
	return s.store.Release(ctx, id, by, !keepFiles, s.now())
}

func (s *Server) ReleaseTask(ctx context.Context, r api.ReleaseTaskRequestObject) (api.ReleaseTaskResponseObject, error) {
	by := string(r.Params.XCfasParticipant)
	if err := participant(by, false, ""); err != nil {
		return api.ReleaseTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	keep := r.Body != nil && deref(r.Body.KeepFiles)
	t, err := s.release(ctx, r.Id, by, keep)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.ReleaseTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.ReleaseTask409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.ReleaseTask200JSONResponse(t), nil
}

func (s *Server) RecoverTask(ctx context.Context, r api.RecoverTaskRequestObject) (api.RecoverTaskResponseObject, error) {
	by, to, release := string(r.Params.XCfasParticipant), deref(r.Body.To), deref(r.Body.Release)
	err := participant(by, true, "recover a task")
	switch {
	case err != nil:
	case (to == "") == !release:
		err = errors.New("give exactly one of to or release")
	case to != "":
		if to, err = s.participantID(ctx, to); err != nil {
			return nil, err
		}
		if err = participant(to, false, ""); err == nil {
			err = s.registered(ctx, to)
		}
	}
	if err != nil {
		return api.RecoverTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	}
	var t api.Task
	if release {
		t, err = s.release(ctx, r.Id, by, deref(r.Body.KeepFiles))
	} else {
		t, err = s.store.Recover(ctx, r.Id, to, by, s.now())
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.RecoverTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	case isState(err):
		return api.RecoverTask400JSONResponse{BadRequestJSONResponse: bad(err.Error())}, nil
	case err != nil:
		return nil, err
	}
	return api.RecoverTask200JSONResponse(t), nil
}

func (s *Server) TaskHistory(ctx context.Context, r api.TaskHistoryRequestObject) (api.TaskHistoryResponseObject, error) {
	if _, err := s.store.Task(ctx, r.Id); errors.Is(err, store.ErrNotFound) {
		return api.TaskHistory404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
	} else if err != nil {
		return nil, err
	}
	events, err := s.store.Events(ctx, 0, r.Id)
	if err != nil {
		return nil, err
	}
	return api.TaskHistory200JSONResponse(events), nil
}

// WaitForTask answers as soon as the task needs its agent, or with 204 after WaitWindow (§5.7).
func (s *Server) WaitForTask(ctx context.Context, r api.WaitForTaskRequestObject) (api.WaitForTaskResponseObject, error) {
	changed, cancel := s.store.Subscribe() // before the first check, so no change is missed
	defer cancel()
	window := time.NewTimer(s.WaitWindow)
	defer window.Stop()
	for {
		w, ok, err := s.store.Wake(ctx, r.Id)
		if errors.Is(err, store.ErrNotFound) {
			return api.WaitForTask404JSONResponse{NotFoundJSONResponse: notFound("task " + r.Id)}, nil
		}
		if err != nil {
			return nil, err
		}
		if ok {
			return api.WaitForTask200JSONResponse{Reason: api.WaitResultReason(w.Reason), Next: w.Next}, nil
		}
		select {
		case <-changed:
		case <-window.C:
			return api.WaitForTask204Response{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *Server) StreamEvents(ctx context.Context, r api.StreamEventsRequestObject) (api.StreamEventsResponseObject, error) {
	return eventStream{ctx: ctx, store: s.store, after: deref(r.Params.Since)}, nil
}

// eventStream writes stored events after a sequence number, then new ones as they are committed.
type eventStream struct {
	ctx   context.Context
	store *store.Store
	after int64
}

func (e eventStream) VisitStreamEventsResponse(w http.ResponseWriter) error {
	changed, cancel := e.store.Subscribe() // subscribe before the first read so no commit is missed
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for {
		events, err := e.store.Events(e.ctx, e.after, "")
		if err != nil {
			return err
		}
		for _, ev := range events {
			data, err := json.Marshal(ev)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", ev.Seq, data); err != nil {
				return err
			}
			e.after = ev.Seq
		}
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-e.ctx.Done():
			return nil
		case <-changed:
		}
	}
}

// Sweep flags tasks with no state change and no file change in their scope for
// staleAfterHours, and clears the flag when activity resumes (§5.2).
func (s *Server) Sweep(ctx context.Context) error {
	staleAfter := time.Duration(s.cfg.Workreg.StaleAfterHours) * time.Hour
	if staleAfter <= 0 {
		return nil
	}
	changes, err := s.repo.Status(ctx)
	if err != nil {
		return err
	}
	entries, err := s.store.ActiveEntries(ctx)
	if err != nil {
		return err
	}
	lastFileChange := map[string]time.Time{}
	for _, c := range changes {
		owner := ownerOf(c.Path, entries)
		if owner == nil || c.Deleted {
			continue
		}
		info, err := os.Stat(filepath.Join(s.repo.Dir, filepath.FromSlash(c.Path)))
		if err == nil && info.ModTime().After(lastFileChange[owner.Id]) {
			lastFileChange[owner.Id] = info.ModTime()
		}
	}
	tasks, err := s.store.Tasks(ctx, true, "")
	if err != nil {
		return err
	}
	now := s.now()
	for _, t := range tasks {
		last := t.UpdatedAt
		if f := lastFileChange[t.Id]; f.After(last) {
			last = f
		}
		if stale := now.Sub(last) > staleAfter; stale != t.Stale {
			if err := s.store.SetStale(ctx, t.Id, stale, last, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func or[T any](p *T, fallback T) T {
	if p == nil {
		return fallback
	}
	return *p
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
