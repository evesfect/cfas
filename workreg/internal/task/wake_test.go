package task

import (
	"strings"
	"testing"
)

func TestWake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		state           State
		rejection       string
		unblockPending  bool
		approvalPending bool
		answer          string
		reason          WakeReason // "" means no wake
		next            string     // substring of next
	}{
		{"turn starts", Testing, "", false, false, "", WakeTesting, "validator done T1"},
		{"compile or setup failure", Failed, "", false, false, "", WakeFailed, "validator result T1"},
		{"rejection", Failed, "dash is too fast", false, false, "", WakeFailed, "dash is too fast"},
		{"answered question", Implementing, "", true, false, "use 0.5s", WakeAnswered, "use 0.5s"},
		{"unblocked without an answer", Implementing, "", true, false, "", WakeAnswered, "continue"},
		{"waits for approval, not told yet", AwaitingApproval, "", false, true, "", WakeApproval, "workreg wait T1"},
		{"waits for approval, already told", AwaitingApproval, "", false, false, "", "", ""},
		{"committed", Done, "", false, false, "", WakeDone, ""},
		{"released", Released, "", false, false, "", WakeReleased, ""},
		{"implementing", Implementing, "", false, false, "", "", ""},
		{"awaiting test", AwaitingTest, "", false, false, "", "", ""},
		{"blocked", Blocked, "", false, false, "", "", ""},
	} {
		w, ok := Wake("T1", tc.state, tc.rejection, tc.unblockPending, tc.approvalPending, tc.answer)
		if ok != (tc.reason != "") || w.Reason != tc.reason || !strings.Contains(w.Next, tc.next) {
			t.Errorf("%s: got %+v %v, want reason %q with next containing %q", tc.name, w, ok, tc.reason, tc.next)
		}
	}
}
