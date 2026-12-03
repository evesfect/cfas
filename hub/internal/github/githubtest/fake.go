// Package githubtest fakes the GitHub REST endpoints the hub uses: the signed-in
// user and their organizations, one repository's issues, labels and comments,
// and any number of user and organization Projects with their fields and items.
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

// Issue is an issue in the fake repository.
type Issue struct {
	Title, Body string
	Labels      []string
	Comments    []string
	PullRequest bool
}

// Project is a fake GitHub Project. Every Project also has a non-select Title field, ID 1.
type Project struct {
	Owner  string
	Org    bool
	Number int
	Title  string
	Fields []Field
}

// Field is a single-select field of a Project. Its options' IDs are OptionID of their names.
type Field struct {
	ID      int64
	Name    string
	Options []string
}

// OptionID is the ID of the option named name.
func OptionID(name string) string { return "opt-" + strings.ReplaceAll(name, " ", "-") }

type project struct {
	Project
	items map[int]map[int64]string // issue → field ID → option name
}

// GitHub is a fake GitHub serving one repository, owned by the signed-in user, and its Projects.
type GitHub struct {
	URL string

	mu       sync.Mutex
	owner    string
	repo     string
	issues   map[int]*Issue
	projects []*project
	pageSize int
	fail     int
	requests []string
}

// New serves a fake GitHub with the repository owner/repo; owner is the signed-in user.
func New(t *testing.T, owner, repo string) *GitHub {
	g := &GitHub{owner: owner, repo: repo, issues: map[int]*Issue{}, pageSize: 100}
	mux := http.NewServeMux()
	issues := "/repos/" + owner + "/" + repo + "/issues"
	mux.HandleFunc("GET "+issues, g.listIssues)
	mux.HandleFunc("POST "+issues, g.createIssue)
	mux.HandleFunc("PATCH "+issues+"/{n}", g.updateIssue)
	mux.HandleFunc("GET "+issues+"/{n}/comments", g.listComments)
	mux.HandleFunc("POST "+issues+"/{n}/comments", g.createComment)
	mux.HandleFunc("POST "+issues+"/{n}/labels", g.addLabels)
	mux.HandleFunc("DELETE "+issues+"/{n}/labels/{name}", g.removeLabel)
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) { write(w, http.StatusOK, map[string]any{"login": owner}) })
	mux.HandleFunc("GET /user/orgs", g.listOrgs)
	for _, kind := range []string{"users", "orgs"} {
		base := "/" + kind + "/{owner}/projectsV2"
		mux.HandleFunc("GET "+base, g.listProjects)
		mux.HandleFunc("GET "+base+"/{n}", g.withProject(g.getProject))
		mux.HandleFunc("GET "+base+"/{n}/fields", g.withProject(g.listFields))
		mux.HandleFunc("GET "+base+"/{n}/items", g.withProject(g.listItems))
		mux.HandleFunc("POST "+base+"/{n}/items", g.withProject(g.addItem))
		mux.HandleFunc("PATCH "+base+"/{n}/items/{id}", g.withProject(g.updateItem))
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

// Add puts an issue in the repository, or replaces it.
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

// AddProject creates a Project, or replaces one with the same owner and number, keeping its items.
func (g *GitHub) AddProject(p Project) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if old := g.find(p.Owner, p.Org, p.Number); old != nil {
		old.Project = p
		return
	}
	g.projects = append(g.projects, &project{Project: p, items: map[int]map[int64]string{}})
}

// Put makes an issue an item of a Project, with the given option name per field ID.
func (g *GitHub) Put(p Project, issue int, values map[int64]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if values == nil {
		values = map[int64]string{}
	}
	g.find(p.Owner, p.Org, p.Number).items[issue] = values
}

// Value is an issue's option name in a Project's field, and whether the issue is an item of the Project.
func (g *GitHub) Value(p Project, issue int, field int64) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	values, ok := g.find(p.Owner, p.Org, p.Number).items[issue]
	return values[field], ok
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

func (g *GitHub) find(owner string, org bool, number int) *project {
	for _, p := range g.projects {
		if p.Owner == owner && p.Org == org && p.Number == number {
			return p
		}
	}
	return nil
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

func (g *GitHub) listOrgs(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []map[string]any{}
	seen := map[string]bool{}
	for _, p := range g.projects {
		if p.Org && !seen[p.Owner] {
			seen[p.Owner] = true
			out = append(out, map[string]any{"login": p.Owner})
		}
	}
	write(w, http.StatusOK, out)
}

func projectJSON(p *project) map[string]any {
	return map[string]any{"id": 500 + p.Number, "number": p.Number, "title": p.Title, "owner": map[string]any{"login": p.Owner}}
}

func (g *GitHub) listProjects(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	org := strings.HasPrefix(r.URL.Path, "/orgs/")
	out := []map[string]any{}
	for _, p := range g.projects {
		if p.Owner == r.PathValue("owner") && p.Org == org {
			out = append(out, projectJSON(p))
		}
	}
	write(w, http.StatusOK, out)
}

// withProject serves a request on the Project its path names, holding g.mu.
func (g *GitHub) withProject(f func(http.ResponseWriter, *http.Request, *project)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.PathValue("n"))
		g.mu.Lock()
		defer g.mu.Unlock()
		p := g.find(r.PathValue("owner"), strings.HasPrefix(r.URL.Path, "/orgs/"), n)
		if p == nil {
			write(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
			return
		}
		f(w, r, p)
	}
}

func (g *GitHub) getProject(w http.ResponseWriter, _ *http.Request, p *project) {
	write(w, http.StatusOK, projectJSON(p))
}

func (g *GitHub) listFields(w http.ResponseWriter, _ *http.Request, p *project) {
	out := []map[string]any{{"id": 1, "name": "Title", "data_type": "title"}}
	for _, f := range p.Fields {
		options := []map[string]any{}
		for _, o := range f.Options {
			options = append(options, map[string]any{"id": OptionID(o), "name": map[string]any{"raw": o, "html": o}})
		}
		out = append(out, map[string]any{"id": f.ID, "name": f.Name, "data_type": "single_select", "options": options})
	}
	write(w, http.StatusOK, out)
}

// itemJSON lists the values of the fields asked for, as GitHub does.
func (g *GitHub) itemJSON(p *project, n int, asked []string) map[string]any {
	fields := []map[string]any{}
	for _, f := range p.Fields {
		if v := p.items[n][f.ID]; v != "" && slices.Contains(asked, strconv.FormatInt(f.ID, 10)) {
			fields = append(fields, map[string]any{"id": f.ID, "name": f.Name, "data_type": "single_select",
				"value": map[string]any{"id": OptionID(v), "name": map[string]any{"raw": v}}})
		}
	}
	return map[string]any{"id": p.Number*1000 + n, "content_type": "Issue", "content": g.issueJSON(n, g.issues[n]), "fields": fields}
}

func (g *GitHub) listItems(w http.ResponseWriter, r *http.Request, p *project) {
	numbers := []int{}
	for n := range p.items {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	asked := strings.Split(r.URL.Query().Get("fields"), ",")
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	out, last := []map[string]any{}, 0
	for _, n := range numbers {
		if n > after && len(out) < g.pageSize {
			out, last = append(out, g.itemJSON(p, n, asked)), n
		}
	}
	if len(out) > 0 && last < numbers[len(numbers)-1] {
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?after=%d>; rel="next"`, g.URL, r.URL.Path, last))
	}
	write(w, http.StatusOK, out)
}

func (g *GitHub) addItem(w http.ResponseWriter, r *http.Request, p *project) {
	var req struct {
		Type, Owner, Repo string
		Number            int
	}
	json.NewDecoder(r.Body).Decode(&req)
	if _, ok := g.issues[req.Number]; req.Type != "Issue" || req.Owner != g.owner || req.Repo != g.repo || !ok {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "bad item"})
		return
	}
	if p.items[req.Number] == nil {
		p.items[req.Number] = map[int64]string{}
	}
	write(w, http.StatusCreated, g.itemJSON(p, req.Number, nil))
}

func (g *GitHub) updateItem(w http.ResponseWriter, r *http.Request, p *project) {
	var req struct {
		Fields []struct {
			ID    int64  `json:"id"`
			Value string `json:"value"`
		}
	}
	json.NewDecoder(r.Body).Decode(&req)
	id, _ := strconv.Atoi(r.PathValue("id"))
	n := id - p.Number*1000
	values, ok := p.items[n]
	if !ok || len(req.Fields) != 1 {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "bad update"})
		return
	}
	i := slices.IndexFunc(p.Fields, func(f Field) bool { return f.ID == req.Fields[0].ID })
	if i < 0 {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "unknown field"})
		return
	}
	o := slices.IndexFunc(p.Fields[i].Options, func(o string) bool { return OptionID(o) == req.Fields[0].Value })
	if o < 0 {
		write(w, http.StatusUnprocessableEntity, map[string]any{"message": "unknown option"})
		return
	}
	values[req.Fields[0].ID] = p.Fields[i].Options[o]
	write(w, http.StatusOK, g.itemJSON(p, n, nil))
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
