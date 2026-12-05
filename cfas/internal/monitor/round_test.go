package monitor

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoundAttentionFollowsBarrier(t *testing.T) {
	t.Parallel()
	reminder := event{Type: "round.waiting", Attention: true, Data: json.RawMessage(`{"waitingFor":["T2"]}`)}
	for _, tc := range []struct {
		name  string
		trail []event
		want  string
	}{
		{"waiting", nil, "Barrier needs attention: T2"},
		{"blockers changed", []event{{Type: "round.barrier_changed", Data: json.RawMessage(`{"waitingFor":["T3"]}`)}}, "Barrier needs attention: T3"},
		{"barrier met", []event{{Type: "round.notice"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, attention := roundResults(append([]event{reminder}, tc.trail...))
			if got := strings.Join(attention, " | "); got != tc.want {
				t.Fatalf("attention %q, want %q", got, tc.want)
			}
		})
	}
}
