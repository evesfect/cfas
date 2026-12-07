package main

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type commandItem struct {
	name, description string
	tab               int
}

func (m model) matches() []commandItem {
	items := []commandItem{
		{"layout", "Customize views and panels", -1},
		{"settings", "Edit CFAS settings (mock only)", -1},
		{"priority", "Editor priority (now " + m.settingValue("priority") + ")", -1},
		{"approval", "Approval mode (now " + m.settingValue("approval") + ")", -1},
		{"testing", "Testing mode (now " + m.settingValue("testing") + ")", -1},
		{"events", "Recent service events", -1},
		{"audit", "Conflicts and unattributed files", -1},
		{"agents", "Agent activity and tasks", -1},
		{"round", "Barrier, compile, setup and turns", -1},
		{"attention", "Who needs you and why", -1},
		{"holds", "Active write-holds", -1},
		{"help", "Monitor keys", -1},
	}
	for i, v := range m.viewsOrDefault() {
		items = append(items, commandItem{strings.ToLower(v.Name), "Open view", i})
	}
	items = append(items, commandItem{"quit", "Close the preview", -1})
	query := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.input.Value(), "/")))
	var matches []commandItem
	for _, item := range items {
		if strings.HasPrefix(item.name, query) {
			matches = append(matches, item)
		}
	}
	return matches
}

func (m *model) updatePicker(msg tea.KeyPressMsg) tea.Cmd {
	items := m.matches()
	switch msg.String() {
	case "esc":
		m.page = ""
	case "up":
		m.selected = max(0, m.selected-1)
	case "down":
		m.selected = min(max(0, len(items)-1), m.selected+1)
	case "enter":
		if len(items) == 0 || m.bodyRoom() < 3 || ansi.StringWidth(items[m.selected].name)+3 > m.w {
			return nil
		}
		item := items[m.selected]
		if item.tab >= 0 {
			m.tab, m.page, m.offset = item.tab, "", 0
			m.timeline.Move("esc")
			return nil
		}
		switch item.name {
		case "layout":
			m.openLayout()
		case "settings":
			return m.openSettings("")
		case "priority", "approval", "testing":
			return m.openSettings(item.name)
		case "quit":
			return tea.Quit
		default:
			m.openPanel(item.name)
		}
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		m.selected = 0
		return cmd
	}
	return nil
}

func (m *model) openPanel(name string) {
	m.page = "panel"
	m.pager.SetWidth(max(1, m.w))
	m.pager.SetHeight(max(1, m.bodyRoom()-1))
	m.pager.SetContentLines(panelRows(name, max(1, m.w)))
	m.pager.GotoTop()
}

func (m model) pickerRows(w, room int) []string {
	rows := []string{heading("COMMANDS") + dim("  ↑↓ select · Enter open · Esc back"), m.input.View()}
	items := m.matches()
	if len(items) == 0 {
		return append(rows, dim("No matching commands"))
	}
	labels := make([]string, len(items))
	for i, item := range items {
		labels[i] = "/" + item.name + "  " + dim(item.description)
	}
	return append(rows, selectedRows(labels, m.selected, room-len(rows))...)
}
