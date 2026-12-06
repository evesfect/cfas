package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/store"
)

// PLAN.md §3.5, §7 step 5: notifyCommand gets each attention event recorded after
// the service started, as JSON, and none from before; a failing or slow command
// holds up nothing and drops no later event.
func TestStart(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	at := time.Unix(0, 0)
	s, err := store.Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	task, err := s.Claim(ctx, "game", "claude:1", issue(1), "", []api.ScopeEntry{{Glob: "Assets/**", Mode: api.Write}}, false, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStale(ctx, task.Id, true, at, at); err != nil { // before the restart: never sent
		t.Fatal(err)
	}
	before, err := s.Events(ctx, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	seq := before[len(before)-1].Seq

	got := make(chan api.Event)
	release := make(chan struct{})
	run := func(_ context.Context, raw []byte) error {
		var ev api.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Error(err)
		}
		got <- ev
		if ev.Type == api.TaskStale {
			<-release // a hung command
			return errors.New("exit status 1")
		}
		return nil
	}
	if err := Start(ctx, s, run, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []bool{false, true} { // task.fresh needs no one; task.stale does
		if err := s.SetStale(ctx, task.Id, stale, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Block(ctx, task.Id, api.Blocker{Kind: api.Question, Text: "Escape or Backspace?"}, "claude:1", at); err != nil {
		t.Fatal(err) // recorded while the command for task.stale hangs
	}
	for _, want := range []api.EventType{api.TaskStale, api.TaskBlocked} {
		select {
		case ev := <-got:
			if ev.Type != want || !ev.Attention || ev.Seq <= seq {
				t.Fatalf("got %+v, want %s", ev, want)
			}
			seq = ev.Seq
		case <-time.After(10 * time.Second): // a guard against a hang, not a wait for progress
			t.Fatalf("no %s", want)
		}
		if want == api.TaskStale {
			close(release)
		}
	}
}

// The command runs in the system shell as written, quotes included, with the event on stdin.
func TestCommand(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "event.json")
	if err := Command(context.Background(), `sort > "`+out+`"`, []byte(`{"seq":7}`)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(out); err != nil || strings.TrimSpace(string(data)) != `{"seq":7}` {
		t.Errorf("stdin: %q %v", data, err)
	}
	if err := Command(context.Background(), "exit 3", nil); err == nil {
		t.Error("a failing command reported no error")
	}
}

func issue(n int) *int { return &n }
