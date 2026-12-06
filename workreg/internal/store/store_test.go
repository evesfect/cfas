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
	"github.com/evesfect/cfas/workreg/internal/task"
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
	if _, err := s.Claim(ctx, "game", "claude:1", issue(1), "", nil, false, time.Unix(0, 0)); err != nil {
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
		if _, err := s.Claim(ctx, "game", "claude:1", issue(1), "", nil, false, at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Block(ctx, "T1", api.Blocker{Kind: api.Reason, Text: "waiting for art"}, "claude:1", at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Unblock(ctx, "T1", "", nil, tc.by, at); err != nil {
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

func TestRetryAnswerCannotReplay(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"before consumption", "after consumption", "after reopening"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			ctx, at := context.Background(), time.Unix(0, 0)
			path := filepath.Join(t.TempDir(), "workreg.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			const owner, validator, human = "claude:1", "service:validator", "human:eve"
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			_, err = s.Claim(ctx, "game", owner, issue(1), "", nil, false, at)
			must(err)
			_, err = s.SetCommitInfo(ctx, "T1", api.CommitInfo{Message: "Fix bug"}, owner, at)
			must(err)
			budget := api.RetryBudget{Id: "first", Generation: 4}
			blocker := api.Blocker{Kind: api.Question, Text: "Retry?", RetryBudget: &budget}
			_, err = s.Block(ctx, "T1", blocker, validator, at)
			must(err)
			granted, err := s.Unblock(ctx, "T1", "retry", &budget, human, at)
			must(err)
			grant := granted.Blocker.RetryGrant
			if grant == nil {
				t.Fatal("first answer did not mint a grant")
			}
			wantState := api.TaskStateImplementing
			if step != "before consumption" {
				_, err = s.ChangeState(ctx, "T1", api.StateChange{State: api.TaskStateAwaitingTest, RetryGrant: grant}, validator, true, at)
				must(err)
				wantState = api.TaskStateAwaitingTest
				grant = nil
			}
			if step == "after reopening" {
				must(s.Close())
				s, err = Open(path)
				must(err)
			}
			if _, err := s.Unblock(ctx, "T1", "retry", &budget, human, at); !errors.Is(err, task.ErrInvalidTransition) {
				t.Errorf("replayed answer: got %v, want state conflict", err)
			}
			current, err := s.Task(ctx, "T1")
			must(err)
			if current.State != wantState || (current.Blocker.RetryGrant == nil) != (grant == nil) {
				t.Errorf("replay changed state or grant: %+v", current)
			}
			if step == "after reopening" {
				if current.State == api.TaskStateAwaitingTest {
					_, err = s.ChangeState(ctx, "T1", api.StateChange{State: api.TaskStateImplementing}, validator, true, at)
					must(err)
				}
				if _, err := s.Block(ctx, "T1", blocker, validator, at); !errors.Is(err, task.ErrInvalidTransition) {
					t.Errorf("reissued consumed challenge: got %v, want state conflict", err)
				}
				_, err = s.ChangeState(ctx, "T1", api.StateChange{State: api.TaskStateBlocked}, owner, true, at)
				must(err)
				if _, err := s.Unblock(ctx, "T1", "retry", &budget, human, at); !errors.Is(err, task.ErrInvalidTransition) {
					t.Errorf("answered retained blocker: got %v, want state conflict", err)
				}
				// Older stores could reissue the same challenge after it was consumed.
				must(s.write(ctx, func(tx *sql.Tx) error {
					return appendEvent(ctx, tx, at, "task.blocked", "game", "T1", true, api.TaskBlockedData{Blocker: blocker})
				}))
				if _, err := s.Unblock(ctx, "T1", "retry", &budget, human, at); !errors.Is(err, task.ErrInvalidTransition) {
					t.Errorf("answered previously consumed challenge: got %v, want state conflict", err)
				}
				if _, err := s.Unblock(ctx, "T1", "", nil, owner, at); err != nil {
					t.Fatal(err)
				}
				fresh := api.RetryBudget{Id: "fresh", Generation: budget.Generation}
				blocker.RetryBudget = &fresh
				_, err = s.Block(ctx, "T1", blocker, validator, at)
				must(err)
				next, err := s.Unblock(ctx, "T1", "retry", &fresh, human, at)
				must(err)
				if next.Blocker.RetryGrant == nil || next.Blocker.RetryGrant.Budget != fresh {
					t.Fatal("fresh challenge did not authorize another grant")
				}
			}
		})
	}
}

func TestUnblockRequiresBlockedState(t *testing.T) {
	t.Parallel()
	for _, state := range []api.TaskState{api.TaskStateAwaitingTest, api.TaskStateFailed} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			ctx, at := context.Background(), time.Unix(0, 0)
			s := open(t)
			const owner = "claude:1"
			if _, err := s.Claim(ctx, "game", owner, issue(1), "", nil, false, at); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetCommitInfo(ctx, "T1", api.CommitInfo{Message: "Fix bug"}, owner, at); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ChangeState(ctx, "T1", api.StateChange{State: api.TaskStateAwaitingTest}, owner, true, at); err != nil {
				t.Fatal(err)
			}
			if state == api.TaskStateFailed {
				if _, err := s.ChangeState(ctx, "T1", api.StateChange{State: state}, "service:validator", true, at); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Unblock(ctx, "T1", "", nil, owner, at); !errors.Is(err, task.ErrInvalidTransition) {
				t.Fatalf("unblock from %s: got %v, want state conflict", state, err)
			}
		})
	}
}

func TestClaimRegistersNewParticipant(t *testing.T) {
	t.Parallel()
	s := open(t)
	ctx := context.Background()
	if _, err := s.Claim(ctx, "game", "claude:7", issue(12), "", nil, false, time.Unix(0, 0)); err != nil {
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
			_, err := s.Claim(context.Background(), "game", "claude:1", issue(i+1), "",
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

func TestUpgradeKeepsCommitInfoAsMessage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, info, want string }{
		{"notes", `{"type":"feat","summary":"Add menu","notes":["Opens on Esc","- Closes on click"]}`, "feat: Add menu\n\n- Opens on Esc\n- Closes on click"},
		{"no notes", `{"type":"fix","summary":"Fix jump","notes":[]}`, "fix: Fix jump"},
	} {
		path := filepath.Join(t.TempDir(), "workreg.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(schemaV1 + "PRAGMA user_version = 1;"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO participants VALUES ('claude:1', 'x');
			INSERT INTO tasks(project, issue, owner, state, commit_info, created_at, updated_at)
			VALUES ('game', 0, 'claude:1', 'implementing', ?, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`, tc.info); err != nil {
			t.Fatal(err)
		}
		db.Close()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		task, err := s.Task(context.Background(), "T1")
		s.Close()
		if err != nil || task.CommitInfo == nil || task.CommitInfo.Message != tc.want || task.Issue != nil {
			t.Errorf("%s: got %+v %v", tc.name, task, err)
		}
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

func issue(n int) *int { return &n }
