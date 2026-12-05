package monitor

import (
	"strings"
	"testing"
	"time"
)

func TestHoldsDisappearAtRecordedExpiry(t *testing.T) {
	t.Parallel()
	expires := time.Date(2026, 1, 1, 14, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		now     time.Time
		visible bool
	}{{"before", expires.Add(-time.Second), true}, {"at expiry", expires, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMonitor("holds", true, nil)
			m.snapshot = Snapshot{Now: tc.now, Holds: []Hold{{Detail: "Expiring hold", ExpiresAt: expires}, {Detail: "Permanent hold"}}}
			frame := m.View().Content
			if strings.Contains(frame, "Expiring hold") != tc.visible || !strings.Contains(frame, "Permanent hold") {
				t.Fatal(frame)
			}
		})
	}
}
