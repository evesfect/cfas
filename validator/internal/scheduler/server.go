package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

// Handler returns the HTTP handler for the API.
func (s *Scheduler) Handler() http.Handler {
	strict := api.NewStrictHandlerWithOptions(s, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadRequest, api.ErrorErrorCodeBadRequest, err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		},
	})
	return api.HandlerWithOptions(strict, api.StdHTTPServerOptions{ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
		writeError(w, http.StatusBadRequest, api.ErrorErrorCodeBadRequest, err.Error())
	}})
}

func writeError(w http.ResponseWriter, status int, code api.ErrorErrorCode, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(apiError(code, msg))
}

func apiError(code api.ErrorErrorCode, msg string) api.Error {
	var e api.Error
	e.Error.Code, e.Error.Message = code, msg
	return e
}

func stateError(code api.ErrorErrorCode, format string, args ...any) api.StateErrorJSONResponse {
	return api.StateErrorJSONResponse(apiError(code, fmt.Sprintf(format, args...)))
}

// view is the API's form of a round.
func (s *Scheduler) view(r *Round) api.Round {
	v := api.Round{Id: r.ID, State: r.State, OpenedAt: r.OpenedAt, StartsAt: r.StartsAt, ClosedAt: r.ClosedAt,
		Members: []api.Member{}, Queue: append([]string{}, r.Queue...), WaitingFor: []string{}}
	for _, m := range r.Members {
		readyAt := m.ReadyAt
		if rd, ok := s.ready[m.Task]; ok && readyAt == nil {
			readyAt = &rd.At
		}
		noTurn := m.NoTurn
		if rd, ok := s.ready[m.Task]; ok && m.ReadyAt == nil {
			noTurn = rd.NoTurn
		}
		v.Members = append(v.Members, api.Member{Task: m.Task, Issue: m.Issue, Title: m.Title, Owner: m.Owner, ReadyAt: readyAt,
			Ready: readyAt != nil, Outcome: m.Outcome, NoTurn: optional(noTurn)})
	}
	if r.State == api.Open {
		v.WaitingFor = waitingFor(r, s.states)
	}
	if !r.Emergency && r.Turn != nil && r.Turn.EndedBy == "" {
		v.CurrentTurn = &api.Turn{Task: r.Turn.Task, StartedAt: r.Turn.StartedAt, Deadline: r.Turn.Deadline}
	}
	if r.Stopping {
		v.Stopping = &r.Stopping
	}
	if r.SafetyAttention {
		v.EditorSafetyPending = &r.SafetyAttention
	}
	return v
}

// human reports whether the caller is a human, who alone uses the engine controls (§2).
func (s *Scheduler) human(ctx context.Context, by string) (bool, error) {
	caller, err := s.participantID(ctx, by)
	return strings.HasPrefix(caller, "human:"), err
}

func forbidden(what string) api.ForbiddenJSONResponse {
	return api.ForbiddenJSONResponse(apiError(api.ErrorErrorCodeForbidden, "only a human may "+what))
}

func (s *Scheduler) participantID(ctx context.Context, by string) (string, error) {
	if by == "" || strings.Contains(by, ":") {
		return by, nil
	}
	r, err := s.wr.FindParticipantByNameWithResponse(ctx, &workreg.FindParticipantByNameParams{Name: by})
	if err != nil {
		return "", fmt.Errorf("look up participant %q: %w", by, err)
	}
	if r.JSON200 != nil {
		return r.JSON200.Id, nil
	}
	if r.StatusCode() == http.StatusNotFound {
		return "", nil
	}
	return "", fmt.Errorf("look up participant %q: workreg returned %s", by, r.Status())
}

// task reads a task from workreg and checks that by may act on it: its owner or a human.
func (s *Scheduler) task(ctx context.Context, id, by string) (workreg.Task, *api.Error, error) {
	resp, err := s.wr.GetTaskWithResponse(ctx, id)
	if err != nil {
		return workreg.Task{}, nil, err
	}
	if resp.JSON200 == nil {
		e := apiError(api.ErrorErrorCodeNotFound, "task "+id)
		return workreg.Task{}, &e, nil
	}
	t := *resp.JSON200
	caller, err := s.participantID(ctx, by)
	if err != nil {
		return t, nil, err
	}
	if t.Owner != caller && !strings.HasPrefix(caller, "human:") {
		e := apiError(api.ErrorErrorCodeInvalidState, fmt.Sprintf("%s belongs to %s, not %s", id, t.Owner, by))
		return t, &e, nil
	}
	return t, nil, nil
}

// DeclareReady moves the task to awaiting-test and records when, which orders the
// turns. A task that is not a member of the open round waits for the next (§5.3).
// Once the task has used its retry budget it needs a reason, kept as the
// transition's note in workreg; at twice the budget, also one grant from the user
// for each failure since (§5.9).
func (s *Scheduler) DeclareReady(ctx context.Context, r api.DeclareReadyRequestObject) (api.DeclareReadyResponseObject, error) {
	var setup *api.SetupScript
	var reason, skipApproval string
	var noTurn *string
	if r.Body != nil {
		setup, reason, noTurn = r.Body.Setup, strings.TrimSpace(deref(r.Body.Reason)), r.Body.NoTurn
		skipApproval = strings.TrimSpace(deref(r.Body.SkipApproval))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if refusal := s.checkNoTurn(noTurn, skipApproval); refusal != "" {
		return api.DeclareReady400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, refusal))}, nil
	}
	t, refused, err := s.task(ctx, r.Task, r.Params.XCfasParticipant)
	switch {
	case err != nil:
		return nil, err
	case refused != nil && refused.Error.Code == api.ErrorErrorCodeNotFound:
		return api.DeclareReady404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(*refused)}, nil
	case refused != nil:
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: api.StateErrorJSONResponse(*refused)}, nil
	}
	if setup != nil {
		if err := checkSetup(*setup, t); err != nil {
			return api.DeclareReady400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, err.Error()))}, nil
		}
	}
	steps := map[workreg.TaskState][]workreg.TaskState{
		workreg.TaskStateImplementing: {workreg.TaskStateAwaitingTest},
		workreg.TaskStateFailed:       {workreg.TaskStateImplementing, workreg.TaskStateAwaitingTest},
	}[t.State]
	switch {
	case t.State == workreg.TaskStateBlocked:
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"%s is blocked until the user answers; run `workreg wait %s`", t.Id, t.Id)}, nil
	case steps == nil:
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"%s is %s; only an implementing or failed task can declare ready", t.Id, t.State)}, nil
	case t.CommitInfo == nil:
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeCommitInfoRequired,
			"%s needs commit info before awaiting-test", t.Id)}, nil
	}
	counts, err := s.failures(ctx)
	if err != nil {
		return nil, err
	}
	n := counts[t.Id]
	if reason == "" && n >= s.set.MaxFailures {
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeReasonRequired,
			"%s failed %d times, its retry budget; declare ready with --reason saying why it passes now", t.Id, n)}, nil
	}
	var grant *workreg.RetryGrant
	if n >= 2*s.set.MaxFailures {
		if b := t.Blocker; b != nil && b.RetryBudget != nil && b.RetryGrant != nil &&
			b.RetryGrant.Budget == *b.RetryBudget && b.RetryBudget.Generation == n &&
			strings.HasPrefix(b.RetryGrant.Responder, "human:") {
			grant = b.RetryGrant
		}
		if grant == nil {
			if err := s.askForRetry(ctx, t.Id, n); err != nil {
				return nil, err
			}
			return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
				"%s failed %d times; only the user can grant one attempt by answering the budget question with exactly \"retry\"", t.Id, n)}, nil
		}
	}
	rd := Readiness{Task: t.Id, At: s.clock.Now(), Setup: setup, NoTurn: strings.TrimSpace(deref(noTurn)), SkipApproval: skipApproval}
	if err := s.store.Update(ctx, func(tx *store.Tx) error { return tx.Put(store.Readiness, t.Id, rd) }); err != nil {
		return nil, err
	}
	s.ready[t.Id] = rd
	for _, to := range steps {
		change := workreg.StateChange{State: to}
		if to == workreg.TaskStateAwaitingTest {
			change.Note = optional(reason)
			change.RetryGrant = grant
		}
		resp, err := s.wr.ChangeStateWithResponse(ctx, t.Id, &workreg.ChangeStateParams{XCfasParticipant: self}, change)
		if err != nil {
			return nil, err
		}
		if resp.JSON409 != nil {
			code := api.ErrorErrorCodeInvalidState
			if resp.JSON409.Error.Code == workreg.ErrorErrorCodeCommitInfoRequired {
				code = api.ErrorErrorCodeCommitInfoRequired
			}
			return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(code, "%s", resp.JSON409.Error.Message)}, nil
		}
		if resp.JSON200 == nil {
			return nil, fmt.Errorf("workreg %s → %s: %s %s", t.Id, to, resp.Status(), resp.Body)
		}
	}
	s.states[t.Id] = workreg.TaskStateAwaitingTest
	if s.round == nil {
		tasks, err := s.tasks(ctx)
		if err != nil {
			return nil, err
		}
		if err := s.open(ctx, tasks); err != nil {
			return nil, err
		}
	}
	s.Kick()
	return api.DeclareReady200JSONResponse(s.view(s.round)), nil
}

// checkNoTurn applies the testing mode to a request to pass without an Editor turn
// (§5.6) and returns why it is refused, if it is.
func (s *Scheduler) checkNoTurn(noTurn *string, skipApproval string) string {
	switch {
	case noTurn == nil && skipApproval != "":
		return "--skip-approval on ready needs --no-turn; after a turn, give it to `validator done`"
	case noTurn == nil:
		return ""
	case s.set.Testing.Mode == api.Strict:
		return "testing is strict: every task gets an Editor turn"
	case strings.TrimSpace(*noTurn) == "":
		return "--no-turn needs the reason the task needs no Editor turn"
	}
	return ""
}

// checkSetup refuses a setup script outside AgentScripts/<issue>/, or
// AgentScripts/<task>/ for a task without an issue (§5.6).
func checkSetup(sc api.SetupScript, t workreg.Task) error {
	file := path.Clean(strings.ReplaceAll(sc.File, `\`, "/"))
	dir := "AgentScripts/" + t.Id + "/"
	if t.Issue != nil {
		dir = fmt.Sprintf("AgentScripts/%d/", *t.Issue)
	}
	if !strings.HasPrefix(file, dir) || sc.Entry == "" {
		return fmt.Errorf("a setup script is a file under %s with an entry point Type.Method", dir)
	}
	return nil
}

// WithdrawReady returns an awaiting-test task to implementing, while its round has not started compiling.
func (s *Scheduler) WithdrawReady(ctx context.Context, r api.WithdrawReadyRequestObject) (api.WithdrawReadyResponseObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, refused, err := s.task(ctx, r.Task, r.Params.XCfasParticipant)
	switch {
	case err != nil:
		return nil, err
	case refused != nil && refused.Error.Code == api.ErrorErrorCodeNotFound:
		return api.WithdrawReady404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(*refused)}, nil
	case refused != nil:
		return api.WithdrawReady409JSONResponse{StateErrorJSONResponse: api.StateErrorJSONResponse(*refused)}, nil
	}
	rd := s.round
	inRound := rd != nil && member(rd, t.Id) != nil
	if inRound && rd.State != api.Open && rd.State != api.WaitingRun && !rd.Preflight {
		return api.WithdrawReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"round %d is %s; %s can no longer withdraw", rd.ID, rd.State, t.Id)}, nil
	}
	if t.State != workreg.TaskStateAwaitingTest {
		return api.WithdrawReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState, "%s is %s, not awaiting-test", t.Id, t.State)}, nil
	}
	// Invalidate first: a crash after workreg sees the withdrawal must never reuse the request.
	if inRound {
		if err := s.invalidateRun(ctx, rd); err != nil {
			return nil, err
		}
	}
	defer s.Kick()
	if err := s.changeState(ctx, t.Id, workreg.TaskStateImplementing, "Readiness withdrawn.", ""); err != nil {
		return nil, err
	}
	if err := s.store.Update(ctx, func(tx *store.Tx) error { return tx.Delete(store.Readiness, t.Id) }); err != nil {
		return nil, err
	}
	delete(s.ready, t.Id)
	s.states[t.Id] = workreg.TaskStateImplementing
	s.Kick()
	return api.WithdrawReady204Response{}, nil
}

// EndTurn ends the caller's turn with its verdict. The task's new state is in
// workreg before this answers, so the agent's next wait does not see testing again.
func (s *Scheduler) EndTurn(ctx context.Context, r api.EndTurnRequestObject) (api.EndTurnResponseObject, error) {
	by := r.Params.XCfasParticipant
	s.mu.Lock()
	defer s.mu.Unlock()
	rd := s.round
	if rd == nil || rd.State != api.Turns || rd.Emergency || rd.Turn == nil || rd.Turn.EndedBy != "" || rd.Turn.Task != r.Body.Task {
		return api.EndTurn409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeNotYourTurn, "it is not %s's turn", r.Body.Task)}, nil
	}
	caller, err := s.participantID(ctx, by)
	if err != nil {
		return nil, err
	}
	if m := member(rd, r.Body.Task); m.Owner != caller && !strings.HasPrefix(caller, "human:") {
		return api.EndTurn409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeNotYourTurn, "%s belongs to %s, not %s", m.Task, m.Owner, by)}, nil
	}
	if strings.TrimSpace(r.Body.Report) == "" {
		return api.EndTurn400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, "the report is empty"))}, nil
	}
	var evidence []string
	if r.Body.Evidence != nil {
		var err error
		if evidence, err = s.keepEvidence(rd.ID, r.Body.Task, *r.Body.Evidence); err != nil {
			return api.EndTurn400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, err.Error()))}, nil
		}
	}
	t := rd.Turn
	ended := *t
	ended.EndedBy, ended.Passed, ended.Report, ended.Evidence = api.TurnReportEndedByAgent, r.Body.Passed, r.Body.Report, evidence
	if r.Body.Passed {
		ended.SkipApproval = strings.TrimSpace(deref(r.Body.SkipApproval))
	}
	if err := s.recordTurnEnd(ctx, rd, ended); err != nil {
		return nil, err
	}
	s.Kick()
	if err := s.applyTurn(ctx, rd); err != nil {
		return nil, fmt.Errorf("the turn ended, but workreg did not take the result yet (validator retries): %w", err)
	}
	return api.EndTurn200JSONResponse(turnResult(rd.ID, ended)), nil
}

// keepEvidence copies the turn's evidence files into the evidence folder and returns their stored names.
func (s *Scheduler) keepEvidence(round int, task string, files []string) ([]string, error) {
	if err := os.MkdirAll(s.evidence, 0o755); err != nil {
		return nil, err
	}
	names := []string{}
	for i, f := range files {
		name := fmt.Sprintf("R%d-%s-%d-%s", round, task, i+1, filepath.Base(f))
		if err := copyFile(f, filepath.Join(s.evidence, name)); err != nil {
			return nil, fmt.Errorf("evidence %s: %w", f, err)
		}
		names = append(names, name)
	}
	return names, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func (s *Scheduler) GetEvidence(_ context.Context, r api.GetEvidenceRequestObject) (api.GetEvidenceResponseObject, error) {
	// Only a plain file name: never a path out of the evidence folder.
	if r.File != filepath.Base(r.File) || r.File == "." || r.File == ".." {
		return api.GetEvidence404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNotFound, r.File))}, nil
	}
	f, err := os.Open(filepath.Join(s.evidence, r.File))
	if errors.Is(err, os.ErrNotExist) {
		return api.GetEvidence404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNotFound, r.File))}, nil
	}
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return api.GetEvidence200ApplicationoctetStreamResponse{Body: f, ContentLength: info.Size()}, nil
}

func (s *Scheduler) GetResult(ctx context.Context, r api.GetResultRequestObject) (api.GetResultResponseObject, error) {
	var res api.TaskResult
	ok, err := s.store.Get(ctx, store.Results, r.Task, &res)
	if err != nil {
		return nil, err
	}
	if !ok {
		return api.GetResult404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNotFound, "no result for "+r.Task))}, nil
	}
	if r.Params.Full != nil && *r.Params.Full && res.Round != nil {
		var rd Round
		if _, err := s.store.Get(ctx, store.Rounds, *res.Round, &rd); err != nil {
			return nil, err
		}
		res.Full = &rd.Output
	}
	return api.GetResult200JSONResponse(res), nil
}

func (s *Scheduler) GetStatus(context.Context, api.GetStatusRequestObject) (api.GetStatusResponseObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := api.Status{Repo: s.repo, Lock: "idle", Priority: s.priority, Editor: s.health, Testing: s.set.Testing}
	if r := s.round; r != nil {
		v := s.view(r)
		st.Round = &v
		if r.State != api.Open && r.State != api.WaitingRun {
			st.Lock = fmt.Sprintf("round:%d", r.ID)
		}
	}
	return api.GetStatus200JSONResponse(st), nil
}

func (s *Scheduler) GetCurrentRound(context.Context, api.GetCurrentRoundRequestObject) (api.GetCurrentRoundResponseObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.round == nil {
		return api.GetCurrentRound404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNoRound, "no round is open"))}, nil
	}
	return api.GetCurrentRound200JSONResponse(s.view(s.round)), nil
}

func (s *Scheduler) ListRounds(ctx context.Context, _ api.ListRoundsRequestObject) (api.ListRoundsResponseObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rounds := api.ListRounds200JSONResponse{}
	err := s.store.All(ctx, store.Rounds, func(raw []byte) error {
		var r Round
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		rounds = append(rounds, s.view(&r))
		return nil
	})
	return rounds, err
}

// SetPriority switches the Editor priority (§5.4). Switching to user while a round
// compiles, sets up or runs turns makes it stop at the next safe boundary.
func (s *Scheduler) SetPriority(ctx context.Context, r api.SetPriorityRequestObject) (api.SetPriorityResponseObject, error) {
	p := r.Body.Priority
	if p != api.Agents && p != api.User {
		return api.SetPriority400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, "priority is user or agents"))}, nil
	}
	if ok, err := s.human(ctx, r.Params.XCfasParticipant); err != nil {
		return nil, err
	} else if !ok {
		return api.SetPriority403JSONResponse{ForbiddenJSONResponse: forbidden("set the Editor priority")}, nil
	}
	s.mu.Lock()
	if s.priority != p {
		if err := s.saveMode("priority", string(p)); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		rd := s.round
		stop := p == api.User && rd != nil && (rd.State == api.Compiling || rd.State == api.Setup || rd.State == api.Turns)
		cancelRun := p == api.User && rd != nil && rd.RunRequested
		var updated Round
		if stop || cancelRun {
			updated = *rd
			updated.Stopping = rd.Stopping || stop
			updated.RunRequested = false
		}
		err := s.store.Update(ctx, func(tx *store.Tx) error {
			if stop || cancelRun {
				if err := tx.Put(store.Rounds, rd.ID, updated); err != nil {
					return err
				}
			}
			return tx.Event(s.clock.Now(), api.EventTypePriorityChanged, "", false, api.PriorityChangedData{Priority: p})
		})
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.priority = p
		if stop || cancelRun {
			*rd = updated
		}
		s.Kick()
	}
	s.mu.Unlock()
	st, err := s.GetStatus(ctx, api.GetStatusRequestObject{})
	if err != nil {
		return nil, err
	}
	return api.SetPriority200JSONResponse(st.(api.GetStatus200JSONResponse)), nil
}

// saveMode writes a switched mode to cfas.yaml, which keeps it across restarts.
func (s *Scheduler) saveMode(key, mode string) error {
	if s.set.Save == nil {
		return nil
	}
	return s.set.Save(key, mode)
}

// SetTesting switches the testing mode (§5.6); custom needs cfas.yaml's rule.
// Readiness already declared keeps the choice it was declared under.
func (s *Scheduler) SetTesting(ctx context.Context, r api.SetTestingRequestObject) (api.SetTestingResponseObject, error) {
	mode := r.Body.Mode
	if !slices.Contains([]api.TestingMode{api.Strict, api.Balanced, api.Custom}, mode) {
		return api.SetTesting400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, "testing is strict, balanced or custom"))}, nil
	}
	if ok, err := s.human(ctx, r.Params.XCfasParticipant); err != nil {
		return nil, err
	} else if !ok {
		return api.SetTesting403JSONResponse{ForbiddenJSONResponse: forbidden("set the testing mode")}, nil
	}
	s.mu.Lock()
	if mode == api.Custom && deref(s.set.Testing.Rule) == "" {
		s.mu.Unlock()
		return api.SetTesting400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, "custom needs validator.testing.rule in cfas.yaml"))}, nil
	}
	if s.set.Testing.Mode != mode {
		if err := s.saveMode("testing", string(mode)); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		err := s.store.Update(ctx, func(tx *store.Tx) error {
			return tx.Event(s.clock.Now(), api.EventTypeTestingChanged, "", false, api.TestingChangedData{Mode: mode})
		})
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.set.Testing.Mode = mode
	}
	s.mu.Unlock()
	st, err := s.GetStatus(ctx, api.GetStatusRequestObject{})
	if err != nil {
		return nil, err
	}
	return api.SetTesting200JSONResponse(st.(api.GetStatus200JSONResponse)), nil
}

func (s *Scheduler) StreamEvents(ctx context.Context, r api.StreamEventsRequestObject) (api.StreamEventsResponseObject, error) {
	after := int64(0)
	if r.Params.Since != nil {
		after = *r.Params.Since
	}
	return eventStream{ctx: ctx, store: s.store, after: after}, nil
}

// eventStream writes stored events after a sequence number, then new ones as they are committed.
type eventStream struct {
	ctx   context.Context
	store *store.Store
	after int64
}

func (e eventStream) VisitStreamEventsResponse(w http.ResponseWriter) error {
	changed, cancel := e.store.Subscribe() // before the first read, so no commit is missed
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for {
		events, err := e.store.Events(e.ctx, e.after)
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

// EndTurnByHuman ends the current turn as failed with the human's reason.
func (s *Scheduler) EndTurnByHuman(ctx context.Context, r api.EndTurnByHumanRequestObject) (api.EndTurnByHumanResponseObject, error) {
	if ok, err := s.human(ctx, r.Params.XCfasParticipant); err != nil {
		return nil, err
	} else if !ok {
		return api.EndTurnByHuman403JSONResponse{ForbiddenJSONResponse: forbidden("end a turn")}, nil
	}
	reason := "no reason given"
	if r.Body != nil && strings.TrimSpace(deref(r.Body.Reason)) != "" {
		reason = strings.TrimSpace(*r.Body.Reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rd := s.round
	if rd == nil || rd.State != api.Turns || rd.Emergency || rd.Turn == nil || rd.Turn.EndedBy != "" {
		return api.EndTurnByHuman409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState, "no turn is running")}, nil
	}
	ended := *rd.Turn
	ended.EndedBy, ended.Passed, ended.Report = api.TurnReportEndedByHuman, false, "The user ended the turn: "+reason
	if err := s.recordTurnEnd(ctx, rd, ended); err != nil {
		return nil, err
	}
	s.Kick()
	if err := s.applyTurn(ctx, rd); err != nil {
		return nil, fmt.Errorf("the turn ended, but workreg did not take the result yet (validator retries): %w", err)
	}
	return api.EndTurnByHuman204Response{}, nil
}

// RunRound runs a round whose barrier is met now: it skips the notice, or starts a
// round waiting in waiting-run (§5.4). A round waiting on an unusable Editor checks
// it again at once.
func (s *Scheduler) RunRound(ctx context.Context, r api.RunRoundRequestObject) (api.RunRoundResponseObject, error) {
	if ok, err := s.human(ctx, r.Params.XCfasParticipant); err != nil {
		return nil, err
	} else if !ok {
		return api.RunRound403JSONResponse{ForbiddenJSONResponse: forbidden("run a round")}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rd := s.round
	switch {
	case rd == nil:
		return api.RunRound404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNoRound, "no round is open"))}, nil
	case rd.SafetyAttention || rd.State == api.Compiling && rd.EditorProblem != "" && !rd.Stopping:
		s.checkNow = true
		s.Kick()
		return api.RunRound200JSONResponse(s.view(rd)), nil
	case rd.Stopping || rd.State != api.Open && rd.State != api.WaitingRun:
		return api.RunRound409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState, "round %d is already %s", rd.ID, rd.State)}, nil
	}
	if _, err := s.tasks(ctx); err != nil {
		return nil, err
	}
	if waiting := waitingFor(rd, s.states); len(waiting) > 0 {
		return api.RunRound409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"round %d still waits for %s", rd.ID, strings.Join(waiting, ", "))}, nil
	}
	updated := *rd
	updated.RunRequested = true
	if err := s.save(ctx, &updated, nil); err != nil {
		return nil, err
	}
	*rd = updated
	s.Kick()
	return api.RunRound200JSONResponse(s.view(rd)), nil
}

// invalidateRun discards a pending run before its readiness can change.
func (s *Scheduler) invalidateRun(ctx context.Context, r *Round) error {
	updated := *r
	updated.RunRequested, updated.Preflight = false, false
	updated.StartsAt, updated.EditorProblem = nil, ""
	if r.State != api.Open {
		if err := s.moveTo(ctx, &updated, api.Open, nil); err != nil {
			return err
		}
	} else if err := s.save(ctx, &updated, nil); err != nil {
		return err
	}
	*r = updated
	return nil
}

// AbortRound aborts a round that has not started compiling at once; otherwise the
// round stops at the next safe boundary. now is the emergency stop: it also ends the
// turn at once, and drops the result of a compile or setup script the Editor is
// running, which is never interrupted (§5.4). The next round waits for RunRound.
func (s *Scheduler) AbortRound(ctx context.Context, r api.AbortRoundRequestObject) (api.AbortRoundResponseObject, error) {
	if ok, err := s.human(ctx, r.Params.XCfasParticipant); err != nil {
		return nil, err
	} else if !ok {
		return api.AbortRound403JSONResponse{ForbiddenJSONResponse: forbidden("abort a round")}, nil
	}
	now := r.Body != nil && deref(r.Body.Now)
	s.mu.Lock()
	defer s.mu.Unlock()
	rd := s.round
	if rd == nil {
		return api.AbortRound404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNoRound, "no round is open"))}, nil
	}
	defer s.Kick()
	if err := s.requestAbort(ctx, rd, now); err != nil {
		return nil, err
	}
	if rd.State == api.Open || rd.State == api.WaitingRun {
		if err := s.abort(ctx, rd); err != nil {
			return nil, err
		}
	}
	return api.AbortRound200JSONResponse(s.view(rd)), nil
}

// requestAbort commits the explicit-run requirement, stop intent and permission
// revocation together. Recovery also uses it to repair older emergency records.
func (s *Scheduler) requestAbort(ctx context.Context, r *Round, emergency bool) error {
	updated := *r
	updated.Stopping, updated.Emergency = true, r.Emergency || emergency
	updated.RunRequested = false
	revoke := updated.Emergency && r.Turn != nil && r.Turn.EndedBy == ""
	if revoke {
		ended := *r.Turn
		ended.EndedBy, ended.Report = api.TurnReportEndedByEmergencyStop, "An emergency stop ended the turn."
		updated.Turn = &ended
	}
	if err := s.save(ctx, &updated, func(tx *store.Tx) error {
		if err := tx.Set(runRequiredKey, "true"); err != nil {
			return err
		}
		if revoke {
			return s.turnOwnershipEnded(tx, &updated, *updated.Turn)
		}
		return nil
	}); err != nil {
		return err
	}
	*r = updated
	s.runRequired = true
	return nil
}

// CheckTurn decides whether an agent may run an engine command now (§5.6): read-only
// commands always, compile and refresh never, anything else only in its task's turn.
func (s *Scheduler) CheckTurn(ctx context.Context, r api.CheckTurnRequestObject) (api.CheckTurnResponseObject, error) {
	switch s.engine.Classify(r.Params.Command) {
	case engine.ReadOnly:
		return api.CheckTurn200JSONResponse{Allowed: true, Reason: "the command only reads the Editor"}, nil
	case engine.Forbidden:
		return api.CheckTurn200JSONResponse{Reason: "validator alone compiles, refreshes assets and runs the Editor; agents never do"}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rd := s.round; rd != nil && rd.State == api.Turns && !rd.Emergency && rd.Operation == "" && rd.Turn != nil && rd.Turn.EndedBy == "" {
		caller, err := s.participantID(ctx, r.Params.Participant)
		if err != nil {
			return nil, err
		}
		if m := member(rd, rd.Turn.Task); m != nil && m.Owner == caller {
			return api.CheckTurn200JSONResponse{Allowed: true, Reason: "it is " + m.Task + "'s turn"}, nil
		}
	}
	return api.CheckTurn200JSONResponse{Reason: "the command drives the Editor, which only the task whose turn it is may do; wait for your task to reach testing"}, nil
}

// member returns the round's member for a task, or nil.
func member(r *Round, task string) *Member {
	for i := range r.Members {
		if r.Members[i].Task == task {
			return &r.Members[i]
		}
	}
	return nil
}
