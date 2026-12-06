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

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/store"
)

// PLAN.md §3.5, §7 step 5: notifyCommand gets each attention event recorded after
// the service started, as JSON, and none from before; a failing or slow command
// holds up nothing and drops no later event.
func TestStart(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s, err := store.Open(filepath.Join(t.TempDir(), "validator.db"), "game")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	record := func(typ api.EventType, attention bool) {
		t.Helper()
		if err := s.Update(ctx, func(tx *store.Tx) error {
			return tx.Event(time.Unix(0, 0), typ, "", attention, api.RoundWaitingData{Round: 1})
		}); err != nil {
			t.Fatal(err)
		}
	}
	record(api.EventTypeRoundWaiting, true) // before the restart: never sent

	got := make(chan api.Event)
	release := make(chan struct{})
	run := func(_ context.Context, raw []byte) error {
		var ev api.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Error(err)
		}
		got <- ev
		if ev.Seq == 2 {
			<-release // a hung command
			return errors.New("exit status 1")
		}
		return nil
	}
	if err := Start(ctx, s, run, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	record(api.EventTypeRoundWaiting, true)
	record(api.EventTypeRoundBarrierChanged, false)
	record(api.EventTypeEditorAttention, true) // recorded while the command for seq 2 hangs
	for _, want := range []int64{2, 4} {
		select {
		case ev := <-got:
			if ev.Seq != want || !ev.Attention {
				t.Fatalf("got %+v, want seq %d", ev, want)
			}
		case <-time.After(10 * time.Second): // a guard against a hang, not a wait for progress
			t.Fatalf("no event %d", want)
		}
		if want == 2 {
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
