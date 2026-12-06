package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPreviewLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		w, h int
		tab  int
		want []string
		hide string
	}{
		{"tiny", 12, 4, 0, []string{"AGENTS", "Nova"}, "TIMELINE"},
		{"short", 120, 10, 0, []string{"AGENTS", "T-142", "Which", "approval:auto", "testing:balanced"}, "TIMELINE"},
		{"compact", 42, 17, 0, []string{"AGENTS", "NEEDS YOU", "T-142", "Which", "● Workreg", "● Validator", "● Editor", "T-148 Texture import", "T-135 Player camera", "question"}, "TIMELINE"},
		{"narrow tall", 42, 24, 0, []string{"AGENTS", "NEEDS YOU", "ROUND 07", "\n" + strings.Repeat("─", 42) + "\nTIMELINE", "Rowan"}, "RECENT TIMELINE"},
		{"standard", 90, 24, 0, []string{"AGENTS", "NEEDS YOU", "ROUND 07", "\n" + strings.Repeat("─", 90) + "\nTIMELINE", "● testing", "priority:agents  approval:auto  testing:balanced"}, "RECENT TIMELINE"},
		{"wide", 128, 27, 0, []string{"AGENTS", "NEEDS YOU", "\n" + strings.Repeat("─", 128) + "\nTIMELINE", "● work", "● testing"}, "RECENT TIMELINE"},
		{"timeline", 90, 24, 1, []string{"\n" + strings.Repeat("─", 90) + "\nTIMELINE", "TIME", "Nova", "Rowan", "● approval", "↑↓ zoom"}, "SCHEDULER TIMELINE"},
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
