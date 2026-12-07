package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

var monitorZooms = [...]struct {
	window time.Duration
	label  string
}{
	{time.Minute, "1m"}, {2 * time.Minute, "2m"}, {4 * time.Minute, "4m"},
	{8 * time.Minute, "8m"}, {16 * time.Minute, "16m"}, {30 * time.Minute, "30m"},
	{time.Hour, "1h"}, {4 * time.Hour, "4h"}, {24 * time.Hour, "24h"},
}

type monitorSpanRef struct {
	lane, index int
	span        Span
}

type monitorSpanKey struct {
	name, kind, label string
	start             time.Time
}

func (m monitorModel) spanKey(r monitorSpanRef) monitorSpanKey {
	lane := m.snapshot.Timeline[r.lane]
	return monitorSpanKey{lane.Name, lane.Kind, r.span.Label, r.span.Start}
}

func validMonitorSpan(s Span) bool {
	return !s.Start.IsZero() && (s.End.IsZero() || !s.End.Before(s.Start))
}

func (m monitorModel) spanRefs() ([]monitorSpanRef, int) {
	var refs []monitorSpanRef
	for li, lane := range m.snapshot.Timeline {
		for si, span := range lane.Spans {
			if validMonitorSpan(span) {
				refs = append(refs, monitorSpanRef{li, si, span})
			}
		}
	}
	// At identical timestamps, inspect scheduler lanes after agent lanes.
	slices.SortStableFunc(refs, func(a, b monitorSpanRef) int {
		if cmp := a.span.Start.Compare(b.span.Start); cmp != 0 {
			return cmp
		}
		return b.lane - a.lane
	})
	for i, ref := range refs {
		key := m.spanKey(ref)
		if key.name == m.focus.name && key.kind == m.focus.kind && key.label == m.focus.label && key.start.Equal(m.focus.start) {
			return refs, i
		}
	}
	return refs, len(refs) - 1
}

func (m *monitorModel) moveTimeline(key string) {
	switch key {
	case "up":
		m.zoom = max(0, m.zoom-1)
	case "down":
		m.zoom = min(len(monitorZooms)-1, m.zoom+1)
	case "left", "right":
		refs, index := m.spanRefs()
		if len(refs) == 0 {
			return
		}
		if !m.inspecting { // the first press selects the latest span
			m.inspecting, m.focus = true, monitorSpanKey{}
			return
		}
		if key == "left" {
			index = max(0, index-1)
		} else {
			index = min(len(refs)-1, index+1)
		}
		m.focus = monitorSpanKey{}
		if index < len(refs)-1 {
			m.focus = m.spanKey(refs[index])
		}
	}
}

func (m monitorModel) timeline(w, h int) []string {
	return m.timelineRows(w, h, "TIMELINE")
}

func (m monitorModel) timelineRows(w, h int, title string) []string {
	zoom := monitorZooms[m.zoom]
	refs, index := m.spanRefs()
	mode := "LIVE"
	if m.inspecting && !m.focus.start.IsZero() && index >= 0 && m.spanKey(refs[index]).start.Equal(m.focus.start) {
		mode = "HISTORY"
	}
	status := m.paint(" "+mode+" ", monitorCyan, true) + m.dim("  "+zoom.label)
	rows := []string{monitorRow(m.sectionTitle(title), status, w)}
	if h == 1 {
		return rows
	}
	if index < 0 {
		return append(rows, m.dim("No spans reported"))
	}
	selected := monitorSpanRef{lane: -1, index: -1}
	if m.inspecting {
		selected = refs[index]
	}
	now := m.snapshot.Now
	if now.IsZero() {
		for _, ref := range refs {
			if ref.span.Start.After(now) {
				now = ref.span.Start
			}
			if ref.span.End.After(now) {
				now = ref.span.End
			}
		}
	}
	end := now
	if mode == "HISTORY" && selected.span.Start.Before(now.Add(-zoom.window)) {
		end = selected.span.Start.Add(zoom.window * 3 / 4)
	}
	start := end.Add(-zoom.window)
	var detail []string
	if m.inspecting {
		detailRoom := h - 1
		if w >= 22 {
			detailRoom -= min(2, len(m.snapshot.Timeline))
		}
		detail = m.spanDetail(selected, start, end, w, max(0, detailRoom))
	}
	room := h - 1 - len(detail)
	if room <= 0 || w < 22 {
		return append(rows, detail...)
	}
	gutter := min(19, max(12, w/4))
	plot := w - gutter - 2
	if plot >= 20 && room >= 3 {
		rows = append(rows, m.timelineTicks(start, zoom.window, gutter, plot))
		room--
	}
	markers := phaseMarkers(m.snapshot.Phases, start, end, plot)
	words := m.phaseRow(m.snapshot.Phases, markers, start, end, gutter, plot)
	if room-len(words) < min(room, len(m.snapshot.Timeline)) {
		words = nil
	}
	room -= len(words)
	for i := 0; i < min(room, len(m.snapshot.Timeline)); i++ {
		lane := i
		if i == room-1 && selected.lane >= room {
			lane = selected.lane
		}
		rows = append(rows, m.timelineLane(m.snapshot.Timeline[lane], start, end, gutter, plot, selected.lane == lane, selected.index, markers))
	}
	rows = append(rows, words...)
	if !m.hideLegend {
		rows = append(rows, m.legend(w, h-len(rows)-len(detail))...)
	}
	return append(rows, detail...)
}

func (m monitorModel) timelineTicks(start time.Time, window time.Duration, gutter, plot int) string {
	r := monitorPad(m.dim("TIME"), gutter+1)
	divisions := min(4, plot/10)
	for i := range divisions {
		width := (i+1)*plot/divisions - i*plot/divisions
		tick := start.Add(window * time.Duration(i) / time.Duration(divisions))
		r += monitorPad(m.dim("┊"+tick.Format("15:04:05")), width)
	}
	return r
}

// timelineLane draws a lane as one colored line, by the kind of each span, with a
// thin mark where a span ends. A span's short label sits at its right end where it
// fits, and is left out where it does not; the compile color needs none. The
// selected span is a cut line with its label in capitals, a commit is a done mark,
// and markers cross every lane where a compile or the test turns start or end.
func (m monitorModel) timelineLane(lane Lane, start, end time.Time, gutter, plot int, selected bool, focus int, markers map[int]phaseMarker) string {
	label := monitorText(lane.Name)
	kind := monitorText(lane.Kind)
	if kind != "" && ansi.StringWidth(label)+1+ansi.StringWidth(kind) <= gutter {
		label += m.dim(" " + kind)
	}
	owners := make([]int, plot)
	lefts := make([]int, len(lane.Spans))
	for i, span := range lane.Spans {
		left, right, ok := spanCells(span, start, end, plot)
		lefts[i] = -1
		if !ok {
			continue
		}
		lefts[i] = left
		for j := left; j < right; j++ {
			owners[j] = i + 1
		}
	}
	// A span shorter than a column keeps its first column.
	for i, left := range lefts {
		if left >= 0 && !slices.Contains(owners, i+1) {
			owners[left] = i + 1
		}
	}
	cells := make([]string, plot)
	plain := make([]bool, plot) // cells a label may cover
	for from := 0; from < plot; {
		to := from + 1
		for to < plot && owners[to] == owners[from] {
			to++
		}
		owner := owners[from]
		var span Span
		if owner != 0 {
			span = lane.Spans[owner-1]
		}
		chosen := selected && owner-1 == focus
		for c := from; c < to; c++ {
			switch {
			case markers[c].kind != "":
				cells[c] = m.spanStyle("┃", markers[c].kind)
			case owner == 0:
				cells[c] = m.dim("·")
			case span.Kind == "done":
				cells[c] = "✓"
			case c == from && from > 0 && owners[from-1] != 0 && lane.Spans[owners[from-1]-1].Kind == "done":
				cells[c] = m.dim("│") // the done mark stands between two thin marks
			case c == to-1 && !span.End.IsZero() && to-from > 1 && markers[to].kind == "": // a marker already ends it
				cells[c] = m.dim("│")
			case chosen && (c-from)%2 == 1:
				cells[c] = " "
				plain[c] = true
			case chosen:
				cells[c] = m.spanStyle("-", span.Kind)
				plain[c] = true
			default:
				cells[c] = m.spanStyle("━", span.Kind)
				plain[c] = true
			}
		}
		text := []rune(monitorText(span.Label))
		if chosen {
			text = []rune(strings.ToUpper(string(text)))
		}
		last := to
		for last > from && !plain[last-1] {
			last--
		}
		// The label needs a line cell before it, and no marker or end mark under it.
		at := last - len(text)
		if !m.hideLabels && owner != 0 && span.Kind != "build" && span.Kind != "done" && len(text) > 0 && at > from && !slices.Contains(plain[at:last], false) {
			for k, r := range text {
				cells[at+k] = m.spanStyle(string(r), span.Kind)
			}
		}
		from = to
	}
	return monitorPad(label, gutter) + m.dim("│") + strings.Join(cells, "") + m.paint("│", monitorCyan, false)
}

// spanCells is the columns [left, right) a span covers in the window, at least one.
func spanCells(span Span, start, end time.Time, plot int) (int, int, bool) {
	if !validMonitorSpan(span) {
		return 0, 0, false
	}
	until := span.End
	if until.IsZero() {
		until = span.ObservedUntil
		if until.IsZero() {
			until = end
		}
	}
	if span.Start.After(end) || until.Before(start) || (until.Equal(start) && span.Start.Before(start)) {
		return 0, 0, false
	}
	position := func(t time.Time) int {
		return int(float64(t.Sub(start)) / float64(end.Sub(start)) * float64(plot))
	}
	left := max(0, min(plot-1, position(span.Start)))
	return left, min(plot, max(left+1, position(until))), true
}

type phaseMarker struct{ kind string }

// phaseMarkers are the columns where the round's compiles and test turns start and end.
func phaseMarkers(phases []Span, start, end time.Time, plot int) map[int]phaseMarker {
	markers := map[int]phaseMarker{}
	for _, span := range phases {
		if !markedPhase(span) {
			continue
		}
		left, right, ok := spanCells(span, start, end, plot)
		if !ok {
			continue
		}
		if !span.End.IsZero() && right < plot {
			if _, taken := markers[right]; !taken {
				markers[right] = phaseMarker{span.Kind}
			}
		}
		if !span.Start.Before(start) {
			markers[left] = phaseMarker{span.Kind}
		}
	}
	return markers
}

func markedPhase(span Span) bool { return span.Label == "Compile" || span.Label == "Test turns" }

// phaseRow continues the markers under the lanes on a thin line and through the row
// under it, which names each compile and test turns centered between its markers:
// the longest of compile, comp, c or tests, test, t that fits.
func (m monitorModel) phaseRow(phases []Span, markers map[int]phaseMarker, start, end time.Time, gutter, plot int) []string {
	cells := slices.Repeat([]string{" "}, plot)
	names := slices.Repeat([]string{" "}, plot)
	named := false
	for _, span := range phases {
		if !markedPhase(span) {
			continue
		}
		left, right, ok := spanCells(span, start, end, plot)
		if !ok {
			continue
		}
		named = true
		for c := left; c < right; c++ {
			cells[c] = m.spanStyle("─", span.Kind)
		}
		from := left
		if _, marked := markers[left]; marked {
			from++
		}
		for _, name := range map[string][]string{"Compile": {"compile", "comp", "c"}, "Test turns": {"tests", "test", "t"}}[span.Label] {
			if len(name)+2 <= right-from {
				at := from + (right-from-len(name))/2
				for k, r := range name {
					names[at+k] = m.spanStyle(string(r), span.Kind)
				}
				break
			}
		}
	}
	for c, marker := range markers {
		cells[c] = m.spanStyle("┃", marker.kind)
		names[c] = cells[c]
	}
	if !named {
		return nil
	}
	pad := strings.Repeat(" ", gutter+1)
	return []string{pad + strings.Join(cells, ""), pad + strings.Join(names, "")}
}

func (m monitorModel) spanStyle(label, kind string) string {
	switch kind {
	case "wait":
		return m.paint(label, monitorWarn, false)
	case "run":
		return m.paint(label, "4", true)
	case "test":
		return m.paint(label, monitorCyan, true)
	case "build":
		return m.paint(label, "5", true)
	case "approval":
		return m.paint(label, "1", true)
	case "work":
		return m.paint(label, "4", false)
	default:
		return m.dim(label)
	}
}

func (m monitorModel) spanDetail(ref monitorSpanRef, start, end time.Time, w, h int) []string {
	s := ref.span
	label := monitorText(s.Label)
	lane := monitorText(m.snapshot.Timeline[ref.lane].Name)
	when := "15:04:05"
	location := end.Location()
	last := s.End
	if last.IsZero() {
		last = s.ObservedUntil
	}
	localStart, localEnd := s.Start.In(location), last.In(location)
	if start.Format("2006-01-02") != end.Format("2006-01-02") || (!last.IsZero() && localStart.Format("2006-01-02") != localEnd.Format("2006-01-02")) {
		when = "Jan 02 15:04:05"
	}
	until := "now"
	if !s.End.IsZero() {
		until = localEnd.Format(when)
	} else if !s.ObservedUntil.IsZero() {
		until = "last observed " + localEnd.Format(when)
	}
	timing := fmt.Sprintf("%s–%s", localStart.Format(when), until)
	detail := monitorText(s.Detail)
	row := m.paint(timing, monitorWarn, false)
	if detail != "" {
		row += " · " + detail
	}
	if h >= 5 && w >= 50 {
		return m.panel("SELECTED SPAN  /  "+label+" · "+lane, []string{row}, w, 4)
	}
	compact := []string{m.paint(label, monitorCyan, true) + m.dim(" · "+lane), row}
	return compact[:min(h, len(compact))]
}

// legend names the timeline's colors, continuing on the next line where it does
// not fit; the key hint ends the last line when there is room for it.
func (m monitorModel) legend(w, room int) []string {
	var lines []string
	line, width := "", 0
	for _, item := range [...]struct{ kind, name string }{{"work", "work"}, {"wait", "wait"}, {"approval", "approval"}, {"build", "compile"}, {"test", "testing"}} {
		n := 2 + len(item.name)
		if width > 0 && width+2+n > w {
			lines, line, width = append(lines, line), "", 0
		}
		if width > 0 {
			line, width = line+"  ", width+2
		}
		line, width = line+m.spanStyle("●", item.kind)+" "+item.name, width+n
	}
	lines = append(lines, monitorRow(line, m.dim("↑↓ zoom  ←→ inspect"), w))
	return lines[:min(len(lines), max(0, room))]
}
