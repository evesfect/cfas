// Package githubtest fakes the GitHub REST endpoints the hub uses: one
// repository's issues, labels and comments, and one Project's Status field and items.
package githubtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// StatusFieldID is the Project's Status field.
const StatusFieldID = 7

// Issue is an issue in the fake repository.
type Issue struct {
	Title, Body string
	Labels      []string
	Comments    []string
	PullRequest bool
	// InProject is whether the issue is a Project item; Status is its Status there, if any.
	InProject bool
	Status    string
}

// GitHub is a fake GitHub serving one repository and one Project.
type GitHub struct {
	URL string

	mu       sync.Mutex
	owner    string
	repo     string
	statuses []string
	issues   map[int]*Issue
	pageSize int
	fail     int
	requests []string
}

// New serves a fake GitHub with the repository owner/repo and a Project, owned
// by owner, whose Status options are statuses.
func New(t *testing.T, owner, repo string, statuses ...string) *GitHub {
	g := &GitHub{owner: owner, repo: repo, statuses: statuses, issues: map[int]*Issue{}, pageSize: 100}
	mux := http.NewServeMux()
	issues := "/repos/" + owner + "/" + repo + "/issues"
	mux.HandleFunc("GET "+issues, g.listIssues)
	mux.HandleFunc("POST "+issues, g.createIssue)
	mux.HandleFunc("PATCH "+issues+"/{n}", g.updateIssue)
	mux.HandleFunc("GET "+issues+"/{n}/comments", g.listComments)
	mux.HandleFunc("POST "+issues+"/{n}/comments", g.createComment)
	mux.HandleFunc("POST "+issues+"/{n}/labels", g.addLabels)
	mux.HandleFunc("DELETE "+issues+"/{n}/labels/{name}", g.removeLabel)
	for _, kind := range []string{"users", "orgs"} {
		project := "/" + kind + "/" + owner + "/projectsV2/1"
		mux.HandleFunc("GET "+project+"/fields", g.listFields)
		mux.HandleFunc("GET "+project+"/items", g.listItems)
		mux.HandleFunc("POST "+project+"/items", g.addItem)
		mux.HandleFunc("PATCH "+project+"/items/{id}", g.updateItem)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.requests = append(g.requests, r.Method+" "+r.URL.Path)
		failing := g.fail > 0
		if failing {
			g.fail--
		}
		g.mu.Unlock()
		if failing {
			http.Error(w, `{"message":"fake failure"}`, http.StatusInternalServerError)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	g.URL = srv.URL
	return g
}

// Add puts an issue in the repository.
func (g *GitHub) Add(number int, is Issue) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.issues[number] = &is
}

// Issue returns a copy of an issue, or false if there is none.
func (g *GitHub) Issue(number int) (Issue, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	is, ok := g.issues[number]
	if !ok {
		return Issue{}, false
	}
	c := *is
	c.Labels, c.Comments = slices.Clone(is.Labels), slices.Clone(is.Comments)
	return c, true
}

// Fail makes the next n requests fail.
func (g *GitHub) Fail(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = n
}

// PageSize sets how many Project items one page lists.
func (g *GitHub) PageSize(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pageSize = n
}

// Requests returns each request so far as "METHOD path".
func (g *GitHub) Requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.requests)
}

func (g *GitHub) issueJSON(n int, is *Issue) map[string]any {
	labels := []map[string]any{}
	for _, l := range is.Labels {
		labels = append(labels, map[string]any{"name": l})
	}
	out := map[string]any{
		"id": 100000 + n, "number": n, "title": is.Title, "body": is.Body, "state": "open", "labels": labels,
		"html_url":       fmt.Sprintf("https://github.com/%s/%s/issues/%d", g.owner, g.repo, n),
		"repository_url": fmt.Sprintf("%s/repos/%s/%s", g.URL, g.owner, g.repo),
	}
	if is.PullRequest {
		out["pull_request"] = map[string]any{"url": "x"}
	}
	return out
}

func (g *GitHub) listIssues(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	numbers := make([]int, 0, len(g.issues))
	for n := range g.issues {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	slices.Reverse(numbers)
	out := []map[string]any{}
	for _, n := range numbers {
		out = append(out, g.issueJSON(n, g.issues[n]))
	}
	write(w, http.StatusOK, out)
}

type issueRequest struct {
	Title *string `json:"title"`
	Body  *string `json:"body"`
}

func (g *GitHub) createIssue(w http.ResponseWriter, r *http.Request) {
	var req issueRequest
	json.NewDecoder(r.Body).Decode(&req)
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 1
	for k := range g.issues {
		n = max(n, k+1)
	}
	is := &Issue{Title: deref(req.Title), Body: deref(req.Body)}
	g.issues[n] = is
	write(w, http.StatusCreated, g.issueJSON(n, is))
}

func (g *GitHub) updateIssue(w http.ResponseWriter, r *http.Request) {
	var req issueRequest
	json.NewDecoder(r.Body).Decode(&req)
	g.withIssue(w, r, func(n int, is *Issue) {
		if req.Title != nil {
			is.Title = *req.Title
		}
		if req.Body != nil {
			is.Body = *req.Body
		}
		write(w, http.StatusOK, g.issueJSON(n, is))
	})
}

func (g *GitHub) listComments(w http.ResponseWriter, r *http.Request) {
	g.withIssue(w, r, func(_ int, is *Issue) {
		out := []map[string]any{}
		for i := len(is.Comments) - 1; i >= 0; i-- {
			out = append(out, map[string]any{"body": is.Comments[i]})
		}
		write(w, http.StatusOK, out)
	})
}

func (g *GitHub) createComment(w http.ResponseWriter, r *http.Request) {
	var req struct{ Body string }
	json.NewDecoder(r.Body).Decode(&req)
	g.withIssue(w, r, func(_ int, is *Issue) {
		is.Comments = append(is.Comments, req.Body)
		write(w, http.StatusCreated, map[string]any{"body": req.Body})
	})
}

func (g *GitHub) addLabels(w http.ResponseWriter, r *http.Request) {
	var req []string
	json.NewDecoder(r.Body).Decode(&req)
	g.withIssue(w, r, func(_ int, is *Issue) {
		for _, l := range req {
			if !slices.Contains(is.Labels, l) {
				is.Labels = append(is.Labels, l)
			}
		}
		write(w, http.StatusOK, []any{})
	})
}

func (g *GitHub) removeLabel(w http.ResponseWriter, r *http.Request) {
	g.withIssue(w, r, func(_ int, is *Issue) {
		i := slices.Index(is.Labels, r.PathValue("name"))
		if i < 0 {
			write(w, http.StatusNotFound, map[string]any{"message": "Label does not exist"})
			return
		}
		is.Labels = slices.Delete(is.Labels, i, i+1)
		write(w, http.StatusOK, []any{})
	})
}

func optionID(status string) string { return "opt-" + strings.ReplaceAll(status, " ", "-") }

func (g *GitHub) listFields(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	options := []map[string]any{}
	for _, s := range g.statuses {
		options = append(options, map[string]any{"id": optionID(s), "name": map[string]any{"raw": s, "html": s}})
	}
	write(w, http.StatusOK, []map[string]any{
		{"id": 1, "name": "Title", "data_type": "title"},
		{"id": StatusFieldID, "name": "Status", "data_type": "single_select", "options": options},
	})
}

func (g *GitHub) itemJSON(n int, is *Issue) map[string]any {
	fields := []map[string]any{}
	if is.Status != "" {
		fields = append(fields, map[string]any{"id": StatusFieldID, "name": "Status", "data_type": "single_select",
			"value": map[string]any{"id": optionID(is.Status), "name": map[string]any{"raw": is.Status}}})
	}
	return map[string]any{"id": 1000 + n, "content_type": "Issue", "content": g.issueJSON(n, is), "fields": fields}
}

func (g *GitHub) listItems(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	numbers := []int{}
	for n, is := range g.issues {
		if is.InProject {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	out, last := []map[string]any{}, 0
	for _, n := range numbers {
		if n > after && len(out) < g.pageSize {
			out, last = append(out, g.itemJSON(n, g.issues[n])), n
		}
	}
	if len(out) > 0 && last < numbers[len(numbers)-1] {
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?after=%d>; rel="next"`, g.URL, r.URL.Path, last))
	}
	write(w, http.StatusOK, out)
}

func (g *GitHub) addItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type, Owner, Repo string
		Number            int
	}
	json.NewDecoder(r.Body).Decode(&req)
	g.mu.Lock()
	defer g.mu.Unlock()
	is, ok := g.issues[req.Number]
	if req.Type != "Issue" || req.Owner != g.owner || req.Repo != g.repo || !ok {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "bad item"})
		return
	}
	is.InProject = true
	write(w, http.StatusCreated, g.itemJSON(req.Number, is))
}

func (g *GitHub) updateItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fields []struct {
			ID    int64  `json:"id"`
			Value string `json:"value"`
		}
	}
	json.NewDecoder(r.Body).Decode(&req)
	id, _ := strconv.Atoi(r.PathValue("id"))
	g.mu.Lock()
	defer g.mu.Unlock()
	is, ok := g.issues[id-1000]
	if !ok || !is.InProject || len(req.Fields) != 1 || req.Fields[0].ID != StatusFieldID {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "bad update"})
		return
	}
	i := slices.IndexFunc(g.statuses, func(s string) bool { return optionID(s) == req.Fields[0].Value })
	if i < 0 {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "unknown option"})
		return
	}
	is.Status = g.statuses[i]
	write(w, http.StatusOK, g.itemJSON(id-1000, is))
}

func (g *GitHub) withIssue(w http.ResponseWriter, r *http.Request, f func(int, *Issue)) {
	n, _ := strconv.Atoi(r.PathValue("n"))
	g.mu.Lock()
	defer g.mu.Unlock()
	is, ok := g.issues[n]
	if !ok {
		write(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		return
	}
	f(n, is)
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
