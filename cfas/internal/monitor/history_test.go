package monitor

import (
	"encoding/json"
	"fmt"
	"strings"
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
	lanes, phases := buildTimeline(events, nil)
	if len(lanes) != 2 {
		t.Fatalf("want two agent lanes, got %+v", lanes)
	}
	var marked []string
	for _, p := range phases {
		marked = append(marked, fmt.Sprintf("%s %v-%v", p.Label, p.Start.Sub(base).Minutes(), p.End.Sub(base).Minutes()))
	}
	if got := strings.Join(marked, ", "); !strings.Contains(got, "Compile 4-5") || !strings.Contains(got, "Test turns 8-14") {
		t.Errorf("phases: %s", got)
	}
	for _, tc := range []struct {
		lane     int
		label    string
		from, to int
	}{
		{0, "work", 0, 9}, {0, "testing", 9, 10}, {1, "work", 1, 12}, {1, "testing", 12, 13},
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
		{"rejected", "awaiting-approval", "task.rejected", `{}`, "failed", 0},
		{"recovered", "awaiting-test", "task.recovered", `{"from":"claude:1","to":"codex:1"}`, "wait", 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			lanes, _ := buildTimeline([]event{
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
	for _, row := range []struct{ activity, label string }{{"needs-input", "input"}, {"gone", "ended"}} {
		t.Run(row.activity, func(t *testing.T) {
			lanes, _ := buildTimeline([]event{
				{TS: start, Type: "task.claimed", Data: json.RawMessage(`{"task":{"id":"T1","owner":"claude:1","state":"implementing"}}`)},
				{TS: start.Add(time.Second), Type: "task.blocked", Task: "T1", Data: json.RawMessage(`{"blocker":{"kind":"question","text":"Question?"}}`)},
				{TS: start.Add(2 * time.Second), Type: "participant.activity", Data: json.RawMessage(`{"participantId":"claude:1","activity":"` + row.activity + `"}`)},
			}, nil)
			spans := lanes[0].Spans
			if got := spans[len(spans)-1]; got.Label != row.label || got.Detail != "T1" {
				t.Fatalf("last span = %+v, want %s on T1", got, row.label)
			}
		})
	}
}

// §6.5: a ready task takes the compile color while its round compiles, approval
// has its own color, and a commit leaves a done mark.
func TestTimelineAgentStates(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var events []event
	for i, r := range []struct{ typ, task, body string }{
		{"task.claimed", "T1", `{"task":{"id":"T1","owner":"claude:1","state":"implementing"}}`},
		{"task.state_changed", "T1", `{"from":"implementing","to":"awaiting-test"}`},
		{"round.state_changed", "", `{"round":1,"to":"compiling"}`},
		{"round.state_changed", "", `{"round":1,"to":"turns"}`},
		{"turn.started", "", `{"turn":{"task":"T1"}}`},
		{"task.state_changed", "T1", `{"from":"testing","to":"awaiting-approval"}`},
		{"task.approved", "T1", `{"commit":"abc","approvedBy":"human:eve","owner":"claude:1"}`},
	} {
		events = append(events, event{Seq: int64(i + 1), TS: start.Add(time.Duration(i) * time.Minute), Type: r.typ, Task: r.task, Data: json.RawMessage(r.body)})
	}
	lanes, _ := buildTimeline(events, nil)
	var got []string
	for _, s := range lanes[0].Spans {
		got = append(got, s.Label+"/"+s.Kind)
	}
	if want := "work/work wait/wait compile/build wait/wait testing/test approval/approval done/done unknown/unknown"; strings.Join(got, " ") != want {
		t.Errorf("spans %s\nwant  %s", strings.Join(got, " "), want)
	}
}
