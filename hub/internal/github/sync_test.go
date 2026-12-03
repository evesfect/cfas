package github_test

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/github"
	"github.com/evesfect/unity-orchestration/hub/internal/github/githubtest"
	"github.com/evesfect/unity-orchestration/hub/internal/store"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
	"github.com/evesfect/unity-orchestration/hub/internal/workregtest"
)

// set gives a fake workreg task id on issue, owned by claude:3, in state; a done task has its commit.
func set(wr *workregtest.Workreg, id string, issue int, state workreg.TaskState) {
	task := workreg.Task{Id: id, Issue: issue, Owner: "claude:3", State: state, Project: "game"}
	if state == workreg.TaskStateDone {
		task.Commit, task.CommitInfo = ptr("abc1234def"), &workreg.CommitInfo{Type: "feat", Summary: "Add dash ability", Notes: []string{"Dash"}}
	}
	wr.Set(task)
}

func gameRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/eve/game.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path, api.Settings{ScrollbackBytes: 1, Shell: api.Command{"sh"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// syncRun is one running Syncer; results receives the outcome of every attempt.
type syncRun struct {
	syncer  *github.Syncer
	results chan error
	stop    func()
}

func startSync(t *testing.T, wr *workregtest.Workreg, st *store.Store, connect func(context.Context) (*github.Client, error)) *syncRun {
	t.Helper()
	run := &syncRun{results: make(chan error, 100)}
	run.syncer = github.NewSyncer(wr.URL, st, connect, func(err error) { run.results <- err })
	run.syncer.RetryDelay = time.Hour // tests retry through failures with Retry
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.syncer.Run(ctx)
	}()
	run.stop = func() { cancel(); <-done }
	t.Cleanup(run.stop)
	return run
}

// next waits for the sync's next attempt and returns its error.
func (r *syncRun) next(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.results:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the sync made no attempt")
		return nil
	}
}

// until waits for the sync's next successful attempt.
func (r *syncRun) until(t *testing.T) {
	t.Helper()
	for r.next(t) != nil {
	}
}

func connectTo(t *testing.T, g *githubtest.GitHub) func(context.Context) (*github.Client, error) {
	repo := gameRepo(t)
	config := github.Config{API: g.URL, Token: func() (string, error) { return "test-token", nil }}
	return func(ctx context.Context) (*github.Client, error) { return config.Connect(ctx, repo) }
}

const status = int64(7)

// board is a Project whose Status field holds the team's own columns.
var board = githubtest.Project{Owner: "eve", Number: 1, Title: "Game", Fields: []githubtest.Field{
	{ID: status, Name: "Status", Options: []string{"Backlog", "Ready", "In Progress", "Done"}},
}}

var workflow = api.StatusMap{
	"implementing": githubtest.OptionID("In Progress"),
	"done":         githubtest.OptionID("Done"),
	"released":     githubtest.OptionID("Ready"),
}

// fixture is a fake GitHub with board, holding issue #12 in Backlog, and a store with board added and mapped by workflow.
func fixture(t *testing.T) (*githubtest.GitHub, *store.Store) {
	t.Helper()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(board)
	g.Add(12, githubtest.Issue{})
	g.Put(board, 12, map[int64]string{status: "Backlog"})
	st := openStore(t, filepath.Join(t.TempDir(), "hub.db"))
	addProject(t, st, board, workflow)
	return g, st
}

func addProject(t *testing.T, st *store.Store, p githubtest.Project, m api.StatusMap) {
	t.Helper()
	added, err := st.AddProject(context.Background(), api.GitHubProjectRef{Owner: p.Owner, Org: p.Org, Number: p.Number, Title: p.Title, Url: "https://example.com"})
	if err == nil {
		_, err = st.UpdateProject(context.Background(), added.Id, api.GitHubProjectUpdate{StatusField: ptr(status), StatusMap: &m})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func column(g *githubtest.GitHub, p githubtest.Project, issue int) string {
	v, _ := g.Value(p, issue, status)
	return v
}

func TestSyncFollowsTaskState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule         string
		labels       []string
		state        workreg.TaskState
		wantColumn   string
		wantLabels   []string
		wantComments []string
	}{
		{"a claimed task moves its issue to the mapped column", nil, workreg.TaskStateImplementing, "In Progress", nil, nil},
		{"a blocked task labels its issue", nil, workreg.TaskStateBlocked, "Backlog", []string{"blocked"}, nil},
		{"an unblocked task's issue loses the label", []string{"blocked"}, workreg.TaskStateImplementing, "In Progress", nil, nil},
		{"a state not mapped leaves the column", nil, workreg.TaskStateTesting, "Backlog", nil, nil},
		{"a released task's issue goes to its mapped column", nil, workreg.TaskStateReleased, "Ready", nil, nil},
		{"a done task's issue is moved with a completion comment", nil, workreg.TaskStateDone, "Done", nil,
			[]string{"<!-- hub:done T1 -->\nDone by claude:3 (task T1) in commit abc1234: Add dash ability."}},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			t.Parallel()
			g, st := fixture(t)
			g.Add(12, githubtest.Issue{Labels: tc.labels})
			wr := workregtest.New(t)
			set(wr, "T1", 12, tc.state)
			startSync(t, wr, st, connectTo(t, g)).until(t)
			got, _ := g.Issue(12)
			if column(g, board, 12) != tc.wantColumn || !slices.Equal(got.Labels, tc.wantLabels) || !slices.Equal(got.Comments, tc.wantComments) {
				t.Errorf("got column %q labels %v comments %q; want %q %v %q", column(g, board, 12), got.Labels, got.Comments, tc.wantColumn, tc.wantLabels, tc.wantComments)
			}
		})
	}
}

func TestSyncWithoutProjects(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.Add(12, githubtest.Issue{})
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateDone)
	startSync(t, wr, openStore(t, filepath.Join(t.TempDir(), "hub.db")), connectTo(t, g)).until(t)
	if got, _ := g.Issue(12); len(got.Comments) != 1 {
		t.Errorf("a done task is commented on with no Project added: %q", got.Comments)
	}
	if slices.ContainsFunc(g.Requests(), func(r string) bool { return strings.Contains(r, "projectsV2") }) {
		t.Errorf("no Project is read: %v", g.Requests())
	}
}

func TestSyncMovesTheIssueInEveryProject(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	studio := board
	studio.Owner, studio.Org, studio.Title = "acme", true, "Studio"
	other := board
	other.Number, other.Title = 2, "Other"
	for _, p := range []githubtest.Project{studio, other} {
		g.AddProject(p)
		addProject(t, st, p, workflow)
	}
	g.Put(studio, 12, nil)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateImplementing)
	startSync(t, wr, st, connectTo(t, g)).until(t)
	for _, tc := range []struct {
		rule    string
		project githubtest.Project
		want    string
	}{
		{"a user's Project holding the issue", board, "In Progress"},
		{"an organization's Project holding the issue", studio, "In Progress"},
	} {
		if got := column(g, tc.project, 12); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.rule, got, tc.want)
		}
	}
	if _, in := g.Value(other, 12, status); in {
		t.Error("an issue is never added to a Project")
	}
}

func TestSyncReportsABrokenMapping(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateDone)
	g.AddProject(githubtest.Project{Owner: "eve", Number: 1, Title: "Game", Fields: []githubtest.Field{
		{ID: status, Name: "Status", Options: []string{"Backlog", "Ready", "In Progress"}}, // Done was deleted
	}})
	run := startSync(t, wr, st, connectTo(t, g))
	if err := run.next(t); err == nil || !strings.Contains(err.Error(), `"Game"`) {
		t.Fatalf("got %v, want an error naming the Project", err)
	}
	p, _ := st.Projects(context.Background())
	st.UpdateProject(context.Background(), p[0].Id, api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"done": githubtest.OptionID("Ready")}})
	run.syncer.Retry()
	run.until(t)
	if got := column(g, board, 12); got != "Ready" {
		t.Errorf("once the mapping is fixed the waiting events are applied: %q", got)
	}
}

func TestSyncReplayCommentsOnce(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateDone)
	first := startSync(t, wr, st, connectTo(t, g))
	first.until(t)
	first.stop()
	// A cursor lost after the comment was posted: the whole history is applied again.
	st.SetCursor(context.Background(), "workreg", 0)
	startSync(t, wr, st, connectTo(t, g)).until(t)
	if got, _ := g.Issue(12); len(got.Comments) != 1 {
		t.Errorf("a replayed completion is commented once: got %q", got.Comments)
	}
}

func TestSyncFollowsLiveEvents(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	wr := workregtest.New(t)
	run := startSync(t, wr, st, connectTo(t, g))
	for _, step := range []struct {
		state workreg.TaskState
		want  string
	}{
		{workreg.TaskStateImplementing, "In Progress"},
		{workreg.TaskStateReleased, "Ready"},
		{workreg.TaskStateDone, "Done"},
	} {
		set(wr, "T1", 12, step.state)
		run.until(t)
		if got := column(g, board, 12); got != step.want {
			t.Errorf("after %s: got %q, want %q", step.state, got, step.want)
		}
	}
}

func TestSyncResumesAfterRestart(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(board)
	for _, n := range []int{12, 14} {
		g.Add(n, githubtest.Issue{})
		g.Put(board, n, map[int64]string{status: "Backlog"})
	}
	path := filepath.Join(t.TempDir(), "hub.db")
	st := openStore(t, path)
	addProject(t, st, board, workflow)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateImplementing)
	first := startSync(t, wr, st, connectTo(t, g))
	first.until(t)
	first.stop()
	st.Close()

	// While the hub is down: issue #12 is moved back by hand and task T2 is claimed.
	g.Put(board, 12, map[int64]string{status: "Backlog"})
	set(wr, "T2", 14, workreg.TaskStateImplementing)

	startSync(t, wr, openStore(t, path), connectTo(t, g)).until(t)
	if got := column(g, board, 14); got != "In Progress" {
		t.Errorf("an event missed while the hub was down is applied: #14 is %q", got)
	}
	if got := column(g, board, 12); got != "Backlog" {
		t.Errorf("events applied before the restart are not applied again: #12 is %q", got)
	}
}

func TestSyncRetriesFailures(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateImplementing)
	g.Fail(1)
	run := startSync(t, wr, st, connectTo(t, g))
	if err := run.next(t); err == nil {
		t.Fatal("a GitHub failure is reported")
	}
	if seq, _ := st.Cursor(context.Background(), "workreg"); seq != 0 {
		t.Errorf("the cursor stays before an event that failed: %d", seq)
	}
	run.syncer.Retry()
	run.until(t)
	if seq, _ := st.Cursor(context.Background(), "workreg"); seq != 1 {
		t.Errorf("the cursor passes the event once it is applied: %d", seq)
	}
	if got := column(g, board, 12); got != "In Progress" {
		t.Errorf("the retry applies the event: %q", got)
	}
}

func TestSyncWaitsForGitHubSetUp(t *testing.T) {
	t.Parallel()
	g, st := fixture(t)
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateImplementing)
	var mu sync.Mutex
	ready := false
	real := connectTo(t, g)
	run := startSync(t, wr, st, func(ctx context.Context) (*github.Client, error) {
		mu.Lock()
		defer mu.Unlock()
		if !ready {
			return nil, errors.New("no GitHub token")
		}
		return real(ctx)
	})
	if err := run.next(t); err == nil || !strings.Contains(err.Error(), "no GitHub token") {
		t.Fatalf("got %v, want why GitHub is not set up", err)
	}
	mu.Lock()
	ready = true
	mu.Unlock()
	run.syncer.Retry()
	run.until(t)
	if got := column(g, board, 12); got != "In Progress" {
		t.Errorf("once set up, the waiting events are applied: %q", got)
	}
}

func TestSyncPassesEventsWithoutTasks(t *testing.T) {
	t.Parallel()
	wr := workregtest.New(t)
	wr.Event()
	st := openStore(t, filepath.Join(t.TempDir(), "hub.db"))
	startSync(t, wr, st, func(context.Context) (*github.Client, error) {
		return nil, errors.New("GitHub is not needed for an event without a task")
	}).until(t)
	if seq, _ := st.Cursor(context.Background(), "workreg"); seq != 1 {
		t.Errorf("the cursor passes an event without a task: %d", seq)
	}
}

func ptr[T any](v T) *T { return &v }
