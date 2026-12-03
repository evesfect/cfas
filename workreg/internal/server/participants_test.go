package server_test

import (
	"context"
	"testing"

	"github.com/evesfect/cfas/workreg/internal/api"
)

func register(t *testing.T, e env, kind api.ParticipantKind, session, name string) *api.RegisterParticipantResponse {
	t.Helper()
	b := api.RegisterParticipantJSONRequestBody{Kind: kind}
	if session != "" {
		b.Session = &session
	}
	if name != "" {
		b.Name = &name
	}
	r, err := e.client.RegisterParticipantWithResponse(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegisterParticipant(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, session, human string
		kind                 api.ParticipantKind
		status               int
		id                   string
	}{
		{name: "a new claude session gets the next number", kind: api.Claude, session: "new", status: 201, id: "claude:5"},
		{name: "a bound session keeps its ID", kind: api.Claude, session: "session-0", status: 200, id: "claude:1"},
		{name: "a codex session is matched by kind and session", kind: api.Codex, session: "session-0", status: 201, id: "codex:5"},
		{name: "a shell gets an agent ID", kind: api.Agent, status: 201, id: "agent:5"},
		{name: "a human is named", kind: api.Human, human: "eve", status: 201, id: "human:eve"},
		{name: "an agent CLI needs its session", kind: api.Claude, status: 400},
		{name: "a human needs a valid name", kind: api.Human, human: "eve smith", status: 400},
		{name: "a shell has no session", kind: api.Agent, session: "x", status: 400},
		{name: "an unknown kind is refused", kind: "service", status: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := register(t, newEnv(t), tt.kind, tt.session, tt.human)
			if r.StatusCode() != tt.status {
				t.Fatalf("status %d, want %d: %s", r.StatusCode(), tt.status, r.Body)
			}
			p := r.JSON201
			if p == nil {
				p = r.JSON200
			}
			if tt.id != "" && (p == nil || string(p.Id) != tt.id || !p.Bound) {
				t.Errorf("got %+v, want bound %s", p, tt.id)
			}
		})
	}
}

func TestUnregisteredAgentsAreRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tests := []struct {
		as     string
		status int
	}{
		{"claude:1", 201},
		{"agent:9", 403},
		{"codex:9", 403},
		{"human:anyone", 201},
	}
	for i, tt := range tests {
		r, err := claimPaths(e, tt.as, i+1, false, "Assets/F"+tt.as[:1]+".cs")
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode() != tt.status {
			t.Errorf("%s: status %d, want %d: %s", tt.as, r.StatusCode(), tt.status, r.Body)
		}
		if tt.status == 403 && (r.JSON403 == nil || r.JSON403.Error.Code != api.ErrorErrorCodeNotRegistered) {
			t.Errorf("%s: %s, want not_registered", tt.as, r.Body)
		}
	}
}

func TestUnbind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")

	unbind := func(id string) int {
		t.Helper()
		r, err := e.client.UnbindParticipantWithResponse(ctx, api.ParticipantId(id))
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode()
	}
	if got := unbind("claude:1"); got != 409 {
		t.Errorf("unbind with an active task: %d, want 409", got)
	}
	if got := unbind("claude:7"); got != 404 {
		t.Errorf("unbind an unknown ID: %d, want 404", got)
	}
	if got := unbind("claude:2"); got != 204 {
		t.Fatalf("unbind: %d, want 204", got)
	}
	if r, _ := e.client.ResolveParticipantWithResponse(ctx, &api.ResolveParticipantParams{AgentSession: "claude/session-1"}); r.StatusCode() != 404 {
		t.Errorf("resolve after unbind: %d, want 404", r.StatusCode())
	}
	if r, _ := claimPaths(e, "claude:2", 2, false, "Assets/X.cs"); r.StatusCode() != 403 {
		t.Errorf("claim after unbind: %d, want 403", r.StatusCode())
	}
	// The same session registers again under a new ID, never claude:2.
	if r := register(t, e, api.Claude, "session-1", ""); r.JSON201 == nil || r.JSON201.Id != "claude:5" {
		t.Errorf("re-register: %s", r.Body)
	}

	list, err := e.client.ListParticipantsWithResponse(ctx)
	if err != nil || list.JSON200 == nil {
		t.Fatal(err)
	}
	bound := map[string]bool{}
	for _, p := range *list.JSON200 {
		bound[string(p.Id)] = p.Bound
	}
	if bound["claude:2"] || !bound["claude:1"] || !bound["claude:5"] {
		t.Errorf("bindings %v", bound)
	}
}
