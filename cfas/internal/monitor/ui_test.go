package monitor

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestMonitorOverview(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		w, h     int
		contains []string
	}{
		{"wide", 110, 24, []string{"AGENTS", "Nova", "claude", "NEEDS YOU", "Awaiting approval", "ROUND", "Barrier waiting", "2 need you", "Priority: agents", "○ Validator"}},
		{"stacked", 44, 20, []string{"AGENTS", "NEEDS YOU", "ROUND", "2 need you", "○ Validator"}},
		{"short", 32, 3, []string{"AGENTS", "2 need you", "○ Validator"}},
		{"tiny", 1, 1, []string{"A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", true, nil)
			m = sendMonitor(m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = sendMonitor(m, snapshotMsg(Snapshot{
				Project: "Demo", Workreg: "up", Validator: "stale", Engine: "up", Priority: "agents",
				Agents: []Agent{{Name: "Nova", Kind: "claude", Task: "T14", Status: "In Editor"}, {Name: "Pixel", Kind: "codex", Reasons: []string{"Awaiting approval"}}, {Name: "星", Reasons: []string{"Question"}}},
				Round:  []string{"Barrier waiting"},
			}))
			frame := m.View().Content
			assertMonitorFits(t, frame, tc.w, tc.h)
			for _, s := range tc.contains {
				if !strings.Contains(frame, s) {
					t.Errorf("missing %q in:\n%s", s, frame)
				}
			}
			a, b, r := strings.Index(frame, "AGENTS"), strings.Index(frame, "NEEDS YOU"), strings.Index(frame, "ROUND")
			if (b >= 0 && (a < 0 || a >= b)) || (r >= 0 && (b < 0 || b >= r)) {
				t.Error("overview priority must be AGENTS, NEEDS YOU, ROUND")
			}
			if ansi.Strip(frame) != frame {
				t.Error("noColor emitted ANSI styling")
			}
		})
	}
}

func TestMonitorSanitizesSnapshotText(t *testing.T) {
	t.Parallel()
	m := newMonitor("agents", true, nil)
	m = sendMonitor(m, snapshotMsg(Snapshot{Agents: []Agent{{Name: "Pi\x1b[2Jxel\n\u009b\u202e", Detail: "safe\x07line"}}}))
	frame := m.View().Content
	for _, forbidden := range []string{"\x1b", "\u009b", "\u202e", "\x07"} {
		if strings.Contains(frame, forbidden) {
			t.Errorf("frame contains control %q", forbidden)
		}
	}
	if !strings.Contains(frame, "safe line") {
		t.Errorf("agent detail not rendered safely:\n%s", frame)
	}
}

func TestMonitorAttentionPersistsAcrossViews(t *testing.T) {
	t.Parallel()
	m := sendMonitor(newMonitor("overview", true, nil), snapshotMsg(Snapshot{
		Agents:    []Agent{{Name: "Pixel", Reasons: []string{"Question"}}},
		Attention: []string{"Round waiting for user", "Editor dialog open"},
	}))
	for _, key := range []string{"tab", "/", "a", "t", "enter"} {
		m = sendMonitor(m, monitorKey(key))
		if !strings.Contains(m.View().Content, "3 need you") {
			t.Fatalf("attention disappeared after %s:\n%s", key, m.View().Content)
		}
	}
	for _, want := range []string{"Pixel", "Round waiting for user", "Editor dialog open"} {
		if !strings.Contains(m.View().Content, want) {
			t.Errorf("missing %q:\n%s", want, m.View().Content)
		}
	}
}

func TestMonitorServiceStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, status, dot, color string }{
		{"startup", "connecting", "○", "31"},
		{"healthy", "up", "●", "32"},
		{"offline", "down", "○", "31"},
		{"stale", "stale", "○", "31"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", false, nil)
			m = sendMonitor(m, snapshotMsg(Snapshot{Workreg: "up", Validator: "down", Engine: tc.status}))
			for _, w := range []int{110, 30, 20, 11} {
				m = sendMonitor(m, tea.WindowSizeMsg{Width: w, Height: 16})
				frame := m.View().Content
				assertMonitorFits(t, frame, w, 16)
				for _, want := range []string{"\x1b[32m●\x1b[m Workreg", "\x1b[31m●\x1b[m Validator", "\x1b[" + tc.color + "m●\x1b[m Editor"} {
					if !strings.Contains(frame, want) {
						t.Errorf("missing %q at width %d:\n%s", want, w, frame)
					}
				}
				m.noColor = true
				plain := m.View().Content
				m.noColor = false
				if !strings.Contains(plain, tc.dot+" Editor") || strings.Contains(plain, "Editor ") || strings.Contains(plain, "last checked") {
					t.Errorf("unexpected Editor label at width %d:\n%s", w, plain)
				}
			}
		})
	}
}

func TestMonitorServiceHealthInShortWindows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		w, h int
		want []string
	}{
		{"two labels rows and footer", 20, 3, []string{"● Workreg", "○ Validator", "● Editor", "0 need you"}},
		{"three labels rows and footer", 11, 4, []string{"● Workreg", "○ Validator", "● Editor", "0! /"}},
		{"three labels rows and agent panel", 11, 5, []string{"● Workreg", "○ Validator", "● Editor", "AGENTS", "0! /"}},
		{"not enough rows for labels", 11, 3, []string{"● ○ ●", "AGENTS", "0! /"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", true, nil)
			m = sendMonitor(m, snapshotMsg(Snapshot{Workreg: "up", Validator: "down", Engine: "up"}))
			m = sendMonitor(m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			frame := m.View().Content
			assertMonitorFits(t, frame, tc.w, tc.h)
			for _, want := range tc.want {
				if !strings.Contains(frame, want) {
					t.Errorf("missing %q:\n%s", want, frame)
				}
			}
		})
	}
}

func TestMonitorClosedFeedRetainsSnapshot(t *testing.T) {
	t.Parallel()
	updates := make(chan Snapshot, 1)
	updates <- Snapshot{Agents: []Agent{{Name: "Nova", Reasons: []string{"Needs input"}}}}
	close(updates)
	m := newMonitor("overview", true, updates)
	next, command := m.Update(m.waitForSnapshot()())
	m = sendMonitor(next.(monitorModel), command())
	for _, want := range []string{"○ Workreg", "○ Validator", "○ Editor", "Nova", "1 need you"} {
		if !strings.Contains(m.View().Content, want) {
			t.Errorf("missing %q:\n%s", want, m.View().Content)
		}
	}
}

func TestMonitorRunReceivesSnapshotsAndQuits(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	in, keys := io.Pipe()
	defer in.Close()
	defer keys.Close()
	updates := make(chan Snapshot, 1)
	out := &monitorTestOutput{initial: make(chan struct{}), seen: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, in, out, "overview", true, updates, nil) }()
	select {
	case <-out.initial:
	case err := <-done:
		t.Fatalf("monitor exited before rendering: %v", err)
	case <-ctx.Done():
		t.Fatal("monitor did not render initial frame")
	}
	// Use a name that the renderer must emit in full when replacing the placeholder.
	updates <- Snapshot{Agents: []Agent{{Name: "Pixel", Status: "In Editor", Reasons: []string{"Needs input"}}}}
	select {
	case <-out.seen:
	case err := <-done:
		t.Fatalf("monitor exited before rendering a snapshot: %v", err)
	case <-ctx.Done():
		t.Fatal("monitor did not render supplied snapshot")
	}
	if _, err := io.WriteString(keys, "/quit\r"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("quit returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("monitor did not process /quit")
	}
}

type monitorTestOutput struct {
	initialOnce, once sync.Once
	initial, seen     chan struct{}
}

func (w *monitorTestOutput) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "No agents reported") {
		w.initialOnce.Do(func() { close(w.initial) })
	}
	if strings.Contains(string(p), "Pixel") {
		w.once.Do(func() { close(w.seen) })
	}
	return len(p), nil
}

func TestMonitorNavigation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, start string
		keys        []string
		want        string
	}{
		{"tab advances", "overview", []string{"tab"}, "SCHEDULER TIMELINE"},
		{"tab wraps", "overview", []string{"tab", "tab"}, "AGENTS"},
		{"tab leaves drill down", "timeline", []string{"/", "a", "g", "enter", "tab"}, "AGENTS"},
		{"escape dismisses picker", "timeline", []string{"/", "esc"}, "SCHEDULER TIMELINE"},
		{"no matches", "overview", []string{"/", "z", "enter"}, "No matching commands"},
		{"picker selection", "overview", []string{"/", "down", "enter"}, "Barrier check"},
		{"backspace refilters", "overview", []string{"/", "e", "e", "backspace", "enter"}, "Permission requested"},
		{"agents", "overview", []string{"/", "a", "g", "enter"}, "Agent said hello"},
		{"round", "overview", []string{"/", "r", "o", "enter"}, "Barrier check"},
		{"attention", "overview", []string{"/", "a", "t", "enter"}, "Agent said hello"},
		{"holds", "overview", []string{"/", "h", "o", "enter"}, "Scene hold"},
		{"audit", "overview", []string{"/", "a", "u", "enter"}, "Foreign change"},
		{"events", "overview", []string{"/", "e", "v", "enter"}, "Permission requested"},
		{"help", "overview", []string{"/", "h", "e", "enter"}, "Engine controls"},
		{"timeline shortcut", "overview", []string{"/", "t", "i", "enter"}, "SCHEDULER TIMELINE"},
		{"overview shortcut", "timeline", []string{"/", "o", "v", "enter"}, "AGENTS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := sendMonitor(newMonitor(tc.start, true, nil), snapshotMsg(Snapshot{
				Agents: []Agent{{Name: "Pixel", Status: "Question", Detail: "Agent said hello", Reasons: []string{"Question"}}},
				Round:  []string{"Barrier check"}, Holds: []Hold{{Detail: "Scene hold"}}, Audit: []string{"Foreign change"}, Events: []string{"Permission requested"},
			}))
			for _, key := range tc.keys {
				m = sendMonitor(m, monitorKey(key))
			}
			if frame := m.View().Content; !strings.Contains(frame, tc.want) {
				t.Errorf("want %q:\n%s", tc.want, frame)
			}
		})
	}
}

func TestMonitorQuitCommand(t *testing.T) {
	t.Parallel()
	m := newMonitor("overview", true, nil)
	for _, key := range []string{"/", "q"} {
		m = sendMonitor(m, monitorKey(key))
	}
	_, cmd := m.Update(monitorKey("enter"))
	if cmd == nil {
		t.Fatal("/quit did not return a command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("/quit did not quit Bubble Tea")
	}
}

func TestMonitorReadOnlySubviewScrolls(t *testing.T) {
	t.Parallel()
	m := newMonitor("events", true, nil)
	m = sendMonitor(m, tea.WindowSizeMsg{Width: 42, Height: 6})
	m = sendMonitor(m, snapshotMsg(Snapshot{Events: []string{"First", "Second", "Third", "Fourth", "Fifth", "Last"}}))
	for range 8 {
		m = sendMonitor(m, monitorKey("down"))
	}
	if frame := m.View().Content; !strings.Contains(frame, "Last") || strings.Contains(frame, "First") {
		t.Fatalf("did not scroll to the end:\n%s", frame)
	}
	m = sendMonitor(m, monitorKey("esc"))
	if !strings.Contains(m.View().Content, "AGENTS") {
		t.Fatal("Escape did not leave subview")
	}
}

func TestMonitorTimeline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 14, 33, 30, 0, time.UTC)
	at := func(seconds int) time.Time { return now.Add(time.Duration(seconds) * time.Second) }
	snapshot := Snapshot{Now: now, Timeline: []Lane{
		{Name: "Round R07", Spans: []Span{{Start: at(-500), End: at(-460), Label: "Previous round", Kind: "test", Detail: "Earlier round finished"}, {Start: at(-220), End: at(-120), Label: "Barrier wait", Kind: "wait", Detail: "Waiting for Pixel"}, {Start: at(-120), End: at(-60), Label: "Compile", Kind: "build"}}},
		{Name: "Unity Editor", Spans: []Span{{Start: at(-60), End: at(-30), Label: "Pixel / T15", Kind: "run", Detail: "First turn"}, {Start: at(-30), Label: "Nova / T14", Kind: "run", Detail: "Owns the Editor"}}},
		{Name: "Pixel", Kind: "codex", Spans: []Span{{Start: at(-170), End: at(-120), Label: "Ready / wait", Kind: "wait"}}},
	}}
	for _, tc := range []struct {
		name string
		w, h int
		keys []string
		want []string
	}{
		{"live spans", 110, 24, nil, []string{"4m", "LIVE", "Round R07", "Barrier wait", "Compile", "Unity Editor", "codex", "14:33:00–now", "Owns the Editor"}},
		{"up zooms in", 80, 18, []string{"up"}, []string{"2m", "Owns the Editor"}},
		{"down zooms out", 80, 18, []string{"down"}, []string{"8m", "Owns the Editor"}},
		{"left selects prior span", 80, 18, []string{"left"}, []string{"4m", "First turn", "14:32:30–14:33:00"}},
		{"right returns to latest span", 80, 18, []string{"left", "right"}, []string{"4m", "LIVE", "Owns the Editor"}},
		{"left pans back beyond current window", 80, 18, []string{"left", "left", "left", "left", "left"}, []string{"4m", "HISTORY", "Previous round", "Earlier round finished"}},
		{"compact inspector", 44, 8, nil, []string{"SCHEDULER TIMELINE", "Round R07", "Unity Edit", "Nova / T14"}},
		{"compact scheduler lanes stay visible when inspecting agents", 44, 8, []string{"left", "left", "left"}, []string{"Round R07", "Unity Edit", "Ready / wait"}},
		{"unknown timeline gaps are labeled", 110, 24, nil, []string{"No recorded span"}},
		{"tiny", 1, 1, nil, []string{"S"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := sendMonitor(newMonitor("timeline", true, nil), tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = sendMonitor(m, snapshotMsg(snapshot))
			for _, key := range tc.keys {
				m = sendMonitor(m, monitorKey(key))
			}
			frame := m.View().Content
			assertMonitorFits(t, frame, tc.w, tc.h)
			for _, want := range tc.want {
				if !strings.Contains(frame, want) {
					t.Errorf("missing %q:\n%s", want, frame)
				}
			}
		})
	}
	t.Run("lanes share the time axis", func(t *testing.T) {
		t.Parallel()
		m := sendMonitor(newMonitor("timeline", true, nil), snapshotMsg(snapshot))
		var compile, ready int
		for _, line := range strings.Split(m.View().Content, "\n") {
			if index := strings.Index(line, "Compile"); index >= 0 && strings.HasPrefix(line, "Round R07") {
				compile = ansi.StringWidth(line[:index])
			}
			if index := strings.Index(line, "Ready / wait"); index >= 0 && strings.HasPrefix(line, "Pixel") {
				ready = ansi.StringWidth(line[:index])
			}
		}
		if compile <= ready || ready == 0 {
			t.Errorf("span starts were not placed by timestamp: compile=%d ready=%d", compile, ready)
		}
	})
}

func monitorKey(key string) tea.KeyPressMsg {
	switch key {
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	}
	return tea.KeyPressMsg{Code: rune(key[0]), Text: key}
}

func sendMonitor(m monitorModel, msg tea.Msg) monitorModel {
	next, _ := m.Update(msg)
	return next.(monitorModel)
}

func assertMonitorFits(t *testing.T, frame string, w, h int) {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) > h {
		t.Errorf("height %d > %d", len(lines), h)
	}
	for _, s := range lines {
		if n := ansi.StringWidth(s); n > w {
			t.Errorf("width %d > %d: %q", n, w, s)
		}
	}
}
