package monitor

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/evesfect/cfas/cfas/internal/validator"
)

// §5.4: the Round panel says when an aborted round, or one under a switch to user
// priority, ends at the next safe boundary.
func TestRoundShowsItIsStopping(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"lock":"round:3","priority":"user","editor":{"reachable":true},
			"round":{"id":3,"state":"turns","members":[],"waitingFor":[],"queue":["T2"],"openedAt":"2026-12-04T09:00:00Z","stopping":true}}`)
	}))
	defer srv.Close()
	v, err := validator.NewClientWithResponses(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if s := loadValidator(t.Context(), v); !slices.Contains(s.Round, "Stops at the next safe boundary") {
		t.Errorf("round lines: %q", s.Round)
	}
}

// PLAN.md §6.5, §7 step 4: the monitor's engine controls run through Control, and
// it shows what happened; task decisions are not among them.
func TestMonitorEngineControls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, priority string
		keys           []string
		action, shown  string
		fail           bool
	}{
		{"run now", "user", []string{"/", "r", "u"}, "run", "did run", false},
		{"abort", "agents", []string{"/", "a", "b"}, "abort", "did abort", false},
		{"emergency stop", "agents", []string{"/", "s", "t"}, "stop", "did stop", false},
		{"end the turn", "agents", []string{"/", "e", "n"}, "end-turn", "did end-turn", false},
		{"switch to user priority", "agents", []string{"/", "p", "r"}, "priority-user", "did priority-user", false},
		{"switch back to agents priority", "user", []string{"/", "p", "r"}, "priority-agents", "did priority-agents", false},
		{"a refusal", "agents", []string{"/", "r", "u"}, "run", "round 1 still waits for T2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			m := sendMonitor(newMonitor("overview", true, nil), snapshotMsg(Snapshot{Priority: tc.priority}))
			m.control = func(action string) (string, error) {
				got = append(got, action)
				if tc.fail {
					return "", errors.New("round 1 still waits for T2")
				}
				return "did " + action, nil
			}
			for _, key := range tc.keys {
				m = sendMonitor(m, monitorKey(key))
			}
			if frame := m.View().Content; tc.action == "priority-user" && !strings.Contains(frame, "Switch Editor priority to user") {
				t.Errorf("the picker does not say which priority it sets:\n%s", frame)
			}
			next, cmd := m.Update(monitorKey("enter"))
			if cmd == nil {
				t.Fatal("the control did not run")
			}
			m = sendMonitor(next.(monitorModel), cmd())
			if len(got) != 1 || got[0] != tc.action {
				t.Errorf("control actions %v, want %s", got, tc.action)
			}
			if frame := m.View().Content; !strings.Contains(frame, tc.shown) || m.picker {
				t.Errorf("want %q after the control:\n%s", tc.shown, frame)
			}
			if m = sendMonitor(m, monitorKey("esc")); strings.Contains(m.View().Content, tc.shown) {
				t.Error("the result stays after the next key")
			}
		})
	}
	for _, decision := range []string{"approve", "reject", "answer"} {
		m := newMonitor("overview", true, nil)
		m.query = decision
		if len(m.matchingCommands()) != 0 {
			t.Errorf("the monitor offers %s", decision)
		}
	}
}

func TestMonitorStopOnResize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		width   int
		visible bool
	}{
		{"short window with health", 20, true},
		{"command fits exactly", 5, true},
		{"command does not fit", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("overview", true, nil)
			var action string
			m.control = func(name string) (string, error) {
				action = name
				return "stopped", nil
			}
			for _, key := range []string{"/", "s", "t"} {
				m = sendMonitor(m, monitorKey(key))
			}
			m = sendMonitor(m, tea.WindowSizeMsg{Width: tc.width, Height: 3})
			frame := m.View().Content
			if strings.Contains(frame, "/stop") != tc.visible {
				t.Errorf("picker visibility, want %t:\n%s", tc.visible, frame)
			}
			if tc.visible && strings.Count(frame, "○") != 3 {
				t.Errorf("picker hides service health:\n%s", frame)
			}
			_, cmd := m.Update(monitorKey("enter"))
			if cmd != nil {
				cmd()
			}
			want := ""
			if tc.visible {
				want = "stop"
			}
			if action != want {
				t.Errorf("Enter ran %q, want %q", action, want)
			}
		})
	}
}
