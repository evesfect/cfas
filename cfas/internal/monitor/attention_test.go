package monitor

import (
	"strings"
	"testing"

	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func TestOverviewShowsReasonForTheAffectedTask(t *testing.T) {
	t.Parallel()
	name := "Very-long-agent-display-name-that-can-crowd-out-the-reason"
	for _, row := range []struct {
		name  string
		width int
	}{
		{"stacked", 44},
		{"wide", 110},
	} {
		t.Run(row.name, func(t *testing.T) {
			agents := registryAgents([]workreg.ParticipantRecord{{Id: "claude:1", Name: &name, Bound: true}}, []workreg.Task{
				{Id: "T1", Owner: "claude:1", State: workreg.TaskStateImplementing},
				{Id: "T2", Owner: "claude:1", State: workreg.TaskStateImplementing, Stale: true},
			})
			m := newMonitor("overview", true, nil)
			m.w, m.snapshot = row.width, Snapshot{Agents: agents}
			x := m.View().Content
			if !strings.Contains(x, "Stale claim: T2") {
				t.Fatalf("attention reason missing from overview:\n%s", x)
			}
		})
	}
}

func TestEditorHealthLabelIsLastChecked(t *testing.T) {
	t.Parallel()
	m := newMonitor("overview", true, nil)
	m.snapshot = Snapshot{Workreg: "up", Validator: "up", Engine: "up"}
	if got := m.services(110); !strings.Contains(got, "Editor last checked: up") {
		t.Fatalf("service status = %q", got)
	}
}
