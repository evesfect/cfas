package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func typeKeys(m model, text string) model {
	for _, r := range text {
		m = press(m, tea.Key{Code: r, Text: string(r)})
	}
	return m
}

func TestPreviewSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ command, field, want string }{
		{"settings", "priority", "user"},
		{"priority", "priority", "user"},
		{"approval", "approval", "balanced"},
		{"testing", "testing", "strict"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			m := model{w: 90, h: 24, timeline: mockTimeline()}
			m = press(typeKeys(m, "/"+tc.command), tea.Key{Code: tea.KeyEnter})
			if m.page != "settings" {
				t.Fatalf("page = %q", m.page)
			}
			if tc.command == "settings" {
				m = press(m, tea.Key{Code: tea.KeyEnter})
			}
			m = press(m, tea.Key{Code: tea.KeyRight}, tea.Key{Code: tea.KeyEnter})
			if !strings.Contains(ansi.Strip(m.frame()), tc.field+":"+tc.want) {
				t.Fatal(m.frame())
			}
		})
	}
}

func TestPreviewHelp(t *testing.T) {
	t.Parallel()
	m := typeKeys(model{w: 90, h: 24, timeline: mockTimeline()}, "??")
	if got := ansi.Strip(m.frame()); !strings.Contains(got, "HELP") || !strings.Contains(got, "/settings") {
		t.Fatal(got)
	}
}

func TestSettingEditGuidance(t *testing.T) {
	t.Parallel()
	for i, field := range settings {
		t.Run(field.id, func(t *testing.T) {
			m := model{w: 100, h: 26, timeline: mockTimeline()}
			m.openSettings("")
			m.settingsEditor.row = i
			m.editSetting()
			frame := ansi.Strip(m.frame())
			help := settingHelp[field.id]
			if help.purpose == "" || help.format == "" || !strings.Contains(frame, strings.Fields(help.purpose)[0]) || !strings.Contains(frame, strings.Fields(help.format)[0]) {
				t.Fatalf("no purpose or expected value shown: %s", frame)
			}
			if strings.HasSuffix(field.id, "-rule") && !strings.Contains(frame, "Choose file") {
				t.Fatalf("rule did not open a file picker: %s", frame)
			}
		})
	}
}

func TestSelectRuleFile(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"approval-rule", "testing-rule"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "rules.md")
			if err := os.WriteFile(path, []byte("Example rule"), 0600); err != nil {
				t.Fatal(err)
			}
			m := model{w: 90, h: 24, timeline: mockTimeline(), values: map[string]string{id: filepath.Join(dir, "previous.md")}}
			cmd := m.openSettings(id)
			next, _ := m.Update(cmd())
			m = next.(model)
			if !strings.Contains(ansi.Strip(m.frame()), "rules.md") {
				t.Fatal(m.frame())
			}
			m = press(m, tea.Key{Code: tea.KeyEnter})
			if m.settingValue(id) != path || m.settingsEditor.editing {
				t.Fatalf("selected %q, wanted %q", m.settingValue(id), path)
			}
		})
	}
}
