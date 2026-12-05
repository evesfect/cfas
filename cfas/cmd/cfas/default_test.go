package main

import (
	"slices"
	"testing"
)

func TestDefaultStartsOnlyWhenNeededThenOpensMonitor(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name                             string
		running                          bool
		startCode, monitorCode, wantCode int
		want                             []string
	}{
		{"already running", true, 0, 0, 0, []string{"check", "monitor"}},
		{"starts services", false, 0, 0, 0, []string{"check", "up", "monitor"}},
		{"startup fails", false, 1, 0, 1, []string{"check", "up"}},
		{"monitor failure leaves services alone", false, 0, 2, 2, []string{"check", "up", "monitor"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			var calls []string
			code := runDefault(func() bool { calls = append(calls, "check"); return row.running },
				func() int { calls = append(calls, "up"); return row.startCode },
				func() int { calls = append(calls, "monitor"); return row.monitorCode })
			if code != row.wantCode || !slices.Equal(calls, row.want) {
				t.Errorf("got exit %d and %v, want exit %d and %v", code, calls, row.wantCode, row.want)
			}
		})
	}
}
