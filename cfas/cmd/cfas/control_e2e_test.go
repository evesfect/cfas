package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

var (
	buildOnce sync.Once
	binaries  string
	buildErr  error
)

// serviceBinaries builds the real workreg and validator once for the tests that run them.
func serviceBinaries(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		binaries, buildErr = os.MkdirTemp("", "cfas-services")
		for _, m := range []string{"workreg", "validator"} {
			if buildErr != nil {
				return
			}
			out, err := exec.Command("go", "build", "-C", "../../../"+m, "-o", filepath.Join(binaries, m+exe()), "./cmd/"+m).CombinedOutput()
			if err != nil {
				buildErr = fmt.Errorf("building %s: %v\n%s", m, err, out)
			}
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return binaries
}

func exe() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// e2eYAML is a cfas.yaml from a cfas init before the retry budget and notifyCommand, which must still serve.
const e2eYAML = `project: e2e
owner: eve
workreg:
  systems:
    ui: ["Assets/Game/UI/**"]
  commit: { types: [feat, fix] }
validator:
  engine: fake
  roots: [Assets]
  priority: agents
  noticeSeconds: 0
  round: { attentionAfterMinutes: 45 }
  turn: { maxMinutes: 20 }
  results: { maxDiagnosticLinesPerTask: 20 }
`

// serve runs one service on a free port until the test ends and returns its URL.
func serve(t *testing.T, bin string, env []string, args ...string) string {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, append(args, "--addr", "127.0.0.1:0")...)
	cmd.Env = append(os.Environ(), env...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); cmd.Wait() })
	lines := bufio.NewScanner(stderr)
	for lines.Scan() {
		if _, rest, ok := strings.Cut(lines.Text(), " addr="); ok {
			addr, _, _ := strings.Cut(rest, " ")
			go io.Copy(io.Discard, stderr)
			return "http://" + addr
		}
	}
	t.Fatalf("%s did not say where it serves", filepath.Base(bin))
	return ""
}

// follow signals changed on every event of a service's stream until the test ends.
func follow(t *testing.T, url string, changed chan<- struct{}) {
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer resp.Body.Close()
		lines := bufio.NewScanner(resp.Body)
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), "id: ") {
				select {
				case changed <- struct{}{}:
				default:
				}
			}
		}
	}()
}

// PLAN.md §7 step 4: every cfas human command works against the real services with
// the fake engine, through a whole task: user priority, run now, turn end, abort,
// the emergency stop, back to agents priority, review, reject, answer and approve.
func TestHumanCommandsAgainstTheServices(t *testing.T) {
	t.Parallel()
	bins := serviceBinaries(t)
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.com"}} {
		runGit(t, repo, args...)
	}
	if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte(e2eYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-q", "-m", "init")
	wrURL := serve(t, filepath.Join(bins, "workreg"+exe()), nil, "serve", "--repo", repo, "--data", t.TempDir())
	vaURL := serve(t, filepath.Join(bins, "validator"+exe()), []string{"WORKREG_URL=" + wrURL}, "serve", "--repo", repo, "--data", t.TempDir())
	changed := make(chan struct{}, 1)
	follow(t, wrURL, changed)
	follow(t, vaURL, changed)
	wr, _ := workreg.NewClientWithResponses(wrURL)
	va, _ := validator.NewClientWithResponses(vaURL)
	ctx := context.Background()

	cfas := func(code int, args ...string) string {
		t.Helper()
		env := map[string]string{"WORKREG_URL": wrURL, "VALIDATOR_URL": vaURL, "CFAS_ID": "human:eve"}
		var stdout, stderr bytes.Buffer
		if got := run(ctx, args, nil, &stdout, &stderr, func(k string) string { return env[k] }); got != code {
			t.Fatalf("cfas %s: exit %d, want %d: %s%s", strings.Join(args, " "), got, code, &stdout, &stderr)
		}
		return stdout.String()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		timeout := time.After(20 * time.Second) // a guard against a hang, not a wait for progress
		for !ok() {
			select {
			case <-changed:
			case <-timeout:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	status := func() validator.Status {
		r, err := va.GetStatusWithResponse(ctx)
		if err != nil || r.JSON200 == nil {
			t.Fatalf("status: %v", err)
		}
		return *r.JSON200
	}
	roundIs := func(state validator.RoundState) func() bool {
		return func() bool { st := status(); return st.Round != nil && st.Round.State == state }
	}
	turnOf := func(task string) func() bool {
		return func() bool {
			st := status()
			return st.Round != nil && st.Round.CurrentTurn != nil && st.Round.CurrentTurn.Task == task
		}
	}
	state := func(task string) workreg.TaskState {
		r, err := wr.GetTaskWithResponse(ctx, task)
		if err != nil || r.JSON200 == nil {
			t.Fatalf("task %s: %v", task, err)
		}
		return r.JSON200.State
	}
	isState := func(task string, s workreg.TaskState) func() bool { return func() bool { return state(task) == s } }

	reg, err := wr.RegisterParticipantWithResponse(ctx, workreg.Registration{Kind: workreg.Claude, Session: ptr("s1"), Name: ptr("Joshy")})
	if err != nil || reg.JSON201 == nil {
		t.Fatalf("register: %v", err)
	}
	agent := reg.JSON201.Id
	claim, err := wr.ClaimTaskWithResponse(ctx, &workreg.ClaimTaskParams{XCfasParticipant: workreg.Participant(agent)}, workreg.ClaimRequest{Issue: 7, Systems: &[]string{"ui"}})
	if err != nil || claim.JSON201 == nil {
		t.Fatalf("claim: %v", err)
	}
	task := claim.JSON201.Id
	wr.DescribeTaskWithResponse(ctx, task, &workreg.DescribeTaskParams{XCfasParticipant: workreg.Participant(agent)},
		workreg.CommitInfo{Type: "feat", Summary: "Add the pause menu", Notes: []string{"- opens on Escape"}})
	if err := os.MkdirAll(filepath.Join(repo, "Assets", "Game", "UI"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "Assets", "Game", "UI", "Pause.cs"), []byte("class Pause {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ready := func() {
		t.Helper()
		if r, err := va.DeclareReadyWithResponse(ctx, task, &validator.DeclareReadyParams{XCfasParticipant: string(agent)}, validator.ReadyRequest{}); err != nil || r.JSON200 == nil {
			t.Fatalf("ready: %v %s", err, r.Body)
		}
	}
	done := func() {
		t.Helper()
		if r, err := va.EndTurnWithResponse(ctx, &validator.EndTurnParams{XCfasParticipant: string(agent)}, validator.TurnDone{Task: task, Passed: true, Report: "the menu opens"}); err != nil || r.JSON200 == nil {
			t.Fatalf("done: %v %s", err, r.Body)
		}
	}

	cfas(0, "priority", "user")
	ready()
	until("the round to wait for the user", roundIs(validator.WaitingRun))
	cfas(0, "round", "abort")
	until("the next round to wait", func() bool {
		st := status()
		return st.Round != nil && st.Round.Id == 2 && st.Round.State == validator.WaitingRun
	})
	cfas(0, "round", "run")
	until(task+"'s turn", turnOf(task))
	cfas(0, "round", "abort", "--now")
	until("round 3", func() bool {
		st := status()
		return st.Round != nil && st.Round.Id == 3 && st.Round.State == validator.WaitingRun
	})
	if s := state(task); s != workreg.TaskStateAwaitingTest {
		t.Fatalf("after the emergency stop %s is %s", task, s)
	}
	cfas(0, "round", "run")
	until(task+"'s turn", turnOf(task))
	cfas(0, "turn", "end", "stuck")
	until(task+" failed", isState(task, workreg.TaskStateFailed))

	cfas(0, "priority", "agents")
	ready()
	until(task+"'s turn", turnOf(task))
	done()
	out := cfas(0, "review", "--repo", repo, "Joshy")
	for _, want := range []string{"feat: Add the pause menu", "Turn report (passed, validator round", "+class Pause {}"} {
		if !strings.Contains(out, want) {
			t.Errorf("review lacks %q:\n%s", want, out)
		}
	}
	cfas(0, "reject", "Joshy", "close it on Escape too")
	until(task+" failed", isState(task, workreg.TaskStateFailed))

	wr.ChangeStateWithResponse(ctx, task, &workreg.ChangeStateParams{XCfasParticipant: workreg.Participant(agent)}, workreg.StateChange{State: workreg.TaskStateImplementing})
	question := "Escape or Backspace?"
	if r, err := wr.BlockWithResponse(ctx, task, &workreg.BlockParams{XCfasParticipant: workreg.Participant(agent)}, workreg.BlockRequest{Question: &question}); err != nil || r.JSON200 == nil {
		t.Fatalf("block: %v", err)
	}
	cfas(0, "answer", "Joshy", "Escape")
	if s := state(task); s != workreg.TaskStateImplementing {
		t.Fatalf("after the answer %s is %s", task, s)
	}
	ready()
	until(task+"'s turn", turnOf(task))
	done()
	if out := cfas(0, "approve", task); !strings.Contains(out, "Approved "+task) {
		t.Errorf("approve: %s", out)
	}
	if s := state(task); s != workreg.TaskStateDone {
		t.Errorf("after approval %s is %s", task, s)
	}
	cfas(1, "approve", "Joshy") // nothing left to approve
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func ptr[T any](v T) *T { return &v }
