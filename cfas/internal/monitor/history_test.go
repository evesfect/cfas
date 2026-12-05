package monitor

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRecordedTimeline(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var events []event
	for i, r := range []struct{ typ, body string }{
		{"task.claimed", `{"task":{"id":"T1","owner":"claude:1","state":"implementing"}}`},
		{"task.claimed", `{"task":{"id":"T2","owner":"codex:2","state":"implementing"}}`},
		{"round.opened", `{"round":{"id":7,"waitingFor":["T2"]}}`},
		{"round.barrier_changed", `{"round":7,"waitingFor":["T1"]}`},
		{"round.state_changed", `{"round":7,"to":"compiling"}`},
		{"round.state_changed", `{"round":7,"to":"setup"}`},
		{"setup.started", `{"round":7,"task":"T1"}`},
		{"setup.succeeded", `{"round":7,"task":"T1"}`},
		{"round.state_changed", `{"round":7,"to":"turns"}`},
		{"turn.started", `{"turn":{"task":"T1"}}`},
		{"turn.ownership_ended", `{"task":"T1","endedBy":"agent"}`},
		{"turn.ended", `{"task":"T1","passed":true}`},
		{"turn.started", `{"turn":{"task":"T2"}}`},
		{"turn.ended", `{"task":"T2","passed":true}`},
		{"round.state_changed", `{"round":7,"to":"closed"}`},
	} {
		events = append(events, event{Seq: int64(i + 1), TS: base.Add(time.Duration(i) * time.Minute), Type: r.typ, Data: json.RawMessage(r.body)})
	}
	lanes := buildTimeline(events, nil)
	if len(lanes) != 4 {
		t.Fatalf("want round, Editor and two agents, got %+v", lanes)
	}
	for _, tc := range []struct {
		lane     int
		label    string
		from, to int
	}{
		{0, "Barrier wait", 2, 3}, {0, "Barrier wait", 3, 4}, {1, "Compile", 4, 5}, {1, "Setup T1", 6, 7}, {1, "T1", 9, 10}, {1, "T2", 12, 13}, {2, "Implementing (task state)", 0, 9}, {3, "Implementing (task state)", 1, 12},
	} {
		found := false
		for _, span := range lanes[tc.lane].Spans {
			if span.Label == tc.label && span.Start.Equal(base.Add(time.Duration(tc.from)*time.Minute)) && span.End.Equal(base.Add(time.Duration(tc.to)*time.Minute)) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %+v, got %+v", tc, lanes[tc.lane].Spans)
		}
	}
}

func TestTimelineReplaysRejectionAndRecovery(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		name, prior, kind, data, want string
		lane                          int
	}{
		{"rejected", "awaiting-approval", "task.rejected", `{}`, "Failed (task state)", 2},
		{"recovered", "awaiting-test", "task.recovered", `{"from":"claude:1","to":"codex:1"}`, "Ready / waiting", 3},
	} {
		t.Run(row.name, func(t *testing.T) {
			lanes := buildTimeline([]event{
				{TS: start, Type: "task.claimed", Data: json.RawMessage(`{"task":{"id":"T1","owner":"claude:1","state":"implementing"}}`)},
				{TS: start.Add(time.Second), Type: "task.state_changed", Task: "T1", Data: json.RawMessage(`{"to":"` + row.prior + `"}`)},
				{TS: start.Add(2 * time.Second), Type: row.kind, Task: "T1", Data: json.RawMessage(row.data)},
			}, nil)
			spans := lanes[row.lane].Spans
			if got := spans[len(spans)-1].Label; got != row.want {
				t.Errorf("last span = %q, want %q", got, row.want)
			}
		})
	}
}

func TestTimelineReportsSessionActivityAlongsideTaskState(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range []struct{ activity, label string }{{"needs-input", "Needs input"}, {"gone", "Session ended"}} {
		t.Run(row.activity, func(t *testing.T) {
			lanes := buildTimeline([]event{
				{TS: start, Type: "task.claimed", Data: json.RawMessage(`{"task":{"id":"T1","owner":"claude:1","state":"implementing"}}`)},
				{TS: start.Add(time.Second), Type: "task.blocked", Task: "T1", Data: json.RawMessage(`{"blocker":{"kind":"question","text":"Question?"}}`)},
				{TS: start.Add(2 * time.Second), Type: "participant.activity", Data: json.RawMessage(`{"participantId":"claude:1","activity":"` + row.activity + `"}`)},
			}, nil)
			spans := lanes[2].Spans
			if got := spans[len(spans)-1]; got.Label != row.label || got.Detail != "T1" {
				t.Fatalf("last span = %+v, want %s on T1", got, row.label)
			}
		})
	}
}
