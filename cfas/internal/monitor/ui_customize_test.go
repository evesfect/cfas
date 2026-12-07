package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func customizeKeys(m monitorModel, keys ...string) (monitorModel, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range keys {
		var key tea.Key
		switch k {
		case "enter":
			key.Code = tea.KeyEnter
		case "esc":
			key.Code = tea.KeyEscape
		case "down":
			key.Code = tea.KeyDown
		case "right":
			key.Code = tea.KeyRight
		default:
			key.Code = []rune(k)[0]
			key.Text = k
		}
		next, c := m.Update(tea.KeyPressMsg(key))
		m = next.(monitorModel)
		cmd = c
	}
	return m, cmd
}

func TestMonitorLoadDefaultLayout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, saved, first, second string }{
		{"fresh", "", "View 1", "View 2"},
		{"old defaults", `[{"name":"Overview","panels":["agents","attention","round","timeline"]},{"name":"Timeline","panels":["timeline"]}]`, "View 1", "View 2"},
		{"customized", `[{"name":"Overview","panels":["agents","holds"]},{"name":"Timeline","panels":["timeline"]}]`, "Overview", "Timeline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "layout.json")
			if tc.saved != "" {
				if err := os.WriteFile(path, []byte(tc.saved), 0600); err != nil {
					t.Fatal(err)
				}
			}
			views, err := loadLayout(path)
			if err != nil || len(views) != 2 || views[0].Name != tc.first || views[1].Name != tc.second {
				t.Fatalf("views = %#v, error = %v", views, err)
			}
			if tc.first == "View 1" && (strings.Join(views[0].Panels, ",") != "timeline" || strings.Join(views[1].Panels, ",") != "agents,attention,round,timeline") {
				t.Fatalf("unexpected default panels: %#v", views)
			}
		})
	}
}

func TestMonitorCustomizeLayout(t *testing.T) {
	t.Parallel()
	m := newMonitor("overview", nil)
	m.options.LayoutPath = filepath.Join(t.TempDir(), "layout.json")
	m.snapshot.Events = []string{"real event"}
	m, _ = customizeKeys(m, "/", "l", "a", "y", "enter", "n", "O", "p", "s", "enter", "a", "down", "down", "down", "down", "enter", "enter")
	views, err := loadLayout(m.options.LayoutPath)
	if err != nil || len(views) != 3 || views[2].Name != "Ops" || strings.Join(views[2].Panels, ",") != "events" {
		t.Fatalf("views=%#v, err=%v", views, err)
	}
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "[Ops]") || !strings.Contains(screen, "real event") {
		t.Fatal(screen)
	}
	m, _ = customizeKeys(m, "?", "?")
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "HELP") || !strings.Contains(screen, "/settings") {
		t.Fatal(screen)
	}
}

func TestMonitorSettingsUseLiveControls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ id, current, want string }{{"priority", "agents", "user"}, {"approval", "auto", "balanced"}, {"testing", "balanced", "strict"}} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", nil)
			m.options.ReadSettings = func() (map[string]string, error) { return map[string]string{tc.id: tc.current}, nil }
			m.options.WriteSetting = func(string, string) error { t.Fatal("runtime mode wrote config directly"); return nil }
			m.control = func(action string) (string, error) {
				if action != tc.id+"-"+tc.want {
					t.Errorf("action %q", action)
				}
				return "accepted", nil
			}
			m.openSettings(tc.id)
			m, cmd := customizeKeys(m, "right", "enter")
			if cmd == nil {
				t.Fatal("no live action")
			}
			result := cmd().(controlMsg)
			if result.warn {
				t.Fatal(result.text)
			}
			if got := m.settingValue(tc.id); got != tc.current {
				t.Fatalf("display changed before snapshot: %s", got)
			}
		})
	}
}

func TestMonitorImportsRuleContents(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"approval-rule", "testing-rule"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			const rule = "Use this rule, not the filename.\n"
			if err := os.WriteFile(filepath.Join(repo, "rule.md"), []byte(rule), 0600); err != nil {
				t.Fatal(err)
			}
			m := newMonitor("overview", nil)
			m.options = Options{Repo: repo, WriteSetting: func(field, value string) error {
				if field != id || value != rule {
					t.Errorf("write (%q, %q)", field, value)
				}
				return nil
			}}
			init := m.openSettings(id)
			next, _ := m.Update(init())
			m = next.(monitorModel)
			if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "rule.md") || !strings.Contains(screen, "copied into cfas.yaml") {
				t.Fatal(screen)
			}
			m, cmd := customizeKeys(m, "enter")
			if cmd == nil {
				t.Fatal("no import action")
			}
			next, _ = m.Update(cmd())
			m = next.(monitorModel)
			if m.settingValue(id) != rule || !strings.Contains(m.notice, "restart") {
				t.Fatalf("value=%q notice=%q", m.settingValue(id), m.notice)
			}
		})
	}
}
