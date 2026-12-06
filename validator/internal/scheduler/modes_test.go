package scheduler

import (
	"slices"
	"testing"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

// testing sets the scheduler's testing mode, as cfas.yaml's validator.testing does.
func (e *env) testing(mode api.TestingMode) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	e.sched.set.Testing = api.TestingPolicy{Mode: mode, Rule: ptr("test anything with UI")}
}

func TestReadyWithoutTurnFollowsTheTestingMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		mode   api.TestingMode
		noTurn *string
		skip   string
		status int
	}{
		{"strict: a turn", api.Strict, nil, "", 200},
		{"strict: no turn is refused", api.Strict, ptr("only a comment changed"), "", 400},
		{"balanced: no turn with a reason", api.Balanced, ptr("only a comment changed"), "", 200},
		{"balanced: no turn needs a reason", api.Balanced, ptr(" "), "", 400},
		{"custom: no turn with a reason", api.Custom, ptr("the rule allows it"), "skip it too", 200},
		{"skipping approval on ready needs no turn", api.Balanced, nil, "trivial", 400},
	} {
		e := newEnv(t, &engine.Fake{})
		e.testing(tc.mode)
		o, task := e.agent(1, "combat")
		body := api.ReadyRequest{NoTurn: tc.noTurn}
		if tc.skip != "" {
			body.SkipApproval = &tc.skip
		}
		r, err := e.client.DeclareReadyWithResponse(ctx, task, &api.DeclareReadyParams{XCfasParticipant: o}, body)
		if err != nil || r.StatusCode() != tc.status {
			t.Errorf("%s: %v %d %s", tc.name, err, r.StatusCode(), r.Body)
		}
	}
}

// §5.6: a task that declared ready without a turn compiles and runs its setup with
// the round, then passes without taking the Editor; the others take their turns.
func TestPassWithoutTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	e.testing(api.Balanced)
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	r, err := e.client.DeclareReadyWithResponse(ctx, t1, &api.DeclareReadyParams{XCfasParticipant: o1}, api.ReadyRequest{
		NoTurn: ptr("only renames a private field"), SkipApproval: ptr("nothing to review"),
		Setup: &api.SetupScript{File: "AgentScripts/1/Setup.cs", Entry: "Setup.Run"}})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("ready without a turn: %v %s", err, r.Body)
	}
	e.ready(o2, t2, nil)
	e.startsCompiling()
	e.until(t2+"'s turn", turnOf(t2))
	if s := e.state(t1); s != workreg.TaskStateAwaitingApproval {
		t.Errorf("%s is %s after setup, want awaiting-approval", t1, s)
	}
	res, err := e.client.GetResultWithResponse(ctx, t1, nil)
	if err != nil || res.JSON200 == nil || deref(res.JSON200.NoTurn) != "only renames a private field" || res.JSON200.Turn != nil || res.JSON200.TestRef == nil {
		t.Errorf("result of %s: %v %s", t1, err, res.Body)
	}
	if d := e.done(o2, t2, true); d.JSON200 == nil {
		t.Fatalf("done: %s", d.Body)
	}
	e.until("the round to close", noRound)
	if got := e.engine.Recorded(); !slices.Equal(got, []string{"compile", "setup Setup.Run", "begin", main}) {
		t.Errorf("engine: %v, want one compile, the setup and only %s's turn", got, t2)
	}
	if skip := skipApproval(e, t1); skip != "nothing to review" {
		t.Errorf("workreg got skip %q for %s", skip, t1)
	}
}

// The agent's choice on a passed turn reaches workreg, which applies the approval mode.
func TestDonePassesTheApprovalChoiceOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	o, task := e.agent(1, "combat")
	e.ready(o, task, nil)
	e.startsCompiling()
	e.until(task+"'s turn", turnOf(task))
	r, err := e.client.EndTurnWithResponse(ctx, &api.EndTurnParams{XCfasParticipant: o},
		api.TurnDone{Task: task, Passed: true, Report: "tested it", SkipApproval: ptr("copy change only")})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("done: %v %s", err, r.Body)
	}
	if skip := skipApproval(e, task); skip != "copy change only" {
		t.Errorf("workreg got skip %q", skip)
	}
}

// skipApproval is the approval skip workreg recorded when the task reached awaiting-approval.
func skipApproval(e *env, task string) string {
	e.t.Helper()
	h, err := e.wr.TaskHistoryWithResponse(ctx, task)
	if err != nil || h.JSON200 == nil {
		e.t.Fatalf("history: %v", err)
	}
	for _, ev := range *h.JSON200 {
		if d, err := ev.Data.AsTaskStateChangedData(); err == nil && ev.Type == "task.state_changed" && d.To == workreg.TaskStateAwaitingApproval {
			return deref(d.SkipApproval)
		}
	}
	return ""
}

func TestSetTesting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		by     string
		rule   string // the custom rule in cfas.yaml
		mode   api.TestingMode
		status int
	}{
		{"a human switches to balanced", "human:eve", "", api.Balanced, 200},
		{"a human switches to custom with a rule", "human:eve", "test UI", api.Custom, 200},
		{"custom without a rule is refused", "human:eve", "", api.Custom, 400},
		{"an unknown mode is refused", "human:eve", "", "lenient", 400},
		{"an agent is refused", "claude:1", "", api.Balanced, 403},
	} {
		e := newEnv(t, &engine.Fake{})
		e.sched.mu.Lock()
		e.sched.set.Testing = api.TestingPolicy{Mode: api.Strict, Rule: optional(tc.rule)}
		e.sched.mu.Unlock()
		r, err := e.client.SetTestingWithResponse(ctx, &api.SetTestingParams{XCfasParticipant: tc.by}, api.SetTestingJSONRequestBody{Mode: tc.mode})
		if err != nil || r.StatusCode() != tc.status {
			t.Errorf("%s: %v %d %s", tc.name, err, r.StatusCode(), r.Body)
			continue
		}
		want := api.Strict
		if tc.status == 200 {
			want = tc.mode
			if r.JSON200.Testing.Mode != want {
				t.Errorf("%s: status says %s", tc.name, r.JSON200.Testing.Mode)
			}
		}
		if tc.rule != "" {
			continue // the restarted scheduler reads the test settings, which have no rule
		}
		// The mode outlives a restart; cfas.yaml only gives the starting value.
		e.restart()
		st, err := e.client.GetStatusWithResponse(ctx)
		if err != nil || st.JSON200 == nil || st.JSON200.Testing.Mode != want {
			t.Errorf("%s: after restart %v %s, want %s", tc.name, err, st.Body, want)
		}
	}
}
