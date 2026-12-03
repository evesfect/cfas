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

var statuses = []string{"Backlog", "Ready", "Implementing", "Awaiting test", "Testing", "Awaiting human review", "Done"}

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
	return func(ctx context.Context) (*github.Client, error) {
		return config.Connect(ctx, repo, "https://github.com/users/eve/projects/1")
	}
}

func TestSyncFollowsTaskState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule         string
		before       githubtest.Issue
		state        workreg.TaskState
		wantStatus   string
		wantLabels   []string
		wantComments []string
	}{
		{"a claimed task's issue is Implementing", githubtest.Issue{InProject: true, Status: "Ready"}, workreg.TaskStateImplementing, "Implementing", nil, nil},
		{"an issue outside the Project is added", githubtest.Issue{}, workreg.TaskStateImplementing, "Implementing", nil, nil},
		{"a blocked task's issue is labelled blocked", githubtest.Issue{InProject: true}, workreg.TaskStateBlocked, "Implementing", []string{"blocked"}, nil},
		{"an unblocked task's issue loses the label", githubtest.Issue{InProject: true, Labels: []string{"blocked"}}, workreg.TaskStateImplementing, "Implementing", nil, nil},
		{"a task awaiting test", githubtest.Issue{InProject: true}, workreg.TaskStateAwaitingTest, "Awaiting test", nil, nil},
		{"a task in its turn", githubtest.Issue{InProject: true}, workreg.TaskStateTesting, "Testing", nil, nil},
		{"a failed task goes back to Implementing", githubtest.Issue{InProject: true, Status: "Testing"}, workreg.TaskStateFailed, "Implementing", nil, nil},
		{"a task awaiting approval", githubtest.Issue{InProject: true}, workreg.TaskStateAwaitingApproval, "Awaiting human review", nil, nil},
		{"a released task's issue is Ready again", githubtest.Issue{InProject: true, Status: "Implementing"}, workreg.TaskStateReleased, "Ready", nil, nil},
		{"a done task's issue is Done with a completion comment", githubtest.Issue{InProject: true}, workreg.TaskStateDone, "Done", nil,
			[]string{"<!-- hub:done T1 -->\nDone by claude:3 (task T1) in commit abc1234: Add dash ability."}},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			t.Parallel()
			g := githubtest.New(t, "eve", "game", statuses...)
			g.Add(12, tc.before)
			wr := workregtest.New(t)
			set(wr, "T1", 12, tc.state)
			startSync(t, wr, openStore(t, filepath.Join(t.TempDir(), "hub.db")), connectTo(t, g)).until(t)
			got, _ := g.Issue(12)
			if got.Status != tc.wantStatus || !slices.Equal(got.Labels, tc.wantLabels) || !slices.Equal(got.Comments, tc.wantComments) {
				t.Errorf("got Status %q labels %v comments %q; want %q %v %q", got.Status, got.Labels, got.Comments, tc.wantStatus, tc.wantLabels, tc.wantComments)
			}
		})
	}
}

func TestSyncReplayCommentsOnce(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true})
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateDone)
	path := filepath.Join(t.TempDir(), "hub.db")
	st := openStore(t, path)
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
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true})
	wr := workregtest.New(t)
	run := startSync(t, wr, openStore(t, filepath.Join(t.TempDir(), "hub.db")), connectTo(t, g))
	for _, step := range []struct {
		state workreg.TaskState
		want  string
	}{
		{workreg.TaskStateImplementing, "Implementing"},
		{workreg.TaskStateAwaitingTest, "Awaiting test"},
		{workreg.TaskStateTesting, "Testing"},
	} {
		set(wr, "T1", 12, step.state)
		run.until(t)
		if got, _ := g.Issue(12); got.Status != step.want {
			t.Errorf("after %s: got %q, want %q", step.state, got.Status, step.want)
		}
	}
}

func TestSyncResumesAfterRestart(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true})
	g.Add(14, githubtest.Issue{InProject: true})
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateImplementing)
	path := filepath.Join(t.TempDir(), "hub.db")
	first := startSync(t, wr, openStore(t, path), connectTo(t, g))
	first.until(t)
	first.stop()

	// While the hub is down: issue #12's Status is changed by hand and task T2 is claimed.
	g.Add(12, githubtest.Issue{InProject: true, Status: "Backlog"})
	set(wr, "T2", 14, workreg.TaskStateAwaitingTest)

	startSync(t, wr, openStore(t, path), connectTo(t, g)).until(t)
	if got, _ := g.Issue(14); got.Status != "Awaiting test" {
		t.Errorf("an event missed while the hub was down is applied: #14 is %q", got.Status)
	}
	if got, _ := g.Issue(12); got.Status != "Backlog" {
		t.Errorf("events applied before the restart are not applied again: #12 is %q", got.Status)
	}
}

func TestSyncRetriesFailures(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true})
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateTesting)
	st := openStore(t, filepath.Join(t.TempDir(), "hub.db"))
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
	if got, _ := g.Issue(12); got.Status != "Testing" {
		t.Errorf("the retry applies the event: %q", got.Status)
	}
}

func TestSyncWaitsForGitHubSetUp(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true})
	wr := workregtest.New(t)
	set(wr, "T1", 12, workreg.TaskStateTesting)
	var mu sync.Mutex
	ready := false
	real := connectTo(t, g)
	run := startSync(t, wr, openStore(t, filepath.Join(t.TempDir(), "hub.db")), func(ctx context.Context) (*github.Client, error) {
		mu.Lock()
		defer mu.Unlock()
		if !ready {
			return nil, errors.New("no GitHub Project is set")
		}
		return real(ctx)
	})
	if err := run.next(t); err == nil || !strings.Contains(err.Error(), "no GitHub Project") {
		t.Fatalf("got %v, want why GitHub is not set up", err)
	}
	mu.Lock()
	ready = true
	mu.Unlock()
	run.syncer.Retry()
	run.until(t)
	if got, _ := g.Issue(12); got.Status != "Testing" {
		t.Errorf("once set up, the waiting events are applied: %q", got.Status)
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
