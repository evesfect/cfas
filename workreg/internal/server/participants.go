package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/store"
	"github.com/evesfect/cfas/workreg/internal/task"
)

var humanName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (s *Server) ListParticipants(ctx context.Context, _ api.ListParticipantsRequestObject) (api.ListParticipantsResponseObject, error) {
	list, err := s.store.Participants(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListParticipants200JSONResponse(list), nil
}

func (s *Server) RegisterParticipant(ctx context.Context, r api.RegisterParticipantRequestObject) (api.RegisterParticipantResponseObject, error) {
	b := *r.Body
	session, name := deref(b.Session), deref(b.Name)
	var problem string
	switch b.Kind {
	case api.Claude, api.Codex:
		if session == "" {
			problem = "an agent CLI registers with its session"
		}
	case api.Human:
		if !humanName.MatchString(name) || session != "" {
			problem = "a human registers with a name and no session"
		}
	case api.Agent:
		if session != "" {
			problem = "a shell registers without a session"
		}
	default:
		problem = "unknown participant kind"
	}
	if problem == "" && b.Name != nil && !humanName.MatchString(name) {
		problem = "name must contain only letters, digits, '.', '_' or '-'"
	}
	if problem != "" {
		return api.RegisterParticipant400JSONResponse{BadRequestJSONResponse: bad(problem)}, nil
	}
	p, created, err := s.store.Register(ctx, s.cfg.Project, b.Kind, session, name, s.now())
	switch {
	case errors.Is(err, store.ErrNameTaken):
		return api.RegisterParticipant409JSONResponse(apiError(api.ErrorErrorCodeConflict, err.Error())), nil
	case err != nil:
		return nil, err
	case created:
		return api.RegisterParticipant201JSONResponse(p), nil
	}
	return api.RegisterParticipant200JSONResponse(p), nil
}

func (s *Server) SetParticipantActivity(ctx context.Context, r api.SetParticipantActivityRequestObject) (api.SetParticipantActivityResponseObject, error) {
	refused := api.SetParticipantActivity403JSONResponse(apiError(api.ErrorErrorCodeNotRegistered, "activity may only be reported by the bound agent named in the path"))
	id, err := s.participantID(ctx, r.ParticipantId)
	if err != nil {
		return nil, err
	}
	if r.Params.XCfasParticipant != id || !task.NeedsBinding(id) {
		return refused, nil
	}
	if r.Body == nil {
		return api.SetParticipantActivity400JSONResponse{BadRequestJSONResponse: bad("activity is required")}, nil
	}
	a := r.Body.Activity
	switch a {
	case api.Working, api.Idle, api.NeedsInput, api.Gone, api.Unknown:
	default:
		return api.SetParticipantActivity400JSONResponse{BadRequestJSONResponse: bad("unknown activity")}, nil
	}
	err = s.store.SetParticipantActivity(ctx, s.cfg.Project, id, a, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return refused, nil
	}
	if err != nil {
		return nil, err
	}
	return api.SetParticipantActivity204Response{}, nil
}

func (s *Server) ResolveParticipant(ctx context.Context, r api.ResolveParticipantRequestObject) (api.ResolveParticipantResponseObject, error) {
	p, err := s.store.Resolve(ctx, r.Params.AgentSession)
	if errors.Is(err, store.ErrNotFound) {
		return api.ResolveParticipant404JSONResponse{NotFoundJSONResponse: notFound("participant bound to " + r.Params.AgentSession)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.ResolveParticipant200JSONResponse(p), nil
}

func (s *Server) FindParticipantByName(ctx context.Context, r api.FindParticipantByNameRequestObject) (api.FindParticipantByNameResponseObject, error) {
	p, err := s.store.ResolveName(ctx, r.Params.Name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.Kind == api.Human) {
		return api.FindParticipantByName404JSONResponse{NotFoundJSONResponse: notFound("agent named " + r.Params.Name)}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.FindParticipantByName200JSONResponse(p), nil
}

func (s *Server) UnbindParticipant(ctx context.Context, r api.UnbindParticipantRequestObject) (api.UnbindParticipantResponseObject, error) {
	id, err := s.participantID(ctx, r.ParticipantId)
	if err != nil {
		return nil, err
	}
	err = s.store.Unbind(ctx, s.cfg.Project, id, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return api.UnbindParticipant404JSONResponse{NotFoundJSONResponse: notFound("participant " + string(r.ParticipantId))}, nil
	case errors.Is(err, store.ErrOwnsActiveTask):
		return api.UnbindParticipant409JSONResponse(apiError(api.ErrorErrorCodeConflict, err.Error())), nil
	case err != nil:
		return nil, err
	}
	return api.UnbindParticipant204Response{}, nil
}

// errNotRegistered is the answer to an agent ID that is not registered and bound.
var errNotRegistered = errors.New("not registered: run cfas register")

func (s *Server) participantID(ctx context.Context, value string) (string, error) {
	if strings.Contains(value, ":") || value == "" {
		return value, nil
	}
	p, err := s.store.ResolveName(ctx, value)
	// Human identities retain the explicit prefix used by the agent shell guard.
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.Kind == api.Human) {
		return value, nil
	}
	return p.Id, err
}

// registered returns errNotRegistered for an agent ID that is not bound.
func (s *Server) registered(ctx context.Context, id string) error {
	if !task.NeedsBinding(id) {
		return nil
	}
	bound, err := s.store.Bound(ctx, id)
	if err == nil && !bound {
		err = errNotRegistered
	}
	return err
}

// refuseUnregistered answers 403 to a request made as an agent ID that is not
// registered and bound, before any operation sees it (PLAN.md §3.5).
func (s *Server) refuseUnregistered(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := r.Header.Get("X-Cfas-Participant")
		id, err := s.participantID(r.Context(), caller)
		if err == nil {
			err = s.registered(r.Context(), id)
		}
		switch {
		case errors.Is(err, errNotRegistered):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(apiError(api.ErrorErrorCodeNotRegistered, err.Error()))
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			if caller != id {
				r.Header.Set("X-Cfas-Participant", id)
			}
			next.ServeHTTP(w, r)
		}
	})
}
