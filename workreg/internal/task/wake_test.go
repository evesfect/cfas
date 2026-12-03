package task

import (
	"strings"
	"testing"
)

func TestWake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		state          State
		rejection      string
		unblockPending bool
		answer         string
		reason         WakeReason // "" means no wake
		next           string     // substring of next
	}{
		{"turn starts", Testing, "", false, "", WakeTesting, "validator done T1"},
		{"compile or setup failure", Failed, "", false, "", WakeFailed, "validator result T1"},
		{"rejection", Failed, "dash is too fast", false, "", WakeFailed, "dash is too fast"},
		{"answered question", Implementing, "", true, "use 0.5s", WakeAnswered, "use 0.5s"},
		{"unblocked without an answer", Implementing, "", true, "", WakeAnswered, "continue"},
		{"approved", Done, "", false, "", WakeDone, ""},
		{"released", Released, "", false, "", WakeReleased, ""},
		{"implementing", Implementing, "", false, "", "", ""},
		{"awaiting test", AwaitingTest, "", false, "", "", ""},
		{"awaiting approval", AwaitingApproval, "", false, "", "", ""},
		{"blocked", Blocked, "", false, "", "", ""},
	} {
		w, ok := Wake("T1", tc.state, tc.rejection, tc.unblockPending, tc.answer)
		if ok != (tc.reason != "") || w.Reason != tc.reason || !strings.Contains(w.Next, tc.next) {
			t.Errorf("%s: got %+v %v, want reason %q with next containing %q", tc.name, w, ok, tc.reason, tc.next)
		}
	}
}
