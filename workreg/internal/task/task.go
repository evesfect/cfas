// Package task holds the task state machine (PLAN.md §4.1) and participant IDs.
package task

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// State is a task state.
type State string

const (
	Implementing     State = "implementing"
	Blocked          State = "blocked"
	AwaitingTest     State = "awaiting-test"
	Testing          State = "testing"
	Failed           State = "failed"
	AwaitingApproval State = "awaiting-approval"
	Done             State = "done"
	Released         State = "released"
)

// States lists every task state.
var States = []State{Implementing, Blocked, AwaitingTest, Testing, Failed, AwaitingApproval, Done, Released}

var (
	ErrInvalidTransition  = errors.New("invalid transition")
	ErrCommitInfoRequired = errors.New("a commit message is required before awaiting-test")
)

var next = map[State][]State{
	Implementing:     {Blocked, AwaitingTest},
	Blocked:          {Implementing},
	AwaitingTest:     {Testing, Failed, Implementing, AwaitingApproval},
	Testing:          {Failed, AwaitingApproval, AwaitingTest},
	Failed:           {Implementing},
	AwaitingApproval: {Done, Failed},
}

// Transition reports whether a task may move from one state to another.
// Every state except done and released may move to released.
func Transition(from, to State, hasCommitInfo bool) error {
	final := from == Done || from == Released
	if !(to == Released && !final) && !slices.Contains(next[from], to) {
		return fmt.Errorf("%w: %s → %s", ErrInvalidTransition, from, to)
	}
	if to == AwaitingTest && !hasCommitInfo {
		return ErrCommitInfoRequired
	}
	return nil
}

// Active reports whether a task in this state still holds its scope.
func (s State) Active() bool { return s != Done && s != Released }

// Valid reports whether s is a known state.
func (s State) Valid() bool { return slices.Contains(States, s) }

var participantID = regexp.MustCompile(`^(human|claude|codex|agent|service):[A-Za-z0-9._-]+$`)

// ValidParticipant reports whether id is a participant ID such as human:eve, claude:1 or service:validator.
func ValidParticipant(id string) bool { return participantID.MatchString(id) }

// NeedsBinding reports whether id is an agent ID, which takes part only while
// registered and bound; humans and services need no registration (PLAN.md §3.5).
func NeedsBinding(id string) bool {
	kind, _, _ := strings.Cut(id, ":")
	return kind == "claude" || kind == "codex" || kind == "agent"
}
