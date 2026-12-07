package main

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func press(m model, keys ...tea.Key) model {
	for _, key := range keys {
		next, _ := m.Update(tea.KeyPressMsg(key))
		m = next.(model)
	}
	return m
}

func TestPreviewCustomize(t *testing.T) {
	t.Parallel()
	m := model{w: 90, h: 24, timeline: mockTimeline(), layoutPath: filepath.Join(t.TempDir(), "layout.json")}
	m = press(m, tea.Key{Code: '/', Text: "/"}, tea.Key{Code: 'l', Text: "l"}, tea.Key{Code: 'a', Text: "a"})
	frame := ansi.Strip(m.frame())
	if !strings.Contains(frame, "/layout") || strings.Contains(frame, "Recent service events") {
		t.Fatalf("picker did not filter:\n%s", frame)
	}
	m = press(m, tea.Key{Code: tea.KeyEnter}, tea.Key{Code: 'n', Text: "n"})
	for _, r := range "Ops q" {
		m = press(m, tea.Key{Code: r, Text: string(r)})
	}
	m = press(m, tea.Key{Code: tea.KeyEnter}, tea.Key{Code: 'a', Text: "a"}, tea.Key{Code: tea.KeyEnter}, tea.Key{Code: 'a', Text: "a"}, tea.Key{Code: tea.KeyEnter}, tea.Key{Code: tea.KeyUp, Mod: tea.ModAlt}, tea.Key{Code: tea.KeyEnter})
	got, err := loadViews(m.layoutPath)
	if err != nil || len(got) != 3 || got[2].Name != "Ops q" || strings.Join(got[2].Panels, ",") != "attention,agents" {
		t.Fatalf("saved views = %#v, %v", got, err)
	}
	frame = ansi.Strip(m.frame())
	if a, b := strings.Index(frame, "NEEDS YOU"), strings.Index(frame, "AGENTS"); a < 0 || b <= a {
		t.Fatalf("custom panel order not rendered:\n%s", frame)
	}
	m.openLayout()
	m = press(m, tea.Key{Code: 'r', Text: "r"}, tea.Key{Code: '2', Text: "2"}, tea.Key{Code: tea.KeyEnter}, tea.Key{Code: tea.KeyEnter})
	got, err = loadViews(m.layoutPath)
	if err != nil || len(got) != 3 || got[2].Name != "Ops q2" {
		t.Fatalf("renamed views = %#v, %v", got, err)
	}
	m.openLayout()
	m = press(m, tea.Key{Code: 'x', Text: "x"}, tea.Key{Code: tea.KeyEscape})
	if got := strings.Join(m.views[2].Panels, ","); got != "attention,agents" {
		t.Fatalf("discard changed the active layout: %s", got)
	}
}
