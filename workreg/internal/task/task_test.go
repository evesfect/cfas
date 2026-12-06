package task

import (
	"errors"
	"testing"
)

func TestTransitions(t *testing.T) {
	t.Parallel()
	allowed := map[[2]State]bool{
		{Implementing, Blocked}:          true,
		{Blocked, Implementing}:          true,
		{Implementing, AwaitingTest}:     true,
		{AwaitingTest, Testing}:          true,
		{AwaitingTest, Failed}:           true,
		{AwaitingTest, Implementing}:     true,
		{AwaitingTest, AwaitingApproval}: true,
		{Testing, AwaitingTest}:          true,
		{Testing, Failed}:                true,
		{Testing, AwaitingApproval}:      true,
		{Failed, Implementing}:           true,
		{AwaitingApproval, Done}:         true,
		{AwaitingApproval, Failed}:       true,
		{Implementing, Released}:         true,
		{Blocked, Released}:              true,
		{AwaitingTest, Released}:         true,
		{Testing, Released}:              true,
		{Failed, Released}:               true,
		{AwaitingApproval, Released}:     true,
	}
	for _, from := range States {
		for _, to := range States {
			err := Transition(from, to, true)
			if want := allowed[[2]State{from, to}]; want != (err == nil) {
				t.Errorf("%s → %s: got err %v, want allowed=%v", from, to, err, want)
			}
			if err != nil && !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("%s → %s: got %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
}

func TestAwaitingTestRequiresCommitInfo(t *testing.T) {
	t.Parallel()
	if err := Transition(Implementing, AwaitingTest, false); !errors.Is(err, ErrCommitInfoRequired) {
		t.Fatalf("got %v, want ErrCommitInfoRequired", err)
	}
}

func TestValidParticipant(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"human:eve":         true,
		"claude:1":          true,
		"codex:a.b-c":       true,
		"service:validator": true,
		"agent:2":           true,
		"service:":          false,
		"":                  false,
		"bot:1":             false,
		"claude:":           false,
		"claude:a b":        false,
	} {
		if got := ValidParticipant(id); got != want {
			t.Errorf("ValidParticipant(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestNeedsBinding(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"claude:1":          true,
		"codex:2":           true,
		"agent:3":           true,
		"human:eve":         false,
		"service:validator": false,
	} {
		if got := NeedsBinding(id); got != want {
			t.Errorf("NeedsBinding(%q) = %v, want %v", id, got, want)
		}
	}
}
