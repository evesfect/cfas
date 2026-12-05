package monitor

import (
	"strings"

	tea "charm.land/bubbletea/v2"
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
	{"quit", "Close the monitor"},
}

func (m monitorModel) matchingCommands() []monitorCommand {
	var matches []monitorCommand
	for _, cmd := range monitorCommands {
		if strings.HasPrefix(cmd.name, m.query) {
			matches = append(matches, cmd)
		}
	}
	return matches
}

func (m monitorModel) onKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "ctrl+c":
		return m, tea.Quit
	case "tab":
		m.picker, m.subview, m.scroll = false, "", 0
		if m.mainView == "overview" {
			m.mainView = "timeline"
		} else {
			m.mainView = "overview"
		}
		return m, nil
	}
	if m.picker {
		matches := m.matchingCommands()
		switch key {
		case "esc":
			m.picker = false
		case "up", "down":
			if n := len(matches); n > 0 {
				if key == "up" {
					m.selection = (m.selection + n - 1) % n
				} else {
					m.selection = (m.selection + 1) % n
				}
			}
		case "enter":
			if len(matches) > 0 {
				return m.openCommand(matches[m.selection].name)
			}
		case "backspace":
			if len(m.query) > 0 {
				m.query = m.query[:len(m.query)-1]
				m.selection = 0
			}
		default:
			if len(key) == 1 && len(m.query) < 32 {
				letter := strings.ToLower(key)
				if letter[0] >= 'a' && letter[0] <= 'z' {
					m.query += letter
					m.selection = 0
				}
			}
		}
		return m, nil
	}
	switch key {
	case "/":
		return m.openCommand("/")
	case "esc":
		m.subview, m.scroll = "", 0
	case "up", "down", "left", "right":
		if m.subview == "" && m.mainView == "timeline" {
			m.moveTimeline(key)
		} else if m.subview != "" && (key == "up" || key == "down") {
			_, rows := m.subviewRows(m.w)
			m.scroll = min(m.scroll, len(rows)-1)
			if key == "up" {
				m.scroll = max(0, m.scroll-1)
			} else {
				m.scroll = min(len(rows)-1, m.scroll+1)
			}
		}
	}
	return m, nil
}

func (m monitorModel) openCommand(name string) (tea.Model, tea.Cmd) {
	switch name {
	case "quit":
		return m, tea.Quit
	case "/":
		m.picker, m.query, m.selection = !m.picker, "", 0
	default:
		m.picker, m.subview, m.scroll = false, name, 0
		if name == "overview" || name == "timeline" {
			m.mainView, m.subview = name, ""
		}
	}
	return m, nil
}

func (m monitorModel) tabs(w, y int) (string, []monitorHit) {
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
		return "HELP", []string{
			"CFAS Monitor is read-only.",
			"Tab / click Overview / Timeline",
			"↑ / ↓       Timeline zoom; scroll drill-downs",
			"← / →       Inspect timeline spans",
			"/ or click  Open the command picker",
			"Esc         Close picker or return to main view",
			"Ctrl+C      Quit",
		}
	}
}

func (m monitorModel) commandPicker(w, h int) ([]string, []monitorHit) {
	matches := m.matchingCommands()
	if h == 1 {
		if len(matches) == 0 {
			return []string{"/ No matches"}, nil
		}
		name := matches[m.selection].name
		return []string{m.paint("/"+name, monitorCyan, true)}, []monitorHit{{right: w, action: name}}
	}
	inner, slots := w, h-1
	firstRow := 1
	if w >= 18 && h >= 4 {
		inner, slots = w-4, h-3
		firstRow++
	}
	title := monitorRow("COMMANDS /"+m.query, "↑↓ select   Enter open   Esc close", inner)
	var rows []string
	var hits []monitorHit
	if len(matches) == 0 {
		rows = append(rows, m.dim("No matching commands"))
	} else {
		first := max(0, m.selection-slots+1)
		for i := first; i < min(first+slots, len(matches)); i++ {
			cmd := matches[i]
			hits = append(hits, monitorHit{y: firstRow + len(rows), right: w, action: cmd.name})
			label := monitorPad("/"+cmd.name, 12) + cmd.description
			if i == m.selection {
				rows = append(rows, m.paint("› "+label, monitorCyan, true))
			} else {
				rows = append(rows, m.dim("  "+label))
			}
		}
	}
	return m.panel(title, rows, w, h), hits
}

func (m monitorModel) body(w, h int) []string {
	if h <= 0 {
		return nil
	}
	if m.subview != "" {
		title, rows := m.subviewRows(w)
		return m.panel(title, rows[min(m.scroll, len(rows)-1):], w, h)
	}
	if m.mainView == "timeline" {
		return m.timeline(w, h)
	}
	return m.overview(w, h)
}
