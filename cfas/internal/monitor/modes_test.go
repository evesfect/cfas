package monitor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// §5.6, §5.8: /approval and /testing list their modes and switch through Control.
func TestMonitorModePickers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		keys   []string
		action string
	}{
		{"approval auto", []string{"/", "a", "p", "p", "enter", "a", "u", "enter"}, "approval-auto"},
		{"testing balanced", []string{"/", "t", "e", "enter", "b", "enter"}, "testing-balanced"},
		{"the first mode", []string{"/", "t", "e", "enter", "enter"}, "testing-strict"},
	} {
		var got string
		m := sendMonitor(newMonitor("overview", nil), snapshotMsg(Snapshot{Priority: "agents", Approval: "balanced", Testing: "custom"}))
		m.control = func(action string) (string, error) { got = action; return "did " + action, nil }
		for _, key := range tc.keys {
			next, cmd := m.Update(monitorKey(key))
			m = next.(monitorModel)
			if cmd != nil {
				m = sendMonitor(m, cmd())
			}
		}
		if got != tc.action || m.picker || m.choose != "" {
			t.Errorf("%s: ran %q (picker %v, choose %q), want %s", tc.name, got, m.picker, m.choose, tc.action)
		}
	}
}

func TestSkippedApprovalNotes(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ev := func(typ, task, data string) event {
		return event{Seq: 1, TS: at, Type: typ, Task: task, Data: json.RawMessage(data)}
	}
	for _, tc := range []struct {
		name   string
		events []event
		want   string
	}{
		{"approved by the user", []event{ev("task.approved", "T1", `{"commit":"3f9a1c2aa","approvedBy":"human:eve","owner":"codex:2"}`)}, "  committed 3f9a1c2"},
		{"skipped by the agent", []event{
			ev("task.state_changed", "T1", `{"from":"testing","to":"awaiting-approval","skipApproval":"tooltip text only"}`),
			ev("task.approved", "T1", `{"commit":"3f9a1c2aa","approvedBy":"service:workreg","owner":"codex:2"}`)}, `  committed 3f9a1c2 · approval skipped: "tooltip text only"`},
		{"auto", []event{ev("task.approved", "T1", `{"commit":"3f9a1c2aa","approvedBy":"service:workreg","owner":"codex:2"}`)}, "  committed 3f9a1c2 · approval skipped (auto)"},
	} {
		if got := approvalNote(tc.events, tc.events[len(tc.events)-1]); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTimelineShowsCompileOnlyAsApproval(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var events []event
	for i, r := range []struct{ typ, body string }{
		{"task.claimed", `{"task":{"id":"T1","owner":"codex:2","state":"implementing"}}`},
		{"task.state_changed", `{"from":"implementing","to":"awaiting-test"}`},
		{"task.state_changed", `{"from":"awaiting-test","to":"awaiting-approval"}`},
	} {
		events = append(events, event{Seq: int64(i + 1), TS: at.Add(time.Duration(i) * time.Minute), Type: r.typ, Task: "T1", Data: json.RawMessage(r.body)})
	}
	var labels []string
	lanes, _ := buildTimeline(events, nil)
	for _, s := range lanes[0].Spans {
		labels = append(labels, s.Label)
	}
	if got := strings.Join(labels, " → "); got != "work → wait → approval" {
		t.Errorf("agent lane: %s", got)
	}
}

// §6.5: timeline rows are agent lanes, one colored line each, with a short label at
// the right end of a span where it fits; the compile and the test turns cross every
// lane, named underneath.
func TestTimelineDrawing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return now.Add(time.Duration(s) * time.Second) }
	for _, tc := range []struct {
		name    string
		turnsAt int // seconds before now the test turns start
		keys    []string
		check   func(lines []string) string
	}{
		{"labels sit at the right end of their span", -60, nil, func(lines []string) string {
			if l := laneOf(lines, "Nova"); !strings.Contains(l, "━work│") {
				return "work is not right-aligned in its span"
			}
			return ""
		}},
		{"a label that does not fit is left out, never cut", -60, nil, func(lines []string) string {
			if strings.Contains(strings.Join(lines, "\n"), "…") || strings.Contains(laneOf(lines, "Nova"), "wa") && !strings.Contains(laneOf(lines, "Nova"), "wait") {
				return "a label was cut"
			}
			return ""
		}},
		{"/labels hides the text", -60, []string{"/", "l", "a", "enter"}, func(lines []string) string {
			if l := laneOf(lines, "Nova"); len(l) < 14 || strings.ContainsAny(l[14:], "abcdefghijklmnopqrstuvwxyz") {
				return "text left in " + l
			}
			return ""
		}},
		{"/legend hides the legend", -60, []string{"/", "l", "e", "g", "enter"}, func(lines []string) string {
			if strings.Contains(strings.Join(lines, "\n"), "● work") {
				return "legend still shown"
			}
			return ""
		}},
		{"the legend names the colors", -60, nil, func(lines []string) string {
			if !strings.Contains(strings.Join(lines, "\n"), "● work  ● wait  ● approval  ● compile  ● testing") {
				return "legend missing"
			}
			return ""
		}},
		{"markers cross every lane", -60, nil, func(lines []string) string {
			for _, name := range []string{"Nova", "Pixel"} {
				if strings.Count(laneOf(lines, name), "┃") != 2 { // the compile start, and its end where the turns start
					return "markers missing in " + name
				}
			}
			return ""
		}},
		{"starts are named under their markers", -60, nil, func(lines []string) string {
			if row := markerRow(lines); !strings.Contains(row, "compile") || !strings.Contains(row, "test") {
				return "want compile and test under the markers: " + row
			}
			return ""
		}},
		{"a name without room becomes its letter", -110, nil, func(lines []string) string {
			if row := markerRow(lines); strings.Contains(row, "comp") || !strings.Contains(row, "┃ c ┃") || !strings.Contains(row, "tests") {
				return "want c, then tests: " + row
			}
			return ""
		}},
		{"a thin line joins the markers above the names", -60, nil, func(lines []string) string {
			if line := []rune(lineRow(lines)); !strings.Contains(string(line), "┃────") || strings.ContainsAny(string(line), "━▔¯") {
				return "want ┃──┃── : " + string(line)
			}
			return ""
		}},
		{"names sit centered between their markers", -60, nil, func(lines []string) string {
			line, names := []rune(lineRow(lines)), []rune(markerRow(lines))
			first := slices.Index(line, '┃')
			second := first + 1 + slices.Index(line[first+1:], '┃')
			if n := []rune(markerRow(lines)); first < 0 || n[first] != '┃' || n[second] != '┃' {
				return "markers do not reach the names: " + string(n)
			}
			mid := strings.Index(string(names), "compile")
			if mid < 0 {
				return "no compile name"
			}
			mid = len([]rune(string(names)[:mid]))
			if before, after := mid-first-1, second-(mid+len("compile")); first < 0 || second <= first || before-after > 1 || after-before > 1 {
				return fmt.Sprintf("compile not centered between %d and %d: %s", first, second, string(names))
			}
			return ""
		}},
		{"lanes do not name the compile; a turn is testing", -60, nil, func(lines []string) string {
			if l := laneOf(lines, "Nova") + laneOf(lines, "Pixel"); strings.Contains(l, "compile") || !strings.Contains(l, "testing") {
				return "lanes: " + l
			}
			return ""
		}},
		{"nothing is selected until an arrow", -60, nil, func(lines []string) string {
			if all := strings.Join(lines, "\n"); strings.Contains(all, "SELECTED SPAN") || strings.Contains(all, "- -") {
				return "a span is selected"
			}
			return ""
		}},
		{"the selected span is a cut line with its label in capitals", -60, []string{"left", "left", "left"}, func(lines []string) string {
			if l := laneOf(lines, "Nova"); !strings.Contains(l, "- - ") || !strings.Contains(l, "TESTING") {
				return "selected: " + l
			}
			return ""
		}},
		{"esc clears the selection", -60, []string{"left", "esc"}, func(lines []string) string {
			if strings.Contains(strings.Join(lines, "\n"), "SELECTED SPAN") {
				return "still selected"
			}
			return ""
		}},
		{"a marker stands in for the end mark", -60, nil, func(lines []string) string {
			if strings.Contains(laneOf(lines, "Nova")+laneOf(lines, "Pixel"), "│┃") {
				return "doubled end"
			}
			return ""
		}},
		{"a name shortens before it becomes a letter", -100, nil, func(lines []string) string {
			if row := markerRow(lines); strings.Contains(row, "compile") || !strings.Contains(row, " comp ") {
				return "want comp: " + row
			}
			return ""
		}},
		{"a commit is a done mark between thin marks", -60, nil, func(lines []string) string {
			if !strings.Contains(laneOf(lines, "Pixel"), "│✓│") {
				return "no done mark: " + laneOf(lines, "Pixel")
			}
			return ""
		}},
	} {
		m := sendMonitor(newMonitor("timeline", nil), snapshotMsg(Snapshot{Now: now,
			Phases: []Span{{Start: at(-120), End: at(tc.turnsAt), Label: "Compile", Kind: "build"}, {Start: at(tc.turnsAt), Label: "Test turns", Kind: "test"}},
			Timeline: []Lane{
				{Name: "Nova", Spans: []Span{{Start: at(-230), End: at(-150), Label: "work", Kind: "work"}, {Start: at(-150), End: at(-148), Label: "wait", Kind: "wait"}, {Start: at(-148), End: at(-120), Label: "compile", Kind: "build"}, {Start: at(-120), Label: "testing", Kind: "test"}}},
				{Name: "Pixel", Spans: []Span{{Start: at(-200), End: at(-120), Label: "work", Kind: "work"}, {Start: at(-120), End: at(-30), Label: "approval", Kind: "approval"}, {Start: at(-30), End: at(-30), Label: "done", Kind: "done"}, {Start: at(-30), Label: "idle", Kind: "idle"}}},
			}}))
		for _, key := range tc.keys {
			m = sendMonitor(m, monitorKey(key))
		}
		if problem := tc.check(strings.Split(plain(m), "\n")); problem != "" {
			t.Errorf("%s: %s\n%s", tc.name, problem, plain(m))
		}
	}
}

func laneOf(lines []string, name string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, name) {
			return l
		}
	}
	return ""
}

// lineRow is the thin line under the lanes, and markerRow the names under it.
func lineRow(lines []string) string { return rowAfterLanes(lines, 1) }

func markerRow(lines []string) string { return rowAfterLanes(lines, 2) }

func rowAfterLanes(lines []string, n int) string {
	for i, l := range lines {
		if strings.HasPrefix(l, "Pixel") && i+n < len(lines) {
			return lines[i+n]
		}
	}
	return ""
}
