package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	lg "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/evesfect/cfas/cfas/internal/monitor"
)

type mockAgent struct{ name, kind, task, title string }

func (a mockAgent) ref() string { return a.name + " / " + a.task }

var (
	lilly  = mockAgent{"Lilly", "claude", "T-7", "Dither shader fix"}
	joshy  = mockAgent{"Joshy", "codex", "T-8", "Taunt animations"}
	eve    = mockAgent{"Eve", "claude", "T-11", "Blender modelling"}
	iris   = mockAgent{"Iris", "codex", "T-15", "Shadow quality target"}
	agents = []mockAgent{lilly, joshy, eve, iris}
)

const (
	ditherQuestion = "Ordered or error diffusion?"
	editorScene    = "Assets/Scenes/Arena.unity"
)

func attentionRows() []string {
	return []string{accentHeading("NEEDS YOU", "9") + dim("  01"), color(lilly.task, "3") + "  " + ditherQuestion}
}

func roundRows() []string {
	return []string{accentHeading("ROUND 07", "6"), "Compile passed · 18s", "Editor turn: " + joshy.ref(), "Next: " + eve.ref()}
}

var (
	switchTab = binding("tab", "tab", "switch view")
	commands  = binding("/", "/", "commands")
	helpKey   = binding("?", "?", "help")
	quit      = binding("q", "q", "quit")
)

func binding(input, label, action string) key.Binding {
	return key.NewBinding(key.WithKeys(input), key.WithHelp(label, action))
}

type model struct {
	w, h, tab      int
	page           string
	pager          viewport.Model
	timeline       monitor.TimelineView
	views          []viewSpec
	layoutPath     string
	editor         layoutEditor
	input          textinput.Model
	selected       int
	offset         int
	values         map[string]string
	settingsEditor settingsEditor
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.pager.SetWidth(max(1, m.w))
		m.pager.SetHeight(max(1, m.bodyRoom()-1))
		m.input.SetWidth(max(1, m.w-ansi.StringWidth(m.input.Prompt)))
		if m.pickingRule() {
			m.settingsEditor.files.SetHeight(max(1, m.settingsFileRoom()))
		}
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.page == "layout" {
			cmd := m.updateLayout(msg)
			return m, cmd
		}
		if m.page == "commands" {
			cmd := m.updatePicker(msg)
			return m, cmd
		}
		if m.page == "settings" && (!key.Matches(msg, helpKey) || m.settingsEditor.editing) {
			cmd := m.updateSettings(msg)
			return m, cmd
		}
		switch {
		case key.Matches(msg, helpKey):
			m.openPanel("help")
		case key.Matches(msg, quit):
			return m, tea.Quit
		case key.Matches(msg, switchTab):
			m.tab, m.page, m.offset = (m.tab+1)%len(m.viewsOrDefault()), "", 0
			m.timeline.Move("esc")
		case key.Matches(msg, commands):
			m.page, m.selected = "commands", 0
			cmd := m.openInput("/", "")
			return m, cmd
		case msg.String() == "esc":
			if m.page == "" {
				m.timeline.Move("esc")
			}
			m.page = ""
		case msg.String() == "e" || msg.String() == "a":
			name := "events"
			if msg.String() == "a" {
				name = "audit"
			}
			m.openPanel(name)
		default:
			if m.page == "panel" {
				var cmd tea.Cmd
				m.pager, cmd = m.pager.Update(msg)
				return m, cmd
			}
			panels := m.viewsOrDefault()[m.tab].Panels
			if slices.Equal(panels, []string{"timeline"}) {
				m.timeline.Move(msg.String())
			} else if !slices.Equal(panels, overviewPanels) {
				vp := m.viewPort(max(1, m.w), max(1, m.bodyRoom()), panels)
				vp, _ = vp.Update(msg)
				m.offset = vp.YOffset()
			}
		}
	default:
		if m.pickingRule() {
			var cmd tea.Cmd
			m.settingsEditor.files, cmd = m.settingsEditor.files.Update(msg)
			return m, cmd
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
func accentHeading(s, foreground string) string {
	return lg.NewStyle().Bold(true).Foreground(lg.Color(foreground)).Render(s)
}
func dim(s string) string { return color(s, "8") }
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
	rows := []string{accentHeading("AGENTS", "6") + dim("  04")}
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
		rows = append(rows, row+color(a.task, "6")+" "+a.title)
	}
	return rows
}

func overview(w, h int) []string {
	snapshot := mockSnapshot()
	attention := attentionRows()
	round := roundRows()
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
	title := color("CFAS", "6")
	if h < 6 {
		return []string{title}
	}
	project := m.settingValue("project")
	if project == previewProjectID {
		project = "A Bit Physical"
	}
	tabs := m.tabs(w)
	top := []string{title + dim(" · "+project+" ("+m.settingValue("engine")+")")}
	status := health(w)
	if len(status) == 1 && ansi.StringWidth(tabs)+2+ansi.StringWidth(status[0]) <= w {
		top = append(top, pad(heading(tabs), w-ansi.StringWidth(status[0]))+status[0])
	} else {
		top = append(append(top, heading(tabs)), status...)
	}
	return append(top, rule(w))
}

func (m model) bodyRoom() int {
	footer := 0
	if m.h >= 8 {
		footer = 2
	} else if m.h >= 4 {
		footer = 1
	}
	return max(0, m.h-len(m.header(max(1, m.w), m.h))-footer)
}

func (m model) frame() string {
	w, h := max(1, m.w), max(1, m.h)
	top := m.header(w, h)
	var body, bottom []string
	modes := "priority:" + m.settingValue("priority")
	for _, id := range []string{"approval", "testing"} {
		next := id + ":" + m.settingValue(id)
		if ansi.StringWidth(modes)+2+ansi.StringWidth(next) > w {
			break
		}
		modes += "  " + next
	}
	if h >= 8 {
		hints := help.New()
		hints.SetWidth(w)
		keys := []key.Binding{commands, helpKey, switchTab, quit}
		bottom = []string{dim(modes), hints.ShortHelpView(keys)}
	} else if h >= 4 {
		bottom = []string{dim(modes)}
	}
	room := max(0, h-len(top)-len(bottom))
	switch m.page {
	case "commands":
		body = m.pickerRows(w, room)
	case "layout":
		body = m.layoutRows(w, room)
	case "settings":
		body = m.settingsRows(w, room)
	case "panel":
		p := m.pager
		p.SetHeight(max(1, room-1))
		body = append([]string{dim("↑/↓ scroll · pgup/pgdn page · Esc back")}, strings.Split(p.View(), "\n")...)
	default:
		body = m.viewRows(w, room)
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
	events := []struct {
		at   int
		text string
	}{
		{0, "Workreg connected"},
		{0, "Validator connected"},
		{0, "Editor connected"},
		{0, lilly.ref() + " started " + lilly.title},
		{8, joshy.ref() + " started " + joshy.title},
		{15, iris.ref() + " started " + iris.title},
		{26, eve.ref() + " started " + eve.title},
		{94, joshy.ref() + " waiting for compile"},
		{110, eve.ref() + " waiting for compile"},
		{110, "Round 07 queued"},
		{compileStart, "Round 07 compile started"},
		{editorStart, "Round 07 compile passed"},
		{editorStart, joshy.ref() + " began Editor turn"},
		{editorStart, joshy.ref() + " holds " + editorScene},
		{editorStart, eve.ref() + " waiting for Editor"},
		{151, joshy.ref() + " previewed taunts in the arena"},
		{162, lilly.ref() + " compared dithering methods"},
		{questionStart, lilly.ref() + " asked: " + ditherQuestion},
	}
	rows := make([]string, 0, len(events))
	for _, event := range events {
		rows = append(rows, mockTime(event.at).Format("15:04:05")+"  "+event.text)
	}
	return strings.Join(rows, "\n")
}

func main() {
	base, err := os.UserConfigDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	layoutPath := flag.String("layout-file", filepath.Join(base, "cfas-preview", "layout.json"), "preview layout file (empty keeps changes in memory)")
	flag.Parse()
	views, err := loadViews(*layoutPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load layout:", err)
		os.Exit(1)
	}
	pager := viewport.New(viewport.WithWidth(110), viewport.WithHeight(18))
	if _, err := tea.NewProgram(model{w: 110, h: 24, pager: pager, timeline: mockTimeline(), views: views, layoutPath: *layoutPath}).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
