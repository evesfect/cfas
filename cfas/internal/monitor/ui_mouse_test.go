package monitor

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestMonitorClick(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, view, label, want string
		w, h                    int
		picker                  bool
		button                  tea.MouseButton
	}{
		{"timeline", "overview", "Timeline", "timeline", 80, 18, false, tea.MouseLeft},
		{"overview after resize", "timeline", "OVR", "overview", 15, 8, false, tea.MouseLeft},
		{"bottom bar", "overview", "/ commands", "picker", 80, 18, false, tea.MouseLeft},
		{"choose picker command", "overview", "/agents", "agents", 80, 18, true, tea.MouseLeft},
		{"choose compact picker command", "overview", "/agents", "agents", 8, 1, true, tea.MouseLeft},
		{"right button ignored", "overview", "Timeline", "overview", 80, 18, false, tea.MouseRight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor(tc.view, false, nil)
			m.w, m.h, m.picker = tc.w, tc.h, tc.picker
			v := m.View()
			if v.MouseMode != tea.MouseModeCellMotion || v.OnMouse == nil {
				t.Fatal("mouse is not enabled")
			}
			for y, line := range strings.Split(ansi.Strip(v.Content), "\n") {
				if i := strings.Index(line, tc.label); i >= 0 {
					cmd := v.OnMouse(tea.MouseClickMsg{X: ansi.StringWidth(line[:i]), Y: y, Button: tc.button})
					if cmd != nil {
						m = sendMonitor(m, cmd())
					}
					got := m.mainView
					if m.subview != "" {
						got = m.subview
					}
					if m.picker {
						got = "picker"
					}
					if got != tc.want {
						t.Fatalf("click led to %s, want %s", got, tc.want)
					}
					return
				}
			}
			t.Fatalf("missing %q in %s", tc.label, v.Content)
		})
	}
}

func TestMonitorUsesTerminalBackground(t *testing.T) {
	t.Parallel()
	for _, view := range []string{"overview", "timeline", "help"} {
		t.Run(view, func(t *testing.T) {
			t.Parallel()
			m := newMonitor(view, false, nil)
			now := time.Now()
			m.snapshot = Snapshot{Now: now, Timeline: []Lane{{Name: "Round", Spans: []Span{{Start: now.Add(-time.Minute), Label: "Compile", Kind: "build"}}}}}
			for _, picker := range []bool{false, true} {
				m.picker = picker
				v := m.View()
				if v.BackgroundColor != nil || v.ForegroundColor != nil || strings.Contains(v.Content, ";48;") || strings.Contains(v.Content, "\x1b[48;") {
					t.Fatal("TUI paints the terminal background")
				}
			}
		})
	}
}
