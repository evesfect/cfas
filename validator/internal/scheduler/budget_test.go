package scheduler

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

type requestDoer func(*http.Request) (*http.Response, error)

func (do requestDoer) Do(r *http.Request) (*http.Response, error) { return do(r) }

func TestFirstHardLimitFailureCannotBeRetriedDirectly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind string
		before     bool
		restart    bool
	}{
		{name: "compile before publication", kind: "compile", before: true},
		{name: "turn before publication", kind: "timed out turn", before: true},
		{name: "compile", kind: "compile"},
		{name: "setup", kind: "setup"},
		{name: "agent turn", kind: "agent turn"},
		{name: "timed out turn", kind: "timed out turn"},
		{name: "human ended turn", kind: "human ended turn"},
		{name: "compile after lost acknowledgement", kind: "compile", restart: true},
		{name: "turn after lost acknowledgement", kind: "timed out turn", restart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &engine.Fake{}
			var setup *api.SetupScript
			switch tc.kind {
			case "compile":
				fake.Compiles = []engine.CompileResult{{Failed: true}}
			case "setup":
				fake.SetupFailures = map[string]string{"Bad.Run": "setup failed"}
				setup = &api.SetupScript{File: "AgentScripts/1/Bad.cs", Entry: "Bad.Run"}
			}
			pause, reachedPublication, release := gate()
			unpause := sync.OnceFunc(func() { close(release) })
			client := requestDoer(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPatch || !strings.HasSuffix(req.URL.Path, "/state") {
					return http.DefaultClient.Do(req)
				}
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				defer body.Close()
				var change workreg.StateChange
				if err := json.NewDecoder(body).Decode(&change); err != nil {
					return nil, err
				}
				failure := change.State == workreg.TaskStateFailed
				if failure && tc.before {
					pause(req.Context())
				}
				resp, err := http.DefaultClient.Do(req)
				if failure && !tc.before && err == nil && resp.StatusCode == http.StatusOK {
					pause(req.Context())
					if err := req.Context().Err(); err != nil {
						resp.Body.Close()
						return nil, err
					}
				}
				return resp, err
			})
			e := newEnvWithDriver(t, fake, fake, workreg.WithHTTPClient(client))
			defer unpause()
			owner, id := e.agent(1, "combat")
			if err := e.store.Update(ctx, func(tx *store.Tx) error {
				for i := 1; i < 2*settings().MaxFailures; i++ {
					r := Round{ID: -i, State: api.Closed, Members: []Member{{Task: id, Outcome: ptr(api.MemberOutcomeCompileFailed)}}}
					if err := tx.Put(store.Rounds, r.ID, r); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			r, err := e.client.DeclareReadyWithResponse(ctx, id, &api.DeclareReadyParams{XCfasParticipant: owner},
				api.DeclareReadyJSONRequestBody{Reason: ptr("fixed it"), Setup: setup})
			if err != nil || r.JSON200 == nil {
				t.Fatalf("ready: %v %v", r, err)
			}
			e.startsCompiling()
			if tc.kind != "compile" && tc.kind != "setup" {
				e.until("turn", turnOf(id))
				switch tc.kind {
				case "agent turn":
					go e.client.EndTurnWithResponse(ctx, &api.EndTurnParams{XCfasParticipant: owner},
						api.TurnDone{Task: id, Passed: false, Report: "test failed"})
				case "human ended turn":
					go e.client.EndTurnByHumanWithResponse(ctx, &api.EndTurnByHumanParams{XCfasParticipant: human},
						api.EndTurnByHumanJSONRequestBody{Reason: ptr("test failed")})
				case "timed out turn":
					e.advance(settings().TurnMax)
				}
			}
			reached(t, reachedPublication)
			if result := e.result(id); result.Round == nil || *result.Round != 1 {
				t.Fatalf("failure result was not durable before publication: %+v", result)
			}
			if tc.before {
				verifyPendingFailure(t, e, owner, id, tc.kind == "compile", unpause)
				return
			}
			if w := e.wait(id); w == nil || w.Reason != workreg.WaitResultReasonFailed {
				t.Fatalf("first hard-limit failure did not wake the owner: %+v", w)
			}
			if tc.restart {
				verifyFailureReplay(t, e, id)
				return
			}
			for _, step := range []struct {
				state workreg.TaskState
				want  int
			}{{workreg.TaskStateImplementing, http.StatusOK}, {workreg.TaskStateAwaitingTest, http.StatusConflict}} {
				r, err := e.wr.ChangeStateWithResponse(ctx, id, &workreg.ChangeStateParams{XCfasParticipant: owner}, workreg.StateChange{State: step.state})
				if err != nil {
					t.Fatal(err)
				}
				if r.StatusCode() != step.want {
					t.Fatalf("direct transition to %s: got HTTP %d, want %d", step.state, r.StatusCode(), step.want)
				}
			}
		})
	}
}

func verifyPendingFailure(t *testing.T, e *env, owner, id string, compiling bool, unpause func()) {
	t.Helper()
	from := workreg.TaskStateTesting
	forbidden := []workreg.TaskState{workreg.TaskStateFailed, workreg.TaskStateAwaitingApproval, workreg.TaskStateAwaitingTest}
	if compiling {
		from = workreg.TaskStateAwaitingTest
		forbidden = []workreg.TaskState{workreg.TaskStateFailed, workreg.TaskStateTesting}
	}
	if got := e.state(id); got != from {
		t.Fatalf("state before publication: got %s, want %s", got, from)
	}
	plainChange := func(to workreg.TaskState, want int) {
		t.Helper()
		r, err := e.wr.ChangeStateWithResponse(ctx, id, &workreg.ChangeStateParams{XCfasParticipant: owner},
			workreg.StateChange{State: to})
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode() != want {
			t.Fatalf("plain transition to %s: got HTTP %d, want %d: %s", to, r.StatusCode(), want, r.Body)
		}
	}
	for _, to := range forbidden {
		plainChange(to, http.StatusForbidden)
	}
	if got := e.state(id); got != from {
		t.Fatalf("state after denied transitions: got %s, want %s", got, from)
	}

	unpause()
	e.until("the budget question", func(api.Status) bool { return e.state(id) == workreg.TaskStateBlocked })
	generation := 2 * settings().MaxFailures
	verifyPublishedFailure(t, e, id, generation)
	task, err := e.wr.GetTaskWithResponse(ctx, id)
	if err != nil || task.JSON200 == nil || task.JSON200.Blocker == nil || task.JSON200.Blocker.RetryBudget == nil ||
		task.JSON200.Blocker.RetryBudget.Generation != generation {
		t.Fatalf("read retry budget question: %v %v", task, err)
	}
	u, err := e.wr.UnblockWithResponse(ctx, id, &workreg.UnblockParams{XCfasParticipant: human}, workreg.UnblockJSONRequestBody{
		Answer: ptr("retry"), RetryBudget: task.JSON200.Blocker.RetryBudget,
	})
	if err != nil || u.JSON200 == nil || u.JSON200.Blocker == nil || u.JSON200.Blocker.RetryGrant == nil {
		t.Fatalf("answer retry budget question: %v %v", u, err)
	}
	plainChange(workreg.TaskStateAwaitingTest, http.StatusConflict)
	if r := e.readyWithReason(owner, id, "fixed it"); r.JSON200 == nil {
		t.Fatalf("ready with grant: %d %s", r.StatusCode(), r.Body)
	}
	task, err = e.wr.GetTaskWithResponse(ctx, id)
	if err != nil || task.JSON200 == nil || task.JSON200.State != workreg.TaskStateAwaitingTest ||
		task.JSON200.Blocker == nil || task.JSON200.Blocker.RetryGrant != nil {
		t.Fatalf("expected readiness to consume the grant: %v %v", task, err)
	}
}

func verifyFailureReplay(t *testing.T, e *env, id string) {
	t.Helper()
	budget := workreg.RetryBudget{Id: "approved-retry", Generation: 2 * settings().MaxFailures}
	b, err := e.wr.BlockWithResponse(ctx, id, &workreg.BlockParams{XCfasParticipant: self},
		workreg.BlockRequest{Question: ptr("Retry?"), RetryBudget: &budget})
	if err != nil || b.JSON200 == nil {
		t.Fatalf("issue retry question: %v %v", b, err)
	}
	u, err := e.wr.UnblockWithResponse(ctx, id, &workreg.UnblockParams{XCfasParticipant: human},
		workreg.UnblockJSONRequestBody{Answer: ptr("retry"), RetryBudget: &budget})
	if err != nil || u.JSON200 == nil || u.JSON200.Blocker.RetryGrant == nil {
		t.Fatalf("answer retry question: %v %v", u, err)
	}
	r, err := e.wr.ChangeStateWithResponse(ctx, id, &workreg.ChangeStateParams{XCfasParticipant: self},
		workreg.StateChange{State: workreg.TaskStateAwaitingTest, RetryGrant: u.JSON200.Blocker.RetryGrant})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("accept retry: %v %v", r, err)
	}
	// Stop the validator before it receives the committed state change response.
	e.restart()
	e.until("original round to close", func(st api.Status) bool { return st.Round == nil || st.Round.Id > 1 })
	if state := e.state(id); state != workreg.TaskStateAwaitingTest {
		t.Fatalf("publication replay changed the accepted retry to %s", state)
	}
	verifyPublishedFailure(t, e, id, budget.Generation)
}

func verifyPublishedFailure(t *testing.T, e *env, id string, generation int) {
	t.Helper()
	history, err := e.wr.TaskHistoryWithResponse(ctx, id)
	if err != nil || history.JSON200 == nil {
		t.Fatalf("task history: %v %v", history, err)
	}
	failures := 0
	for _, ev := range *history.JSON200 {
		if ev.Type != workreg.TaskStateChanged {
			continue
		}
		data, err := ev.Data.AsTaskStateChangedData()
		if err != nil {
			t.Fatal(err)
		}
		if data.To == workreg.TaskStateFailed {
			failures++
			if data.RetryBudgetGeneration == nil || *data.RetryBudgetGeneration != generation {
				t.Fatalf("failure was published without its retry gate: %+v", data)
			}
		}
	}
	if failures != 1 {
		t.Fatalf("published failure %d times, want 1", failures)
	}
}
