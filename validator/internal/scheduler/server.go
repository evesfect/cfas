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
	"strings"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

// errNotBuilt answers the operations of later build steps (PLAN.md §7) with 501.
var errNotBuilt = errors.New("not built yet")

// Handler returns the HTTP handler for the API.
func (s *Scheduler) Handler() http.Handler {
	strict := api.NewStrictHandlerWithOptions(s, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadRequest, api.ErrorErrorCodeBadRequest, err.Error())
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errNotBuilt) {
				writeError(w, http.StatusNotImplemented, api.ErrorErrorCodeNotBuilt, err.Error())
				return
			}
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
		v.Members = append(v.Members, api.Member{Task: m.Task, Issue: m.Issue, Owner: m.Owner, ReadyAt: readyAt,
			Ready: readyAt != nil, Outcome: m.Outcome})
	}
	if r.State == api.Open {
		v.WaitingFor = waitingFor(r, s.states)
	}
	if r.Turn != nil && r.Turn.EndedBy == "" {
		v.CurrentTurn = &api.Turn{Task: r.Turn.Task, StartedAt: r.Turn.StartedAt, Deadline: r.Turn.Deadline}
	}
	return v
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
func (s *Scheduler) DeclareReady(ctx context.Context, r api.DeclareReadyRequestObject) (api.DeclareReadyResponseObject, error) {
	var setup *api.SetupScript
	if r.Body != nil && r.Body.Setup != nil {
		setup = r.Body.Setup
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
		if err := checkSetup(*setup, t.Issue); err != nil {
			return api.DeclareReady400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, err.Error()))}, nil
		}
	}
	steps := map[workreg.TaskState][]workreg.TaskState{
		workreg.TaskStateImplementing: {workreg.TaskStateAwaitingTest},
		workreg.TaskStateFailed:       {workreg.TaskStateImplementing, workreg.TaskStateAwaitingTest},
	}[t.State]
	if steps == nil {
		return api.DeclareReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"%s is %s; only an implementing or failed task can declare ready", t.Id, t.State)}, nil
	}
	for _, to := range steps {
		resp, err := s.wr.ChangeStateWithResponse(ctx, t.Id, &workreg.ChangeStateParams{XCfasParticipant: self}, workreg.StateChange{State: to})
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
	rd := Readiness{Task: t.Id, At: s.clock.Now(), Setup: setup}
	if err := s.store.Update(ctx, func(tx *store.Tx) error { return tx.Put(store.Readiness, t.Id, rd) }); err != nil {
		return nil, err
	}
	s.ready[t.Id] = rd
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

// checkSetup refuses a setup script outside AgentScripts/<issue>/ (§5.6).
func checkSetup(sc api.SetupScript, issue int) error {
	file := path.Clean(strings.ReplaceAll(sc.File, `\`, "/"))
	dir := fmt.Sprintf("AgentScripts/%d/", issue)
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
	if rd := s.round; rd != nil && rd.State != api.Open && member(rd, t.Id) != nil {
		return api.WithdrawReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState,
			"round %d is %s; %s can no longer withdraw", rd.ID, rd.State, t.Id)}, nil
	}
	if t.State != workreg.TaskStateAwaitingTest {
		return api.WithdrawReady409JSONResponse{StateErrorJSONResponse: stateError(api.ErrorErrorCodeInvalidState, "%s is %s, not awaiting-test", t.Id, t.State)}, nil
	}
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
	if rd == nil || rd.State != api.Turns || rd.Turn == nil || rd.Turn.EndedBy != "" || rd.Turn.Task != r.Body.Task {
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
	if err := s.recordTurnEnd(ctx, rd, ended); err != nil {
		return nil, err
	}
	s.Kick()
	if err := s.applyTurn(ctx, rd); err != nil {
		return nil, fmt.Errorf("the turn ended, but workreg did not take the result yet (validator retries): %w", err)
	}
	result := api.TaskResult{Task: t.Task, Round: &rd.ID, CompileErrors: []api.CompileError{},
		Turn: &api.TurnReport{Passed: t.Passed, Report: t.Report, Evidence: append([]string{}, evidence...), EndedBy: t.EndedBy}}
	if t.Passed {
		result.TestRef = ptr(testRef(rd.ID))
	}
	return api.EndTurn200JSONResponse(result), nil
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
	st := api.Status{Repo: s.repo, Lock: "idle", Priority: s.priority, Editor: s.health}
	if r := s.round; r != nil {
		v := s.view(r)
		st.Round = &v
		if r.State != api.Open {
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

// SetPriority accepts agents only: user priority is built in PLAN.md §7 step 4.
func (s *Scheduler) SetPriority(ctx context.Context, r api.SetPriorityRequestObject) (api.SetPriorityResponseObject, error) {
	if r.Body.Priority != api.Agents {
		return api.SetPriority400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeNotBuilt,
			"user priority is not built yet (PLAN.md §7 step 4)"))}, nil
	}
	s.mu.Lock()
	if s.priority != r.Body.Priority {
		err := s.store.Update(ctx, func(tx *store.Tx) error {
			if err := tx.Set("priority", string(r.Body.Priority)); err != nil {
				return err
			}
			return tx.Event(s.clock.Now(), api.EventTypePriorityChanged, "", false, api.PriorityChangedData{Priority: r.Body.Priority})
		})
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.priority = r.Body.Priority
	}
	s.mu.Unlock()
	st, err := s.GetStatus(ctx, api.GetStatusRequestObject{})
	if err != nil {
		return nil, err
	}
	return api.SetPriority200JSONResponse(st.(api.GetStatus200JSONResponse)), nil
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

// The engine controls and the turn-check hook come in later build steps (PLAN.md §7).

func (s *Scheduler) EndTurnByHuman(context.Context, api.EndTurnByHumanRequestObject) (api.EndTurnByHumanResponseObject, error) {
	return nil, fmt.Errorf("ending a turn as a human is %w (PLAN.md §7 step 4)", errNotBuilt)
}

func (s *Scheduler) RunRound(context.Context, api.RunRoundRequestObject) (api.RunRoundResponseObject, error) {
	return nil, fmt.Errorf("running a round is %w (PLAN.md §7 step 4)", errNotBuilt)
}

func (s *Scheduler) AbortRound(context.Context, api.AbortRoundRequestObject) (api.AbortRoundResponseObject, error) {
	return nil, fmt.Errorf("aborting a round is %w (PLAN.md §7 step 4)", errNotBuilt)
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
	if rd := s.round; rd != nil && rd.State == api.Turns && rd.Turn != nil && rd.Turn.EndedBy == "" {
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
