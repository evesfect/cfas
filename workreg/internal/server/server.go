// Package server implements the workreg REST API on top of the store.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/evesfect/unity-orchestration/workreg/internal/api"
	"github.com/evesfect/unity-orchestration/workreg/internal/config"
	"github.com/evesfect/unity-orchestration/workreg/internal/store"
	"github.com/evesfect/unity-orchestration/workreg/internal/task"
)

// errNotImplemented marks endpoints that S05 implements.
var errNotImplemented = errors.New("not implemented yet")

type server struct {
	store *store.Store
	cfg   config.Config
	now   func() time.Time
}

// Handler serves the workreg API. now supplies the time for every change.
func Handler(s *store.Store, cfg config.Config, now func() time.Time) http.Handler {
	strict := api.NewStrictHandlerWithOptions(&server{store: s, cfg: cfg, now: now}, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  badRequest,
		ResponseErrorHandlerFunc: responseError,
	})
	return api.HandlerWithOptions(strict, api.StdHTTPServerOptions{ErrorHandlerFunc: badRequest})
}

func badRequest(w http.ResponseWriter, _ *http.Request, err error) {
	writeError(w, http.StatusBadRequest, api.ErrorErrorCodeBadRequest, err.Error())
}

func responseError(w http.ResponseWriter, _ *http.Request, err error) {
	if errors.Is(err, errNotImplemented) {
		http.Error(w, err.Error(), http.StatusNotImplemented)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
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

func participant(id string) error {
	if !task.ValidParticipant(id) {
		return fmt.Errorf("participant %q is not of the form human|claude|codex:<name>", id)
	}
	return nil
}

func (s *server) ListProjects(context.Context, api.ListProjectsRequestObject) (api.ListProjectsResponseObject, error) {
	return api.ListProjects200JSONResponse{{Name: s.cfg.Project}}, nil
}

func (s *server) ListTasks(ctx context.Context, r api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	owner := ""
	if r.Params.Mine != nil && *r.Params.Mine {
		if r.Params.XOrchParticipant == nil || participant(string(*r.Params.XOrchParticipant)) != nil {
			return api.ListTasks400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(
				apiError(api.ErrorErrorCodeBadRequest, "mine needs a valid X-Orch-Participant header"))}, nil
		}
		owner = string(*r.Params.XOrchParticipant)
	}
	tasks, err := s.store.Tasks(ctx, r.Params.Active != nil && *r.Params.Active, owner)
	if err != nil {
		return nil, err
	}
	return api.ListTasks200JSONResponse(tasks), nil
}

func (s *server) ClaimTask(ctx context.Context, r api.ClaimTaskRequestObject) (api.ClaimTaskResponseObject, error) {
	bad := func(msg string) (api.ClaimTaskResponseObject, error) {
		return api.ClaimTask400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, msg))}, nil
	}
	if err := participant(string(r.Params.XOrchParticipant)); err != nil {
		return bad(err.Error())
	}
	if r.Body.Issue < 1 {
		return bad("issue must be a positive number")
	}
	mode := api.Write
	if r.Body.Mode != nil {
		mode = *r.Body.Mode
	}
	var scope []api.ScopeEntry
	for _, name := range deref(r.Body.Systems) {
		globs, ok := s.cfg.Workreg.Systems[name]
		if !ok {
			return bad(fmt.Sprintf("unknown system %q", name))
		}
		for _, g := range globs {
			scope = append(scope, api.ScopeEntry{Glob: g, Mode: mode, System: &name})
		}
	}
	for _, p := range deref(r.Body.Paths) {
		scope = append(scope, api.ScopeEntry{Glob: p, Mode: mode})
	}
	if len(scope) == 0 {
		return bad("a claim needs systems or paths")
	}
	t, err := s.store.Claim(ctx, s.cfg.Project, string(r.Params.XOrchParticipant), r.Body.Issue, scope, s.now())
	if err != nil {
		return nil, err
	}
	return api.ClaimTask201JSONResponse(t), nil
}

func (s *server) GetTask(ctx context.Context, r api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	t, err := s.store.Task(ctx, r.Id)
	if errors.Is(err, store.ErrNotFound) {
		return api.GetTask404JSONResponse{NotFoundJSONResponse: notFound(r.Id)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetTask200JSONResponse(t), nil
}

func (s *server) ChangeState(ctx context.Context, r api.ChangeStateRequestObject) (api.ChangeStateResponseObject, error) {
	by := string(r.Params.XOrchParticipant)
	to := task.State(r.Body.State)
	if err := participant(by); err != nil || !to.Valid() {
		return api.ChangeState400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(
			apiError(api.ErrorErrorCodeBadRequest, "needs a valid participant and state"))}, nil
	}
	t, err := s.store.ChangeState(ctx, r.Id, to, deref(r.Body.Note), deref(r.Body.Ref), by, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.ChangeState404JSONResponse{NotFoundJSONResponse: notFound(r.Id)}, nil
	case errors.Is(err, task.ErrInvalidTransition), errors.Is(err, task.ErrCommitInfoRequired):
		return api.ChangeState409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.ChangeState200JSONResponse(t), nil
}

func (s *server) ReleaseTask(ctx context.Context, r api.ReleaseTaskRequestObject) (api.ReleaseTaskResponseObject, error) {
	by := string(r.Params.XOrchParticipant)
	if err := participant(by); err != nil {
		return api.ReleaseTask400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse(apiError(api.ErrorErrorCodeBadRequest, err.Error()))}, nil
	}
	// shortcut: files are never reverted yet; S05 adds the revert and honours keepFiles.
	t, err := s.store.Release(ctx, r.Id, by, false, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.ReleaseTask404JSONResponse{NotFoundJSONResponse: notFound(r.Id)}, nil
	case errors.Is(err, task.ErrInvalidTransition):
		return api.ReleaseTask409JSONResponse{StateErrorJSONResponse: stateError(err)}, nil
	case err != nil:
		return nil, err
	}
	return api.ReleaseTask200JSONResponse(t), nil
}

func (s *server) TaskHistory(ctx context.Context, r api.TaskHistoryRequestObject) (api.TaskHistoryResponseObject, error) {
	if _, err := s.store.Task(ctx, r.Id); errors.Is(err, store.ErrNotFound) {
		return api.TaskHistory404JSONResponse{NotFoundJSONResponse: notFound(r.Id)}, nil
	} else if err != nil {
		return nil, err
	}
	events, err := s.store.Events(ctx, 0, r.Id)
	if err != nil {
		return nil, err
	}
	return api.TaskHistory200JSONResponse(events), nil
}

func (s *server) StreamEvents(ctx context.Context, r api.StreamEventsRequestObject) (api.StreamEventsResponseObject, error) {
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

func notFound(id string) api.NotFoundJSONResponse {
	return api.NotFoundJSONResponse(apiError(api.ErrorErrorCodeNotFound, fmt.Sprintf("no task %s", id)))
}

func stateError(err error) api.StateErrorJSONResponse {
	code := api.ErrorErrorCodeInvalidTransition
	if errors.Is(err, task.ErrCommitInfoRequired) {
		code = api.ErrorErrorCodeCommitInfoRequired
	}
	return api.StateErrorJSONResponse(apiError(code, err.Error()))
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// Endpoints built in S05 (PLAN.md §9).

func (s *server) Audit(context.Context, api.AuditRequestObject) (api.AuditResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) CheckConflicts(context.Context, api.CheckConflictsRequestObject) (api.CheckConflictsResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) RecordEdit(context.Context, api.RecordEditRequestObject) (api.RecordEditResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) ListHolds(context.Context, api.ListHoldsRequestObject) (api.ListHoldsResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) PlaceHold(context.Context, api.PlaceHoldRequestObject) (api.PlaceHoldResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) CheckHold(context.Context, api.CheckHoldRequestObject) (api.CheckHoldResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) LiftHold(context.Context, api.LiftHoldRequestObject) (api.LiftHoldResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) GetOwner(context.Context, api.GetOwnerRequestObject) (api.GetOwnerResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) ApproveTask(context.Context, api.ApproveTaskRequestObject) (api.ApproveTaskResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) Unblock(context.Context, api.UnblockRequestObject) (api.UnblockResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) Block(context.Context, api.BlockRequestObject) (api.BlockResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) DescribeTask(context.Context, api.DescribeTaskRequestObject) (api.DescribeTaskResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) RecoverTask(context.Context, api.RecoverTaskRequestObject) (api.RecoverTaskResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) RejectTask(context.Context, api.RejectTaskRequestObject) (api.RejectTaskResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) ChangeScope(context.Context, api.ChangeScopeRequestObject) (api.ChangeScopeResponseObject, error) {
	return nil, errNotImplemented
}
func (s *server) WaitForTask(context.Context, api.WaitForTaskRequestObject) (api.WaitForTaskResponseObject, error) {
	return nil, errNotImplemented
}
