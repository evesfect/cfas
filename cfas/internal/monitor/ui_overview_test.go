package monitor

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func TestMonitorSectionTitleColors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, view, title, color string
		snapshot                 Snapshot
	}{
		{"overview agents", "overview", "AGENTS", "6", Snapshot{}},
		{"overview round", "overview", "ROUND", "6", Snapshot{}},
		{"overview clear", "overview", "NEEDS YOU", "6", Snapshot{}},
		{"overview agent waiting", "overview", "NEEDS YOU", "9", Snapshot{Agents: []Agent{{Name: "Iris", Reasons: []string{"Awaiting a decision"}}}}},
		{"attention detail clear", "attention", "NEEDS YOU", "6", Snapshot{}},
		{"attention detail blocked", "attention", "NEEDS YOU", "9", Snapshot{Attention: []string{"Editor needs input"}}},
		{"agents detail", "agents", "AGENTS", "6", Snapshot{}},
		{"round detail", "round", "ROUND", "6", Snapshot{}},
		{"holds detail", "holds", "HOLDS", "6", Snapshot{}},
		{"timeline", "timeline", "TIMELINE", "6", Snapshot{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor(tc.view, nil)
			m.w, m.h, m.snapshot = 110, 24, tc.snapshot
			if got, want := m.View().Content, m.paint(tc.title, tc.color, true); !strings.Contains(got, want) {
				t.Errorf("missing title %q with foreground %s", tc.title, tc.color)
			}
		})
	}
}

func TestOverviewActivityAndTask(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, label, want  string
		start, end, cutoff time.Time
	}{
		{name: "work", label: "work", start: now, want: "work"},
		{name: "wait", label: "wait", start: now, want: "wait"},
		{name: "approval", label: "approval", start: now, want: "approval"},
		{name: "question", label: "question", start: now, want: "question"},
		{name: "testing", label: "testing", start: now, want: "testing"},
		{name: "no span", want: "—"},
		{name: "finished", label: "approval", start: now.Add(-time.Minute), end: now, want: "—"},
		{name: "stale", label: "work", start: now.Add(-time.Minute), cutoff: now, want: "—"},
		{name: "future", label: "wait", start: now.Add(time.Second), want: "—"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name, title, issue := "Nova", "Repair pickup scene", 12
			m := newMonitor("overview", nil)
			m.snapshot = Snapshot{Now: now, Agents: registryAgents([]workreg.ParticipantRecord{
				{Id: "claude:1", Name: &name, Kind: workreg.Claude, Bound: true},
			}, []workreg.Task{
				{Id: "T-142", Owner: "claude:1", State: workreg.TaskStateImplementing, Title: &title, Issue: &issue},
			})}
			if tc.label != "" {
				m.snapshot.Timeline = []Lane{{Name: name, Kind: "claude", Spans: []Span{{Label: tc.label, Start: tc.start, End: tc.end, ObservedUntil: tc.cutoff}}}}
			}
			frame := ansi.Strip(strings.Join(m.overview(110, 20), "\n"))
			if !strings.Contains(frame, tc.want+strings.Repeat(" ", 10-len([]rune(tc.want)))+"T-142 Repair pickup scene") || strings.Contains(frame, "implementing") {
				t.Errorf("wanted observed activity %q followed by task ID and title:\n%s", tc.want, frame)
			}
		})
	}
}

func TestOverviewLayoutKeepsPriorityAndReusesTimeline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                  string
		w, h                  int
		wide, round, timeline bool
	}{
		{"wide with room", 110, 20, true, true, true},
		{"narrow with room", 44, 20, false, true, true},
		{"one lane fits", 44, 10, false, true, true},
		{"wide but short", 110, 2, true, false, false},
		{"narrow and short", 44, 4, false, false, false},
		{"too narrow to draw lanes", 21, 20, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", nil)
			m.snapshot = Snapshot{
				Now:      now,
				Agents:   []Agent{{Name: "Nova", Reasons: []string{"Question: T-142"}}},
				Round:    []string{"Barrier waiting"},
				Timeline: []Lane{{Name: "Nova", Spans: []Span{{Start: now.Add(-time.Minute), Label: "question", Kind: "wait"}}}},
			}
			rows := m.overview(tc.w, tc.h)
			frame := ansi.Strip(strings.Join(rows, "\n"))
			assertMonitorFits(t, frame, tc.w, tc.h)
			if !strings.Contains(frame, "AGENTS") || !strings.Contains(frame, "NEEDS YOU") || !strings.Contains(frame, "Question: T-142") {
				t.Fatalf("priority content lost:\n%s", frame)
			}
			if strings.Contains(ansi.Strip(rows[0]), "NEEDS YOU") != tc.wide || strings.Contains(frame, "ROUND") != tc.round {
				t.Errorf("unexpected layout:\n%s", frame)
			}
			if strings.Contains(frame, "TIMELINE") != tc.timeline {
				t.Fatalf("unexpected timeline visibility:\n%s", frame)
			}
			if tc.timeline {
				heading := slices.IndexFunc(rows, func(row string) bool { return strings.HasPrefix(ansi.Strip(row), "TIMELINE") })
				if heading < 1 || strings.Count(frame, "TIMELINE") != 1 || ansi.Strip(rows[heading-1]) != strings.Repeat("─", tc.w) {
					t.Fatalf("wanted one heading directly after a full-width separator:\n%s", frame)
				}
				if !slices.Equal(rows[heading:], m.timelineRows(tc.w, tc.h-heading, "TIMELINE")) {
					t.Errorf("inline timeline differs from the original renderer:\n%s", frame)
				}
			}
		})
	}
}

func TestOverviewCompactsRoundToMakeRoomForTimeline(t *testing.T) {
	t.Parallel()
	for _, w := range []int{44, 110} {
		m := newMonitor("overview", nil)
		now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
		m.snapshot = Snapshot{
			Now:      now,
			Agents:   []Agent{{Name: "Nova", Reasons: []string{"Question: T-142"}}},
			Round:    append([]string{"Barrier waiting"}, slices.Repeat([]string{"Optional round details"}, 20)...),
			Timeline: []Lane{{Name: "Nova", Spans: []Span{{Start: now.Add(-time.Minute), Label: "question", Kind: "wait"}}}},
		}
		frame := ansi.Strip(strings.Join(m.overview(w, 10), "\n"))
		for _, want := range []string{"Question: T-142", "Barrier waiting", "TIMELINE"} {
			if !strings.Contains(frame, want) {
				t.Errorf("width %d: missing %q in:\n%s", w, want, frame)
			}
		}
	}
}
