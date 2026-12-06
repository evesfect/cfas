package agentview

import (
	"testing"

	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func TestStatus(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		label    string
		bound    bool
		activity workreg.ParticipantActivity
		state    workreg.TaskState
		want     string
	}{
		{"working", true, workreg.Working, workreg.TaskStateImplementing, "Joshy is implementing T3"},
		{"stopped", true, workreg.Idle, workreg.TaskStateImplementing, "Joshy is idle on T3"},
		{"unknown", true, "", workreg.TaskStateImplementing, "Joshy has unknown activity on T3"},
		{"prompt", true, workreg.NeedsInput, workreg.TaskStateImplementing, "Joshy needs input"},
		{"ended", true, workreg.Gone, workreg.TaskStateImplementing, "Joshy has ended"},
		{"unregistered", false, workreg.Working, workreg.TaskStateImplementing, "Joshy has ended"},
		{"blocker", true, workreg.Idle, workreg.TaskStateBlocked, "Joshy asked a question"},
		{"approval", true, workreg.Idle, workreg.TaskStateAwaitingApproval, "Joshy awaits your approval"},
		{"test wait", true, workreg.Idle, workreg.TaskStateAwaitingTest, "Joshy is waiting to test T3"},
		{"testing", true, workreg.Working, workreg.TaskStateTesting, "Joshy is testing T3"},
		{"failure", true, workreg.Idle, workreg.TaskStateFailed, "Joshy needs to fix T3"},
		{"no active task", true, workreg.Idle, workreg.TaskStateDone, "Joshy is idle"},
	} {
		t.Run(tt.label, func(t *testing.T) {
			t.Parallel()
			name := "Joshy"
			p := workreg.ParticipantRecord{Id: "claude:1", Name: &name, Bound: tt.bound}
			if tt.activity != "" {
				p.Activity = &tt.activity
			}
			tasks := []workreg.Task{{Id: "T2", Owner: "claude:2", State: workreg.TaskStateBlocked}, {Id: "T3", Owner: p.Id, State: tt.state}}
			if got := Status(p, tasks); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			p.Name = nil
			if got := Name(p); got != p.Id {
				t.Errorf("fallback %q, want %q", got, p.Id)
			}
		})
	}
}

func TestTaskLabel(t *testing.T) {
	t.Parallel()
	issue, title := 12, "jump buffer"
	for _, tt := range []struct {
		issue *int
		title *string
		want  string
	}{
		{&issue, nil, "issue #12"},
		{&issue, &title, "issue #12"},
		{nil, &title, "jump buffer"},
		{nil, nil, ""},
	} {
		if got := TaskLabel(tt.issue, tt.title); got != tt.want {
			t.Errorf("TaskLabel(%v, %v) = %q, want %q", tt.issue, tt.title, got, tt.want)
		}
	}
}
