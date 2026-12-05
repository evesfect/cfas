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
	zoom := monitorZooms[m.zoom]
	refs, index := m.spanRefs()
	mode := "LIVE"
	if !m.focus.start.IsZero() && index >= 0 && m.spanKey(refs[index]).start.Equal(m.focus.start) {
		mode = "HISTORY"
	}
	status := m.paint(" "+mode+" ", monitorCyan, true) + m.dim("  "+zoom.label)
	title := m.paint("SCHEDULER TIMELINE", "", true)
	if w < 32 && w >= 14 {
		title = m.paint("TIMELINE", "", true)
	}
	rows := []string{monitorRow(title, status, w)}
	if h == 1 {
		return rows
	}
	if index < 0 {
		return append(rows, m.dim("No spans reported"))
	}
	selected := refs[index]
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
	detailRoom := h - 1
	if w >= 22 {
		detailRoom -= min(2, len(m.snapshot.Timeline))
	}
	detail := m.spanDetail(selected, start, end, w, max(0, detailRoom))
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
	for i := 0; i < min(room, len(m.snapshot.Timeline)); i++ {
		lane := i
		if i >= 2 && i == room-1 && selected.lane >= room {
			lane = selected.lane
		}
		rows = append(rows, m.timelineLane(m.snapshot.Timeline[lane], start, end, gutter, plot, selected.lane == lane, selected.index))
	}
	if h-len(rows) > len(detail) && w >= 65 {
		legend := m.spanStyle(" WORK ", "work") + " " + m.spanStyle(" WAIT ", "wait") + " " + m.spanStyle(" COMPILE / SETUP ", "build") + " " + m.spanStyle(" EDITOR TURN ", "test") + m.dim("   · No recorded span")
		rows = append(rows, monitorRow(legend, m.dim("↑↓ zoom  ←→ inspect"), w))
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

func (m monitorModel) timelineLane(lane Lane, start, end time.Time, gutter, plot int, selected bool, focus int) string {
	label := monitorText(lane.Name)
	if lane.Kind != "" {
		label += m.dim(" " + monitorText(lane.Kind))
	}
	out := monitorPad(label, gutter) + m.dim("│")
	// Paint in cell space so every lane uses exactly the same timestamp projection.
	owners := make([]int, plot)
	position := func(t time.Time) int {
		return int(float64(t.Sub(start)) / float64(end.Sub(start)) * float64(plot))
	}
	for i, span := range lane.Spans {
		if !validMonitorSpan(span) {
			continue
		}
		until := span.End
		if until.IsZero() {
			until = span.ObservedUntil
			if until.IsZero() {
				until = end
			}
		}
		if until.Before(span.Start) || span.Start.After(end) || until.Before(start) || (until.Equal(start) && span.Start.Before(start)) {
			continue
		}
		left := max(0, min(plot-1, position(span.Start)))
		right := min(plot, max(left+1, position(until)))
		for j := left; j < right; j++ {
			owners[j] = i + 1
		}
	}
	for from := 0; from < plot; {
		owner := owners[from]
		to := from + 1
		for to < plot && owners[to] == owner {
			to++
		}
		width := to - from
		if owner == 0 {
			out += m.spanStyle(strings.Repeat("·", width), "idle")
		} else {
			span := lane.Spans[owner-1]
			text := monitorText(span.Label)
			if selected && owner-1 == focus {
				text = "› " + text
			}
			if width > ansi.StringWidth(text)+1 {
				text = " " + text
			}
			separator := ""
			if to < plot && width > 3 {
				width--
				separator = m.dim("│")
			}
			text = ansi.Truncate(text, width, "…")
			if gap := width - ansi.StringWidth(text); gap > 0 {
				text += " " + strings.Repeat("━", gap-1)
			}
			out += m.spanStyle(text, span.Kind) + separator
		}
		from = to
	}
	return out + m.paint("│", monitorCyan, false)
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
