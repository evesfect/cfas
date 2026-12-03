package server

import (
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

var statuses = []string{"Backlog", "Ready", "Implementing", "Awaiting test", "Testing", "Awaiting human review", "Done"}

const project = "https://github.com/users/eve/projects/1"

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
	h.gh.syncer.RetryDelay = time.Hour // tests retry through Retry, which a settings change calls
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
			url := issuesHub(t, workregtest.New(t), githubtest.New(t, "eve", "game", statuses...))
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
	url := issuesHub(t, wr, githubtest.New(t, "eve", "game", statuses...))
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
	url := issuesHub(t, wr, githubtest.New(t, "eve", "game", statuses...))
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

func TestIssuesAPI(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(1, githubtest.Issue{Title: "Dash", InProject: true, Status: "Ready"})
	url := issuesHub(t, workregtest.New(t), g)
	c := connect(t, url)

	if code := call(t, "GET", url+"/issues", nil, nil); code != http.StatusBadGateway {
		t.Errorf("without a Project: status %d, want 502", code)
	}
	if code := call(t, "PATCH", url+"/settings", api.SettingsUpdate{GithubProject: ptr(project)}, nil); code != http.StatusOK {
		t.Fatalf("set the Project: status %d", code)
	}
	waitIssues(t, c, func() bool { return true })

	var list api.IssueList
	if code := call(t, "GET", url+"/issues", nil, &list); code != http.StatusOK || !slices.Equal(list.Statuses, statuses) || len(list.Issues) != 1 || deref(list.Issues[0].Status) != "Ready" {
		t.Errorf("list: status %d, %+v", code, list)
	}
	for _, tc := range []struct {
		rule         string
		method, path string
		body         any
		want         int
	}{
		{"create an issue", "POST", "/issues", api.IssueCreate{Title: "Combat", Status: ptr("Backlog")}, http.StatusCreated},
		{"an issue needs a title", "POST", "/issues", api.IssueCreate{}, http.StatusBadRequest},
		{"a new issue's Status is one of the Project's", "POST", "/issues", api.IssueCreate{Title: "x", Status: ptr("Shipped")}, http.StatusBadRequest},
		{"change an issue's Status", "PATCH", "/issues/1", api.IssueUpdate{Status: ptr("Testing")}, http.StatusOK},
		{"a title cannot be emptied", "PATCH", "/issues/1", api.IssueUpdate{Title: ptr("")}, http.StatusBadRequest},
	} {
		if code := call(t, tc.method, url+tc.path, tc.body, nil); code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, code, tc.want)
		}
	}
	if got, _ := g.Issue(2); got.Title != "Combat" || got.Status != "Backlog" {
		t.Errorf("the created issue: %+v", got)
	}
	if got, _ := g.Issue(1); got.Status != "Testing" {
		t.Errorf("the changed issue: %+v", got)
	}
}

func TestStatusSyncStartsOnceGitHubIsSetUp(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true, Status: "Ready"})
	wr := workregtest.New(t)
	url := issuesHub(t, wr, g)
	c := connect(t, url)
	wr.Set(task("T1", 12, "claude:1", workreg.TaskStateTesting))
	waitIssues(t, c, func() bool { return true }) // the attempt without a Project
	if got, _ := g.Issue(12); got.Status != "Ready" {
		t.Fatalf("synced without a Project: %q", got.Status)
	}

	call(t, "PATCH", url+"/settings", api.SettingsUpdate{GithubProject: ptr(project)}, nil)
	waitIssues(t, c, func() bool { got, _ := g.Issue(12); return got.Status == "Testing" })
	var list api.IssueList
	call(t, "GET", url+"/issues", nil, &list)
	if list.SyncError != nil {
		t.Errorf("no sync error once the sync works: %q", *list.SyncError)
	}
}
