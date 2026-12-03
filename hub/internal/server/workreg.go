package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

// The /workreg operations: each is one call to the workreg endpoint of the same path,
// as the owner where workreg needs a participant (PLAN.md §3.2: the hub changes
// workreg's state only through calls a human could make with the CLI).

// workregClient returns a client of the workreg service the hub follows, or nil if it follows none.
func workregClient(services []Service) *workreg.Client {
	for _, s := range services {
		if s.Name == api.Workreg {
			c, _ := workreg.NewClient(s.URL) // only fails on an unparsable URL, which then fails every call
			return c
		}
	}
	return nil
}

// forward makes one workreg call and passes its answer on unchanged.
func (h *Hub) forward(w http.ResponseWriter, call func(c *workreg.Client) (*http.Response, error)) {
	if h.workreg == nil {
		writeError(w, http.StatusBadGateway, errors.New("the hub follows no workreg"))
		return
	}
	resp, err := call(h.workreg)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("workreg: %w", err))
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// asOwner makes one workreg call as the owner, refusing when no owner is set.
func (h *Hub) asOwner(w http.ResponseWriter, r *http.Request, call func(c *workreg.Client, owner workreg.Participant) (*http.Response, error)) {
	settings, err := h.store.Settings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if settings.Owner == "" {
		writeError(w, http.StatusForbidden, errors.New("set the owner in Settings first: workreg actions are taken as the owner"))
		return
	}
	h.forward(w, func(c *workreg.Client) (*http.Response, error) { return call(c, settings.Owner) })
}

func contentType(r *http.Request) string {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		return ct
	}
	return "application/json"
}

// WorkregListTasks lists workreg's tasks.
func (h *Hub) WorkregListTasks(w http.ResponseWriter, r *http.Request, params api.WorkregListTasksParams) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) {
		return c.ListTasks(r.Context(), &workreg.ListTasksParams{Active: params.Active})
	})
}

// WorkregTaskHistory returns one task's events.
func (h *Hub) WorkregTaskHistory(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) { return c.TaskHistory(r.Context(), id) })
}

// WorkregListHolds lists the active write-holds.
func (h *Hub) WorkregListHolds(w http.ResponseWriter, r *http.Request) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) { return c.ListHolds(r.Context()) })
}

// WorkregAudit runs the scope audit.
func (h *Hub) WorkregAudit(w http.ResponseWriter, r *http.Request, params api.WorkregAuditParams) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) {
		return c.Audit(r.Context(), &workreg.AuditParams{Task: params.Task})
	})
}

// WorkregGetOwner returns the task that owns a path.
func (h *Hub) WorkregGetOwner(w http.ResponseWriter, r *http.Request, params api.WorkregGetOwnerParams) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) {
		return c.GetOwner(r.Context(), &workreg.GetOwnerParams{Path: params.Path})
	})
}

// WorkregCheckConflicts is a dry run of a claim.
func (h *Hub) WorkregCheckConflicts(w http.ResponseWriter, r *http.Request) {
	h.forward(w, func(c *workreg.Client) (*http.Response, error) {
		return c.CheckConflictsWithBody(r.Context(), contentType(r), r.Body)
	})
}

// WorkregClaimTask claims an issue as the owner.
func (h *Hub) WorkregClaimTask(w http.ResponseWriter, r *http.Request) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.ClaimTaskWithBody(r.Context(), &workreg.ClaimTaskParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}

// WorkregChangeScope changes a task's scope as the owner.
func (h *Hub) WorkregChangeScope(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.ChangeScopeWithBody(r.Context(), id, &workreg.ChangeScopeParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}

// WorkregUnblock unblocks a task as the owner.
func (h *Hub) WorkregUnblock(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.UnblockWithBody(r.Context(), id, &workreg.UnblockParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}

// WorkregApproveTask approves a task as the owner.
func (h *Hub) WorkregApproveTask(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.ApproveTask(r.Context(), id, &workreg.ApproveTaskParams{XOrchParticipant: owner})
	})
}

// WorkregRejectTask rejects a task as the owner.
func (h *Hub) WorkregRejectTask(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.RejectTaskWithBody(r.Context(), id, &workreg.RejectTaskParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}

// WorkregReleaseTask releases a task as the owner.
func (h *Hub) WorkregReleaseTask(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.ReleaseTaskWithBody(r.Context(), id, &workreg.ReleaseTaskParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}

// WorkregRecoverTask hands a task over, or releases it, as the owner.
func (h *Hub) WorkregRecoverTask(w http.ResponseWriter, r *http.Request, id api.TaskId) {
	h.asOwner(w, r, func(c *workreg.Client, owner workreg.Participant) (*http.Response, error) {
		return c.RecoverTaskWithBody(r.Context(), id, &workreg.RecoverTaskParams{XOrchParticipant: owner}, contentType(r), r.Body)
	})
}
