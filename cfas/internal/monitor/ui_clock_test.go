package monitor

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestLiveWindowAdvancesWithoutServiceEvents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		delay time.Duration
		want  string
	}{{"initial", 0, "13:56:00"}, {"quiet ten minutes", 10 * time.Minute, "14:06:00"}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 1, 1, 14, 0, 0, 0, time.Local)
			var m tea.Model = newMonitor("timeline", true, nil)
			m, _ = m.Update(snapshotMsg(Snapshot{Now: now, Timeline: []Lane{{Name: "Round", Spans: []Span{{Start: now.Add(-time.Minute), Label: "Waiting", Kind: "wait"}}}}}))
			m, _ = m.Update(clockMsg(now.Add(tc.delay)))
			frame := ansi.Strip(m.View().Content)
			if !strings.Contains(frame, tc.want) {
				t.Fatalf("want %s in live window:\n%s", tc.want, frame)
			}
		})
	}
}
