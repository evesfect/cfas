package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/filepicker"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type setting struct {
	id, label, initial string
	choices            []string
	typeOf             string
}

const previewProjectID = "a-bit-physical"

var settings = []setting{
	{"priority", "Priority", "agents", []string{"agents", "user"}, ""},
	{"approval", "Approval", "auto", []string{"auto", "balanced", "manual", "custom"}, ""},
	{"testing", "Testing", "balanced", []string{"balanced", "strict", "custom"}, ""},
	{"issues", "Issues", "optional", []string{"optional", "required"}, ""},
	{"approval-rule", "Approval custom rule", "", nil, "file"},
	{"testing-rule", "Testing custom rule", "", nil, "file"},
	{"project", "Project ID", previewProjectID, nil, "project"},
	{"owner", "Owner", "demo-owner", nil, "required"},
	{"systems", "Workreg systems", `{"ui":["Assets/UI/**"]}`, nil, "systems"},
	{"exclusive", "Workreg exclusive globs", `["**/*.unity","**/*.prefab"]`, nil, "list"},
	{"stale", "Workreg stale after (hours)", "6", nil, "positive"},
	{"workreg-notify", "Workreg notify command", "", nil, "text"},
	{"engine", "Validator engine", "unity", []string{"unity", "fake"}, ""},
	{"roots", "Validator roots", `["Assets","Packages","ProjectSettings"]`, nil, "roots"},
	{"notice", "Validator notice (seconds)", "10", nil, "nonnegative"},
	{"round", "Round attention after (minutes)", "45", nil, "positive"},
	{"turn", "Turn maximum (minutes)", "20", nil, "positive"},
	{"budget", "Failed rounds per task", "3", nil, "positive"},
	{"results", "Diagnostic lines per task", "20", nil, "positive"},
	{"validator-notify", "Validator notify command", "", nil, "text"},
	{"unity-path", "Unity project path", ".", nil, "local"},
	{"unity-timeout", "Unity compile timeout (minutes)", "10", nil, "positive"},
}

var projectSlug = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

type settingsEditor struct {
	row, choice int
	editing     bool
	notice      string
	files       filepicker.Model
}

func (m model) settingValue(id string) string {
	if value, ok := m.values[id]; ok {
		return value
	}
	for _, field := range settings {
		if field.id == id {
			return field.initial
		}
	}
	return ""
}

func (m *model) openSettings(id string) tea.Cmd {
	m.page = "settings"
	m.settingsEditor = settingsEditor{}
	for i, s := range settings {
		if s.id == id {
			m.settingsEditor.row = i
			return m.editSetting()
		}
	}
	return nil
}

func (m *model) editSetting() tea.Cmd {
	e := &m.settingsEditor
	field := settings[e.row]
	e.editing = true
	e.notice = ""
	if field.typeOf == "file" {
		e.files = filepicker.New()
		e.files.AutoHeight, e.files.ShowSize, e.files.ShowPermissions = false, false, false
		e.files.AllowedTypes = []string{".md", ".txt"}
		if path := m.settingValue(field.id); path != "" {
			e.files.CurrentDirectory = filepath.Dir(path)
		} else if dir, err := os.Getwd(); err == nil {
			e.files.CurrentDirectory = dir
		}
		e.files.SetHeight(max(1, m.settingsFileRoom()))
		return e.files.Init()
	}
	if len(field.choices) > 0 {
		e.choice = max(0, slices.Index(field.choices, m.settingValue(field.id)))
		return nil
	}
	cmd := m.openInput(settingHelp[field.id].prompt, m.settingValue(field.id))
	m.input.CharLimit = 0
	m.input.SetValue(m.settingValue(field.id))
	m.input.CursorEnd()
	return cmd
}

func (m *model) updateSettings(msg tea.KeyPressMsg) tea.Cmd {
	e := &m.settingsEditor
	if !e.editing {
		switch msg.String() {
		case "esc":
			m.page = ""
		case "up":
			e.row = max(0, e.row-1)
		case "down":
			e.row = min(len(settings)-1, e.row+1)
		case "enter":
			if m.bodyRoom() >= 3 {
				return m.editSetting()
			}
		}
		return nil
	}
	field := settings[e.row]
	switch msg.String() {
	case "esc":
		e.editing, e.notice = false, ""
		return nil
	}
	if field.typeOf == "file" {
		if m.settingsFileRoom() < 1 {
			return nil
		}
		var cmd tea.Cmd
		e.files, cmd = e.files.Update(msg)
		if ok, path := e.files.DidSelectFile(msg); ok {
			m.applySetting(field, path)
		} else if ok, _ := e.files.DidSelectDisabledFile(msg); ok {
			e.notice = "Choose a .md or .txt file"
		}
		return cmd
	}
	switch msg.String() {
	case "enter":
		if m.bodyRoom() < 3 {
			return nil
		}
		value := m.input.Value()
		if len(field.choices) > 0 {
			value = field.choices[e.choice]
		}
		m.applySetting(field, value)
	default:
		if len(field.choices) == 0 {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return cmd
		}
		switch msg.String() {
		case "left", "up":
			e.choice = (e.choice + len(field.choices) - 1) % len(field.choices)
		case "right", "down":
			e.choice = (e.choice + 1) % len(field.choices)
		}
	}
	return nil
}

func (m *model) applySetting(field setting, value string) {
	e := &m.settingsEditor
	e.notice = m.validateSetting(field, value)
	if e.notice != "" {
		return
	}
	if m.values == nil {
		m.values = make(map[string]string)
	}
	m.values[field.id] = value
	e.editing = false
}

func (m model) validateSetting(field setting, value string) string {
	if field.id == "approval" || field.id == "testing" {
		if value == "custom" && strings.TrimSpace(m.settingValue(field.id+"-rule")) == "" {
			return "Set the custom rule first"
		}
	}
	if field.id == "approval-rule" || field.id == "testing-rule" {
		if strings.TrimSpace(value) == "" && m.settingValue(strings.TrimSuffix(field.id, "-rule")) == "custom" {
			return "Custom mode requires a rule"
		}
	}
	switch field.typeOf {
	case "project":
		if !projectSlug.MatchString(value) {
			return "Use letters, digits, underscores, hyphens or dots; do not start with a dot"
		}
	case "required":
		if strings.TrimSpace(value) == "" {
			return "Enter a value"
		}
	case "local":
		if !filepath.IsLocal(value) {
			return "Enter a path relative to the project repository"
		}
	case "positive", "nonnegative":
		v, err := strconv.Atoi(value)
		if err != nil || v < 0 || (v == 0 && field.typeOf == "positive") {
			if field.typeOf == "positive" {
				return "Enter a positive integer"
			}
			return "Enter zero or a positive integer"
		}
	case "list", "roots":
		var values []string
		if json.Unmarshal([]byte(value), &values) != nil || values == nil || (field.typeOf == "roots" && len(values) == 0) {
			return `Enter a JSON list, e.g. ["Assets"]`
		}
	case "systems":
		var systems map[string][]string
		if json.Unmarshal([]byte(value), &systems) != nil || systems == nil {
			return `Enter a JSON object, e.g. {"ui":["Assets/UI/**"]}`
		}
		for _, paths := range systems {
			if len(paths) == 0 {
				return "Each system needs at least one path glob"
			}
		}
	}
	return ""
}

func settingGuidance(field setting, w int) []string {
	help := settingHelp[field.id]
	return strings.Split(ansi.Wrap(help.purpose+"\n"+help.format, max(1, w), ""), "\n")
}

func (m model) pickingRule() bool {
	return m.page == "settings" && m.settingsEditor.editing && settings[m.settingsEditor.row].typeOf == "file"
}

func (m model) settingsFileRoom() int {
	return m.bodyRoom() - 4 - len(settingGuidance(settings[m.settingsEditor.row], m.w))
}

func (m model) settingsRows(w, room int) []string {
	e := m.settingsEditor
	rows := []string{heading("SETTINGS") + dim("  ·  mock session only")}
	if e.editing {
		field := settings[e.row]
		rows = append(rows, heading(field.label))
		for _, line := range settingGuidance(field, w) {
			rows = append(rows, dim(line))
		}
		if field.typeOf == "file" {
			rows = append(rows, "Choose file: "+e.files.CurrentDirectory)
			if room > len(rows)+1 {
				rows = append(rows, strings.Split(strings.TrimSuffix(e.files.View(), "\n"), "\n")...)
			}
			hint := "↑↓ select · ← parent · Enter open or choose · Esc back"
			if e.notice != "" {
				hint = e.notice
			}
			return append(rows, dim(hint))
		}
		if len(field.choices) == 0 {
			rows = append(rows, m.input.View())
		} else {
			rows = append(rows, selectedRows(field.choices, e.choice, room-len(rows)-2)...)
		}
		if e.notice != "" {
			rows = append(rows, color(e.notice, "3"))
		}
		return append(rows, helpLine(w, binding("enter", "Enter", "apply"), binding("esc", "Esc", "back")))
	}
	rows = append(rows, helpLine(w, binding("up", "↑↓", "select"), binding("enter", "Enter", "edit"), binding("esc", "Esc", "close")))
	items := make([]string, len(settings))
	for i, field := range settings {
		value := m.settingValue(field.id)
		if value == "" {
			value = "—"
		} else if field.typeOf == "file" {
			value = filepath.Base(value)
		}
		label := fit(field.label, max(1, w-9))
		items[i] = label + dim("  ·  ") + ansi.Strip(value)
	}
	return append(rows, selectedRows(items, e.row, room-len(rows))...)
}

func keyboardHelp(w int) []string {
	return []string{
		heading("HELP"),
		helpLine(w, switchTab, commands, helpKey, quit),
		"/settings   CFAS settings (mock session)",
		"/priority   Editor priority",
		"/approval   Approval mode",
		"/testing    Testing mode",
		"/layout     Views and panels",
		"Timeline    ↑↓ zoom · ←→ inspect · Esc clear",
		"Lists       ↑↓ scroll · PgUp/PgDn page",
		"Esc closes this panel",
	}
}
