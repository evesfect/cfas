package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

func TestPreviewLoadSavedViews(t *testing.T) {
	t.Parallel()
	oldOverview := viewSpec{"Overview", []string{"agents", "attention", "round", "timeline"}}
	oldTimeline := viewSpec{"Timeline", []string{"timeline"}}
	renamed := viewSpec{"Ops", oldOverview.Panels}
	reordered := viewSpec{"Overview", []string{"attention", "agents", "round", "timeline"}}
	extra := viewSpec{"Ops", []string{"events"}}
	for _, tc := range []struct {
		name  string
		saved []viewSpec
		want  []viewSpec
	}{
		{"old defaults", []viewSpec{oldOverview, oldTimeline}, []viewSpec{{"View 1", oldTimeline.Panels}, {"View 2", oldOverview.Panels}}},
		{"renamed view", []viewSpec{renamed, oldTimeline}, nil},
		{"changed panels", []viewSpec{reordered, oldTimeline}, nil},
		{"swapped views", []viewSpec{oldTimeline, oldOverview}, nil},
		{"extra view", []viewSpec{oldOverview, oldTimeline, extra}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := tc.want
			if want == nil {
				want = tc.saved
			}
			path := filepath.Join(t.TempDir(), "layout.json")
			before, err := json.Marshal(tc.saved)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadViews(path)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("loadViews = %#v, %v; want %#v", got, err, want)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, before) {
				t.Fatalf("saved layout was changed: %q, %v", after, err)
			}
		})
	}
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
