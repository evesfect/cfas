package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

type gatedEngine struct {
	*engine.Fake
	check, prepare, compile, setup, cleanup func(context.Context)
	compileErr                              error
	safe                                    func(context.Context) error
}

func (g *gatedEngine) Check(ctx context.Context) (api.EditorHealth, error) {
	if g.check != nil {
		g.check(ctx)
	}
	return g.Fake.Check(ctx)
}
func (g *gatedEngine) Prepare(ctx context.Context) error {
	if g.prepare != nil {
		g.prepare(ctx)
	}
	return nil
}
func (g *gatedEngine) Compile(ctx context.Context) (engine.CompileResult, error) {
	if g.compile != nil {
		g.compile(ctx)
	}
	if g.compileErr != nil {
		return engine.CompileResult{}, g.compileErr
	}
	return g.Fake.Compile(ctx)
}
func (g *gatedEngine) RunSetup(ctx context.Context, file, entry string) (string, error) {
	if g.setup != nil {
		g.setup(ctx)
	}
	return g.Fake.RunSetup(ctx, file, entry)
}
func (g *gatedEngine) CleanupTurn(ctx context.Context, state string) error {
	if g.cleanup != nil {
		g.cleanup(ctx)
	}
	return g.Fake.CleanupTurn(ctx, state)
}
func (g *gatedEngine) ConfirmSafe(ctx context.Context, _ string) error {
	if g.safe != nil {
		return g.safe(ctx)
	}
	return nil
}

func gate() (func(context.Context), <-chan struct{}, chan struct{}) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	return func(ctx context.Context) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}, entered, release
}

func reached(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("engine operation did not start")
	}
}

func TestStopDuringEngineBoundaries(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"check", "prepare", "compile", "setup"} {
		for _, user := range []bool{false, true} {
			name := stage + "/abort"
			if user {
				name = stage + "/user"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				wait, entered, release := gate()
				g := &gatedEngine{Fake: &engine.Fake{}}
				var expected []string
				switch stage {
				case "check":
					first := true
					g.check = func(ctx context.Context) {
						if first {
							first = false
							return
						}
						wait(ctx)
					}
				case "prepare":
					g.prepare = wait
				case "compile":
					g.compile, expected = wait, []string{"compile"}
				case "setup":
					g.setup, expected = wait, []string{"compile", "setup First.Run"}
				}
				e := newEnvWithDriver(t, g.Fake, g)
				o1, t1 := e.agent(1, "combat")
				o2, t2 := e.agent(2, "ui")
				e.ready(o1, t1, &api.SetupScript{File: "AgentScripts/1/test.cs", Entry: "First.Run"})
				e.advance(time.Second)
				e.ready(o2, t2, &api.SetupScript{File: "AgentScripts/2/test.cs", Entry: "Second.Run"})
				e.startsCompiling()
				reached(t, entered)
				if user {
					e.setPriority(human, api.User)
				} else {
					e.abort(human, false)
				}
				close(release)
				e.until("next round waiting for run", func(st api.Status) bool { return roundOpened(2)(st) && roundIn(api.WaitingRun)(st) })
				if got := g.Recorded(); !slices.Equal(got, expected) {
					t.Fatalf("operations %v, want %v", got, expected)
				}
			})
		}
	}
}

func TestEmergencyWaitsForSafeConfirmationAcrossRestart(t *testing.T) {
	t.Parallel()
	wait, entered, release := gate()
	busy := make(chan struct{})
	g := &gatedEngine{Fake: &engine.Fake{}, compile: wait, compileErr: context.DeadlineExceeded, safe: func(context.Context) error {
		select {
		case <-busy:
			return nil
		default:
			return errors.New("Editor still busy")
		}
	}}
	e := newEnvWithDriver(t, g.Fake, g)
	owner, task := e.agent(1, "combat")
	e.ready(owner, task, nil)
	e.startsCompiling()
	reached(t, entered)
	e.abort(human, true)
	close(release)
	e.until("attention about uncertain cleanup", func(api.Status) bool { return len(e.eventsOf(api.EventTypeEditorAttention)) > 0 })
	e.restart()
	if st := e.status(); st.Lock != "round:1" {
		t.Fatalf("released lock before confirmation: %+v", st)
	}
	close(busy)
	if r := e.run(human); r.JSON200 == nil {
		t.Fatalf("recheck safety: %s", r.Body)
	}
	e.until("aborted and waiting for explicit run", func(st api.Status) bool { return roundOpened(2)(st) && roundIn(api.WaitingRun)(st) })
}

func TestWithdrawInvalidatesExplicitRunDuringFailedPreflight(t *testing.T) {
	t.Parallel()
	f := &engine.Fake{}
	e := newEnv(t, f)
	owner, task := e.agent(1, "combat")
	e.ready(owner, task, nil)
	e.abort(human, false)
	e.until("explicit run required", roundIn(api.WaitingRun))
	f.SetHealth(api.EditorHealth{})
	e.run(human)
	e.until("preflight failed", func(api.Status) bool { return len(e.eventsOf(api.EventTypeEditorAttention)) > 0 })
	if required, err := e.store.Setting(ctx, runRequiredKey); err != nil || required != "true" {
		t.Fatalf("preflight consumed explicit-run requirement: %q, %v", required, err)
	}
	r, err := e.client.WithdrawReadyWithResponse(ctx, task, &api.WithdrawReadyParams{XCfasParticipant: owner})
	if err != nil || r.StatusCode() != http.StatusNoContent {
		t.Fatalf("withdraw after failed preflight: %v, %s", err, r.Body)
	}
	e.ready(owner, task, nil)
	e.restart()
	f.SetHealth(api.EditorHealth{Reachable: true})
	e.advance(2 * recheckDelay)
	e.until("fresh run required", roundIn(api.WaitingRun))
	if got := f.Recorded(); len(got) != 0 {
		t.Fatalf("unexpected operations: %v", got)
	}
}

func TestTurnOutcomeIsDurableBeforeWorkregPublication(t *testing.T) {
	t.Parallel()
	for _, pass := range []bool{true, false} {
		name := "failure"
		if pass {
			name = "approval"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cleanup, entered, release := gate()
			g := &gatedEngine{Fake: &engine.Fake{}, cleanup: cleanup}
			e := newEnvWithDriver(t, g.Fake, g)
			owner, task := e.agent(1, "combat")
			e.ready(owner, task, nil)
			e.startsCompiling()
			e.until("turn", turnOf(task))
			e.done(owner, task, pass)
			reached(t, entered)
			defer close(release)
			want := workreg.TaskStateFailed
			if pass {
				want = workreg.TaskStateAwaitingApproval
			}
			if got := e.state(task); got != want {
				t.Fatalf("workreg state %s, want %s", got, want)
			}
			if got := e.result(task); got.Turn == nil || got.Turn.Passed != pass {
				t.Fatalf("persisted result: %+v", got)
			}
			counts, err := e.sched.failures(ctx)
			if err != nil || !pass && counts[task] != 1 || pass && counts[task] != 0 {
				t.Fatalf("failure counts %v: %v", counts, err)
			}
		})
	}
}

func TestEmergencyCommitAndPermissionRecovery(t *testing.T) {
	t.Parallel()
	for _, recovery := range []bool{false, true} {
		name := "atomic commit failure"
		if recovery {
			name = "legacy interrupted stop recovery"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &engine.Fake{Classes: map[string]engine.Class{"drive": engine.Driving}}
			e := newEnv(t, f)
			owner, task := e.agent(1, "combat")
			e.ready(owner, task, nil)
			e.startsCompiling()
			e.until("turn", turnOf(task))
			check := func(want bool) {
				t.Helper()
				r, err := e.client.CheckTurnWithResponse(ctx, &api.CheckTurnParams{Participant: owner, Command: "drive"})
				if err != nil || r.JSON200 == nil || r.JSON200.Allowed != want {
					t.Fatalf("drive permission, want %v: %v, %v", want, r, err)
				}
			}
			if !recovery {
				db, err := sql.Open("sqlite", filepath.Join(e.data, "validator.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				_, err = db.Exec(`CREATE TRIGGER reject_emergency BEFORE INSERT ON rounds
					WHEN json_extract(NEW.doc, '$.emergency') BEGIN SELECT RAISE(ABORT, 'injected'); END`)
				if err != nil {
					t.Fatal(err)
				}
				if r := e.abort(human, true); r.StatusCode() != http.StatusInternalServerError {
					t.Fatalf("abort with failed commit: %d %s", r.StatusCode(), r.Body)
				}
				if required, err := e.store.Setting(ctx, runRequiredKey); err != nil || required == "true" {
					t.Fatalf("partial stop persisted: run required=%q, %v", required, err)
				}
				check(true)
				return
			}
			e.sched.mu.Lock()
			legacy := *e.sched.round
			legacy.Stopping, legacy.Emergency = true, true
			err := e.sched.save(ctx, &legacy, nil)
			e.sched.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			e.restart()
			check(false)
			e.until("aborted and waiting for explicit run", func(st api.Status) bool {
				return roundOpened(2)(st) && roundIn(api.WaitingRun)(st)
			})
		})
	}
}

func TestTurnPublicationReplayAfterWorkregMovedOn(t *testing.T) {
	t.Parallel()
	cleanup, entered, release := gate()
	g := &gatedEngine{Fake: &engine.Fake{}, cleanup: cleanup}
	e := newEnvWithDriver(t, g.Fake, g)
	owner, task := e.agent(1, "combat")
	e.ready(owner, task, nil)
	e.startsCompiling()
	e.until("turn", turnOf(task))
	if r := e.done(owner, task, true); r.JSON200 == nil {
		t.Fatalf("done: %s", r.Body)
	}
	reached(t, entered)
	r, err := e.wr.RejectTaskWithResponse(ctx, task, &workreg.RejectTaskParams{XCfasParticipant: human}, workreg.RejectTaskJSONRequestBody{Feedback: "review feedback"})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("reject: %v %v", r, err)
	}
	for _, state := range []workreg.TaskState{workreg.TaskStateImplementing, workreg.TaskStateAwaitingTest, workreg.TaskStateTesting} {
		change, err := e.wr.ChangeStateWithResponse(ctx, task, &workreg.ChangeStateParams{XCfasParticipant: self}, workreg.StateChange{State: state})
		if err != nil || change.JSON200 == nil {
			t.Fatalf("move on to %s: %v %v", state, change, err)
		}
	}
	// Lose validator's acknowledgement while retaining workreg's publication.
	e.sched.mu.Lock()
	round := *e.sched.round
	turn := *round.Turn
	turn.Applied = false
	round.Turn = &turn
	err = e.sched.save(ctx, &round, nil)
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.restart()
	close(release)
	e.until("round to close after replay", noRound)
	if e.state(task) != workreg.TaskStateTesting {
		t.Fatal("publication replay changed a later testing state")
	}
	result := e.result(task)
	if result.Turn == nil || !result.Turn.Passed {
		t.Fatalf("recovered result: %+v", result)
	}
	history, err := e.wr.TaskHistoryWithResponse(ctx, task)
	if err != nil || history.JSON200 == nil {
		t.Fatalf("history: %v %v", history, err)
	}
	count := 0
	for _, event := range *history.JSON200 {
		if event.Type == workreg.TaskStateChanged {
			data, err := event.Data.AsTaskStateChangedData()
			if err == nil && data.To == workreg.TaskStateAwaitingApproval {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("workreg published approval %d times", count)
	}
	var saved Round
	if ok, err := e.store.Get(ctx, store.Rounds, 1, &saved); err != nil || !ok || saved.Turn != nil {
		t.Fatalf("durable round after recovery: %+v %v", saved, err)
	}
}
