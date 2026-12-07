package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestPreviewProjectHeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		h    int
		id   string
		want string
	}{
		{"short", 4, "", "CFAS"},
		{"default", 24, "", "CFAS · A Bit Physical (unity)"},
		{"custom project", 24, "another-game", "CFAS · another-game (unity)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := model{w: 90, h: tc.h, timeline: mockTimeline()}
			if tc.id != "" {
				m.values = map[string]string{"project": tc.id}
			}
			first, _, _ := strings.Cut(ansi.Strip(m.frame()), "\n")
			if first != tc.want {
				t.Errorf("header = %q, want %q", first, tc.want)
			}
		})
	}
}

func TestPreviewDefaultViewCycle(t *testing.T) {
	t.Parallel()
	m := model{w: 90, h: 24, timeline: mockTimeline()}
	for _, tc := range []struct {
		name string
		keys []tea.Key
		tabs string
		want string
		hide string
	}{
		{"startup", nil, "[View 1]  View 2", "↑↓ zoom", "AGENTS"},
		{"next", []tea.Key{{Code: tea.KeyTab}}, "View 1  [View 2]", "AGENTS", ""},
		{"wrap", []tea.Key{{Code: tea.KeyTab}, {Code: tea.KeyTab}}, "[View 1]  View 2", "↑↓ zoom", "AGENTS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			frame := ansi.Strip(press(m, tc.keys...).frame())
			if !strings.Contains(frame, tc.tabs) || !strings.Contains(frame, tc.want) {
				t.Fatalf("want %q and %q in:\n%s", tc.tabs, tc.want, frame)
			}
			if tc.hide != "" && strings.Contains(frame, tc.hide) {
				t.Fatalf("unexpected %q in:\n%s", tc.hide, frame)
			}
		})
	}
}

func TestPreviewLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		w, h int
		tab  int
		want []string
		hide string
	}{
		{"tiny", 12, 4, 1, []string{"AGENTS", "Lilly"}, "TIMELINE"},
		{"short", 120, 10, 1, []string{"AGENTS", "T-7  Ordered or error diffusion?", "approval:auto", "testing:balanced"}, "TIMELINE"},
		{"compact", 42, 17, 1, []string{"AGENTS", "NEEDS YOU", "T-7  Ordered or error diffusion?", "● Workreg", "● Validator", "● Editor", "T-7 Dither shader fix", "T-8 Taunt animations", "T-11 Blender modelling", "question"}, "TIMELINE"},
		{"narrow tall", 42, 24, 1, []string{"AGENTS", "NEEDS YOU", "ROUND 07", "\n" + strings.Repeat("─", 42) + "\nTIMELINE", "Joshy"}, "RECENT TIMELINE"},
		{"standard", 90, 24, 1, []string{"AGENTS", "NEEDS YOU", "ROUND 07", "\n" + strings.Repeat("─", 90) + "\nTIMELINE", "● testing", "priority:agents  approval:auto  testing:balanced"}, "RECENT TIMELINE"},
		{"wide", 128, 27, 1, []string{"AGENTS", "NEEDS YOU", "\n" + strings.Repeat("─", 128) + "\nTIMELINE", "● work", "● testing"}, "RECENT TIMELINE"},
		{"timeline", 90, 24, 0, []string{"\n" + strings.Repeat("─", 90) + "\nTIMELINE", "TIME", "Lilly", "Joshy", "Eve", "Iris", "● approval", "↑↓ zoom"}, "SCHEDULER TIMELINE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := model{w: tc.w, h: tc.h, tab: tc.tab, timeline: mockTimeline()}.frame()
			plain := ansi.Strip(raw)
			for _, text := range tc.want {
				if !strings.Contains(plain, text) {
					t.Errorf("missing %q in:\n%s", text, plain)
				}
			}
			if tc.hide != "" && strings.Contains(plain, tc.hide) {
				t.Errorf("unexpected %q", tc.hide)
			}
			lines := strings.Split(raw, "\n")
			if len(lines) != tc.h {
				t.Errorf("height = %d, want %d", len(lines), tc.h)
			}
			for _, line := range lines {
				if n := ansi.StringWidth(line); n > tc.w {
					t.Errorf("width = %d, limit %d: %s", n, tc.w, line)
				}
			}
		})
	}
}

func TestPreviewTimelineAgentTypes(t *testing.T) {
	t.Parallel()
	for _, tab := range []int{0, 1} {
		m := model{w: 120, h: 32, tab: tab, timeline: mockTimeline()}
		_, timeline, ok := strings.Cut(ansi.Strip(m.frame()), "TIMELINE")
		for _, want := range []string{"Lilly claude", "Joshy codex", "Eve claude", "Iris codex"} {
			if !ok || !strings.Contains(timeline, want) {
				t.Errorf("tab %d: missing %q in timeline lanes", tab, want)
			}
		}
	}
}

func TestPreviewSectionTitleColors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ panel, title, code string }{
		{"agents", "AGENTS", "36"}, {"round", "ROUND 07", "36"},
		{"holds", "HOLDS", "36"}, {"attention", "NEEDS YOU", "91"},
	} {
		t.Run(tc.panel, func(t *testing.T) {
			t.Parallel()
			if row := panelRows(tc.panel, 90)[0]; !strings.Contains(row, tc.code+"m"+tc.title) {
				t.Errorf("unexpected heading style: %q", row)
			}
		})
	}
}

func TestPreviewFixtureAcrossViews(t *testing.T) {
	t.Parallel()
	m := model{w: 120, h: 32, tab: 1, timeline: mockTimeline()}
	snapshot := mockSnapshot()
	for _, tc := range []struct {
		name string
		view string
		want []string
	}{
		{"overview", m.frame(), []string{"Joshy / T-8", "Eve / T-11", "T-15 Shadow quality target"}},
		{"attention panel", strings.Join(panelRows("attention", m.w), "\n"), []string{"T-7  Ordered or error diffusion?"}},
		{"round panel", strings.Join(panelRows("round", m.w), "\n"), []string{"Joshy / T-8", "Eve / T-11"}},
		{"holds panel", strings.Join(panelRows("holds", m.w), "\n"), []string{"Joshy / T-8"}},
		{"events", logRows("EVENTS"), []string{
			"Lilly / T-7", "Joshy / T-8", "Eve / T-11", "Iris / T-15",
			"06:02:23  Joshy / T-8 began Editor turn", "06:02:48  Lilly / T-7 asked: Ordered or error diffusion?",
		}},
		{"Lilly timeline", snapshot.Timeline[0].Spans[0].Detail, []string{"T-7 · Dither shader fix"}},
		{"Joshy timeline", snapshot.Phases[1].Detail, []string{"Joshy · T-8 · Taunt animations"}},
		{"Eve timeline", snapshot.Timeline[2].Spans[0].Detail, []string{"T-11 · Blender modelling"}},
		{"Lilly question", snapshot.Timeline[0].Spans[len(snapshot.Timeline[0].Spans)-1].Detail, []string{"T-7 · Ordered or error diffusion?"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range tc.want {
				if !strings.Contains(ansi.Strip(tc.view), want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}

func TestPreviewEventsScrollToDecision(t *testing.T) {
	t.Parallel()
	m := typeKeys(model{w: 90, h: 24, timeline: mockTimeline()}, "e")
	const decision = "T-7 asked: Ordered or error diffusion?"
	if strings.Contains(ansi.Strip(m.frame()), decision) {
		t.Fatal("decision is already visible before scrolling")
	}
	m = press(m, tea.Key{Code: tea.KeyPgDown})
	if !strings.Contains(ansi.Strip(m.frame()), decision) {
		t.Fatal("scrolling did not reveal the decision")
	}
}
