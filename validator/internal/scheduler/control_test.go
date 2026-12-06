package scheduler

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

const human = "human:eve"

func (e *env) setPriority(by string, p api.Priority) *api.SetPriorityResponse {
	e.t.Helper()
	r, err := e.client.SetPriorityWithResponse(ctx, &api.SetPriorityParams{XCfasParticipant: by}, api.SetPriorityJSONRequestBody{Priority: p})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) run(by string) *api.RunRoundResponse {
	e.t.Helper()
	r, err := e.client.RunRoundWithResponse(ctx, &api.RunRoundParams{XCfasParticipant: by})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) abort(by string, now bool) *api.AbortRoundResponse {
	e.t.Helper()
	r, err := e.client.AbortRoundWithResponse(ctx, &api.AbortRoundParams{XCfasParticipant: by}, api.AbortRoundJSONRequestBody{Now: &now})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) endTurn(by, reason string) *api.EndTurnByHumanResponse {
	e.t.Helper()
	r, err := e.client.EndTurnByHumanWithResponse(ctx, &api.EndTurnByHumanParams{XCfasParticipant: by}, api.EndTurnByHumanJSONRequestBody{Reason: &reason})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// step takes one loop step itself, so a test can see that the step changed nothing.
// Use it only where the step makes no engine call, which would run beside the loop's own.
func (e *env) step() {
	e.t.Helper()
	if _, _, err := e.sched.advance(ctx); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) eventsOf(typ api.EventType) []api.Event {
	e.t.Helper()
	return slices.DeleteFunc(e.events(), func(ev api.Event) bool { return ev.Type != typ })
}

func (e *env) round(id int) api.Round {
	e.t.Helper()
	r, err := e.client.ListRoundsWithResponse(ctx)
	if err != nil || r.JSON200 == nil {
		e.t.Fatalf("rounds: %v", err)
	}
	for _, rd := range *r.JSON200 {
		if rd.Id == id {
			return rd
		}
	}
	e.t.Fatalf("no round %d", id)
	return api.Round{}
}

func roundIn(state api.RoundState) func(api.Status) bool {
	return func(st api.Status) bool { return st.Round != nil && st.Round.State == state }
}

func roundOpened(id int) func(api.Status) bool {
	return func(st api.Status) bool { return st.Round != nil && st.Round.Id == id }
}

// PLAN.md §7 step 4, §5.4: under user priority no round runs until the user starts it.
func TestUserPriorityWaitsUntilTheUserRunsTheRound(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	if r := e.setPriority(human, api.User); r.JSON200 == nil || r.JSON200.Priority != api.User {
		t.Fatalf("priority: %d %s", r.StatusCode(), r.Body)
	}
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	if st := e.until("waiting-run", roundIn(api.WaitingRun)); st.Lock != "idle" || st.Round.StartsAt != nil {
		t.Errorf("a round waiting to run holds the lock or a start time: %+v", st)
	}
	e.clock.advance(24 * time.Hour)
	e.step()
	if st := e.status(); st.Round.State != api.WaitingRun || len(e.engine.Recorded()) > 0 {
		t.Fatalf("the round ran by itself: %s, engine %v", st.Round.State, e.engine.Recorded())
	}
	waiting := slices.DeleteFunc(e.eventsOf(api.EventTypeRoundStateChanged), func(ev api.Event) bool { return !ev.Attention })
	if len(waiting) != 1 {
		t.Errorf("want one attention event for the waiting round, got %d", len(waiting))
	}

	if r := e.run(human); r.JSON200 == nil {
		t.Fatalf("run: %d %s", r.StatusCode(), r.Body)
	}
	e.until(t1+"'s turn", turnOf(t1))
	if got := e.engine.Recorded(); !slices.Equal(got, []string{"compile", "begin"}) {
		t.Errorf("engine calls %v", got)
	}
}

// §5.4: a round waiting to run goes back to waiting when a member withdraws, and
// switching to agents priority gives it the notice.
func TestWaitingRoundFollowsTheBarrierAndPriority(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	e.setPriority(human, api.User)
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.until("waiting-run", roundIn(api.WaitingRun))
	if r, _ := e.client.WithdrawReadyWithResponse(ctx, t1, &api.WithdrawReadyParams{XCfasParticipant: o1}); r.StatusCode() != http.StatusNoContent {
		t.Fatalf("withdraw from a waiting round: %d %s", r.StatusCode(), r.Body)
	}
	e.until("open", roundIn(api.Open))
	if r := e.run(human); r.StatusCode() != http.StatusConflict {
		t.Errorf("run with the barrier unmet: %d %s", r.StatusCode(), r.Body)
	}
	e.ready(o1, t1, nil)
	e.until("waiting-run", roundIn(api.WaitingRun))
	e.setPriority(human, api.Agents)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
}

// "Run now" under agents priority skips the notice.
func TestRunSkipsTheNotice(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	if r := e.run(human); r.StatusCode() != http.StatusNotFound {
		t.Errorf("run without a round: %d %s", r.StatusCode(), r.Body)
	}
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.until("the notice", func(st api.Status) bool { return st.Round != nil && st.Round.StartsAt != nil })
	e.run(human)
	e.until(t1+"'s turn", turnOf(t1))
}

// PLAN.md §2 principle 5: only humans use the engine controls.
func TestEngineControlsAreHumanOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	for _, tc := range []struct {
		name string
		call func() int
	}{
		{"priority", func() int { return e.setPriority(o1, api.User).StatusCode() }},
		{"run", func() int { return e.run(o1).StatusCode() }},
		{"abort", func() int { return e.abort(o1, true).StatusCode() }},
		{"turn end", func() int { return e.endTurn(o1, "done with it").StatusCode() }},
		{"a service", func() int { return e.abort(self, true).StatusCode() }},
	} {
		if got := tc.call(); got != http.StatusForbidden {
			t.Errorf("%s by an agent: %d", tc.name, got)
		}
	}
	if st := e.status(); st.Priority != api.Agents || !turnOf(t1)(st) {
		t.Errorf("a refused control changed something: %+v", st)
	}
}

// §5.4: aborting, or switching to user priority, mid-round stops at the next safe
// boundary: the current turn finishes and members without a turn stay awaiting-test.
// Aborted work waits for the user to run it again, even under agents priority.
func TestStopAtTheNextSafeBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		stop func(e *env)
		next api.RoundState // round 2's state
	}{
		{"abort", func(e *env) {
			if r := e.abort(human, false); r.JSON200 == nil || r.JSON200.Stopping == nil || !*r.JSON200.Stopping {
				e.t.Fatalf("abort: %d %s", r.StatusCode(), r.Body)
			}
		}, api.WaitingRun},
		{"switch to user priority", func(e *env) { e.setPriority(human, api.User) }, api.WaitingRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, &engine.Fake{})
			o1, t1 := e.agent(1, "combat")
			o2, t2 := e.agent(2, "ui")
			e.ready(o1, t1, nil)
			e.clock.advance(time.Second)
			e.ready(o2, t2, nil)
			e.startsCompiling()
			e.until(t1+"'s turn", turnOf(t1))
			tc.stop(e)
			if st := e.status(); !turnOf(t1)(st) {
				t.Fatalf("the current turn did not continue: %+v", st.Round)
			}
			e.done(o1, t1, true)
			st := e.until("round 2 "+string(tc.next), func(st api.Status) bool { return roundOpened(2)(st) && roundIn(tc.next)(st) })
			if len(st.Round.Members) != 1 || !st.Round.Members[0].Ready {
				t.Errorf("round 2: %+v", st.Round)
			}
			if r := e.round(1); r.State != api.Aborted {
				t.Errorf("round 1 is %s", r.State)
			}
			if s1, s2 := e.state(t1), e.state(t2); s1 != workreg.TaskStateAwaitingApproval || s2 != workreg.TaskStateAwaitingTest {
				t.Errorf("%s is %s, %s is %s", t1, s1, t2, s2)
			}
			if got := e.engine.Recorded(); !slices.Equal(got, []string{"compile", "begin", main}) {
				t.Errorf("engine calls %v", got)
			}
			e.restart()
			e.advance(24 * time.Hour)
			if st := e.until("round 2 after the restart", roundOpened(2)); st.Round.State != api.WaitingRun {
				t.Fatalf("round 2 ran by itself: %s", st.Round.State)
			}
			e.run(human)
			e.until(t2+"'s turn", turnOf(t2))
		})
	}
}

// §5.4: the emergency stop ends the turn at once, stops what it started, releases
// the lock and returns the unfinished members to awaiting-test. A compile already
// running in the Editor is never interrupted: the lock is kept until it ends and its
// result is dropped. The aborted work waits for the user to run it again.
func TestEmergencyStop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reach  func(e *env, task string)
		after  func(e *env, owner string) // after the stop, before the round ends
		engine []string
	}{
		{"while compiling", func(e *env, _ string) {
			e.until("compiling", roundIn(api.Compiling))
		}, func(e *env, _ string) {
			if st := e.status(); st.Lock != "round:1" || st.Round.Stopping == nil || !*st.Round.Stopping {
				e.t.Errorf("the lock was released while the Editor compiles: %+v", st)
			}
			e.engine.Release()
		}, []string{"compile"}},
		{"in a turn", func(e *env, task string) {
			e.engine.Release()
			e.until(task+"'s turn", turnOf(task))
		}, func(e *env, owner string) {
			if r, _ := e.client.CheckTurnWithResponse(ctx, &api.CheckTurnParams{Participant: owner, Command: "unity editor.playmode start"}); r.JSON200 == nil || r.JSON200.Allowed {
				e.t.Errorf("the agent may still drive the Editor: %s", r.Body)
			}
		}, []string{"compile", "begin", main}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, &engine.Fake{Gate: make(chan struct{}), Classes: map[string]engine.Class{"unity editor.playmode start": engine.Driving}})
			o1, t1 := e.agent(1, "combat")
			e.ready(o1, t1, nil)
			e.startsCompiling()
			tc.reach(e, t1)
			if r := e.abort(human, true); r.JSON200 == nil {
				t.Fatalf("abort now: %d %s", r.StatusCode(), r.Body)
			}
			tc.after(e, o1)
			st := e.until("round 2 to wait for the user", func(st api.Status) bool { return roundOpened(2)(st) && roundIn(api.WaitingRun)(st) })
			if st.Lock != "idle" || st.Priority != api.Agents || !st.Round.Members[0].Ready {
				t.Errorf("after the stop: %+v", st)
			}
			if r := e.round(1); r.State != api.Aborted || r.Members[0].Outcome != nil {
				t.Errorf("round 1: %+v", r)
			}
			if s := e.state(t1); s != workreg.TaskStateAwaitingTest {
				t.Errorf("%s is %s", t1, s)
			}
			if got := e.engine.Recorded(); !slices.Equal(got, tc.engine) {
				t.Errorf("engine calls %v, want %v", got, tc.engine)
			}
			if ended := e.eventsOf(api.EventTypeTurnEnded); len(tc.engine) > 1 && (len(ended) != 1 || !strings.Contains(string(mustJSON(t, ended[0].Data)), "emergency-stop")) {
				t.Errorf("turn.ended: %+v", ended)
			}

			e.run(human)
			e.until(t1+"'s turn", turnOf(t1))
			e.done(o1, t1, true)
			o2, t2 := e.agent(2, "ui")
			e.ready(o2, t2, nil)
			e.startsCompiling() // the run let aborted work go; later rounds get the notice again
			e.until(t2+"'s turn", turnOf(t2))
		})
	}
}

// §6.2: a human ends the current turn, which fails the task with the reason.
func TestHumanEndsTheTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	if r := e.endTurn(human, "stuck"); r.StatusCode() != http.StatusConflict {
		t.Errorf("turn end without a turn: %d %s", r.StatusCode(), r.Body)
	}
	o1, t1 := e.agent(1, "combat")
	e.ready(o1, t1, nil)
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	if r := e.endTurn(human, "stuck in Play Mode"); r.StatusCode() != http.StatusNoContent {
		t.Fatalf("turn end: %d %s", r.StatusCode(), r.Body)
	}
	if w := e.wait(t1); w == nil || w.Reason != workreg.WaitResultReasonFailed {
		t.Errorf("wait: %+v", w)
	}
	e.until("the round to close", noRound)
	if r := e.result(t1); r.Turn == nil || r.Turn.EndedBy != api.TurnReportEndedByHuman || r.Turn.Passed || !strings.Contains(r.Turn.Report, "stuck in Play Mode") {
		t.Errorf("result: %+v", r.Turn)
	}
	if o := e.round(1).Members[0].Outcome; o == nil || *o != api.MemberOutcomeEndedByHuman {
		t.Errorf("outcome: %v", o)
	}
}

// PLAN.md §7 step 5, §5.9: after maxFailedRoundsPerTask failures, ready needs a
// reason; at twice that, the task is blocked with a question for the user.
func TestRetryBudget(t *testing.T) {
	t.Parallel()
	limit := settings().MaxFailures
	fail := engine.CompileResult{Failed: true, Errors: []api.CompileError{{Path: "Assets/Game/Combat/Hit.cs", Line: 1, Column: 1, Message: "broken"}}}
	e := newEnv(t, &engine.Fake{Compiles: slices.Repeat([]engine.CompileResult{fail}, 2*limit)})
	o1, t1 := e.agent(1, "combat")
	for i := range 2 * limit {
		var r *api.DeclareReadyResponse
		if i >= limit {
			if r = e.ready(o1, t1, nil); r.JSON409 == nil || r.JSON409.Error.Code != api.ErrorErrorCodeReasonRequired {
				t.Fatalf("ready without a reason after %d failures: %d %s", i, r.StatusCode(), r.Body)
			}
			r = e.readyWithReason(o1, t1, "fixed the null check")
		} else {
			r = e.ready(o1, t1, nil)
		}
		if r.JSON200 == nil {
			t.Fatalf("ready after %d failures: %d %s", i, r.StatusCode(), r.Body)
		}
		e.startsCompiling()
		e.until("the round to close", noRound)
	}
	e.until(t1+" blocked", func(api.Status) bool { return e.state(t1) == workreg.TaskStateBlocked })
	task, _ := e.wr.GetTaskWithResponse(ctx, t1)
	if b := task.JSON200.Blocker; b == nil || b.Kind != workreg.Question || !strings.Contains(b.Text, "failed 4 times") {
		t.Errorf("blocker: %+v", b)
	}
	if r := e.ready(o1, t1, nil); r.StatusCode() != http.StatusConflict || !strings.Contains(string(r.Body), "workreg wait") {
		t.Errorf("ready while blocked: %d %s", r.StatusCode(), r.Body)
	}
}

func (e *env) readyWithReason(owner, task, reason string) *api.DeclareReadyResponse {
	e.t.Helper()
	r, err := e.client.DeclareReadyWithResponse(ctx, task, &api.DeclareReadyParams{XCfasParticipant: owner}, api.ReadyRequest{Reason: &reason})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// PLAN.md §7 step 5, §5.4: before each round the engine check runs; a problem makes
// the round wait with an attention event until the Editor is usable again.
func TestPreRoundEngineCheck(t *testing.T) {
	t.Parallel()
	refresh := "enabled"
	for _, tc := range []struct {
		name   string
		health api.EditorHealth
		kind   api.EditorAttentionDataKind
	}{
		{"a dialog", api.EditorHealth{Reachable: true, Dialog: &api.Dialog{Title: "Save scene?", Message: "Unsaved changes", Buttons: []string{"Save"}}}, api.EditorAttentionDataKindDialog},
		{"unreachable", api.EditorHealth{}, api.EditorAttentionDataKindUnreachable},
		{"auto refresh on", api.EditorHealth{Reachable: true, AutoRefresh: &refresh}, api.EditorAttentionDataKindAutoRefresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &engine.Fake{}
			fake.SetHealth(tc.health)
			e := newEnv(t, fake)
			o1, t1 := e.agent(1, "combat")
			e.ready(o1, t1, nil)
			e.startsCompiling()
			e.until("an attention event", func(api.Status) bool { return len(e.eventsOf(api.EventTypeEditorAttention)) > 0 })
			ev := e.eventsOf(api.EventTypeEditorAttention)[0]
			var data api.EditorAttentionData
			if err := json.Unmarshal(mustJSON(t, ev.Data), &data); err != nil || !ev.Attention || data.Kind != tc.kind {
				t.Errorf("event: %+v %v", ev, err)
			}
			if got := e.engine.Recorded(); len(got) > 0 {
				t.Errorf("the engine was used: %v", got)
			}
			fake.SetHealth(api.EditorHealth{Reachable: true})
			e.advance(recheckDelay)
			e.until(t1+"'s turn", turnOf(t1))
		})
	}
}

// §5.4: after fixing the Editor, `round run` checks it again at once instead of in
// 30 seconds; a problem that is still there raises no second attention event. A
// round waiting on the Editor never used it, so aborting it ends it at once.
func TestRunChecksTheEditorAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fixed bool
	}{
		{"fixed", true},
		{"still broken, then aborted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &engine.Fake{}
			fake.SetHealth(api.EditorHealth{})
			e := newEnv(t, fake)
			o1, t1 := e.agent(1, "combat")
			e.ready(o1, t1, nil)
			e.startsCompiling()
			e.until("an attention event", func(api.Status) bool { return len(e.eventsOf(api.EventTypeEditorAttention)) > 0 })
			if tc.fixed {
				fake.SetHealth(api.EditorHealth{Reachable: true})
			}
			if r := e.run(human); r.JSON200 == nil {
				t.Fatalf("run while waiting on the Editor: %d %s", r.StatusCode(), r.Body)
			}
			if tc.fixed {
				e.until(t1+"'s turn", turnOf(t1))
				return
			}
			e.until("the Editor checked again", func(st api.Status) bool { return !st.Editor.Reachable })
			if r := e.abort(human, false); r.JSON200 == nil {
				t.Fatalf("abort: %d %s", r.StatusCode(), r.Body)
			}
			st := e.until("round 2", roundOpened(2))
			if n := len(e.eventsOf(api.EventTypeEditorAttention)); n != 1 || st.Lock != "idle" || len(fake.Recorded()) > 0 {
				t.Errorf("%d attention events, lock %s, engine %v", n, st.Lock, fake.Recorded())
			}
		})
	}
}

// §5.9: at twice the retry budget only the exact answer "retry" to the budget question lets the
// task try once more; failures keep counting.
func TestRetryNeedsAnExplicitGrant(t *testing.T) {
	t.Parallel()
	limit := settings().MaxFailures
	fail := engine.CompileResult{Failed: true, Errors: []api.CompileError{{Path: "Assets/Game/Combat/Hit.cs", Line: 1, Column: 1, Message: "broken"}}}
	e := newEnv(t, &engine.Fake{Compiles: slices.Repeat([]engine.CompileResult{fail}, 2*limit+1)})
	o1, t1 := e.agent(1, "combat")
	failOnce := func() {
		t.Helper()
		if r := e.readyWithReason(o1, t1, "fixed it"); r.JSON200 == nil {
			t.Fatalf("ready: %d %s", r.StatusCode(), r.Body)
		}
		e.startsCompiling()
		e.until("the round to close", noRound)
	}
	changeState := func(by string, state workreg.TaskState, grant *workreg.RetryGrant, want int) {
		t.Helper()
		r, err := e.wr.ChangeStateWithResponse(ctx, t1, &workreg.ChangeStateParams{XCfasParticipant: by},
			workreg.StateChange{State: state, RetryGrant: grant})
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode() != want {
			t.Fatalf("direct state change to %s by %s: got %d, want %d: %s", state, by, r.StatusCode(), want, r.Body)
		}
	}
	answer := func(text string) {
		t.Helper()
		task, err := e.wr.GetTaskWithResponse(ctx, t1)
		if err != nil || task.JSON200 == nil || task.JSON200.Blocker == nil {
			t.Fatalf("read blocker: %v", err)
		}
		body := workreg.UnblockJSONRequestBody{Answer: &text}
		if text == "retry" {
			body.RetryBudget = task.JSON200.Blocker.RetryBudget
		}
		if r, _ := e.wr.UnblockWithResponse(ctx, t1, &workreg.UnblockParams{XCfasParticipant: human}, body); r.JSON200 == nil {
			t.Fatalf("answer: %d %s", r.StatusCode(), r.Body)
		}
	}
	blocked := func(times string) {
		t.Helper()
		e.until(t1+" blocked", func(api.Status) bool { return e.state(t1) == workreg.TaskStateBlocked })
		task, _ := e.wr.GetTaskWithResponse(ctx, t1)
		if b := task.JSON200.Blocker; b == nil || !strings.Contains(b.Text, "failed "+times+" times") || !strings.Contains(b.Text, `"retry"`) {
			t.Errorf("blocker: %+v", b)
		}
	}
	for range 2 * limit {
		failOnce()
	}
	blocked("4")
	first, _ := e.wr.GetTaskWithResponse(ctx, t1)
	for _, text := range []string{"hmm, not sure", "Retry", "retry: use the pooled list", " retry"} {
		answer(text)
		changeState(o1, workreg.TaskStateAwaitingTest, nil, http.StatusConflict)
		changeState(self, workreg.TaskStateAwaitingTest, nil, http.StatusConflict)
		if r := e.readyWithReason(o1, t1, "fixed it"); r.StatusCode() != http.StatusConflict || !strings.Contains(string(r.Body), "retry") {
			t.Fatalf("ready after %q: %d %s", text, r.StatusCode(), r.Body)
		}
		blocked("4")
	}
	stale := workreg.UnblockJSONRequestBody{Answer: ptr("retry"), RetryBudget: first.JSON200.Blocker.RetryBudget}
	if r, _ := e.wr.UnblockWithResponse(ctx, t1, &workreg.UnblockParams{XCfasParticipant: human}, stale); r.StatusCode() != http.StatusConflict {
		t.Fatalf("stale budget question granted retry: %d %s", r.StatusCode(), r.Body)
	}
	attempt := "retry"
	if r, _ := e.wr.UnblockWithResponse(ctx, t1, &workreg.UnblockParams{XCfasParticipant: o1}, workreg.UnblockJSONRequestBody{Answer: &attempt}); r.JSON200 != nil {
		t.Fatal("the agent answered its budget question")
	}
	if r, _ := e.wr.UnblockWithResponse(ctx, t1, &workreg.UnblockParams{XCfasParticipant: o1}, workreg.UnblockJSONRequestBody{}); r.JSON200 == nil {
		t.Fatalf("clear: %d %s", r.StatusCode(), r.Body)
	}
	question := "Retry budget used up: spoofed by agent"
	if r, _ := e.wr.BlockWithResponse(ctx, t1, &workreg.BlockParams{XCfasParticipant: o1}, workreg.BlockRequest{
		Question: &question, RetryBudget: &workreg.RetryBudget{Id: "spoofed", Generation: 2 * limit},
	}); r.StatusCode() != http.StatusForbidden {
		t.Fatalf("agent issued typed budget question: %d %s", r.StatusCode(), r.Body)
	}
	if r, _ := e.wr.BlockWithResponse(ctx, t1, &workreg.BlockParams{XCfasParticipant: o1}, workreg.BlockRequest{Question: &question}); r.JSON200 == nil {
		t.Fatalf("block: %d %s", r.StatusCode(), r.Body)
	}
	answer("retry")
	changeState(o1, workreg.TaskStateAwaitingTest, nil, http.StatusConflict)
	if r := e.readyWithReason(o1, t1, "fixed it"); r.StatusCode() != http.StatusConflict {
		t.Fatalf("unrelated question granted retry: %d %s", r.StatusCode(), r.Body)
	}
	blocked("4")
	answer("retry")
	changeState(o1, workreg.TaskStateAwaitingTest, nil, http.StatusConflict)
	failOnce()
	blocked("5")
	answer("retry")
	e.restart()
	granted, err := e.wr.GetTaskWithResponse(ctx, t1)
	if err != nil || granted.JSON200 == nil || granted.JSON200.Blocker == nil || granted.JSON200.Blocker.RetryGrant == nil {
		t.Fatalf("read grant: %+v %v", granted, err)
	}
	grant := granted.JSON200.Blocker.RetryGrant
	wrong := *grant
	wrong.Budget.Id += "-wrong"
	changeState(self, workreg.TaskStateAwaitingTest, &wrong, http.StatusConflict)
	if r := e.readyWithReason(o1, t1, "fixed it"); r.JSON200 == nil {
		t.Fatalf("ready after a second grant: %d %s", r.StatusCode(), r.Body)
	}
	used, _ := e.wr.GetTaskWithResponse(ctx, t1)
	if b := used.JSON200.Blocker; b == nil || b.RetryGrant != nil {
		t.Fatalf("grant wasn't consumed with readiness: %+v", b)
	}
	e.startsCompiling()
	e.until(t1+"'s turn", turnOf(t1))
	changeState(o1, workreg.TaskStateAwaitingTest, nil, http.StatusForbidden)
	if r := e.abort(human, true); r.JSON200 == nil {
		t.Fatalf("requeue the interrupted retry: %d %s", r.StatusCode(), r.Body)
	}
	e.until("the requeued task to wait for run", func(st api.Status) bool {
		return roundIn(api.WaitingRun)(st) && e.state(t1) == workreg.TaskStateAwaitingTest
	})
	if r, _ := e.client.WithdrawReadyWithResponse(ctx, t1, &api.WithdrawReadyParams{XCfasParticipant: o1}); r.StatusCode() != http.StatusNoContent {
		t.Fatalf("withdraw: %d %s", r.StatusCode(), r.Body)
	}
	for _, used := range []*workreg.RetryGrant{nil, grant} {
		changeState(self, workreg.TaskStateAwaitingTest, used, http.StatusConflict)
	}
	if r := e.readyWithReason(o1, t1, "fixed it"); r.StatusCode() != http.StatusConflict {
		t.Fatalf("used grant admitted another readiness: %d %s", r.StatusCode(), r.Body)
	}

}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
