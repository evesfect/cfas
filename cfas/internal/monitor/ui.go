package monitor

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	lg "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Snapshot is the read-only state shown by the monitor.
type Snapshot struct {
	Agents                                        []Agent
	Workreg, Validator, Engine, Priority, Project string
	Round, Audit, Events, Attention               []string
	Holds                                         []Hold
	Timeline                                      []Lane
	Now                                           time.Time
}

// Hold is an active write restriction with an optional expiry.
type Hold struct {
	Detail    string
	ExpiresAt time.Time
}

// Agent summarizes a registered participant and any reason they need the user.
type Agent struct {
	ID, Name, Kind, Task, Status, Detail string
	Reasons                              []string
}

// Lane groups related intervals on the shared timeline.
type Lane struct {
	Name, Kind string
	Spans      []Span
}

// Span is a timeline interval. A zero End means it is ongoing.
type Span struct {
	Start, End, ObservedUntil time.Time
	Label, Kind, Detail       string
}

type snapshotMsg Snapshot
type monitorDisconnected struct{}
type clockMsg time.Time

type monitorModel struct {
	w, h              int
	noColor, closed   bool
	updates           <-chan Snapshot
	done              <-chan struct{}
	snapshot          Snapshot
	mainView, subview string
	picker            bool
	query             string
	selection, scroll int
	zoom              int
	focus             monitorSpanKey
	control           Control
	// notice is what the last engine control did, shown until the next key.
	notice     string
	noticeWarn bool
}

// Control runs one engine control (priority-user, priority-agents, run, abort, stop
// or end-turn) and says what it did. It is called off the UI goroutine.
type Control func(action string) (string, error)

func newMonitor(view string, noColor bool, updates <-chan Snapshot) monitorModel {
	m := monitorModel{w: 110, h: 24, noColor: noColor, updates: updates, mainView: "overview", zoom: 2}
	switch view {
	case "timeline":
		m.mainView = view
	case "agents", "round", "attention", "holds", "audit", "events", "help":
		m.subview = view
	}
	return m
}

// Run displays snapshots until the monitor is closed or ctx is canceled. control
// runs the engine controls; nil leaves them unavailable.
func Run(ctx context.Context, in io.Reader, out io.Writer, view string, noColor bool, updates <-chan Snapshot, control Control) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newMonitor(view, noColor, updates)
	m.done, m.control = ctx.Done(), control
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithWindowSize(m.w, m.h)).Run()
	return err
}

func (m monitorModel) Init() tea.Cmd { return tea.Batch(m.waitForSnapshot(), monitorClock()) }

func monitorClock() tea.Cmd {
	return tea.Tick(time.Second, func(at time.Time) tea.Msg { return clockMsg(at) })
}

func (m monitorModel) waitForSnapshot() tea.Cmd {
	if m.updates == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case snapshot, ok := <-m.updates:
			if !ok {
				return monitorDisconnected{}
			}
			return snapshotMsg(snapshot)
		case <-m.done:
			return nil
		}
	}
}

func (m monitorModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = max(1, msg.Width), max(1, msg.Height)
	case snapshotMsg:
		m.snapshot = Snapshot(msg)
		return m, m.waitForSnapshot()
	case clockMsg:
		m.snapshot.Now = time.Time(msg)
		return m, monitorClock()
	case monitorDisconnected:
		m.closed = true
	case controlMsg:
		m.notice, m.noticeWarn = msg.text, msg.warn
	case tea.KeyPressMsg:
		return m.onKey(msg)
	case monitorClick:
		return m.openCommand(string(msg))
	}
	return m, nil
}

const (
	monitorLine = "8"
	monitorMute = "8"
	monitorCyan = "6"
	monitorWarn = "3"
	monitorOK   = "2"
)

func (m monitorModel) paint(s, foreground string, bold bool) string {
	if m.noColor {
		return s
	}
	style := lg.NewStyle().Bold(bold)
	if foreground != "" {
		style = style.Foreground(lg.Color(foreground))
	}
	return style.Render(s)
}

func (m monitorModel) dim(s string) string { return m.paint(s, monitorMute, false) }

func monitorText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

func monitorFit(s string, w int) string { return ansi.Truncate(s, max(0, w), "") }

func monitorPad(s string, w int) string {
	s = monitorFit(s, w)
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func monitorRow(left, right string, w int) string {
	if ansi.StringWidth(left)+ansi.StringWidth(right)+1 > w {
		return monitorFit(left, w)
	}
	return monitorPad(left, w-ansi.StringWidth(right)) + right
}

func (m monitorModel) panel(title string, lines []string, w, h int) []string {
	if h <= 0 {
		return nil
	}
	border := w >= 18 && h >= 4
	inner, rows := w, h
	if border {
		inner, rows = w-4, h-2
	}
	body := []string{m.paint(title, "", true)}
	cap := min(len(lines), rows-1)
	body = append(body, lines[:cap]...)
	if cap < len(lines) && cap > 1 {
		body[cap] = m.dim(fmt.Sprintf("+%d more", len(lines)-cap+1))
	}
	for i, line := range body {
		body[i] = monitorFit(line, inner)
	}
	if !border {
		return body
	}
	b := lg.NewStyle().Width(w).Padding(0, 1).Border(lg.NormalBorder())
	if !m.noColor {
		b = b.BorderForeground(lg.Color(monitorLine))
	}
	return strings.Split(b.Render(strings.Join(body, "\n")), "\n")
}

func (m monitorModel) attentionCount() int {
	count := len(m.snapshot.Attention)
	for _, agent := range m.snapshot.Agents {
		if len(agent.Reasons) > 0 {
			count++
		}
	}
	return count
}

func (m monitorModel) agentLines(details bool, width int) []string {
	var rows []string
	for _, agent := range m.snapshot.Agents {
		name := agent.Name
		if name == "" {
			name = agent.ID
		}
		r := monitorText(name)
		if agent.Kind != "" && width >= 18 {
			r += m.dim(" " + monitorText(agent.Kind))
		}
		statusColor := monitorCyan
		if len(agent.Reasons) > 0 {
			statusColor = monitorWarn
		}
		if agent.Task != "" && width >= 32 {
			r += m.dim("  " + monitorText(agent.Task))
		}
		if agent.Status != "" {
			r += m.paint("  "+monitorText(agent.Status), statusColor, false)
		}
		if details && agent.Detail != "" {
			rows = append(rows, r)
			r = m.dim("  " + monitorText(agent.Detail))
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return []string{m.dim("No agents reported")}
	}
	return rows
}

func (m monitorModel) attentionLines(details bool, w int) []string {
	var rows []string
	for _, line := range m.snapshot.Attention {
		rows = append(rows, m.paint(monitorText(line), monitorWarn, false))
	}
	for _, agent := range m.snapshot.Agents {
		if len(agent.Reasons) == 0 {
			continue
		}
		name := monitorText(agent.Name)
		if name == "" {
			name = monitorText(agent.ID)
		}
		reason := monitorText(agent.Reasons[0])
		if details {
			rows = append(rows, name)
			for _, reason := range agent.Reasons {
				rows = append(rows, m.paint("  "+monitorText(reason), monitorWarn, false))
			}
			if agent.Detail != "" {
				rows = append(rows, m.dim("  "+monitorText(agent.Detail)))
			}
		} else if available := w - ansi.StringWidth(reason) - 2; available > 0 {
			rows = append(rows, ansi.Truncate(name, available, "…")+"  "+m.paint(reason, monitorWarn, false))
		} else {
			rows = append(rows, m.paint(reason, monitorWarn, false))
		}
	}
	if len(rows) == 0 {
		return []string{m.dim("Nothing needs your attention")}
	}
	return rows
}

func (m monitorModel) dataRows(lines []string, empty string) []string {
	if len(lines) == 0 {
		return []string{m.dim(empty)}
	}
	rows := make([]string, len(lines))
	for i, line := range lines {
		rows[i] = monitorText(line)
	}
	return rows
}

func (m monitorModel) overview(w, h int) []string {
	agentTitle := fmt.Sprintf("AGENTS  /  %d", len(m.snapshot.Agents))
	attentionTitle := fmt.Sprintf("NEEDS YOU  /  %d", m.attentionCount())
	round := m.dataRows(m.snapshot.Round, "No round reported")
	if h < 6 {
		return m.panel(agentTitle, m.agentLines(false, w), w, h)
	}
	if w >= 72 {
		left := w * 55 / 100
		top := min(h-2, max(4, len(m.snapshot.Agents)+3))
		agents := m.panel(agentTitle, m.agentLines(false, w-4), w, top)
		room := h - len(agents)
		attention := m.panel(attentionTitle, m.attentionLines(false, left-4), left, room)
		round := m.panel("ROUND", round, w-left, room)
		both := lg.JoinHorizontal(lg.Top, strings.Join(attention, "\n"), strings.Join(round, "\n"))
		return append(agents, strings.Split(both, "\n")...)
	}
	agents := m.panel(agentTitle, m.agentLines(false, w-4), w, min(h-4, max(4, len(m.snapshot.Agents)+3)))
	room := h - len(agents)
	attention := m.panel(attentionTitle, m.attentionLines(false, w-4), w, min(room-2, max(4, m.attentionCount()+3)))
	return append(append(agents, attention...), m.panel("ROUND", round, w, room-len(attention))...)
}

func (m monitorModel) services(w int) string {
	if m.closed {
		if w < len("Connection stale") {
			return m.paint("stale", monitorWarn, false)
		}
		return m.paint("Connection stale", monitorWarn, false)
	}
	var full, short, issues []string
	for _, service := range [...]struct{ name, short, status string }{{"Workreg", "WR", m.snapshot.Workreg}, {"Validator", "VA", m.snapshot.Validator}, {"Editor last checked:", "ED last:", m.snapshot.Engine}} {
		status, color := monitorText(service.status), monitorWarn
		switch status {
		case "up":
			color = monitorOK
		case "", "connecting":
			status, color = "connecting", monitorMute
		}
		full = append(full, m.paint("●", color, false)+" "+service.name+" "+status)
		compact := m.paint(service.short+" "+status, color, false)
		short = append(short, compact)
		if status != "up" {
			issues = append(issues, compact)
		}
	}
	if r := strings.Join(full, "  "); ansi.StringWidth(r) <= w {
		return r
	}
	if r := strings.Join(short, " · "); ansi.StringWidth(r) <= w {
		return r
	}
	if len(issues) == 0 {
		return m.paint("Services up", monitorOK, false)
	}
	if m.snapshot.Workreg == m.snapshot.Validator && m.snapshot.Validator == m.snapshot.Engine {
		status := monitorText(m.snapshot.Workreg)
		if status == "" {
			status = "connecting"
		}
		return m.paint("Services "+status, monitorWarn, false)
	}
	return strings.Join(issues, " · ")
}

func (m monitorModel) footer(w int) string {
	count := m.attentionCount()
	color := monitorMute
	if count > 0 {
		color = monitorWarn
	}
	left := m.paint(fmt.Sprintf("%d need you", count), color, false)
	if w < 12 {
		return m.paint(fmt.Sprintf("%d! /", count), color, false)
	}
	hint := "/ commands"
	if w < 25 {
		hint = "/"
	}
	budget := w - ansi.StringWidth(hint) - 1
	if m.notice != "" {
		color := monitorOK
		if m.noticeWarn {
			color = monitorWarn
		}
		return monitorRow(monitorFit(m.paint(monitorText(m.notice), color, false), budget), m.paint(hint, monitorCyan, true), w)
	}
	if m.h < 7 {
		if room := budget - ansi.StringWidth(left) - 2; room > 0 {
			if health := m.services(room); ansi.StringWidth(health) <= room {
				left += "  " + health
			}
		}
	}
	if w >= 52 && m.snapshot.Priority != "" {
		left += m.dim("   Priority: " + monitorText(m.snapshot.Priority))
	}
	left = monitorFit(left, budget)
	return monitorRow(left, m.paint(hint, monitorCyan, true), w)
}

func (m monitorModel) View() tea.View {
	w, h := m.w, m.h
	var rows []string
	var hits []monitorHit
	if h >= 7 {
		heading := m.paint(" CFAS ", monitorCyan, true)
		if m.snapshot.Project != "" {
			heading += "  " + monitorText(m.snapshot.Project)
		}
		services := m.services(w)
		if ansi.StringWidth(heading)+ansi.StringWidth(services)+1 <= w {
			rows = append(rows, monitorRow(heading, services, w))
		} else {
			rows = append(rows, heading, services)
		}
	}
	if h >= 5 {
		tabs, targets := m.tabs(w, len(rows))
		rows = append(rows, tabs)
		hits = append(hits, targets...)
	}
	bottom := 0
	if h >= 3 {
		bottom = 1
	}
	room := h - len(rows) - bottom
	if m.picker {
		picker, targets := m.commandPicker(w, room)
		rows = append(rows, m.body(w, room-len(picker))...)
		for _, target := range targets {
			target.y += len(rows)
			hits = append(hits, target)
		}
		rows = append(rows, picker...)
	} else {
		rows = append(rows, m.body(w, room)...)
	}
	if bottom > 0 {
		for len(rows) < h-1 {
			rows = append(rows, "")
		}
		footer := m.footer(w)
		plain := ansi.Strip(monitorFit(footer, w))
		if slash := strings.LastIndexByte(plain, '/'); slash >= 0 {
			hits = append(hits, monitorHit{y: len(rows), left: ansi.StringWidth(plain[:slash]), right: w, action: "/"})
		}
		rows = append(rows, footer)
	}
	for i := range rows {
		rows[i] = monitorFit(rows[i], w)
	}
	v := tea.NewView(strings.Join(rows, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		click, ok := msg.(tea.MouseClickMsg)
		if !ok || click.Button != tea.MouseLeft {
			return nil
		}
		for _, hit := range hits {
			if click.Y == hit.y && click.X >= hit.left && click.X < hit.right {
				return func() tea.Msg { return monitorClick(hit.action) }
			}
		}
		return nil
	}
	return v
}
