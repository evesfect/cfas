package monitor

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	lg "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Snapshot is the read-only state shown by the monitor.
type Snapshot struct {
	Agents                                        []Agent
	Workreg, Validator, Engine, Priority, Project string
	Approval, Testing                             string
	Round, Audit, Events, Attention               []string
	Holds                                         []Hold
	Timeline                                      []Lane
	// Phases are the round's compiles and test turns, marked across the timeline.
	Phases []Span
	Now    time.Time
}

// Hold is an active write restriction with an optional expiry.
type Hold struct {
	Detail    string
	ExpiresAt time.Time
}

// Agent summarizes a registered participant and any reason they need the user.
type Agent struct {
	ID, Name, Kind, Task, TaskTitle, Status, Detail string
	Reasons                                         []string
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
	closed            bool
	updates           <-chan Snapshot
	done              <-chan struct{}
	snapshot          Snapshot
	mainView, subview string
	picker            bool
	// hideLabels and hideLegend turn off the timeline's text and legend (/labels, /legend).
	hideLabels, hideLegend bool
	// choose is the policy (approval or testing) whose modes the picker lists.
	choose            string
	query             string
	selection, scroll int
	zoom              int
	focus             monitorSpanKey
	// inspecting is set by ←/→; until then no span is selected.
	inspecting bool
	control    Control
	// notice is what the last engine control did, shown until the next key.
	notice         string
	noticeWarn     bool
	options        Options
	views          []viewSpec
	tab            int
	editor         layoutEditor
	input          textinput.Model
	settingsEditor settingsEditor
	values         map[string]string
}

// Options connects layout preferences and the current project's settings.
type Options struct {
	Repo, LayoutPath string
	ReadSettings     func() (map[string]string, error)
	WriteSetting     func(id, value string) error
}

// Control runs one control (priority-user, priority-agents, approval-<mode>,
// testing-<mode>, run, abort, stop or end-turn) and says what it did. It is called
// off the UI goroutine.
type Control func(action string) (string, error)

func newMonitor(view string, updates <-chan Snapshot) monitorModel {
	m := monitorModel{w: 110, h: 24, updates: updates, mainView: "timeline", zoom: 2}
	switch view {
	case "agents", "round", "attention", "holds", "audit", "events", "help":
		m.subview = view
	default:
		m = m.openNamedView(view)
	}
	return m
}

// Run displays snapshots until the monitor is closed or ctx is canceled. control
// runs the engine controls; nil leaves them unavailable.
func Run(ctx context.Context, in io.Reader, out io.Writer, view string, updates <-chan Snapshot, control Control, options ...Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newMonitor(view, updates)
	m.done, m.control = ctx.Done(), control
	if len(options) > 0 {
		m.options = options[0]
		views, err := loadLayout(m.options.LayoutPath)
		if err != nil {
			m.notice, m.noticeWarn = "Layout: "+err.Error(), true
		} else if m.options.LayoutPath != "" {
			m.views = views
		}
		if m.views != nil && m.subview == "" {
			m.activateView(0)
		}
	}
	if view != "" {
		m = m.openNamedView(view)
		if m.subview == "" && !strings.EqualFold(view, m.viewsOrDefault()[m.tab].Name) && view != "overview" && view != "timeline" {
			return fmt.Errorf("unknown monitor view %q", view)
		}
	}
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
		m.input.SetWidth(max(1, m.w-ansi.StringWidth(m.input.Prompt)))
		if m.pickingRule() {
			m.settingsEditor.files.SetHeight(max(1, m.settingsFileRoom()))
		}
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
	case settingsSaved:
		if msg.err != nil {
			m.notice, m.noticeWarn = msg.err.Error(), true
		} else {
			if m.values == nil {
				m.values = make(map[string]string)
			}
			m.values[msg.id] = msg.value
			m.notice, m.noticeWarn = "Saved to cfas.yaml · restart to apply", false
		}
		m.settingsEditor.notice = m.notice
	default:
		if m.pickingRule() {
			var cmd tea.Cmd
			m.settingsEditor.files, cmd = m.settingsEditor.files.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

const (
	monitorLine  = "8"
	monitorMute  = "8"
	monitorCyan  = "6"
	monitorWarn  = "3"
	monitorAlert = "9"
	monitorOK    = "2"
)

func (m monitorModel) paint(s, foreground string, bold bool) string {
	style := lg.NewStyle().Bold(bold)
	if foreground != "" {
		style = style.Foreground(lg.Color(foreground))
	}
	return style.Render(s)
}

func (m monitorModel) dim(s string) string { return m.paint(s, monitorMute, false) }

func (m monitorModel) sectionTitle(title string) string {
	foreground := ""
	switch title {
	case "AGENTS", "ROUND", "HOLDS", "TIMELINE":
		foreground = monitorCyan
	case "NEEDS YOU":
		foreground = monitorCyan
		if m.attentionCount() > 0 {
			foreground = monitorAlert
		}
	}
	return m.paint(title, foreground, true)
}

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
	body := []string{m.sectionTitle(title)}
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
	b := lg.NewStyle().Width(w).Padding(0, 1).Border(lg.NormalBorder()).BorderForeground(lg.Color(monitorLine))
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
	if w <= 0 || h <= 0 {
		return nil
	}
	timeline := m.overviewCanDrawTimeline(w)
	var rows []string
	if w >= 80 {
		right := max(36, w/3)
		left := w - right - 3
		if w >= 84 && left < 48 {
			left, right = 48, w-51
		}
		agents := m.overviewAgentRows(left, h)
		side := m.overviewAttentionRows(right, h)
		side = m.overviewRound(side, right, h, timeline && h-len(agents) >= overviewTimelineHeight)
		for i := range max(len(agents), len(side)) {
			var a, b string
			if i < len(agents) {
				a = agents[i]
			}
			if i < len(side) {
				b = side[i]
			}
			rows = append(rows, monitorPad(a, left)+m.dim(" │ ")+b)
		}
	} else {
		agentRoom := h
		if h >= 4 {
			agentRoom -= 2
		}
		rows = m.overviewAgentRows(w, agentRoom)
		if h >= 4 {
			rows = append(rows, m.overviewAttentionRows(w, h-len(rows))...)
		}
		rows = m.overviewRound(rows, w, h, timeline)
	}
	if room := h - len(rows); timeline && room >= overviewTimelineHeight {
		rows = append(rows, m.overviewRule(w))
		rows = append(rows, m.timelineRows(w, room-1, "TIMELINE")...)
	}
	return rows
}

func (m monitorModel) services(w int, labels bool) []string {
	var rows []string
	var row string
	for _, service := range [...]struct{ name, status string }{
		{"Workreg", m.snapshot.Workreg}, {"Validator", m.snapshot.Validator}, {"Editor", m.snapshot.Engine},
	} {
		dot, color := "●", "1"
		if !m.closed && service.status == "up" {
			color = monitorOK
		}
		indicator := m.paint(dot, color, false)
		if labels && w >= len("Validator")+2 {
			indicator += " " + service.name
		}
		if row != "" && ansi.StringWidth(row)+1+ansi.StringWidth(indicator) > w {
			rows = append(rows, row)
			row = ""
		}
		if row != "" {
			row += " "
		}
		row += indicator
	}
	return append(rows, row)
}

func (m monitorModel) footer(w int) string {
	hint := "/ commands"
	if w >= 62 {
		hint = "/ commands  ? help"
	}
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
	// Narrow windows drop testing first, then approval; priority stays.
	left := ""
	for _, mode := range [][2]string{{"priority", m.snapshot.Priority}, {"approval", m.snapshot.Approval}, {"testing", m.snapshot.Testing}} {
		if mode[1] == "" {
			continue
		}
		next := mode[0] + ":" + monitorText(mode[1])
		if left != "" {
			next = left + "  " + next
		}
		if ansi.StringWidth(next) > budget {
			break
		}
		left = next
	}
	return monitorRow(m.dim(left), m.paint(hint, monitorCyan, true), w)
}

func (m monitorModel) bodyRoom() int {
	rows, _, bottom := m.chrome()
	return max(0, m.h-len(rows)-bottom)
}

func (m monitorModel) chrome() ([]string, []monitorHit, int) {
	w, h := m.w, m.h
	var rows []string
	var hits []monitorHit
	services := m.services(w, true)
	bottom := 0
	if h >= 3 {
		bottom = 1
	}
	if h >= 7 {
		heading := m.paint(" CFAS ", monitorCyan, true)
		if m.snapshot.Project != "" {
			heading += "  " + monitorText(m.snapshot.Project)
		}
		if len(services) == 1 && ansi.StringWidth(heading)+ansi.StringWidth(services[0])+1 <= w {
			rows = append(rows, monitorRow(heading, services[0], w))
		} else {
			rows = append(append(rows, heading), services...)
		}
	} else {
		room := h - 1 // Keep the footer, or a body row when there is no footer.
		if m.picker {
			room = h - bottom - 1 // Keep the selected command visible.
		}
		if len(services) > room {
			services = m.services(w, false)
		}
		if len(services) <= room {
			rows = append(rows, services...)
		}
	}
	if h >= 5 && len(rows)+bottom+1 < h {
		tabs, targets := m.layoutTabs(w, len(rows))
		rows = append(rows, tabs)
		hits = append(hits, targets...)
	}
	return rows, hits, bottom
}

func (m monitorModel) View() tea.View {
	w, h := m.w, m.h
	rows, hits, bottom := m.chrome()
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
