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
		{"wide", 110, 24, []string{"AGENTS", "Nova", "claude", "NEEDS YOU", "Awaiting approval", "ROUND", "Barrier waiting", "priority:agents  approval:balanced  testing:custom", "● Validator"}},
		{"stacked", 44, 20, []string{"AGENTS", "NEEDS YOU", "ROUND", "priority:agents", "● Validator"}},
		{"short", 32, 3, []string{"AGENTS", "priority:agents", "● Validator"}},
		{"tiny", 1, 1, []string{"A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", nil)
			m = sendMonitor(m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = sendMonitor(m, snapshotMsg(Snapshot{
				Project: "Demo", Workreg: "up", Validator: "stale", Engine: "up", Priority: "agents", Approval: "balanced", Testing: "custom",
				Agents: []Agent{{Name: "Nova", Kind: "claude", Task: "T14", Status: "In Editor"}, {Name: "Pixel", Kind: "codex", Reasons: []string{"Awaiting approval"}}, {Name: "星", Reasons: []string{"Question"}}},
				Round:  []string{"Barrier waiting"},
			}))
			frame := plain(m)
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
		})
	}
}

func TestMonitorSanitizesSnapshotText(t *testing.T) {
	t.Parallel()
	m := newMonitor("agents", nil)
	m = sendMonitor(m, snapshotMsg(Snapshot{Agents: []Agent{{Name: "Pi\x1b[2Jxel\n\u009b\u202e", Detail: "safe\x07line"}}}))
	frame := plain(m)
	for _, forbidden := range []string{"\x1b", "\u009b", "\u202e", "\x07"} {
		if strings.Contains(frame, forbidden) {
			t.Errorf("frame contains control %q", forbidden)
		}
	}
	if !strings.Contains(frame, "safe line") {
		t.Errorf("agent detail not rendered safely:\n%s", frame)
	}
}

func TestMonitorAttentionInNeedsYou(t *testing.T) {
	t.Parallel()
	m := sendMonitor(newMonitor("overview", nil), snapshotMsg(Snapshot{
		Agents:    []Agent{{Name: "Pixel", Reasons: []string{"Question"}}},
		Attention: []string{"Round waiting for user", "Editor dialog open"},
	}))
	if !strings.Contains(plain(m), "NEEDS YOU  /  3") {
		t.Errorf("overview does not count who needs you:\n%s", plain(m))
	}
	for _, key := range []string{"tab", "/", "a", "t", "enter"} {
		m = sendMonitor(m, monitorKey(key))
	}
	for _, want := range []string{"Pixel", "Round waiting for user", "Editor dialog open"} {
		if !strings.Contains(plain(m), want) {
			t.Errorf("missing %q:\n%s", want, plain(m))
		}
	}
}

func TestMonitorServiceStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, status, color string }{
		{"startup", "connecting", "31"},
		{"healthy", "up", "32"},
		{"offline", "down", "31"},
		{"stale", "stale", "31"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", nil)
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
				plain := ansi.Strip(frame)
				if !strings.Contains(plain, "● Editor") || strings.Contains(plain, "Editor ") || strings.Contains(plain, "last checked") {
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
		{"two labels rows and footer", 20, 3, []string{"● Workreg", "● Validator", "● Editor", "/"}},
		{"three labels rows and footer", 11, 4, []string{"● Workreg", "● Validator", "● Editor", "/"}},
		{"three labels rows and agent panel", 11, 5, []string{"● Workreg", "● Validator", "● Editor", "AGENTS", "/"}},
		{"not enough rows for labels", 11, 3, []string{"● ● ●", "AGENTS", "/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", nil)
			m = sendMonitor(m, snapshotMsg(Snapshot{Workreg: "up", Validator: "down", Engine: "up"}))
			m = sendMonitor(m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			frame := plain(m)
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
	m := newMonitor("overview", updates)
	next, command := m.Update(m.waitForSnapshot()())
	m = sendMonitor(next.(monitorModel), command())
	for _, want := range []string{"● Workreg", "● Validator", "● Editor", "Nova"} {
		if !strings.Contains(plain(m), want) {
			t.Errorf("missing %q:\n%s", want, plain(m))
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
	go func() { done <- Run(ctx, in, out, "overview", updates, nil) }()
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
		{"opens on View 1", "", nil, "[View 1]"},
		{"tab advances to View 2", "", []string{"tab"}, "[View 2]"},
		{"tab wraps to View 1", "", []string{"tab", "tab"}, "[View 1]"},
		{"tab leaves drill down", "timeline", []string{"/", "a", "g", "enter", "tab"}, "AGENTS"},
		{"named View 1 is the timeline", "View 1", nil, "No spans reported"},
		{"named View 2 is the overview", "View 2", nil, "AGENTS"},
		{"escape dismisses picker", "timeline", []string{"/", "esc"}, "TIMELINE"},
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
		{"timeline shortcut", "overview", []string{"/", "t", "i", "enter"}, "TIMELINE"},
		{"overview shortcut", "timeline", []string{"/", "o", "v", "enter"}, "AGENTS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := sendMonitor(newMonitor(tc.start, nil), snapshotMsg(Snapshot{
				Agents: []Agent{{Name: "Pixel", Status: "Question", Detail: "Agent said hello", Reasons: []string{"Question"}}},
				Round:  []string{"Barrier check"}, Holds: []Hold{{Detail: "Scene hold"}}, Audit: []string{"Foreign change"}, Events: []string{"Permission requested"},
			}))
			for _, key := range tc.keys {
				m = sendMonitor(m, monitorKey(key))
			}
			if frame := plain(m); !strings.Contains(frame, tc.want) {
				t.Errorf("want %q:\n%s", tc.want, frame)
			}
		})
	}
}

func TestMonitorQuitCommand(t *testing.T) {
	t.Parallel()
	m := newMonitor("overview", nil)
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
	m := newMonitor("events", nil)
	m = sendMonitor(m, tea.WindowSizeMsg{Width: 42, Height: 6})
	m = sendMonitor(m, snapshotMsg(Snapshot{Events: []string{"First", "Second", "Third", "Fourth", "Fifth", "Last"}}))
	for range 8 {
		m = sendMonitor(m, monitorKey("down"))
	}
	if frame := plain(m); !strings.Contains(frame, "Last") || strings.Contains(frame, "First") {
		t.Fatalf("did not scroll to the end:\n%s", frame)
	}
	m = sendMonitor(m, monitorKey("esc"))
	if !strings.Contains(plain(m), "TIMELINE") {
		t.Fatal("Escape did not leave subview")
	}
}

func TestTimelineLaneAgentTypeFits(t *testing.T) {
	t.Parallel()
	m := newMonitor("timeline", nil)
	for _, tc := range []struct {
		name, kind, want string
		gutter           int
	}{
		{"Lilly", "claude", "Lilly claude", 12},
		{"LongAgentName", "codex", "LongAgentName", 15},
		{"Round", "", "Round", 12},
	} {
		row := m.timelineLane(Lane{Name: tc.name, Kind: tc.kind}, time.Time{}, time.Time{}, tc.gutter, 1, false, -1, nil)
		label, _, _ := strings.Cut(ansi.Strip(row), "│")
		if got := strings.TrimSpace(label); got != tc.want {
			t.Errorf("label = %q, want %q", got, tc.want)
		}
	}
}

func TestMonitorTimeline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 14, 33, 30, 0, time.UTC)
	at := func(seconds int) time.Time { return now.Add(time.Duration(seconds) * time.Second) }
	snapshot := Snapshot{Now: now, Timeline: []Lane{
		{Name: "Round R07", Spans: []Span{{Start: at(-500), End: at(-460), Label: "Previous round", Kind: "test", Detail: "Earlier round finished"}, {Start: at(-220), End: at(-120), Label: "Barrier wait", Kind: "wait", Detail: "Waiting for Pixel"}, {Start: at(-120), End: at(-60), Label: "Compile", Kind: "run"}}},
		{Name: "Unity Editor", Spans: []Span{{Start: at(-60), End: at(-30), Label: "Pixel / T15", Kind: "run", Detail: "First turn"}, {Start: at(-30), Label: "Nova / T14", Kind: "run", Detail: "Owns the Editor"}}},
		{Name: "Pixel", Kind: "codex", Spans: []Span{{Start: at(-170), End: at(-120), Label: "Ready / wait", Kind: "wait"}}},
	}}
	for _, tc := range []struct {
		name string
		w, h int
		keys []string
		want []string
	}{
		{"live spans", 110, 24, []string{"right"}, []string{"4m", "LIVE", "Round R07", "Unity Editor", "codex", "14:33:00–now", "Owns the Editor", "● work  ● wait  ● approval  ● compile  ● testing"}},
		{"up zooms in", 80, 18, []string{"right", "up"}, []string{"2m", "Owns the Editor"}},
		{"down zooms out", 80, 18, []string{"right", "down"}, []string{"8m", "Owns the Editor"}},
		{"left selects prior span", 80, 18, []string{"left", "left"}, []string{"4m", "First turn", "14:32:30–14:33:00"}},
		{"right returns to latest span", 80, 18, []string{"left", "left", "right"}, []string{"4m", "LIVE", "Owns the Editor"}},
		{"left pans back beyond current window", 80, 18, []string{"left", "left", "left", "left", "left", "left"}, []string{"4m", "HISTORY", "Previous round", "Earlier round finished"}},
		{"compact inspector", 44, 8, []string{"right"}, []string{"TIMELINE", "Round R07", "Unity Edit", "Nova / T14"}},
		{"compact lanes keep the selected one visible", 44, 8, []string{"left", "left", "left", "left"}, []string{"Round R07", "Ready / wait"}},
		{"the legend wraps in a narrow window", 40, 24, nil, []string{"● work  ● wait", "● testing"}},
		{"tiny", 1, 1, nil, []string{"T"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := sendMonitor(newMonitor("timeline", nil), tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = sendMonitor(m, snapshotMsg(snapshot))
			for _, key := range tc.keys {
				m = sendMonitor(m, monitorKey(key))
			}
			frame := plain(m)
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
		m := sendMonitor(newMonitor("timeline", nil), snapshotMsg(snapshot))
		var compile, ready int
		for _, line := range strings.Split(plain(m), "\n") {
			// Labels end where their span ends.
			if index := strings.Index(line, "Compile"); index >= 0 && strings.HasPrefix(line, "Round R07") {
				compile = ansi.StringWidth(line[:index]) + len("Compile")
			}
			if index := strings.Index(line, "Ready / wait"); index >= 0 && strings.HasPrefix(line, "Pixel") {
				ready = ansi.StringWidth(line[:index]) + len("Ready / wait")
			}
		}
		if compile <= ready || ready == 0 {
			t.Errorf("span ends were not placed by timestamp: compile=%d ready=%d", compile, ready)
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

// plain is the frame without its colors.
func plain(m monitorModel) string { return ansi.Strip(m.View().Content) }
