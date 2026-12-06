package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
)

func TestVisibilityEvents(t *testing.T) {
	t.Parallel()
	ctx, at := context.Background(), time.Unix(0, 0)
	s := open(t)
	p, _, err := s.Register(ctx, "game", api.Claude, "a", "Joshy", at)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []api.ParticipantActivity{api.Working, api.Working, api.Idle} {
		if err := s.SetParticipantActivity(ctx, "game", p.Id, a, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordEdit(ctx, "game", "Assets/UI.cs", p.Id, at); err != nil {
		t.Fatal(err)
	}
	task, err := s.Claim(ctx, "game", p.Id, issue(1), "", []api.ScopeEntry{{Glob: "Assets/**", Mode: api.Write}}, false, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []bool{false, true, true, false, false} {
		if err := s.SetStale(ctx, task.Id, stale, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Release(ctx, task.Id, "human:eve", false, at); err != nil {
		t.Fatal(err)
	}
	events, err := s.Events(ctx, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ typ, key, value string }{
		{"participant.registered", "", ""},
		{"participant.activity", "activity", "working"},
		{"participant.activity", "activity", "idle"},
		{"edit.recorded", "path", "Assets/UI.cs"},
		{"task.claimed", "owner", p.Id},
		{"task.stale", "owner", p.Id},
		{"task.fresh", "owner", p.Id},
		{"task.released", "owner", p.Id},
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(events), len(want), events)
	}
	for i, w := range want {
		ev := events[i]
		if string(ev.Type) != w.typ || ev.Project != "game" {
			t.Fatalf("event %d: %+v", i, ev)
		}
		if w.key == "" {
			continue
		}
		b, err := ev.Data.MarshalJSON()
		var data map[string]any
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &data); err != nil {
			t.Fatal(err)
		}
		if data[w.key] != w.value {
			t.Errorf("%s data %s: want %s=%q", w.typ, b, w.key, w.value)
		}
		if w.typ == "participant.activity" && (data["participantId"] != p.Id || ev.Attention) {
			t.Errorf("activity event %+v: %s", ev, b)
		}
		if w.typ == "edit.recorded" && (len(data) != 1 || ev.Attention) {
			t.Errorf("edit event %+v: %s", ev, b)
		}
	}
}
