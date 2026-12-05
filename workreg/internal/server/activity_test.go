package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/evesfect/cfas/workreg/internal/api"
)

func TestParticipantVisibility(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind          api.ParticipantKind
		session, name string
		status        int
	}{
		{api.Codex, "new", "Joshy", 201}, {api.Agent, "", "Shell", 201}, {api.Human, "", "eve", 201}, {api.Agent, "", "bad\nname", 400},
	} {
		t.Run(string(tt.kind)+tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			r := register(t, e, tt.kind, tt.session, tt.name)
			if r.StatusCode() != tt.status {
				t.Fatalf("status %d, want %d: %s", r.StatusCode(), tt.status, r.Body)
			}
			if tt.status != 201 {
				return
			}
			if p := r.JSON201; p == nil || p.Name == nil || *p.Name != tt.name {
				t.Fatalf("got %s, want name %q", r.Body, tt.name)
			}
		})
	}
}

func TestParticipantActivity(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, actor, target, activity string
		status                        int
	}{
		{"working", "claude:1", "claude:1", "working", 204},
		{"idle", "claude:1", "claude:1", "idle", 204},
		{"prompt", "claude:1", "claude:1", "needs-input", 204},
		{"ended", "claude:1", "claude:1", "gone", 204},
		{"unknown", "claude:1", "claude:1", "unknown", 204},
		{"invalid", "claude:1", "claude:1", "gone-ish", 400},
		{"missing activity", "claude:1", "claude:1", "", 400},
		{"other participant", "claude:2", "claude:1", "idle", 403},
		{"missing actor", "", "claude:1", "idle", 400},
		{"unbound", "claude:9", "claude:9", "idle", 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			for range 2 {
				req, err := http.NewRequest(http.MethodPost, e.url+"/participants/"+tt.target+"/activity", strings.NewReader(`{"activity":"`+tt.activity+`"}`))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				if tt.actor != "" {
					req.Header.Set("X-Cfas-Participant", tt.actor)
				}
				r, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				if r.StatusCode != tt.status {
					t.Fatalf("got %d, want %d", r.StatusCode, tt.status)
				}
			}
			if tt.status != 204 {
				return
			}
			r, err := e.client.ResolveParticipantWithResponse(context.Background(), &api.ResolveParticipantParams{AgentSession: "claude/session-0"})
			if err != nil {
				t.Fatal(err)
			}
			var p struct{ Activity string }
			if err := json.Unmarshal(r.Body, &p); err != nil || p.Activity != tt.activity {
				t.Fatalf("activity: %s (%v)", r.Body, err)
			}
		})
	}
}
