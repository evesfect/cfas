// Package agentview gives the CFAS views a shared interpretation of agent status.
package agentview

import (
	"fmt"

	"github.com/evesfect/cfas/cfas/internal/workreg"
)

// TaskLabel names a task by its issue ("issue #12"), or by its title when it has none.
func TaskLabel(issue *int, title *string) string {
	if issue != nil {
		return fmt.Sprintf("issue #%d", *issue)
	}
	if title != nil {
		return *title
	}
	return ""
}

// Name returns a participant's display name, falling back to its ID.
func Name(p workreg.ParticipantRecord) string {
	if p.Name != nil && *p.Name != "" {
		return *p.Name
	}
	return p.Id
}

// ActiveTasks returns the participant's active tasks, with questions and approvals first.
func ActiveTasks(p workreg.ParticipantRecord, tasks []workreg.Task) []workreg.Task {
	var active []workreg.Task
	for _, t := range tasks {
		if t.Owner == p.Id && t.State != workreg.TaskStateDone && t.State != workreg.TaskStateReleased {
			active = append(active, t)
		}
	}
	for i, t := range active {
		if t.State == workreg.TaskStateBlocked || t.State == workreg.TaskStateAwaitingApproval {
			copy(active[1:i+1], active[:i])
			active[0] = t
			break
		}
	}
	return active
}

// Status describes the participant using its activity and active tasks.
func Status(p workreg.ParticipantRecord, tasks []workreg.Task) string {
	name := Name(p)
	a := workreg.Unknown
	if p.Activity != nil {
		a = *p.Activity
	}
	if !p.Bound || a == workreg.Gone {
		return name + " has ended"
	}
	if a == workreg.NeedsInput {
		return name + " needs input"
	}
	var on string
	if active := ActiveTasks(p, tasks); len(active) > 0 {
		t := active[0]
		switch t.State {
		case workreg.TaskStateBlocked:
			if t.Blocker != nil && t.Blocker.Kind == workreg.Reason {
				return name + " is blocked on " + t.Id
			}
			return name + " asked a question"
		case workreg.TaskStateAwaitingApproval:
			return name + " awaits your approval"
		case workreg.TaskStateAwaitingTest:
			return name + " is waiting to test " + t.Id
		case workreg.TaskStateTesting:
			return name + " is testing " + t.Id
		case workreg.TaskStateFailed:
			return name + " needs to fix " + t.Id
		case workreg.TaskStateImplementing:
			if a == workreg.Working {
				return name + " is implementing " + t.Id
			}
		}
		on = " on " + t.Id
	}
	switch a {
	case workreg.Idle:
		return name + " is idle" + on
	case workreg.Working:
		return name + " is working" + on
	default:
		return name + " has unknown activity" + on
	}
}
