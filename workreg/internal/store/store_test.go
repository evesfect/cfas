package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestWakeCheckNotifiesNoOne(t *testing.T) {
	t.Parallel()
	s := open(t)
	ctx := context.Background()
	if _, err := s.Claim(ctx, "game", "claude:1", 1, nil, false, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	changed, cancel := s.Subscribe()
	defer cancel()
	if _, ok, err := s.Wake(ctx, "T1"); err != nil || ok {
		t.Fatalf("wake of an implementing task: %v %v", ok, err)
	}
	select {
	case <-changed:
		t.Fatal("checking for a wake signalled subscribers, so every wait would spin")
	default:
	}
}

func TestUnblockWakesOnlyWhenSomeoneElseUnblocks(t *testing.T) {
	t.Parallel()
	ctx, at := context.Background(), time.Unix(0, 0)
	for _, tc := range []struct {
		name, by string
		wake     bool
	}{
		{"a human unblocks", "human:eve", true},
		{"the owner unblocks itself", "claude:1", false},
	} {
		s := open(t)
		if _, err := s.Claim(ctx, "game", "claude:1", 1, nil, false, at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Block(ctx, "T1", api.Blocker{Kind: api.Reason, Text: "waiting for art"}, "claude:1", at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Unblock(ctx, "T1", "", tc.by, at); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := s.Wake(ctx, "T1"); ok != tc.wake {
			t.Errorf("%s: woke = %v, want %v", tc.name, ok, tc.wake)
		}
		if _, ok, _ := s.Wake(ctx, "T1"); ok {
			t.Errorf("%s: an unblock woke the agent twice", tc.name)
		}
	}
}

func TestClaimRegistersNewParticipant(t *testing.T) {
	t.Parallel()
	s := open(t)
	ctx := context.Background()
	if _, err := s.Claim(ctx, "game", "claude:7", 12, nil, false, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM participants WHERE id = 'claude:7'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("participants with id claude:7 = %d (err %v), want 1", n, err)
	}
}

func TestConcurrentClaimsAreAtomic(t *testing.T) {
	t.Parallel()
	s := open(t)
	const claimers = 20
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		won, lost int
	)
	for i := range claimers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Claim(context.Background(), "game", "claude:1", i+1,
				[]api.ScopeEntry{{Glob: "Assets/UI/**", Mode: api.Write}}, false, time.Unix(0, 0))
			var conflict *ConflictError
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				won++
			case errors.As(err, &conflict):
				lost++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if won != 1 || lost != claimers-1 {
		t.Fatalf("won %d, lost %d; want exactly one claim to win", won, lost)
	}
}

func TestOpenUpgradesVersion1Database(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "workreg.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1 + "PRAGMA user_version = 1;"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO participants VALUES ('claude:1', 'x');
		INSERT INTO tasks(project, issue, owner, state, created_at, updated_at)
		VALUES ('game', 1, 'claude:1', 'implementing', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if task, err := s.Task(context.Background(), "T1"); err != nil || task.Stale {
		t.Fatalf("v1 task after upgrade: %+v %v", task, err)
	}
	if _, err := s.Holds(context.Background(), time.Now()); err != nil {
		t.Fatalf("holds table after upgrade: %v", err)
	}
}

func TestRegistrationEvents(t *testing.T) {
	t.Parallel()
	s := open(t)
	ctx, at := context.Background(), time.Unix(0, 0)
	if _, _, err := s.Register(ctx, "game", api.Claude, "a", "", at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Register(ctx, "game", api.Claude, "a", "", at); err != nil {
		t.Fatal(err)
	}
	if err := s.Unbind(ctx, "game", "claude:1", at); err != nil {
		t.Fatal(err)
	}
	events, err := s.Events(ctx, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range events {
		types = append(types, string(e.Type))
	}
	if want := []string{"participant.registered", "participant.unregistered"}; !slices.Equal(types, want) {
		t.Errorf("events %v, want %v", types, want)
	}
}
