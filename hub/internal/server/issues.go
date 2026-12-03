package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/evesfect/cfas/hub/internal/api"
	"github.com/evesfect/cfas/hub/internal/github"
	"github.com/evesfect/cfas/hub/internal/store"
)

// issues is the hub's GitHub side: the issues and Projects APIs and the sync.
type issues struct {
	config *github.Config // nil: the hub has no GitHub
	syncer *github.Syncer

	mu      sync.Mutex
	syncErr string
}

func (h *Hub) newIssues(config *github.Config) {
	h.gh.config = config
	if config == nil {
		return
	}
	h.gh.syncer = github.NewSyncer(h.serviceURL(api.Workreg), h.store, h.connectGitHub, h.reportSync)
}

// reportSync records the outcome of the sync's latest attempt and tells clients,
// whose issues may have changed.
func (h *Hub) reportSync(err error) {
	h.gh.mu.Lock()
	h.gh.syncErr = ""
	if err != nil {
		h.gh.syncErr = err.Error()
	}
	h.gh.mu.Unlock()
	h.publish(api.IssuesMessage{Type: api.Issues})
}

func (h *Hub) serviceURL(name api.ServiceName) string {
	for _, s := range h.services {
		if s.Name == name {
			return s.URL
		}
	}
	return ""
}

func (h *Hub) connectGitHub(ctx context.Context) (*github.Client, error) {
	if h.gh.config == nil {
		return nil, errors.New("this hub has no GitHub connection")
	}
	return h.gh.config.Connect(ctx, h.repo)
}

// githubChanged tells clients and the sync that the issues or a Project's mapping changed.
func (h *Hub) githubChanged() {
	if h.gh.syncer != nil {
		h.gh.syncer.Retry()
	}
	h.publish(api.IssuesMessage{Type: api.Issues})
}

// ListIssues returns the open issues, or those in one added Project with their column.
func (h *Hub) ListIssues(w http.ResponseWriter, r *http.Request, params api.ListIssuesParams) {
	var p *api.GitHubProject
	if params.Project != nil {
		got, err := h.store.Project(r.Context(), *params.Project)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		p = &got
	}
	gh, err := h.connectGitHub(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	list, err := gh.Issues(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	h.gh.mu.Lock()
	if h.gh.syncErr != "" {
		list.SyncError = ptr(h.gh.syncErr)
	}
	h.gh.mu.Unlock()
	writeJSON(w, http.StatusOK, list)
}

// CreateIssue creates an issue, in a Project if one is given.
func (h *Hub) CreateIssue(w http.ResponseWriter, r *http.Request) {
	var body api.IssueCreate
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Title == "" {
		writeError(w, http.StatusBadRequest, errors.New("an issue needs a title"))
		return
	}
	gh, p, ok := h.issueTarget(w, r, body.Project)
	if !ok {
		return
	}
	issue, err := gh.CreateIssue(r.Context(), body.Title, deref(body.Body), p, deref(body.Column))
	h.writeIssue(w, http.StatusCreated, issue, err)
}

// UpdateIssue changes an issue's title, body or column in a Project.
func (h *Hub) UpdateIssue(w http.ResponseWriter, r *http.Request, number api.IssueNumber) {
	var body api.IssueUpdate
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Title != nil && *body.Title == "" {
		writeError(w, http.StatusBadRequest, errors.New("an issue needs a title"))
		return
	}
	gh, p, ok := h.issueTarget(w, r, body.Project)
	if !ok {
		return
	}
	issue, err := gh.UpdateIssue(r.Context(), number, body, p)
	h.writeIssue(w, http.StatusOK, issue, err)
}

// issueTarget connects to GitHub and reads the added Project id, if given, or answers why it cannot.
func (h *Hub) issueTarget(w http.ResponseWriter, r *http.Request, id *int64) (*github.Client, *api.GitHubProject, bool) {
	var p *api.GitHubProject
	if id != nil {
		got, err := h.store.Project(r.Context(), *id)
		if errors.Is(err, store.ErrNotFound) {
			err = fmt.Errorf("%w: Project %d is not added", store.ErrInvalid, *id)
		}
		if err != nil {
			writeStoreError(w, err)
			return nil, nil, false
		}
		p = &got
	}
	gh, err := h.connectGitHub(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return nil, nil, false
	}
	return gh, p, true
}

func (h *Hub) writeIssue(w http.ResponseWriter, status int, issue api.Issue, err error) {
	switch {
	case errors.Is(err, github.ErrUnknownColumn):
		writeError(w, http.StatusBadRequest, err)
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
	default:
		h.githubChanged()
		writeJSON(w, status, issue)
	}
}
