package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

// main is the fake engine's cleanup back to the scene a turn started in.
const main = "cleanup Assets/Scenes/Main.unity"

// workregBin is the real workreg, built once for every test.
var workregBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "validator-test")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	workregBin = filepath.Join(dir, "workreg")
	if runtime.GOOS == "windows" {
		workregBin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-C", "../../../workreg", "-o", workregBin, "./cmd/workreg").CombinedOutput(); err != nil {
		fmt.Printf("building workreg: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

var ctx = context.Background()

const settingsNotice = 10 * time.Second

func settings() Settings {
	return Settings{Roots: []string{"Assets", "Packages"}, Notice: settingsNotice, Attention: 45 * time.Minute,
		TurnMax: 20 * time.Minute, MaxDiagnostics: 2, MaxFailures: 2, Priority: api.Agents, Testing: api.TestingPolicy{Mode: api.Strict}}
}

const cfasYAML = `project: game
workreg:
  systems:
    combat: ["Assets/Game/Combat/**"]
    ui:     ["Assets/Game/UI/**"]
    audio:  ["Assets/Game/Audio/**"]
`

// fakeClock is a clock whose timers fire only when the test advances it.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), ch})
	return ch
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.timers = slices.DeleteFunc(c.timers, func(t fakeTimer) bool {
		if t.at.After(c.now) {
			return false
		}
		t.ch <- c.now
		return true
	})
}

type env struct {
	t       *testing.T
	repo    string
	wr      *workreg.ClientWithResponses
	sched   *Scheduler
	client  *api.ClientWithResponses
	engine  *engine.Fake
	driver  engine.Engine
	clock   *fakeClock
	store   *store.Store
	agents  int
	changed <-chan struct{}
	wrURL   string
	data    string
	stop    func()
	// saved stands in for cfas.yaml: the modes a human switched, which a restart keeps.
	savedMu sync.Mutex
	saved   map[string]string
}

// newEnv runs a real workreg on a new git repository and a scheduler with eng.
func newEnv(t *testing.T, eng *engine.Fake) *env {
	t.Helper()
	return newEnvWithDriver(t, eng, eng)
}

func newEnvWithDriver(t *testing.T, eng *engine.Fake, driver engine.Engine, options ...workreg.ClientOption) *env {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.com"}} {
		git(t, repo, args...)
	}
	if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte(cfasYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "init")

	wctx, stop := context.WithCancel(ctx)
	cmd := exec.CommandContext(wctx, workregBin, "serve", "--repo", repo, "--data", t.TempDir(), "--addr", "127.0.0.1:0")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); cmd.Wait() })
	lines := bufio.NewScanner(stderr)
	addr := ""
	for addr == "" && lines.Scan() {
		if _, rest, ok := strings.Cut(lines.Text(), " addr="); ok {
			addr, _, _ = strings.Cut(rest, " ")
		}
	}
	if addr == "" {
		t.Fatal("workreg did not say where it serves")
	}
	go io.Copy(io.Discard, stderr)
	wrURL := "http://" + addr
	wr, err := workreg.NewClientWithResponses(wrURL)
	if err != nil {
		t.Fatal(err)
	}

	e := &env{t: t, repo: repo, wr: wr, engine: eng, driver: driver, wrURL: wrURL, data: t.TempDir(),
		clock: &fakeClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}}
	e.start(options...)
	t.Cleanup(func() { e.stop() })
	return e
}

// start runs a scheduler on the env's data folder, as `validator serve` does.
func (e *env) start(options ...workreg.ClientOption) {
	e.t.Helper()
	st, err := store.Open(filepath.Join(e.data, "validator.db"), "game")
	if err != nil {
		e.t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	set := settings()
	e.savedMu.Lock()
	if p := e.saved["priority"]; p != "" {
		set.Priority = api.Priority(p)
	}
	if m := e.saved["testing"]; m != "" {
		set.Testing.Mode = api.TestingMode(m)
	}
	e.savedMu.Unlock()
	set.Save = func(key, mode string) error {
		e.savedMu.Lock()
		defer e.savedMu.Unlock()
		if e.saved == nil {
			e.saved = map[string]string{}
		}
		e.saved[key] = mode
		return nil
	}
	sched, err := New(ctx, st, e.repo, e.wrURL, e.driver, e.clock, set, filepath.Join(e.data, "evidence"), log)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(options) > 0 {
		sched.wr, err = workreg.NewClientWithResponses(e.wrURL, options...)
		if err != nil {
			e.t.Fatal(err)
		}
	}
	rctx, cancel := context.WithCancel(ctx)
	ran := make(chan struct{})
	go func() { sched.Run(rctx); close(ran) }()
	hs := httptest.NewServer(sched.Handler())
	client, err := api.NewClientWithResponses(hs.URL)
	if err != nil {
		e.t.Fatal(err)
	}
	changed, unsubscribe := st.Subscribe()
	e.sched, e.client, e.store, e.changed = sched, client, st, changed
	e.stop = func() { unsubscribe(); cancel(); <-ran; hs.Close(); st.Close() }
}

// restart stops the scheduler and starts a new one on the same data, as after a crash.
func (e *env) restart() {
	e.stop()
	e.start()
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// agent registers a new Claude Code agent, which claims an issue in systems and
// describes it, so it can declare ready.
func (e *env) agent(issue int, systems ...string) (owner, task string) {
	e.t.Helper()
	e.agents++
	reg, err := e.wr.RegisterParticipantWithResponse(ctx, workreg.Registration{Kind: workreg.Claude, Session: ptr(fmt.Sprintf("session-%d", e.agents)), Name: ptr(fmt.Sprintf("Agent-%d", e.agents))})
	if err != nil || reg.JSON200 == nil && reg.JSON201 == nil {
		e.t.Fatalf("register: %v %s", err, reg.Body)
	}
	owner = firstNonNil(reg.JSON200, reg.JSON201).Id
	claim, err := e.wr.ClaimTaskWithResponse(ctx, &workreg.ClaimTaskParams{XCfasParticipant: owner}, workreg.ClaimRequest{Issue: &issue, Systems: &systems})
	if err != nil || claim.JSON201 == nil {
		e.t.Fatalf("claim: %v %s", err, claim.Body)
	}
	task = claim.JSON201.Id
	desc, err := e.wr.DescribeTaskWithResponse(ctx, task, &workreg.DescribeTaskParams{XCfasParticipant: owner},
		workreg.CommitInfo{Message: "Add " + systems[0]})
	if err != nil || desc.JSON200 == nil {
		e.t.Fatalf("describe: %v %s", err, desc.Body)
	}
	return owner, task
}

func firstNonNil[T any](ps ...*T) *T {
	for _, p := range ps {
		if p != nil {
			return p
		}
	}
	return nil
}

func (e *env) ready(owner, task string, setup *api.SetupScript) *api.DeclareReadyResponse {
	e.t.Helper()
	r, err := e.client.DeclareReadyWithResponse(ctx, task, &api.DeclareReadyParams{XCfasParticipant: owner}, api.ReadyRequest{Setup: setup})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) done(owner, task string, passed bool) *api.EndTurnResponse {
	e.t.Helper()
	r, err := e.client.EndTurnWithResponse(ctx, &api.EndTurnParams{XCfasParticipant: owner}, api.TurnDone{Task: task, Passed: passed, Report: "tested it"})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) status() api.Status {
	e.t.Helper()
	r, err := e.client.GetStatusWithResponse(ctx)
	if err != nil || r.JSON200 == nil {
		e.t.Fatalf("status: %v", err)
	}
	return *r.JSON200
}

func TestStatusReportsCheckout(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	r, err := e.client.GetStatusWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r.JSON200 == nil || r.JSON200.Repo != e.repo {
		t.Fatalf("got %s, want checkout %s", r.Body, e.repo)
	}
}

// until waits for the scheduler to reach a status; it re-checks after every change it stores.
func (e *env) until(what string, ok func(api.Status) bool) api.Status {
	e.t.Helper()
	timeout := time.After(10 * time.Second) // a guard against a hang, not a wait for progress
	for {
		if st := e.status(); ok(st) {
			return st
		}
		select {
		case <-e.changed:
		case <-timeout:
			st, _ := json.Marshal(e.status())
			e.t.Fatalf("timed out waiting for %s; status %s; engine %v", what, st, e.engine.Recorded())
		}
	}
}

// advance moves the clock on and makes the loop look again.
func (e *env) advance(d time.Duration) {
	e.clock.advance(d)
	e.sched.Kick()
}

// startsCompiling passes the notice of an agents-priority round whose barrier is met.
func (e *env) startsCompiling() {
	e.t.Helper()
	e.until("the notice", func(st api.Status) bool { return st.Round != nil && st.Round.StartsAt != nil })
	e.advance(settingsNotice)
}

func (e *env) state(task string) workreg.TaskState {
	e.t.Helper()
	r, err := e.wr.GetTaskWithResponse(ctx, task)
	if err != nil || r.JSON200 == nil {
		e.t.Fatalf("task %s: %v", task, err)
	}
	return r.JSON200.State
}

func (e *env) wait(task string) *workreg.WaitResult {
	e.t.Helper()
	r, err := e.wr.WaitForTaskWithResponse(ctx, task)
	if err != nil {
		e.t.Fatal(err)
	}
	return r.JSON200
}

func (e *env) holdCheck(path string) bool {
	e.t.Helper()
	r, err := e.wr.CheckHoldWithResponse(ctx, &workreg.CheckHoldParams{Path: path})
	if err != nil || r.JSON200 == nil {
		e.t.Fatalf("hold check: %v", err)
	}
	return r.JSON200.Allowed
}

func (e *env) result(task string) api.TaskResult {
	e.t.Helper()
	r, err := e.client.GetResultWithResponse(ctx, task, &api.GetResultParams{})
	if err != nil || r.JSON200 == nil {
		e.t.Fatalf("result %s: %v %s", task, err, r.Body)
	}
	return *r.JSON200
}

func turnOf(task string) func(api.Status) bool {
	return func(st api.Status) bool {
		return st.Round != nil && st.Round.CurrentTurn != nil && st.Round.CurrentTurn.Task == task
	}
}

func noRound(st api.Status) bool { return st.Round == nil }

// PLAN.md §7 step 1: three tasks go ready → one compile → setup → three turns in
// ready order → awaiting-approval.
func TestThreeTasksShareOneCompileAndTakeTurnsInReadyOrder(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	o3, t3 := e.agent(3, "audio")

	// T2 first: turns follow ready order, not task order.
	if r := e.ready(o2, t2, &api.SetupScript{File: "AgentScripts/2/Setup.cs", Entry: "Setup.Run"}); r.JSON200 == nil {
		t.Fatalf("ready: %s", r.Body)
	}
	st := e.status()
	if st.Round == nil || len(st.Round.Members) != 3 || !slices.Equal(st.Round.WaitingFor, []string{t1, t3}) {
		t.Fatalf("round after the first ready: %+v", st.Round)
	}
	if e.holdCheck("Assets/Game/Combat/Hit.cs") != true {
		t.Error("a member's own path is held")
	}
	e.clock.advance(time.Second)
	e.ready(o1, t1, nil)
	e.clock.advance(time.Second)
	e.ready(o3, t3, nil)
	e.startsCompiling()

	for _, turn := range []struct{ owner, task string }{{o2, t2}, {o1, t1}, {o3, t3}} {
		e.until(turn.task+"'s turn", turnOf(turn.task))
		if w := e.wait(turn.task); w == nil || w.Reason != workreg.WaitResultReasonTesting {
			t.Fatalf("%s's wait: %+v", turn.task, w)
		}
		if r := e.done(turn.owner, turn.task, true); r.JSON200 == nil || r.JSON200.TestRef == nil {
			t.Fatalf("done %s: %s", turn.task, r.Body)
		}
		if s := e.state(turn.task); s != workreg.TaskStateAwaitingApproval {
			t.Errorf("%s is %s after a passed turn", turn.task, s)
		}
	}
	e.until("the round to close", noRound)
	if got, want := e.engine.Recorded(), []string{"compile", "setup Setup.Run", "begin", main, "begin", main, "begin", main}; !slices.Equal(got, want) {
		t.Errorf("engine calls %v, want %v", got, want)
	}
	if !e.holdCheck("Assets/Other/New.cs") {
		t.Error("the write-hold outlived the round")
	}
	if r := e.result(t1); r.TestRef == nil || *r.TestRef != "validator round 1" || r.Turn == nil || !r.Turn.Passed {
		t.Errorf("result: %+v", r)
	}
}

// PLAN.md §7 step 1, §5.5: a compile error fails only the task that owns its path,
// so only that agent's wait returns; errors no member owns go to every member.
func TestCompileErrorsFailOnlyTheirOwners(t *testing.T) {
	t.Parallel()
	errAt := func(path string) api.CompileError {
		return api.CompileError{Path: path, Line: 3, Column: 7, Code: ptr("CS0103"), Message: "The name 'x' does not exist"}
	}
	for _, tc := range []struct {
		name      string
		compile   engine.CompileResult
		failed    []int // which of the three tasks fail
		truncated bool
	}{
		{"an error in one task's file", engine.CompileResult{Failed: true, Errors: []api.CompileError{errAt("Assets/Game/Combat/Hit.cs")}}, []int{0}, false},
		{"errors beyond the cap", engine.CompileResult{Failed: true, Errors: []api.CompileError{
			errAt("Assets/Game/UI/A.cs"), errAt("Assets/Game/UI/B.cs"), errAt("Assets/Game/UI/C.cs")}}, []int{1}, true},
		{"an error in a file no task owns", engine.CompileResult{Failed: true, Errors: []api.CompileError{errAt("Assets/Shared/Util.cs")}}, []int{0, 1, 2}, false},
		{"a failed compile without a parsed error", engine.CompileResult{Failed: true, Output: "the compiler crashed"}, []int{0, 1, 2}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, &engine.Fake{Compiles: []engine.CompileResult{tc.compile}})
			var owners, tasks []string
			for i, system := range []string{"combat", "ui", "audio"} {
				o, task := e.agent(i+1, system)
				owners, tasks = append(owners, o), append(tasks, task)
			}
			for i := range tasks {
				e.ready(owners[i], tasks[i], nil)
			}
			e.startsCompiling()
			if len(tasks) > len(tc.failed) {
				st := e.until("round 2 to open", func(st api.Status) bool { return st.Round != nil && st.Round.Id == 2 })
				if len(st.Round.WaitingFor) != len(tc.failed) {
					t.Errorf("round 2: %+v", st.Round)
				}
			} else {
				e.until("round 1 to close", func(st api.Status) bool { return st.Round == nil })
			}
			for i, task := range tasks {
				fails := slices.Contains(tc.failed, i)
				want := workreg.TaskStateAwaitingTest
				if fails {
					want = workreg.TaskStateFailed
				}
				if got := e.state(task); got != want {
					t.Errorf("%s is %s, want %s", task, got, want)
				}
				if !fails {
					continue
				}
				if w := e.wait(task); w == nil || w.Reason != workreg.WaitResultReasonFailed || !strings.Contains(w.Next, "validator result "+task) {
					t.Errorf("%s's wait: %+v", task, w)
				}
				if r := e.result(task); len(r.CompileErrors) == 0 || r.Truncated != tc.truncated {
					t.Errorf("%s's result: %+v", task, r)
				}
			}
			if got := e.engine.Recorded(); !slices.Equal(got, []string{"compile"}) {
				t.Errorf("engine calls %v: a failed compile runs no setup or turn", got)
			}
		})
	}
}

// PLAN.md §7 step 1, §5.3: a task claimed while a round compiles is not a member,
// and its writes under the roots are held until setup ends.
func TestTaskClaimedMidRoundIsHeldUntilSetupEnds(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	e := newEnv(t, &engine.Fake{Gate: gate})
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.startsCompiling()
	e.until("compiling", func(st api.Status) bool { return st.Round != nil && st.Round.State == api.Compiling })

	_, t2 := e.agent(2, "ui")
	if e.holdCheck("Assets/Game/UI/Menu.cs") {
		t.Errorf("%s, claimed mid-round, may write under the roots", t2)
	}
	if !e.holdCheck("Assets/Game/Combat/Hit.cs") {
		t.Error("the member may not write its own files")
	}
	if !e.holdCheck("AgentScripts/2/Setup.cs") {
		t.Error("a path outside the roots is held")
	}
	gate <- struct{}{}
	st := e.until(t1+"'s turn", turnOf(t1))
	if slices.ContainsFunc(st.Round.Members, func(m api.Member) bool { return m.Task == t2 }) {
		t.Errorf("%s joined a round opened before its claim", t2)
	}
	if !e.holdCheck("Assets/Game/UI/Menu.cs") {
		t.Error("the hold outlived setup")
	}
}

// §5.6: a turn ends as failed after turn.maxMinutes.
func TestTurnTimesOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	e.advance(settings().TurnMax)
	e.until("the round to close", noRound)
	if s := e.state(t1); s != workreg.TaskStateFailed {
		t.Errorf("%s is %s after its turn timed out", t1, s)
	}
	if r := e.result(t1); r.Turn == nil || r.Turn.EndedBy != api.TurnReportEndedByTimeout {
		t.Errorf("result: %+v", r.Turn)
	}
	if r := e.done(o1, t1, true); r.StatusCode() != http.StatusConflict {
		t.Errorf("done after the timeout: %d", r.StatusCode())
	}
}

// §5.3: the barrier names who it waits for after attentionAfterMinutes; a released
// member leaves, which can meet the barrier; withdrawing during the notice stops it.
func TestBarrier(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	e.ready(o1, t1, nil)
	e.advance(settings().Attention)
	e.until("attention", func(st api.Status) bool { return roundEvent(t, e, api.EventTypeRoundWaiting) })

	if r := e.ready(o2, t2, nil); r.JSON200 == nil {
		t.Fatalf("ready: %s", r.Body)
	}
	e.until("the notice", func(st api.Status) bool { return st.Round.StartsAt != nil })
	if r, _ := e.client.WithdrawReadyWithResponse(ctx, t2, &api.WithdrawReadyParams{XCfasParticipant: o2}); r.StatusCode() != http.StatusNoContent {
		t.Fatalf("withdraw: %d %s", r.StatusCode(), r.Body)
	}
	e.until("the notice to stop", func(st api.Status) bool { return st.Round.StartsAt == nil })

	if r, _ := e.wr.ReleaseTaskWithResponse(ctx, t2, &workreg.ReleaseTaskParams{XCfasParticipant: "human:eve"}, workreg.ReleaseTaskJSONRequestBody{}); r.JSON200 == nil {
		t.Fatalf("release: %s", r.Body)
	}
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	if st := e.status(); len(st.Round.Members) != 1 {
		t.Errorf("members after the release: %+v", st.Round.Members)
	}
}

func roundEvent(t *testing.T, e *env, typ api.EventType) bool {
	t.Helper()
	events, err := e.store.Events(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(events, func(ev api.Event) bool { return ev.Type == typ && ev.Attention })
}

// §5.6: a failing setup script fails only its task.
func TestSetupFailureFailsOnlyItsTask(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{SetupFailures: map[string]string{"Bad.Run": "NullReferenceException"}})
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	e.ready(o1, t1, &api.SetupScript{File: "AgentScripts/1/Bad.cs", Entry: "Bad.Run"})
	e.ready(o2, t2, nil)
	e.startsCompiling()
	e.until(t2+"'s turn", turnOf(t2))
	if s := e.state(t1); s != workreg.TaskStateFailed {
		t.Errorf("%s is %s after its setup failed", t1, s)
	}
	if r := e.result(t1); r.SetupError == nil || *r.SetupError != "NullReferenceException" {
		t.Errorf("result: %+v", r)
	}
}

func TestReadyRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	o2, _ := e.agent(2, "ui")
	for _, tc := range []struct {
		name   string
		by     string
		setup  *api.SetupScript
		status int
	}{
		{"another agent's task", o2, nil, http.StatusConflict},
		{"a setup script outside AgentScripts/<issue>/", o1, &api.SetupScript{File: "Assets/Setup.cs", Entry: "Setup.Run"}, http.StatusBadRequest},
		{"a setup script of another issue", o1, &api.SetupScript{File: "AgentScripts/2/../1x/Setup.cs", Entry: "Setup.Run"}, http.StatusBadRequest},
	} {
		if r := e.ready(tc.by, t1, tc.setup); r.StatusCode() != tc.status {
			t.Errorf("%s: %d %s", tc.name, r.StatusCode(), r.Body)
		}
	}
	if r := e.ready("human:eve", "T99", nil); r.StatusCode() != http.StatusNotFound {
		t.Errorf("unknown task: %d", r.StatusCode())
	}
}

func TestReadyNeedsCommitInfo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	reg, _ := e.wr.RegisterParticipantWithResponse(ctx, workreg.Registration{Kind: workreg.Claude, Session: ptr("bare")})
	owner := firstNonNil(reg.JSON200, reg.JSON201).Id
	claim, _ := e.wr.ClaimTaskWithResponse(ctx, &workreg.ClaimTaskParams{XCfasParticipant: owner}, workreg.ClaimRequest{Issue: ptr(9), Systems: &[]string{"ui"}})
	r := e.ready(owner, claim.JSON201.Id, nil)
	if r.JSON409 == nil || r.JSON409.Error.Code != api.ErrorErrorCodeCommitInfoRequired {
		t.Errorf("ready without commit info: %d %s", r.StatusCode(), r.Body)
	}
}

func TestReadyOrder(t *testing.T) {
	t.Parallel()
	at := func(m int) *time.Time { v := time.Date(2026, 1, 1, 0, m, 0, 0, time.UTC); return &v }
	for _, tc := range []struct {
		name    string
		members []Member
		want    []int
	}{
		{"by ready time", []Member{{ReadyAt: at(3)}, {ReadyAt: at(1)}, {ReadyAt: at(2)}}, []int{1, 2, 0}},
		{"a member without a ready time goes last", []Member{{}, {ReadyAt: at(2)}, {ReadyAt: at(1)}}, []int{2, 1, 0}},
	} {
		if got := readyOrder(tc.members); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCheckSetup(t *testing.T) {
	t.Parallel()
	withIssue := workreg.Task{Id: "T9", Issue: ptr(4)}
	withoutIssue := workreg.Task{Id: "T9"}
	for _, tc := range []struct {
		task        workreg.Task
		file, entry string
		ok          bool
	}{
		{withIssue, "AgentScripts/4/Setup.cs", "Setup.Run", true},
		{withIssue, `AgentScripts\4\Setup.cs`, "Setup.Run", true},
		{withIssue, "AgentScripts/4/Setup.cs", "", false},
		{withIssue, "AgentScripts/5/Setup.cs", "Setup.Run", false},
		{withIssue, "AgentScripts/T9/Setup.cs", "Setup.Run", false},
		{withIssue, "AgentScripts/4/../5/Setup.cs", "Setup.Run", false},
		{withIssue, "Assets/Setup.cs", "Setup.Run", false},
		{withoutIssue, "AgentScripts/T9/Setup.cs", "Setup.Run", true},
		{withoutIssue, "AgentScripts/4/Setup.cs", "Setup.Run", false},
	} {
		if err := checkSetup(api.SetupScript{File: tc.file, Entry: tc.entry}, tc.task); (err == nil) != tc.ok {
			t.Errorf("%s %s %q: %v", tc.task.Id, tc.file, tc.entry, err)
		}
	}
}

// §4.3: a restarted validator resumes the open round where it was.
func TestRestartResumesTheRound(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	e.ready(o1, t1, nil)
	e.restart()
	e.clock.advance(time.Second)
	e.ready(o2, t2, nil)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	e.restart()
	if r := e.done(o1, t1, true); r.JSON200 == nil {
		t.Fatalf("done after a restart: %s", r.Body)
	}
	e.until(t2+"'s turn", turnOf(t2))
	e.done(o2, t2, true)
	e.until("the round to close", noRound)
	if got := e.engine.Recorded(); !slices.Equal(got, []string{"compile", "begin", main, "begin", main}) {
		t.Errorf("engine calls %v", got)
	}
}

// A hold validator placed but never recorded, before a crash, is lifted on start.
func TestStrayHoldIsLifted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	r, err := e.wr.PlaceHoldWithResponse(ctx, &workreg.PlaceHoldParams{XCfasParticipant: self},
		workreg.HoldRequest{Paths: []string{"AgentScripts/**"}, Reason: "left by a crash"})
	if err != nil || r.JSON201 == nil {
		t.Fatalf("place hold: %v", err)
	}
	e.restart()
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	// The loop lifts stray holds before it takes any step, such as the notice.
	e.until("the notice", func(st api.Status) bool { return st.Round != nil && st.Round.StartsAt != nil })
	if !e.holdCheck("AgentScripts/1/Setup.cs") {
		t.Error("the stray hold is still in place")
	}
	if e.holdCheck("Assets/Other/New.cs") {
		t.Error("the open round's own hold was lifted")
	}
}

// §5.6: read-only engine commands are always allowed, compile and refresh never,
// and a driving command only for the owner of the task whose turn it is.
func TestCheckTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{Classes: map[string]engine.Class{"play": engine.Driving, "recompile": engine.Forbidden}})
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	check := func(who, command string) bool {
		t.Helper()
		r, err := e.client.CheckTurnWithResponse(ctx, &api.CheckTurnParams{Participant: who, Command: command})
		if err != nil || r.JSON200 == nil {
			t.Fatalf("check %q: %v %s", command, err, r.Body)
		}
		return r.JSON200.Allowed
	}
	if !check(o1, "status") || check(o1, "play") || check(o1, "recompile") {
		t.Error("outside a turn: read-only allowed, driving and forbidden refused")
	}
	e.ready(o1, t1, nil)
	e.ready(o2, t2, nil)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	if !check(o1, "play") || check(o2, "play") || check(o1, "recompile") {
		t.Error("in T1's turn only T1's owner may drive, and nobody may recompile")
	}
}
