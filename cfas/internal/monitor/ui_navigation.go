package monitor

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type monitorCommand struct{ name, description string }
type monitorClick string
type monitorHit struct {
	y, left, right int
	action         string
}

var monitorCommands = [...]monitorCommand{
	{"agents", "Agent activity and tasks"},
	{"round", "Barrier, compile, setup and turns"},
	{"attention", "Who needs you and why"},
	{"holds", "Active write-holds"},
	{"audit", "Conflicts and unattributed files"},
	{"events", "Recent service events"},
	{"help", "Monitor keys"},

	{"overview", "Agent activity, attention and the current round"},
	{"timeline", "Scheduler and Editor ownership"},
	{"labels", "Show or hide the timeline's text"},
	{"legend", "Show or hide the timeline's legend"},
	{"layout", "Customize views and panels"},
	{"settings", "Edit CFAS project settings"},
	{"priority", "Switch Editor priority"},
	{"approval", "Set the approval mode"},
	{"testing", "Set the testing mode"},
	{"run", "Run the round now"},
	{"abort", "Abort the round at the next safe boundary"},
	{"stop", "Emergency stop: end the turn, abort now"},
	{"endturn", "End the current turn; its task fails"},
	{"quit", "Close the monitor"},
}

// policyModes are the modes /approval and /testing offer (§5.6, §5.8).
var policyModes = map[string][]monitorCommand{
	"approval": {
		{"manual", "Every passed task waits for /approve or /reject"},
		{"balanced", "The agent decides whether to ask"},
		{"auto", "Commit as soon as the task passes"},
		{"custom", "The agent follows the rule in cfas.yaml"},
	},
	"testing": {
		{"strict", "Every task gets an Editor test turn"},
		{"balanced", "The agent decides whether to test in the Editor"},
		{"custom", "The agent follows the rule in cfas.yaml"},
	},
}

// engineActions are the picker's engine controls, as Control actions; priority
// toggles, so its action depends on the current priority.
var engineActions = map[string]string{"run": "run", "abort": "abort", "stop": "stop", "endturn": "end-turn"}

type controlMsg struct {
	text string
	warn bool
}

func (m monitorModel) matchingCommands() []monitorCommand {
	var matches []monitorCommand
	if m.choose != "" {
		for _, mode := range policyModes[m.choose] {
			if strings.HasPrefix(mode.name, m.query) {
				matches = append(matches, mode)
			}
		}
		return matches
	}
	for _, cmd := range monitorCommands {
		if m.control == nil && (cmd.name == "priority" || cmd.name == "approval" || cmd.name == "testing" || engineActions[cmd.name] != "") {
			continue
		}
		if strings.HasPrefix(cmd.name, m.query) {
			if cmd.name == "priority" {
				cmd.description = "Switch Editor priority to " + strings.TrimPrefix(m.priorityAction(), "priority-")
			}
			if cmd.name == "approval" && m.snapshot.Approval != "" {
				cmd.description += " (now " + m.snapshot.Approval + ")"
			}
			if cmd.name == "testing" && m.snapshot.Testing != "" {
				cmd.description += " (now " + m.snapshot.Testing + ")"
			}
			matches = append(matches, cmd)
		}
	}
	for i, v := range m.views {
		if v.Name == "Overview" || v.Name == "Timeline" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(v.Name), m.query) {
			matches = append(matches, monitorCommand{fmt.Sprintf("view:%d", i), "Open view"})
		}
	}
	return matches
}

func (m monitorModel) commandName(action string) string {
	if i, ok := viewIndex(action); ok && i < len(m.views) {
		return m.views[i].Name
	}
	return action
}

func viewIndex(action string) (int, bool) {
	value, ok := strings.CutPrefix(action, "view:")
	if !ok {
		return 0, false
	}
	i, err := strconv.Atoi(value)
	return i, err == nil && i >= 0
}

func (m monitorModel) openNamedView(name string) monitorModel {
	for i, v := range m.viewsOrDefault() {
		if strings.EqualFold(name, v.Name) {
			m.activateView(i)
			return m
		}
	}
	switch name {
	case "overview", "timeline":
		m.subview, m.scroll = name, 0
	}
	return m
}

func (m monitorModel) priorityAction() string {
	if m.snapshot.Priority == "user" {
		return "priority-agents"
	}
	return "priority-user"
}

// runControl runs an engine control off the UI goroutine and reports its result.
func (m monitorModel) runControl(action string) tea.Cmd {
	control := m.control
	return func() tea.Msg {
		if control == nil {
			return controlMsg{"Engine controls are not available", true}
		}
		text, err := control(action)
		if err != nil {
			return controlMsg{err.Error(), true}
		}
		return controlMsg{text, false}
	}
}

func (m monitorModel) onKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	m.notice = ""
	if key != "ctrl+c" && key != "tab" {
		switch m.subview {
		case "layout":
			if !m.picker {
				cmd := m.updateLayout(msg)
				return m, cmd
			}
		case "settings":
			if !m.picker && (key != "?" || m.settingsEditor.editing) {
				cmd := m.updateSettings(msg)
				return m, cmd
			}
		}
	}
	switch key {
	case "ctrl+c":
		return m, tea.Quit
	case "tab":
		m.activateView((m.tab + 1) % len(m.viewsOrDefault()))
		return m, nil
	}
	if m.picker {
		matches := m.matchingCommands()
		switch key {
		case "esc":
			m.picker, m.choose = false, ""
		case "up", "down":
			if n := len(matches); n > 0 {
				if key == "up" {
					m.selection = (m.selection + n - 1) % n
				} else {
					m.selection = (m.selection + 1) % n
				}
			}
		case "enter":
			if len(matches) > 0 && m.commandFits(matches[m.selection].name, m.w, m.bodyRoom()) {
				return m.openCommand(matches[m.selection].name)
			}
		case "backspace":
			if query := []rune(m.query); len(query) > 0 {
				m.query = string(query[:len(query)-1])
				m.selection = 0
			}
		default:
			if msg.Text != "" && len([]rune(m.query)) < 32 {
				m.query += strings.ToLower(monitorText(msg.Text))
				m.selection = 0
			} else if len(key) == 1 && key[0] >= 'a' && key[0] <= 'z' && len(m.query) < 32 {
				m.query += key
				m.selection = 0
			}
		}
		return m, nil
	}
	switch key {
	case "/":
		return m.openCommand("/")
	case "?":
		return m.openCommand("help")
	case "q":
		return m, tea.Quit
	case "esc":
		m.subview, m.scroll = "", 0
		m.inspecting, m.focus = false, monitorSpanKey{}
	case "up", "down", "left", "right", "pgup", "pgdown":
		if m.subview == "timeline" || (m.subview == "" && m.mainView == "timeline") {
			m.moveTimeline(key)
		} else if m.subview == "" && m.mainView == "custom" {
			vp := m.customViewport(m.w, max(1, m.bodyRoom()))
			vp, _ = vp.Update(msg)
			m.scroll = vp.YOffset()
		} else if m.subview != "" && key != "left" && key != "right" {
			_, rows := m.subviewRows(m.w)
			m.scroll = scrollRows(rows, m.w, m.bodyRoom(), m.scroll, msg)
		}
	}
	return m, nil
}

func (m monitorModel) openCommand(name string) (tea.Model, tea.Cmd) {
	if i, ok := viewIndex(name); ok && i < len(m.views) {
		m.activateView(i)
		return m, nil
	}
	if policy := m.choose; policy != "" {
		m.picker, m.choose = false, ""
		return m, m.runControl(policy + "-" + name)
	}
	switch name {
	case "quit":
		return m, tea.Quit
	case "/":
		m.picker, m.query, m.selection = !m.picker, "", 0
	case "layout":
		m.picker = false
		m.openLayout()
	case "settings":
		m.picker = false
		cmd := m.openSettings("")
		return m, cmd
	case "priority":
		m.picker = false
		return m, m.runControl(m.priorityAction())
	case "approval", "testing":
		m.picker, m.choose, m.query, m.selection = true, name, "", 0
	case "labels":
		m.picker, m.hideLabels = false, !m.hideLabels
	case "legend":
		m.picker, m.hideLegend = false, !m.hideLegend
	case "run", "abort", "stop", "endturn":
		m.picker = false
		return m, m.runControl(engineActions[name])
	default:
		m.picker, m.subview, m.scroll = false, name, 0
		m = m.openNamedView(name)
	}
	return m, nil
}

func (m monitorModel) tabs(w, y int) (string, []monitorHit) {
	if m.views != nil {
		return m.layoutTabs(w, y)
	}
	main := [...]struct{ name, label, compact string }{{"overview", "Overview", "OVR"}, {"timeline", "Timeline", "TIME"}}
	var tabs string
	var hits []monitorHit
	x := 0
	for _, tab := range main {
		label := tab.label
		if w < 20 {
			label = tab.compact
		}
		if w < 12 {
			label = label[:1]
		}
		active := m.mainView == tab.name && m.subview == ""
		if active {
			label = "[" + label + "]"
		} else {
			label = " " + label + " "
		}
		end := x + len(label)
		if end > w && w < 6 {
			return m.paint(strings.ToUpper(m.mainView[:1]), monitorCyan, true), nil
		}
		hits = append(hits, monitorHit{y: y, left: x, right: min(end, w), action: tab.name})
		if active {
			tabs += m.paint(label, monitorCyan, true)
		} else {
			tabs += m.dim(label)
		}
		x = end
	}
	return monitorRow(tabs, m.dim("Tab next"), w), hits
}

func (m monitorModel) subviewRows(w int) (string, []string) {
	switch m.subview {
	case "agents":
		return "AGENTS", m.agentLines(true, w)
	case "round":
		return "ROUND", m.dataRows(m.snapshot.Round, "No round reported")
	case "attention":
		return "NEEDS YOU", m.attentionLines(true, w)
	case "holds":
		var active []string
		for _, hold := range m.snapshot.Holds {
			if hold.ExpiresAt.IsZero() || hold.ExpiresAt.After(m.snapshot.Now) {
				active = append(active, hold.Detail)
			}
		}
		return "HOLDS", m.dataRows(active, "No holds reported")
	case "audit":
		return "AUDIT", m.dataRows(m.snapshot.Audit, "No audit findings reported")
	case "events":
		return "EVENTS", m.dataRows(m.snapshot.Events, "No events reported")
	default:
		controls := "Engine controls require a human session."
		if m.control != nil {
			controls = "Controls: /priority /approval /testing /run /abort /stop /endturn."
		}
		return "HELP", []string{
			controls,
			"Approve, reject and answer in the agent's session or with cfas.",
			"Tab / click to switch views; /layout edits views and panels",
			"? or /help           Show this help",
			"/settings           CFAS project settings",
			"↑ / ↓       Timeline zoom; scroll drill-downs",
			"← / →       Inspect timeline spans",
			"/ or click  Open the command picker",
			"Esc         Close picker, return to main view or clear the span",
			"Ctrl+C      Quit",
		}
	}
}

func (m monitorModel) commandPicker(w, h int) ([]string, []monitorHit) {
	matches := m.matchingCommands()
	if h == 1 || w < 12 {
		if len(matches) == 0 {
			return []string{"/ No matches"}, nil
		}
		action := matches[m.selection].name
		name := m.commandName(action)
		row := []string{m.paint("/"+name, monitorCyan, true)}
		if !m.commandFits(action, w, h) {
			return row, nil
		}
		return row, []monitorHit{{right: w, action: action}}
	}
	inner, slots := w, h-1
	firstRow := 1
	if w >= 18 && h >= 4 {
		inner, slots = w-4, h-3
		firstRow++
	}
	heading := "COMMANDS /"
	if m.choose != "" {
		heading = strings.ToUpper(m.choose) + " "
	}
	title := monitorRow(heading+m.query, "↑↓ select   Enter open   Esc close", inner)
	var rows []string
	var hits []monitorHit
	if len(matches) == 0 {
		rows = append(rows, m.dim("No matching commands"))
	} else {
		first := max(0, m.selection-slots+1)
		for i := first; i < min(first+slots, len(matches)); i++ {
			cmd := matches[i]
			name := "/" + m.commandName(cmd.name)
			if m.choose != "" {
				name = cmd.name
			}
			if m.commandFits(cmd.name, w, h) {
				hits = append(hits, monitorHit{y: firstRow + len(rows), right: w, action: cmd.name})
			}
			label := monitorPad(name, max(12, ansi.StringWidth(name)+1)) + cmd.description
			if i == m.selection {
				rows = append(rows, m.paint("› "+label, monitorCyan, true))
			} else {
				rows = append(rows, m.dim("  "+label))
			}
		}
	}
	return m.panel(title, rows, w, h), hits
}

func (m monitorModel) commandFits(action string, w, h int) bool {
	n := ansi.StringWidth(m.commandName(action))
	if h <= 0 {
		return false
	}
	if h == 1 || w < 12 {
		return n+1 <= w
	}
	if m.choose == "" {
		n++
	}
	if w >= 18 && h >= 4 {
		w -= 4
	}
	return n+2 <= w
}

func (m monitorModel) body(w, h int) []string {
	if h <= 0 {
		return nil
	}
	if m.subview != "" {
		switch m.subview {
		case "layout":
			rows := m.layoutRows(w, h)
			return rows[:min(h, len(rows))]
		case "settings":
			rows := m.settingsRows(w, h)
			return rows[:min(h, len(rows))]
		case "overview":
			return m.overview(w, h)
		case "timeline":
			return m.timeline(w, h)
		}
		title, rows := m.subviewRows(w)
		return m.panel(title, rows[max(0, min(m.scroll, len(rows)-1)):], w, h)
	}
	if m.mainView == "custom" {
		return strings.Split(m.customViewport(w, h).View(), "\n")
	}
	if m.mainView == "timeline" {
		return m.timeline(w, h)
	}
	return m.overview(w, h)
}
