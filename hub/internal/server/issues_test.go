package server

import (
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/github"
	"github.com/evesfect/unity-orchestration/hub/internal/github/githubtest"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
	"github.com/evesfect/unity-orchestration/hub/internal/workregtest"
)

const status = int64(7)

// board is a Project whose Status field holds the team's own columns.
var board = githubtest.Project{Owner: "eve", Number: 1, Title: "Game", Fields: []githubtest.Field{
	{ID: status, Name: "Status", Options: []string{"Backlog", "Ready", "In Progress", "Done"}},
}}

// issuesHub runs a hub on a game repository whose origin is eve/game on the fake
// GitHub g, following the fake workreg wr. Its agents run the helper in lines mode.
func issuesHub(t *testing.T, wr *workregtest.Workreg, g *githubtest.GitHub) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/eve/game.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	url, h := startHubWith(t, Options{
		Repo:   repo,
		Agents: map[api.AgentName][]string{api.Claude: helper("lines"), api.Codex: helper("lines")},
		GitHub: &github.Config{API: g.URL, Token: func() (string, error) { return "test-token", nil }},
	}, Service{Name: api.Workreg, URL: wr.URL})
	h.gh.syncer.RetryDelay = time.Hour // tests retry through Retry, which a mapping change calls
	return url
}

// waitIssues waits for issues messages until ok holds after one.
func waitIssues(t *testing.T, c *wsClient, ok func() bool) {
	t.Helper()
	for {
		for recv(t, c.msgs).Type != "issues" {
		}
		if ok() {
			return
		}
	}
}

func task(id string, issue int, owner string, state workreg.TaskState) workreg.Task {
	return workreg.Task{Id: id, Issue: issue, Owner: workreg.ParticipantId(owner), State: state}
}

func TestIdle(t *testing.T) {
	t.Parallel()
	claude, issue12, issue14 := api.Claude, 12, 14
	running := api.Session{Id: 1, Kind: api.Agent, Agent: &claude, Participant: "claude:1", State: api.Running, Issue: &issue12}
	with := func(change func(*api.Session)) api.Session { s := running; change(&s); return s }
	for _, tc := range []struct {
		rule    string
		session api.Session
		tasks   []workreg.Task
		want    bool
	}{
		{"its task is done", running, []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateDone)}, true},
		{"its task is released", running, []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateReleased)}, true},
		{"its task is active", running, []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateImplementing)}, false},
		{"it has not claimed its issue yet", running, nil, false},
		{"a task on its issue owned by another participant is not its own", running, []workreg.Task{task("T1", 12, "codex:2", workreg.TaskStateDone)}, false},
		{"a finished task on an earlier issue does not count", with(func(s *api.Session) { s.Issue = &issue14 }), []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateDone)}, false},
		{"a released task does not hide an active one on the same issue", running, []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateReleased), task("T2", 12, "claude:1", workreg.TaskStateTesting)}, false},
		{"a session never assigned an issue is not reused", with(func(s *api.Session) { s.Issue = nil }), nil, false},
		{"an ended session is not idle", with(func(s *api.Session) { s.State = api.Exited }), []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateDone)}, false},
		{"a shell session is not idle", with(func(s *api.Session) { s.Kind, s.Agent = api.Shell, nil }), []workreg.Task{task("T1", 12, "claude:1", workreg.TaskStateDone)}, false},
	} {
		if got := idle(tc.session, tc.tasks); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.rule, got, tc.want)
		}
	}
}

func TestAssignStartsAnAgentOnTheIssue(t *testing.T) {
	t.Parallel()
	for _, agent := range []api.AgentName{api.Claude, api.Codex} {
		t.Run(string(agent), func(t *testing.T) {
			t.Parallel()
			url := issuesHub(t, workregtest.New(t), githubtest.New(t, "eve", "game"))
			c := connect(t, url)
			var s api.Session
			if code := call(t, "POST", url+"/issues/12/assign", api.Assignment{Agent: &agent}, &s); code != http.StatusCreated {
				t.Fatalf("status %d", code)
			}
			if s.Kind != api.Agent || deref(s.Agent) != agent || deref(s.Issue) != 12 {
				t.Errorf("got %+v, want a %s session on issue 12", s, agent)
			}
			waitSession(t, c, s.Id, func(s api.Session) bool { return deref(s.Issue) == 12 })
			c.send(t, api.SubscribeMessage{Type: api.Subscribe, Session: s.Id})
			out := &output{session: s.Id}
			out.waitFor(t, c, `id:`+s.Participant)
			out.waitFor(t, c, `args:["Work on issue #12 following CLAUDE.md/AGENTS.md."]`)
		})
	}
}

func TestAssignReusesAnIdleSession(t *testing.T) {
	t.Parallel()
	wr := workregtest.New(t)
	url := issuesHub(t, wr, githubtest.New(t, "eve", "game"))
	c := connect(t, url)
	claude := api.Claude
	var s api.Session
	call(t, "POST", url+"/issues/12/assign", api.Assignment{Agent: &claude}, &s)

	idleNow := func() []int64 {
		var list []api.Session
		if code := call(t, "GET", url+"/sessions/idle", nil, &list); code != http.StatusOK {
			t.Fatalf("idle sessions: status %d", code)
		}
		ids := []int64{}
		for _, s := range list {
			ids = append(ids, s.Id)
		}
		return ids
	}
	if got := idleNow(); len(got) != 0 {
		t.Errorf("a session that has not claimed its issue is busy: idle %v", got)
	}
	wr.Set(task("T1", 12, s.Participant, workreg.TaskStateDone))
	if got := idleNow(); !slices.Equal(got, []int64{s.Id}) {
		t.Errorf("a session whose task is done is idle: idle %v", got)
	}

	var reused api.Session
	if code := call(t, "POST", url+"/issues/14/assign", api.Assignment{Session: &s.Id}, &reused); code != http.StatusOK {
		t.Fatalf("assigning an idle session: status %d", code)
	}
	if reused.Id != s.Id || deref(reused.Issue) != 14 {
		t.Errorf("got %+v, want session %d on issue 14", reused, s.Id)
	}
	c.send(t, api.SubscribeMessage{Type: api.Subscribe, Session: s.Id})
	(&output{session: s.Id}).waitFor(t, c, "got:Work on issue #14 following CLAUDE.md/AGENTS.md.")
	if got := idleNow(); len(got) != 0 {
		t.Errorf("a reused session is busy again: idle %v", got)
	}
}

func TestAssignRejects(t *testing.T) {
	t.Parallel()
	wr := workregtest.New(t)
	url := issuesHub(t, wr, githubtest.New(t, "eve", "game"))
	claude := api.Claude
	var busy api.Session
	call(t, "POST", url+"/issues/12/assign", api.Assignment{Agent: &claude}, &busy)
	wr.Set(task("T1", 12, busy.Participant, workreg.TaskStateImplementing))
	plain := newAgent(t, url, api.Claude)
	unknown := int64(99)
	for _, tc := range []struct {
		rule string
		body api.Assignment
		want int
	}{
		{"an assignment needs an agent or a session", api.Assignment{}, http.StatusBadRequest},
		{"an assignment takes an agent or a session, not both", api.Assignment{Agent: &claude, Session: &busy.Id}, http.StatusBadRequest},
		{"an unknown session", api.Assignment{Session: &unknown}, http.StatusNotFound},
		{"a session whose task is active is busy", api.Assignment{Session: &busy.Id}, http.StatusConflict},
		{"a session never assigned an issue is not reused", api.Assignment{Session: &plain.Id}, http.StatusConflict},
	} {
		if code := call(t, "POST", url+"/issues/14/assign", tc.body, nil); code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, code, tc.want)
		}
	}
}

func TestProjectsAPI(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(board)
	url := issuesHub(t, workregtest.New(t), g)
	var p api.GitHubProject
	if code := call(t, "POST", url+"/github/projects", api.GitHubProjectAdd{Owner: "eve", Number: 1}, &p); code != http.StatusCreated || p.Title != "Game" || p.StatusField != nil {
		t.Fatalf("add a Project: status %d, %+v", code, p)
	}
	id := fmt.Sprint(p.Id)
	field := status
	for _, tc := range []struct {
		rule         string
		method, path string
		body         any
		want         int
	}{
		{"the user's Projects are available", "GET", "/github/projects/available", nil, http.StatusOK},
		{"a Project is added once", "POST", "/github/projects", api.GitHubProjectAdd{Owner: "eve", Number: 1}, http.StatusConflict},
		{"a Project needs an owner and a number", "POST", "/github/projects", api.GitHubProjectAdd{}, http.StatusBadRequest},
		{"a Project GitHub does not have", "POST", "/github/projects", api.GitHubProjectAdd{Owner: "eve", Number: 9}, http.StatusBadGateway},
		{"an added Project's fields", "GET", "/github/projects/" + id + "/fields", nil, http.StatusOK},
		{"the fields of a Project not added", "GET", "/github/projects/99/fields", nil, http.StatusNotFound},
		{"map task states to columns", "PATCH", "/github/projects/" + id, api.GitHubProjectUpdate{StatusField: &field, StatusMap: &api.StatusMap{"done": githubtest.OptionID("Done")}}, http.StatusOK},
		{"a mapping key is a task state", "PATCH", "/github/projects/" + id, api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"shipped": "x"}}, http.StatusBadRequest},
		{"map a Project not added", "PATCH", "/github/projects/99", api.GitHubProjectUpdate{}, http.StatusNotFound},
		{"the issues of a Project not added", "GET", "/issues?project=99", nil, http.StatusNotFound},
	} {
		if code := call(t, tc.method, url+tc.path, tc.body, nil); code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, code, tc.want)
		}
	}
	var list []api.GitHubProject
	if call(t, "GET", url+"/github/projects", nil, &list); len(list) != 1 || list[0].StatusMap["done"] != githubtest.OptionID("Done") {
		t.Errorf("the added Projects: %+v", list)
	}
	if code := call(t, "DELETE", url+"/github/projects/"+id, nil, nil); code != http.StatusNoContent {
		t.Errorf("remove a Project: status %d", code)
	}
	if code := call(t, "DELETE", url+"/github/projects/"+id, nil, nil); code != http.StatusNotFound {
		t.Errorf("remove a removed Project: status %d", code)
	}
}

func TestIssuesAPI(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(board)
	g.Add(1, githubtest.Issue{Title: "Dash"})
	g.Add(2, githubtest.Issue{Title: "Outside"})
	g.Put(board, 1, map[int64]string{status: "Ready"})
	url := issuesHub(t, workregtest.New(t), g)
	var p api.GitHubProject
	call(t, "POST", url+"/github/projects", api.GitHubProjectAdd{Owner: "eve", Number: 1}, &p)
	field := status
	call(t, "PATCH", url+fmt.Sprintf("/github/projects/%d", p.Id), api.GitHubProjectUpdate{StatusField: &field}, nil)

	var all, inBoard api.IssueList
	if code := call(t, "GET", url+"/issues", nil, &all); code != http.StatusOK || len(all.Issues) != 2 || len(all.Columns) != 0 {
		t.Errorf("without a Project: status %d, %+v", code, all)
	}
	if code := call(t, "GET", url+fmt.Sprintf("/issues?project=%d", p.Id), nil, &inBoard); code != http.StatusOK || !slices.Equal(inBoard.Columns, board.Fields[0].Options) || len(inBoard.Issues) != 1 || deref(inBoard.Issues[0].Column) != "Ready" {
		t.Errorf("with a Project: status %d, %+v", code, inBoard)
	}
	unknown := int64(99)
	for _, tc := range []struct {
		rule         string
		method, path string
		body         any
		want         int
	}{
		{"create an issue in a Project's column", "POST", "/issues", api.IssueCreate{Title: "Combat", Project: &p.Id, Column: ptr("Backlog")}, http.StatusCreated},
		{"an issue needs a title", "POST", "/issues", api.IssueCreate{}, http.StatusBadRequest},
		{"a column needs a Project", "POST", "/issues", api.IssueCreate{Title: "x", Column: ptr("Backlog")}, http.StatusBadRequest},
		{"a column is one of the Project's", "POST", "/issues", api.IssueCreate{Title: "x", Project: &p.Id, Column: ptr("Shipped")}, http.StatusBadRequest},
		{"the Project is an added one", "POST", "/issues", api.IssueCreate{Title: "x", Project: &unknown}, http.StatusBadRequest},
		{"change an issue's column", "PATCH", "/issues/1", api.IssueUpdate{Project: &p.Id, Column: ptr("Done")}, http.StatusOK},
		{"a title cannot be emptied", "PATCH", "/issues/1", api.IssueUpdate{Title: ptr("")}, http.StatusBadRequest},
	} {
		if code := call(t, tc.method, url+tc.path, tc.body, nil); code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, code, tc.want)
		}
	}
	if got, _ := g.Issue(3); got.Title != "Combat" {
		t.Errorf("the created issue: %+v", got)
	}
	if got, _ := g.Value(board, 3, status); got != "Backlog" {
		t.Errorf("the created issue's column: %q", got)
	}
	if got, _ := g.Value(board, 1, status); got != "Done" {
		t.Errorf("the changed issue's column: %q", got)
	}
}

func TestSyncRetriesOnceTheMappingIsFixed(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(board)
	g.Add(12, githubtest.Issue{})
	g.Put(board, 12, map[int64]string{status: "Backlog"})
	wr := workregtest.New(t)
	url := issuesHub(t, wr, g)
	c := connect(t, url)
	var p api.GitHubProject
	call(t, "POST", url+"/github/projects", api.GitHubProjectAdd{Owner: "eve", Number: 1}, &p)
	field, path := status, url+fmt.Sprintf("/github/projects/%d", p.Id)
	call(t, "PATCH", path, api.GitHubProjectUpdate{StatusField: &field, StatusMap: &api.StatusMap{"implementing": "opt-deleted"}}, nil)

	wr.Set(task("T1", 12, "claude:1", workreg.TaskStateImplementing))
	syncError := func() string {
		var list api.IssueList
		call(t, "GET", url+"/issues", nil, &list)
		return deref(list.SyncError)
	}
	waitIssues(t, c, func() bool { return syncError() != "" })
	call(t, "PATCH", path, api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"implementing": githubtest.OptionID("In Progress")}}, nil)
	waitIssues(t, c, func() bool { got, _ := g.Value(board, 12, status); return got == "In Progress" })
	if got := syncError(); got != "" {
		t.Errorf("no sync error once the sync works: %q", got)
	}
}
