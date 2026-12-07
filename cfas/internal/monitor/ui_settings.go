package monitor

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/filepicker"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type setting struct {
	id, label, initial string
	choices            []string
	typeOf             string
}

var settings = []setting{
	{"priority", "Priority", "agents", []string{"agents", "user"}, ""},
	{"approval", "Approval", "auto", []string{"auto", "balanced", "manual", "custom"}, ""},
	{"testing", "Testing", "balanced", []string{"balanced", "strict", "custom"}, ""},
	{"issues", "Issues", "optional", []string{"optional", "required"}, ""},
	{"approval-rule", "Approval custom rule", "", nil, "file"},
	{"testing-rule", "Testing custom rule", "", nil, "file"},
	{"project", "Project ID", "", nil, "project"},
	{"owner", "Owner", "", nil, "required"},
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

func (m monitorModel) settingValue(id string) string {
	switch id {
	case "priority":
		if m.snapshot.Priority != "" {
			return m.snapshot.Priority
		}
	case "approval":
		if m.snapshot.Approval != "" {
			return m.snapshot.Approval
		}
	case "testing":
		if m.snapshot.Testing != "" {
			return m.snapshot.Testing
		}
	}
	if value, ok := m.values[id]; ok {
		return value
	}
	return ""
}

func (m *monitorModel) openSettings(id string) tea.Cmd {
	m.subview = "settings"
	m.settingsEditor = settingsEditor{}
	if m.options.ReadSettings != nil {
		values, err := m.options.ReadSettings()
		if err != nil {
			m.settingsEditor.notice = err.Error()
		} else {
			m.values = values
		}
	}
	for i, s := range settings {
		if s.id == id {
			m.settingsEditor.row = i
			return m.editSetting()
		}
	}
	return nil
}

func (m *monitorModel) editSetting() tea.Cmd {
	e := &m.settingsEditor
	field := settings[e.row]
	e.notice = ""
	if (runtimeSetting(field.id) && m.control == nil) || (!runtimeSetting(field.id) && m.options.WriteSetting == nil) {
		e.notice = "This setting is read-only in this session"
		return nil
	}
	e.editing = true
	if field.typeOf == "file" {
		e.files = filepicker.New()
		e.files.AutoHeight, e.files.ShowSize, e.files.ShowPermissions = false, false, false
		e.files.AllowedTypes = []string{".md", ".txt"}
		if m.options.Repo != "" {
			e.files.CurrentDirectory = m.options.Repo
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

func (m *monitorModel) updateSettings(msg tea.KeyPressMsg) tea.Cmd {
	e := &m.settingsEditor
	if !e.editing {
		switch msg.String() {
		case "esc":
			m.subview = ""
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
			return m.importRule(field, path)
		} else if ok, _ := e.files.DidSelectDisabledFile(msg); ok {
			e.notice = "Choose a .md or .txt file"
		}
		return cmd
	}
	switch msg.String() {
	case "enter":
		if m.bodyRoom() <= 2+len(settingGuidance(field, m.w)) {
			return nil
		}
		value := m.input.Value()
		if len(field.choices) > 0 {
			value = field.choices[e.choice]
		}
		return m.applySetting(field, value)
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

func runtimeSetting(id string) bool { return id == "priority" || id == "approval" || id == "testing" }

func (m *monitorModel) applySetting(field setting, value string) tea.Cmd {
	e := &m.settingsEditor
	e.notice = m.validateSetting(field, value)
	if e.notice != "" {
		return nil
	}
	e.editing = false
	if runtimeSetting(field.id) {
		return m.runControl(field.id + "-" + value)
	}
	write := m.options.WriteSetting
	return func() tea.Msg { return settingsSaved{field.id, value, write(field.id, value)} }
}

func (m *monitorModel) importRule(field setting, path string) tea.Cmd {
	write := m.options.WriteSetting
	m.settingsEditor.editing = false
	return func() tea.Msg {
		file, err := os.Open(path)
		if err != nil {
			return settingsSaved{id: field.id, err: err}
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return settingsSaved{id: field.id, err: err}
		}
		if !info.Mode().IsRegular() {
			return settingsSaved{id: field.id, err: fmt.Errorf("choose a regular text file")}
		}
		const limit = 64 << 10
		data, err := io.ReadAll(io.LimitReader(file, limit+1))
		if err == nil && (len(data) > limit || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || strings.TrimSpace(string(data)) == "") {
			err = fmt.Errorf("choose a nonempty UTF-8 text file under 64 KiB")
		}
		if err == nil {
			err = write(field.id, string(data))
		}
		return settingsSaved{field.id, string(data), err}
	}
}

type settingsSaved struct {
	id, value string
	err       error
}

func (m monitorModel) validateSetting(field setting, value string) string {
	if field.id == "approval" || field.id == "testing" {
		if value == "custom" && strings.TrimSpace(m.settingValue(field.id+"-rule")) == "" {
			return "Import a custom rule, then restart CFAS before enabling custom mode"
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

func (m monitorModel) pickingRule() bool {
	return m.subview == "settings" && m.settingsEditor.editing && settings[m.settingsEditor.row].typeOf == "file"
}

func (m monitorModel) settingsFileRoom() int {
	return m.bodyRoom() - 4 - len(settingGuidance(settings[m.settingsEditor.row], m.w))
}

func (m monitorModel) settingsRows(w, room int) []string {
	e := m.settingsEditor
	rows := []string{heading("SETTINGS") + dim("  ·  CFAS project")}
	if e.editing {
		field := settings[e.row]
		rows = append(rows, heading(field.label))
		for _, line := range settingGuidance(field, w) {
			rows = append(rows, dim(line))
		}
		if field.typeOf == "file" {
			rows = append(rows, "Choose file: "+monitorText(e.files.CurrentDirectory))
			if room > len(rows)+1 {
				rows = append(rows, strings.Split(strings.TrimSuffix(e.files.View(), "\n"), "\n")...)
			}
			hint := "↑↓ select · ← parent · Enter open or choose · Esc back"
			if e.notice != "" {
				hint = monitorText(e.notice)
			}
			return append(rows, dim(hint))
		}
		if len(field.choices) == 0 {
			rows = append(rows, m.input.View())
		} else {
			rows = append(rows, selectedRows(field.choices, e.choice, room-len(rows)-2)...)
		}
		if e.notice != "" {
			rows = append(rows, color(monitorText(e.notice), monitorWarn))
		}
		return append(rows, helpLine(w, binding("enter", "Enter", "apply"), binding("esc", "Esc", "back")))
	}
	rows = append(rows, helpLine(w, binding("up", "↑↓", "select"), binding("enter", "Enter", "edit"), binding("esc", "Esc", "close")))
	if e.notice != "" {
		rows = append(rows, color(monitorText(e.notice), monitorWarn))
	}
	items := make([]string, len(settings))
	for i, field := range settings {
		value := m.settingValue(field.id)
		if value == "" {
			value = "—"
		} else if field.typeOf == "file" {
			value = "Imported rule"
		}
		label := monitorFit(field.label, max(1, w-9))
		items[i] = label + dim("  ·  ") + monitorText(value)
	}
	return append(rows, selectedRows(items, e.row, room-len(rows))...)
}
