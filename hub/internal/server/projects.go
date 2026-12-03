package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
)

// ListGitHubProjects returns the Projects added to the hub.
func (h *Hub) ListGitHubProjects(w http.ResponseWriter, r *http.Request) {
	list, err := h.store.Projects(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// AddGitHubProject adds a Project, with its title as GitHub has it.
func (h *Hub) AddGitHubProject(w http.ResponseWriter, r *http.Request) {
	var body api.GitHubProjectAdd
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Owner == "" || body.Number < 1 {
		writeError(w, http.StatusBadRequest, errors.New("a Project needs an owner and a number"))
		return
	}
	gh, err := h.connectGitHub(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	ref, err := gh.Project(r.Context(), body)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	p, err := h.store.AddProject(r.Context(), ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	h.publish(api.IssuesMessage{Type: api.Issues})
	writeJSON(w, http.StatusCreated, p)
}

// ListAvailableGitHubProjects returns the Projects the hub's token can see.
func (h *Hub) ListAvailableGitHubProjects(w http.ResponseWriter, r *http.Request) {
	gh, err := h.connectGitHub(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	list, err := gh.AvailableProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// UpdateGitHubProject changes a Project's column field and mapping.
func (h *Hub) UpdateGitHubProject(w http.ResponseWriter, r *http.Request, id api.ProjectId) {
	var body api.GitHubProjectUpdate
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p, err := h.store.UpdateProject(r.Context(), id, body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	h.githubChanged()
	writeJSON(w, http.StatusOK, p)
}

// RemoveGitHubProject forgets a Project; nothing changes on GitHub.
func (h *Hub) RemoveGitHubProject(w http.ResponseWriter, r *http.Request, id api.ProjectId) {
	if err := h.store.RemoveProject(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	h.githubChanged()
	w.WriteHeader(http.StatusNoContent)
}

// ListGitHubProjectFields returns a Project's single-select fields.
func (h *Hub) ListGitHubProjectFields(w http.ResponseWriter, r *http.Request, id api.ProjectId) {
	p, err := h.store.Project(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	gh, err := h.connectGitHub(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	fields, err := gh.Fields(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, fields)
}
