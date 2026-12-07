package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type viewSpec struct {
	Name   string   `json:"name"`
	Panels []string `json:"panels"`
}

var panelNames = [...]string{"agents", "attention", "round", "timeline", "events", "audit", "holds", "help"}
var overviewPanels = []string{"agents", "attention", "round", "timeline"}

func defaultViews() []viewSpec {
	return []viewSpec{{"View 1", []string{"timeline"}}, {"View 2", slices.Clone(overviewPanels)}}
}

func loadViews(path string) ([]viewSpec, error) {
	if path == "" {
		return defaultViews(), nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultViews(), nil
	}
	if err != nil {
		return nil, err
	}
	var views []viewSpec
	if err := json.Unmarshal(data, &views); err != nil {
		return nil, err
	}
	if len(views) == 0 {
		return nil, errors.New("layout must contain a view")
	}
	for i, v := range views {
		if !validName(views[:i], -1, v.Name) {
			return nil, errors.New("invalid or duplicate view name")
		}
		var seen []string
		for _, panel := range v.Panels {
			if !slices.Contains(panelNames[:], panel) || slices.Contains(seen, panel) {
				return nil, fmt.Errorf("invalid or duplicate panel %q", panel)
			}
			seen = append(seen, panel)
		}
	}
	// Match the old defaults exactly so customized layouts keep their names and order.
	if len(views) == 2 &&
		views[0].Name == "Overview" && slices.Equal(views[0].Panels, []string{"agents", "attention", "round", "timeline"}) &&
		views[1].Name == "Timeline" && slices.Equal(views[1].Panels, []string{"timeline"}) {
		return defaultViews(), nil
	}
	return views, nil
}

func validName(views []viewSpec, skip int, name string) bool {
	if strings.TrimSpace(name) != name || name == "" || len([]rune(name)) > 24 || strings.ContainsAny(name, "[]") || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for i, v := range views {
		if i != skip && strings.EqualFold(name, v.Name) {
			return false
		}
	}
	return true
}

func saveViews(path string, views []viewSpec) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "layout-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(views)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type layoutEditor struct {
	views               []viewSpec
	view, panel, choice int
	mode, notice        string
}

func (m model) viewsOrDefault() []viewSpec {
	if len(m.views) == 0 {
		return defaultViews()
	}
	return m.views
}

func (m model) tabs(w int) string {
	views := m.viewsOrDefault()
	first, end := m.tab, m.tab+1
	used := ansi.StringWidth(views[m.tab].Name) + 2
	for first > 0 {
		n := ansi.StringWidth(views[first-1].Name) + 2
		if used+n > w {
			break
		}
		used += n
		first--
	}
	for end < len(views) {
		n := ansi.StringWidth(views[end].Name) + 2
		if used+n > w {
			break
		}
		used += n
		end++
	}
	names := make([]string, 0, end-first)
	for i := first; i < end; i++ {
		name := views[i].Name
		if i == m.tab {
			name = "[" + name + "]"
		}
		names = append(names, name)
	}
	return strings.Join(names, "  ")
}

func (m *model) openLayout() {
	views := slices.Clone(m.viewsOrDefault())
	for i := range views {
		views[i].Panels = slices.Clone(views[i].Panels)
	}
	m.editor = layoutEditor{views: views, view: m.tab}
	m.page = "layout"
}

func (m *model) openInput(prompt, value string) tea.Cmd {
	m.input = textinput.New()
	m.input.Prompt = prompt
	m.input.CharLimit = 24
	m.input.SetValue(value)
	m.input.SetWidth(max(1, m.w-ansi.StringWidth(prompt)))
	return m.input.Focus()
}

func (m *model) updateLayout(msg tea.KeyPressMsg) tea.Cmd {
	e := &m.editor
	v := &e.views[e.view]
	if e.mode == "new" || e.mode == "rename" {
		switch msg.String() {
		case "esc":
			e.mode, e.notice = "", ""
		case "enter":
			name := strings.TrimSpace(m.input.Value())
			skip := -1
			if e.mode == "rename" {
				skip = e.view
			}
			if !validName(e.views, skip, name) {
				e.notice = "Use a unique, nonempty name without brackets"
				return nil
			}
			if skip < 0 {
				e.views = append(e.views, viewSpec{Name: name})
				e.view, e.panel = len(e.views)-1, 0
			} else {
				v.Name = name
			}
			e.mode, e.notice = "", ""
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return cmd
		}
		return nil
	}
	if e.mode == "add" {
		available := availablePanels(v.Panels)
		switch msg.String() {
		case "esc":
			e.mode = ""
		case "up":
			e.choice = max(0, e.choice-1)
		case "down":
			e.choice = min(len(available)-1, e.choice+1)
		case "enter":
			if m.bodyRoom() < 3 {
				return nil
			}
			v.Panels = append(v.Panels, available[e.choice])
			e.panel, e.mode = len(v.Panels)-1, ""
		}
		return nil
	}
	e.notice = ""
	switch msg.String() {
	case "esc":
		m.page = ""
	case "enter":
		if err := saveViews(m.layoutPath, e.views); err != nil {
			e.notice = err.Error()
			return nil
		}
		m.views, m.tab, m.page, m.offset = e.views, e.view, "", 0
	case "left", "right":
		delta := 1
		if msg.String() == "left" {
			delta = -1
		}
		e.view = (e.view + delta + len(e.views)) % len(e.views)
		e.panel = 0
	case "shift+left", "shift+right":
		delta := 1
		if msg.String() == "shift+left" {
			delta = -1
		}
		i := e.view + delta
		if i >= 0 && i < len(e.views) {
			e.views[i], e.views[e.view] = *v, e.views[i]
			e.view = i
		}
	case "up":
		e.panel = max(0, e.panel-1)
	case "down":
		e.panel = min(max(0, len(v.Panels)-1), e.panel+1)
	case "alt+up", "alt+down":
		delta := 1
		if msg.String() == "alt+up" {
			delta = -1
		}
		i := e.panel + delta
		if i >= 0 && i < len(v.Panels) {
			v.Panels[i], v.Panels[e.panel] = v.Panels[e.panel], v.Panels[i]
			e.panel = i
		}
	case "x":
		if len(v.Panels) > 0 {
			v.Panels = slices.Delete(v.Panels, e.panel, e.panel+1)
			e.panel = min(e.panel, max(0, len(v.Panels)-1))
		}
	case "d":
		if len(e.views) > 1 {
			e.views = slices.Delete(e.views, e.view, e.view+1)
			e.view = min(e.view, len(e.views)-1)
			e.panel = 0
		} else {
			e.notice = "Keep at least one view"
		}
	case "a":
		if len(availablePanels(v.Panels)) > 0 {
			e.mode, e.choice = "add", 0
		}
	case "n":
		e.mode = "new"
		return m.openInput("Name: ", "")
	case "r":
		e.mode = "rename"
		return m.openInput("Name: ", v.Name)
	}
	return nil
}

func availablePanels(current []string) []string {
	var rows []string
	for _, p := range panelNames {
		if !slices.Contains(current, p) {
			rows = append(rows, p)
		}
	}
	return rows
}

func panelName(panel string) string {
	if panel == "attention" {
		return "Needs You"
	}
	return strings.ToUpper(panel[:1]) + panel[1:]
}

func selectedRows(items []string, selected, room int) []string {
	room = max(0, room)
	first := max(0, selected-room+1)
	var rows []string
	for i := first; i < min(len(items), first+room); i++ {
		if i == selected {
			rows = append(rows, color("> "+items[i], "6"))
		} else {
			rows = append(rows, "  "+items[i])
		}
	}
	return rows
}

func helpLine(w int, keys ...key.Binding) string {
	h := help.New()
	h.SetWidth(w)
	return h.ShortHelpView(keys)
}

func (m model) layoutRows(w, room int) []string {
	e := m.editor
	v := e.views[e.view]
	rows := []string{heading("LAYOUT") + dim(fmt.Sprintf("  ·  %d/%d  %s", e.view+1, len(e.views), v.Name))}
	if e.mode == "new" || e.mode == "rename" {
		return append(rows, m.input.View(), e.notice, dim("Enter accept · Esc back"))
	}
	if e.mode == "add" {
		rows = append(rows, dim("Add panel · ↑↓ select · Enter add · Esc back"))
		return append(rows, selectedRows(panelLabels(availablePanels(v.Panels)), e.choice, room-len(rows))...)
	}
	rows = append(rows, helpLine(w, binding("left", "←→", "view"), binding("up", "↑↓", "panel"), binding("alt+up", "Alt+↑↓", "move panel")),
		helpLine(w, binding("a", "a", "add"), binding("x", "x", "remove"), binding("n", "n", "new"), binding("r", "r", "rename"), binding("d", "d", "delete")),
		helpLine(w, binding("enter", "Enter", "save"), binding("esc", "Esc", "discard"), binding("shift+left", "Shift+←→", "move view")))
	if e.notice != "" {
		rows = append(rows, color(e.notice, "3"))
	}
	if len(v.Panels) == 0 {
		return append(rows, dim("No panels · press a to add one"))
	}
	return append(rows, selectedRows(panelLabels(v.Panels), e.panel, room-len(rows))...)
}

func panelLabels(panels []string) []string {
	labels := make([]string, len(panels))
	for i, p := range panels {
		labels[i] = panelName(p)
	}
	return labels
}

func (m model) viewRows(w, room int) []string {
	v := m.viewsOrDefault()[m.tab]
	if slices.Equal(v.Panels, overviewPanels) {
		return overview(w, room)
	}
	if slices.Equal(v.Panels, []string{"timeline"}) {
		return m.timeline.Rows(w, room)
	}
	if len(v.Panels) == 0 {
		return []string{dim("No panels · /layout to add one")}
	}
	return strings.Split(m.viewPort(w, max(1, room), v.Panels).View(), "\n")
}

func (m model) viewPort(w, room int, panels []string) viewport.Model {
	var rows []string
	for _, p := range panels {
		if len(rows) > 0 {
			rows = append(rows, rule(w))
		}
		if p == "timeline" {
			rows = append(rows, m.timeline.Rows(w, max(10, room))...)
		} else {
			rows = append(rows, panelRows(p, w)...)
		}
	}
	vp := viewport.New(viewport.WithWidth(w), viewport.WithHeight(room))
	vp.SetContentLines(rows)
	vp.SetYOffset(m.offset)
	return vp
}

func panelRows(p string, w int) []string {
	switch p {
	case "agents":
		return agentRows(w, mockSnapshot())
	case "attention":
		return attentionRows()
	case "round":
		return roundRows()
	case "events", "audit":
		return append([]string{heading(strings.ToUpper(p))}, strings.Split(logRows(strings.ToUpper(p)), "\n")...)
	case "holds":
		return []string{accentHeading("HOLDS", "6"), editorScene + " · " + joshy.ref() + " · Editor turn"}
	default:
		return keyboardHelp(w)
	}
}
