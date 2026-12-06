package main

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	lg "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/evesfect/cfas/cfas/internal/monitor"
)

var agents = []struct{ name, kind, task, issue string }{
	{"Nova", "Claude", "T-148", "Texture import"},
	{"Rowan", "Codex", "T-135", "Player camera"},
	{"Iris", "Claude", "T-137", "Pickup effects"},
	{"Mika", "Codex", "T-142", "Scene ownership"},
}

var (
	switchTab = binding("tab", "tab", "switch view")
	commands  = binding("/", "/", "commands")
	quit      = binding("q", "q", "quit")
)

func binding(input, label, action string) key.Binding {
	return key.NewBinding(key.WithKeys(input), key.WithHelp(label, action))
}

type model struct {
	w, h, tab int
	page      string
	pager     viewport.Model
	timeline  monitor.TimelineView
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.pager.SetWidth(max(1, m.w))
		m.pager.SetHeight(max(1, m.h-len(m.header(m.w, m.h))-4))
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, quit) || msg.String() == "ctrl+c":
			return m, tea.Quit
		case key.Matches(msg, switchTab):
			m.tab, m.page = 1-m.tab, ""
			m.timeline.Move("esc")
		case key.Matches(msg, commands):
			m.page = "commands"
		case msg.String() == "esc":
			if m.page == "" {
				m.timeline.Move("esc")
			}
			m.page = ""
		case msg.String() == "e" || msg.String() == "a":
			m.page = "EVENTS"
			if msg.String() == "a" {
				m.page = "AUDIT"
			}
			m.pager.SetContent(logRows(m.page))
			m.pager.GotoTop()
		default:
			if m.page == "" && m.tab == 1 {
				m.timeline.Move(msg.String())
			}
			if m.page == "EVENTS" || m.page == "AUDIT" {
				var cmd tea.Cmd
				m.pager, cmd = m.pager.Update(msg)
				return m, cmd
			}
		}
	}
	return m, nil
}

func (m model) View() tea.View {
	v := tea.NewView(m.frame())
	v.AltScreen = true
	return v
}

func color(s, c string) string { return lg.NewStyle().Foreground(lg.Color(c)).Render(s) }
func heading(s string) string  { return lg.NewStyle().Bold(true).Render(s) }
func dim(s string) string      { return color(s, "8") }
func fit(s string, w int) string {
	return ansi.Truncate(s, max(0, w), "")
}
func pad(s string, w int) string {
	s = fit(s, w)
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}
func rule(w int) string { return dim(strings.Repeat("─", max(0, w))) }

func health(w int) []string {
	rows := []string{""}
	if w < 11 {
		return []string{color("● ● ●", "2")}
	}
	for _, service := range []string{"Workreg", "Validator", "Editor"} {
		item := color("●", "2") + " " + service
		last := len(rows) - 1
		switch {
		case rows[last] == "":
			rows[last] = item
		case ansi.StringWidth(rows[last])+2+ansi.StringWidth(item) <= w:
			rows[last] += "  " + item
		default:
			rows = append(rows, item)
		}
	}
	return rows
}

func agentRows(w int, snapshot monitor.Snapshot) []string {
	rows := []string{heading("AGENTS") + dim("  04")}
	nameWidth := 7
	if w >= 52 {
		nameWidth = 16
		rows = append(rows, dim(pad("AGENT", nameWidth)+pad("ACTIVITY", 10)+"TASK"))
	}
	activities := make(map[string]string, len(snapshot.Timeline))
	for _, lane := range snapshot.Timeline {
		for i := len(lane.Spans) - 1; i >= 0; i-- {
			s := lane.Spans[i]
			if !s.Start.After(snapshot.Now) && s.End.IsZero() && s.ObservedUntil.IsZero() {
				activities[lane.Name] = s.Label
				break
			}
		}
	}
	for _, a := range agents {
		name := heading(a.name)
		if nameWidth > 7 {
			name += " " + dim(a.kind)
		}
		row := pad(name, nameWidth)
		if activity := activities[a.name]; w >= nameWidth+16 {
			if activity == "" {
				activity = "—"
			}
			row += pad(activity, 10)
		}
		rows = append(rows, row+color(a.task, "6")+" "+a.issue)
	}
	return rows
}

func overview(w, h int) []string {
	snapshot := mockSnapshot()
	attention := []string{heading("NEEDS YOU") + color("  01", "3"), color("T-142", "3") + "  Which scene owns the pickup?"}
	round := []string{heading("ROUND 07"), "Compile passed · 18s", "Editor turn: Rowan / T-135", "Next: Iris / T-137"}
	var rows []string
	if w >= 80 {
		left := w - max(36, w/3) - 3
		if left < 48 && w >= 84 {
			left = 48
		}
		right := w - left - 3
		agent := agentRows(left, snapshot)
		side := append(append(attention, rule(right)), round...)
		rows = make([]string, max(len(agent), len(side)))
		for i := range rows {
			var a, b string
			if i < len(agent) {
				a = agent[i]
			}
			if i < len(side) {
				b = side[i]
			}
			rows[i] = pad(a, left) + dim(" │ ") + fit(b, right)
		}
	} else {
		rows = agentRows(w, snapshot)
		if h >= 4 {
			rows = rows[:min(len(rows), h-2)]
			rows = append(rows, attention...)
		}
		if h >= len(rows)+2 {
			rows = append(rows, rule(w))
			rows = append(rows, round...)
		}
	}
	room := h - len(rows)
	if preview := monitor.NewTimelineView(snapshot).Rows(w, room-1); len(preview) >= 3 {
		rows = append(rows, rule(w))
		rows = append(rows, preview...)
	}
	return rows
}

func (m model) header(w, h int) []string {
	if h < 6 {
		return []string{color("CFAS / MOCK", "6")}
	}
	tabs := "[Overview]  Timeline"
	if m.tab == 1 {
		tabs = " Overview  [Timeline]"
	}
	top := []string{color("CFAS", "6") + dim(" / MOCK · Starling (Unity)")}
	status := health(w)
	if len(status) == 1 && ansi.StringWidth(tabs)+2+ansi.StringWidth(status[0]) <= w {
		top = append(top, pad(heading(tabs), w-ansi.StringWidth(status[0]))+status[0])
	} else {
		top = append(append(top, heading(tabs)), status...)
	}
	return append(top, rule(w))
}

func (m model) frame() string {
	w, h := max(1, m.w), max(1, m.h)
	top := m.header(w, h)
	var body, bottom []string
	modes := "priority:agents"
	for _, next := range []string{"approval:auto", "testing:balanced"} {
		if ansi.StringWidth(modes)+2+ansi.StringWidth(next) > w {
			break
		}
		modes += "  " + next
	}
	if h >= 8 {
		hints := help.New()
		hints.SetWidth(w)
		keys := []key.Binding{switchTab, commands, quit}
		bottom = []string{dim(modes), hints.ShortHelpView(keys)}
	} else if h >= 4 {
		bottom = []string{dim(modes)}
	}
	room := max(0, h-len(top)-len(bottom))
	switch m.page {
	case "commands":
		body = []string{heading("COMMANDS · preview only"), "e    Events", "a    Audit", "Esc  Back", "q    Quit"}
	case "EVENTS", "AUDIT":
		p := m.pager
		p.SetHeight(max(1, room-2))
		body = append([]string{heading(m.page), dim("↑/↓ scroll · pgup/pgdn page · Esc back")}, strings.Split(p.View(), "\n")...)
	default:
		if m.tab == 0 {
			body = overview(w, room)
		} else {
			body = m.timeline.Rows(w, room)
		}
	}
	rows := append(top, body[:min(room, len(body))]...)
	for len(rows) < h-len(bottom) {
		rows = append(rows, "")
	}
	rows = append(rows, bottom...)
	rows = rows[:min(h, len(rows))]
	for i := range rows {
		rows[i] = fit(rows[i], w)
	}
	return strings.Join(rows, "\n")
}

func logRows(page string) string {
	if page == "AUDIT" {
		return "06:00  Approval mode: auto\n06:00  Testing mode: balanced\n06:00  Priority: agents"
	}
	rows := []string{"06:00  Workreg connected", "06:00  Validator connected", "06:00  Round 07 queued"}
	for i := range 24 {
		rows = append(rows, fmt.Sprintf("06:%02d  T-%03d  Mock activity report", i+1, 150+i))
	}
	return strings.Join(append(rows, "06:25  Round 07 compiled", "06:26  Rowan began Editor turn", "06:27  T-142  Mika asked which scene owns the pickup"), "\n")
}

func main() {
	pager := viewport.New(viewport.WithWidth(110), viewport.WithHeight(18))
	if _, err := tea.NewProgram(model{w: 110, h: 24, pager: pager, timeline: mockTimeline()}).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
