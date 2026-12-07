package monitor

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const overviewTimelineHeight = 3 // Separator, heading and at least one lane.

func (m monitorModel) overviewRule(w int) string {
	return m.dim(strings.Repeat("─", w))
}

func (m monitorModel) overviewAgentRows(w, h int) []string {
	rows := []string{monitorFit(m.sectionTitle("AGENTS")+m.dim(fmt.Sprintf("  /  %d", len(m.snapshot.Agents))), w)}
	if h == 1 {
		return rows
	}
	if len(m.snapshot.Agents) == 0 {
		return append(rows, monitorFit(m.dim("No agents reported"), w))
	}
	nameWidth := 7
	const activityWidth = 10
	if w >= 52 {
		nameWidth = 16
		if h >= 3 {
			rows = append(rows, m.dim(monitorPad("AGENT", nameWidth)+monitorPad("ACTIVITY", activityWidth)+"TASK"))
		}
	}
	activities := m.overviewActivities()
	for _, a := range m.snapshot.Agents[:min(h-len(rows), len(m.snapshot.Agents))] {
		name := a.Name
		if name == "" {
			name = a.ID
		}
		label := m.paint(monitorText(name), "", true)
		if nameWidth > 7 && a.Kind != "" {
			label += m.dim(" " + monitorText(a.Kind))
		}
		task := monitorText(a.Task)
		width := nameWidth
		if task != "" {
			width = min(width, max(2, w-ansi.StringWidth(task)))
		}
		row := monitorPad(label, width-1) + " "
		if w >= width+activityWidth+max(6, ansi.StringWidth(task)) {
			activity := activities[[2]string{name, a.Kind}]
			if activity == "" {
				activity = "—"
			}
			row += monitorPad(activity, activityWidth)
		}
		row += m.paint(task, monitorCyan, false)
		if a.TaskTitle != "" {
			row += " " + monitorText(a.TaskTitle)
		}
		rows = append(rows, monitorFit(row, w))
	}
	return rows
}

func (m monitorModel) overviewActivities() map[[2]string]string {
	if m.closed {
		return nil
	}
	activities := make(map[[2]string]string, len(m.snapshot.Timeline))
	for _, lane := range m.snapshot.Timeline {
		key := [2]string{lane.Name, lane.Kind}
		if _, present := activities[key]; present {
			// Reused names must not make an older lane look like the current agent.
			activities[key] = ""
			continue
		}
		activities[key] = ""
		for _, s := range slices.Backward(lane.Spans) {
			if validMonitorSpan(s) && !s.Start.After(m.snapshot.Now) && s.End.IsZero() && s.ObservedUntil.IsZero() {
				if s.Label != "unknown" {
					activities[key] = monitorText(s.Label)
				}
				break
			}
		}
	}
	return activities
}

func (m monitorModel) overviewAttentionRows(w, h int) []string {
	rows := []string{m.sectionTitle("NEEDS YOU") + m.dim(fmt.Sprintf("  /  %d", m.attentionCount()))}
	rows = append(rows, m.attentionLines(false, w)...)
	rows = rows[:min(h, len(rows))]
	for i, row := range rows {
		rows[i] = monitorFit(row, w)
	}
	return rows
}

func (m monitorModel) overviewRound(rows []string, w, h int, reserveTimeline bool) []string {
	room := h - len(rows)
	if reserveTimeline && room >= 2+overviewTimelineHeight {
		room -= overviewTimelineHeight
	}
	if room < 2 {
		return rows
	}
	if room >= 3 {
		rows = append(rows, m.overviewRule(w))
		room--
	}
	rows = append(rows, m.sectionTitle("ROUND"))
	round := m.dataRows(m.snapshot.Round, "No round reported")
	for _, row := range round[:min(room-1, len(round))] {
		rows = append(rows, monitorFit(row, w))
	}
	return rows
}

func (m monitorModel) overviewCanDrawTimeline(w int) bool {
	return w >= 22 && slices.ContainsFunc(m.snapshot.Timeline, func(l Lane) bool {
		return slices.ContainsFunc(l.Spans, validMonitorSpan)
	})
}
