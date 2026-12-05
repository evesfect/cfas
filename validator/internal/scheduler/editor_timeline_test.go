package scheduler

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

func TestTimelineRecordsSetupOnlyForActualScripts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, failure, finish, finishBody string
	}{
		{"no script", "", "", ""},
		{"succeeds", "", "setup.succeeded", `{"round":1,"task":"T1"}`},
		{"fails", "script error", "setup.failed", `{"round":1,"task":"T1","error":"script error"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			compile := make(chan struct{})
			fake := &engine.Fake{Gate: compile, SetupFailures: map[string]string{"Setup.Run": tc.failure}}
			driver := &timelineEngine{Fake: fake, setup: newTimelineGate()}
			e := newEnvWithDriver(t, fake, driver)
			owner, task := e.agent(1, "combat")
			var script *api.SetupScript
			if tc.finish != "" {
				script = &api.SetupScript{File: "AgentScripts/1/Setup.cs", Entry: "Setup.Run"}
			}
			e.ready(owner, task, script)
			e.startsCompiling()
			e.until("shared compilation", func(st api.Status) bool { return st.Round != nil && st.Round.State == api.Compiling })
			assertTimelineEvent(t, e.lastEvent(), "round.state_changed", "", `{"round":1,"from":"open","to":"compiling"}`)
			close(compile)
			if script != nil {
				driver.setup.await(t)
				assertTimelineEvent(t, e.lastEvent(), "setup.started", task, `{"round":1,"task":"T1"}`)
				if tc.failure == "" {
					e.restart()
				}
				close(driver.setup.resume)
			}
			if tc.failure == "" {
				e.until("turn starts", turnOf(task))
			} else {
				e.until("failed setup closes round", noRound)
			}
			events := slices.DeleteFunc(e.events(), func(ev api.Event) bool { return !strings.HasPrefix(string(ev.Type), "setup.") })
			if script == nil {
				if len(events) != 0 {
					t.Fatalf("no script ran, but replay contains %v", events)
				}
				return
			}
			if len(events) != 2 {
				t.Fatalf("expected start and outcome, got %v", events)
			}
			assertTimelineEvent(t, events[1], tc.finish, task, tc.finishBody)
		})
	}
}

func TestTimelineSeparatesTurnOwnershipFromCleanup(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"agent", "timeout", "released"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			fake := &engine.Fake{}
			driver := &timelineEngine{Fake: fake, cleanup: newTimelineGate()}
			e := newEnvWithDriver(t, fake, driver)
			owner, task := e.agent(1, "combat")
			e.ready(owner, task, nil)
			e.startsCompiling()
			turn := e.until("turn starts", turnOf(task)).Round.CurrentTurn
			started := e.lastEvent()
			assertTimelineEvent(t, started, "turn.started", task, fmt.Sprintf(`{"round":1,"turn":{"task":%q,"startedAt":%q,"deadline":%q}}`, task, turn.StartedAt.Format(time.RFC3339), turn.Deadline.Format(time.RFC3339)))
			switch reason {
			case "agent":
				e.advance(time.Second)
				if r := e.done(owner, task, true); r.JSON200 == nil {
					t.Fatalf("done: %s", r.Body)
				}
			case "timeout":
				e.advance(settings().TurnMax)
			case "released":
				r, err := e.wr.ReleaseTaskWithResponse(ctx, task, &workreg.ReleaseTaskParams{XCfasParticipant: "human:eve"}, workreg.ReleaseTaskJSONRequestBody{})
				if err != nil || r.JSON200 == nil {
					t.Fatalf("release: %v, %v", r, err)
				}
			}
			driver.cleanup.await(t)
			revoked := e.lastEvent()
			if reason == "released" {
				if revoked.Seq != started.Seq {
					t.Errorf("release should use turn.ended once cleanup completes: %v", revoked)
				}
			} else {
				assertTimelineEvent(t, revoked, "turn.ownership_ended", task, fmt.Sprintf(`{"round":1,"task":%q,"endedBy":%q}`, task, reason))
				if !revoked.Ts.Equal(e.clock.Now()) || e.status().Round.CurrentTurn != nil {
					t.Errorf("ownership did not end before cleanup: %v", revoked)
				}
			}
			e.advance(time.Second)
			close(driver.cleanup.resume)
			e.until("round closes", noRound)
			rest := e.replay(revoked.Seq, 2)
			assertTimelineEvent(t, rest[0], "turn.ended", task, fmt.Sprintf(`{"round":1,"task":%q,"endedBy":%q,"passed":%t}`, task, reason, reason == "agent"))
			if !rest[0].Ts.After(revoked.Ts) {
				t.Errorf("cleanup did not end later: %v and %v", revoked, rest[0])
			}
			assertTimelineEvent(t, rest[1], "round.state_changed", "", `{"round":1,"from":"turns","to":"closed"}`)
		})
	}
}

func TestEditorHealthChangesInvalidateStatus(t *testing.T) {
	t.Parallel()
	fake := &engine.Fake{}
	driver := &timelineEngine{Fake: fake, health: make(chan api.EditorHealth, 1)}
	driver.health <- api.EditorHealth{Reachable: true}
	e := newEnvWithDriver(t, fake, driver)
	e.until("initial healthy Editor", func(st api.Status) bool { return st.Editor.Reachable })
	assertTimelineEvent(t, e.lastEvent(), "editor.health_changed", "", `{"editor":{"reachable":true}}`)
	for _, tc := range []struct {
		name string
		h    api.EditorHealth
		body string
	}{
		{"unreachable", api.EditorHealth{}, `{"editor":{"reachable":false}}`},
		{"recovers", api.EditorHealth{Reachable: true}, `{"editor":{"reachable":true}}`},
		{"auto-refresh changes", api.EditorHealth{Reachable: true, AutoRefresh: ptr("enabled")}, `{"editor":{"reachable":true,"autoRefresh":"enabled"}}`},
	} {
		before := e.lastEvent()
		driver.health <- tc.h
		e.restart()
		ev := e.replay(before.Seq, 1)[0]
		assertTimelineEvent(t, ev, "editor.health_changed", "", tc.body)
		if got := e.status().Editor; !reflect.DeepEqual(got, tc.h) {
			t.Errorf("%s: status=%+v, want %+v", tc.name, got, tc.h)
		}
	}
	before := e.lastEvent()
	driver.health <- e.status().Editor
	e.restart()
	owner, task := e.agent(1, "combat")
	e.ready(owner, task, nil)
	e.until("notice after unchanged Editor check", func(st api.Status) bool { return st.Round != nil && st.Round.StartsAt != nil })
	if slices.ContainsFunc(e.events(), func(ev api.Event) bool { return ev.Seq > before.Seq && ev.Type == "editor.health_changed" }) {
		t.Error("unchanged Editor health emitted another event")
	}
}

type timelineGate struct {
	entered, resume chan struct{}
	once            sync.Once
}

func newTimelineGate() *timelineGate {
	return &timelineGate{entered: make(chan struct{}), resume: make(chan struct{})}
}

func (g *timelineGate) await(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("engine operation did not start")
	}
}

func (g *timelineGate) block(ctx context.Context) error {
	if g == nil {
		return nil
	}
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type timelineEngine struct {
	*engine.Fake
	setup, cleanup *timelineGate
	health         chan api.EditorHealth
}

func (f *timelineEngine) Check(ctx context.Context) (api.EditorHealth, error) {
	if f.health != nil {
		select {
		case h := <-f.health:
			return h, nil
		case <-ctx.Done():
			return api.EditorHealth{}, ctx.Err()
		}
	}
	return f.Fake.Check(ctx)
}

func (f *timelineEngine) RunSetup(ctx context.Context, file, entry string) (string, error) {
	if err := f.setup.block(ctx); err != nil {
		return "", err
	}
	return f.Fake.RunSetup(ctx, file, entry)
}

func (f *timelineEngine) CleanupTurn(ctx context.Context, state string) error {
	if err := f.cleanup.block(ctx); err != nil {
		return err
	}
	return f.Fake.CleanupTurn(ctx, state)
}

func (e *env) lastEvent() api.Event {
	e.t.Helper()
	events := e.events()
	if len(events) == 0 {
		e.t.Fatal("no events stored")
	}
	return events[len(events)-1]
}
