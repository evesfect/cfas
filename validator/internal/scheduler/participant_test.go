package scheduler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

func TestTurnCheckDistinguishesLookupFailureFromRefusal(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(backend.Close)
	wr, err := workreg.NewClientWithResponses(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{wr: wr, engine: &engine.Fake{Classes: map[string]engine.Class{"play": engine.Driving, "recompile": engine.Forbidden}},
		round: &Round{State: api.Turns, Turn: &Turn{Task: "T1"}, Members: []Member{{Task: "T1", Owner: "claude:1"}}}}
	for _, row := range []struct {
		who, command    string
		allowed, failed bool
	}{
		{"Alice", "play", false, true},
		{"Alice", "status", true, false},
		{"Alice", "recompile", false, false},
		{"claude:1", "play", true, false},
	} {
		out, err := s.CheckTurn(t.Context(), api.CheckTurnRequestObject{Params: api.CheckTurnParams{Participant: row.who, Command: row.command}})
		if row.failed {
			if err == nil || !strings.Contains(err.Error(), "503") {
				t.Errorf("%s as %s: %v, want workreg failure", row.command, row.who, err)
			}
			continue
		}
		if got, ok := out.(api.CheckTurn200JSONResponse); err != nil || !ok || got.Allowed != row.allowed {
			t.Errorf("%s as %s: %v, %v; want allowed = %t", row.command, row.who, out, err, row.allowed)
		}
	}
}

func TestValidatorAcceptsBoundDisplayNames(t *testing.T) {
	t.Parallel()
	for _, identity := range []string{"ID", "name"} {
		t.Run(identity, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, &engine.Fake{Classes: map[string]engine.Class{"play": engine.Driving, "recompile": engine.Forbidden}})
			owner, task := e.agent(1, "combat")
			other, second := e.agent(2, "ui")
			gone, err := e.wr.RegisterParticipantWithResponse(ctx, workreg.Registration{Kind: workreg.Agent, Name: ptr("Gone")})
			if err != nil || gone.JSON201 == nil {
				t.Fatalf("register Gone: %v", err)
			}
			u, err := e.wr.UnbindParticipantWithResponse(ctx, gone.JSON201.Id)
			if err != nil || u.StatusCode() != http.StatusNoContent {
				t.Fatalf("unbind Gone: %v", err)
			}
			if identity == "name" {
				owner, other = "Agent-1", "Agent-2"
			}
			withdraw := func(who string) int {
				t.Helper()
				r, err := e.client.WithdrawReadyWithResponse(ctx, task, &api.WithdrawReadyParams{XCfasParticipant: who})
				if err != nil {
					t.Fatal(err)
				}
				return r.StatusCode()
			}
			for _, who := range []string{other, "Gone", "Unknown"} {
				if got := e.ready(who, task, nil).StatusCode(); got != http.StatusConflict {
					t.Errorf("ready as %s = %d, want refusal", who, got)
				}
			}
			if r := e.ready(owner, task, nil); r.JSON200 == nil {
				t.Fatalf("ready as %s: %s", owner, r.Body)
			}
			for _, who := range []string{other, "Gone", "Unknown"} {
				if got := withdraw(who); got != http.StatusConflict {
					t.Errorf("withdraw as %s = %d, want refusal", who, got)
				}
			}
			if got := withdraw(owner); got != http.StatusNoContent {
				t.Fatalf("withdraw as %s = %d", owner, got)
			}
			e.ready(owner, task, nil)
			e.ready(other, second, nil)
			e.startsCompiling()
			e.until("first turn", turnOf(task))
			for _, row := range []struct {
				who, command string
				allow        bool
			}{
				{owner, "play", true}, {other, "play", false}, {"Unknown", "play", false}, {"Gone", "play", false},
				{"Unknown", "status", true}, {"Unknown", "recompile", false},
			} {
				r, err := e.client.CheckTurnWithResponse(ctx, &api.CheckTurnParams{Participant: row.who, Command: row.command})
				if err != nil || r.JSON200 == nil || r.JSON200.Allowed != row.allow {
					t.Errorf("check %s as %s: %v %v, want allowed = %t", row.command, row.who, r, err, row.allow)
				}
			}
			for _, who := range []string{other, "Gone", "Unknown"} {
				if got := e.done(who, task, true).StatusCode(); got != http.StatusConflict {
					t.Errorf("done as %s = %d, want refusal", who, got)
				}
			}
			if r := e.done(owner, task, true); r.JSON200 == nil {
				t.Errorf("done as %s: %s", owner, r.Body)
			}
		})
	}
}
