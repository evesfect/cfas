package server_test

import (
	"context"
	"testing"

	"github.com/evesfect/cfas/workreg/internal/api"
)

func TestBoundParticipantNames(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		label, owner        string
		unbind              bool
		registration, claim int
	}{
		{"unique", "Joshy", false, 409, 201},
		{"unknown name", "missing", false, 409, 400},
		{"reused after unbind", "Joshy", true, 201, 201},
	} {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			first := register(t, e, api.Codex, "one", "Joshy")
			if first.JSON201 == nil {
				t.Fatalf("first registration: %s", first.Body)
			}
			if tt.unbind {
				r, err := e.client.UnbindParticipantWithResponse(context.Background(), first.JSON201.Id)
				if err != nil || r.StatusCode() != 204 {
					t.Fatalf("unbind: %v, %v", r, err)
				}
			}
			r := register(t, e, api.Claude, "two", "Joshy")
			if r.StatusCode() != tt.registration {
				t.Errorf("duplicate registration: %d, want %d", r.StatusCode(), tt.registration)
			}
			claim, err := claimPaths(e, tt.owner, 1, false, "Assets/X.cs")
			if err != nil || claim.StatusCode() != tt.claim {
				t.Fatalf("claim as %q: %v, %v", tt.owner, claim, err)
			}
			if claim.JSON201 != nil {
				want := first.JSON201.Id
				if tt.unbind {
					want = r.JSON201.Id
				}
				if claim.JSON201.Owner != want {
					t.Errorf("owner %s, want %s", claim.JSON201.Owner, want)
				}
			}
		})
	}
}
