package task

import "fmt"

// WakeReason is why `workreg wait` returns (PLAN.md §5.7).
type WakeReason string

const (
	WakeTesting  WakeReason = "testing"
	WakeFailed   WakeReason = "failed"
	WakeApproval WakeReason = "approval"
	WakeAnswered WakeReason = "answered"
	WakeDone     WakeReason = "done"
	WakeReleased WakeReason = "released"
)

// WakeResult is what a returning wait tells the agent.
type WakeResult struct {
	Reason WakeReason
	Next   string
}

// Wake reports whether a task in this state needs its agent, and what to do next.
// It depends only on the stored state, so a wait started late or after a restart
// still sees the reason. unblockPending means someone other than the owner unblocked
// the task and the agent has not been told yet; approvalPending means the task waits
// for the user's approval and the agent has not been told yet.
func Wake(id string, s State, rejection string, unblockPending, approvalPending bool, answer string) (WakeResult, bool) {
	switch {
	case s == Testing:
		return WakeResult{WakeTesting, fmt.Sprintf(
			"It is your turn: test your own behaviour as the task says, then run `validator done %s --passed|--failed --report \"...\"`.", id)}, true
	case s == Failed && rejection != "":
		return WakeResult{WakeFailed, rejection}, true
	case s == Failed:
		return WakeResult{WakeFailed, fmt.Sprintf("Run `validator result %s` to see what failed.", id)}, true
	case s == AwaitingApproval && approvalPending:
		return WakeResult{WakeApproval, fmt.Sprintf(
			"%s passed and waits for the user's approval. Tell the user in one short message what changed and was tested, and that they can approve or reject with what to fix; then run `workreg wait %s` again.", id, id)}, true
	case s == Done:
		return WakeResult{WakeDone, "Committed. Stop."}, true
	case s == Released:
		return WakeResult{WakeReleased, "Released. Stop."}, true
	case s == Implementing && unblockPending && answer != "":
		return WakeResult{WakeAnswered, answer}, true
	case s == Implementing && unblockPending:
		return WakeResult{WakeAnswered, "Unblocked: continue the task."}, true
	}
	return WakeResult{}, false
}
