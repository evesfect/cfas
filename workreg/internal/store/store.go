// Package store persists workreg's participants, tasks, holds, edit records and
// events in SQLite. Each change is written in one transaction together with its event.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/scope"
	"github.com/evesfect/cfas/workreg/internal/task"
)

var (
	//go:embed schema.sql
	schemaV1 string
	//go:embed v2.sql
	schemaV2 string
	//go:embed v3.sql
	schemaV3 string
	//go:embed v4.sql
	schemaV4 string
	//go:embed v5.sql
	schemaV5 string
	//go:embed v6.sql
	schemaV6 string
	// migrations[i] upgrades a database from user_version i to i+1.
	migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6}
)

var errOutcomeAlreadyPublished = errors.New("outcome publication already resolved")

// ErrNotFound is returned for an unknown task or hold.
var ErrNotFound = errors.New("not found")

// ErrValidatorTransition is returned when another participant attempts a validator-owned transition.
var ErrValidatorTransition = errors.New("only validator may start or requeue test turns or publish test outcomes")

// ConflictError lists the other tasks' scope entries a claim or scope change overlaps.
type ConflictError struct{ Conflicts []api.Conflict }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("scope overlaps %d entries of other tasks", len(e.Conflicts))
}

// Store is workreg's database.
type Store struct {
	db   *sql.DB
	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

// Open opens or creates the database at path and upgrades its schema.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// busy_timeout makes a second process wait for the writer instead of failing at once.
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// One connection serializes writes, which makes claims and scope changes atomic.
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, subs: map[chan struct{}]struct{}{}}, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[version]); err != nil {
			tx.Rollback()
			return fmt.Errorf("schema v%d: %w", version+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Subscribe returns a channel that receives a signal after every committed change.
// Signals are coalesced: a reader catches up by reading the current state or events.
func (s *Store) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

func (s *Store) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notify()
	return nil
}

// event is what a task change records.
type event struct {
	typ       string
	attention bool
	data      any
}

// change runs fn on an existing task inside a transaction, then reloads the task
// and records fn's event. fn returns no event when nothing should be recorded.
func (s *Store) change(ctx context.Context, id, by string, now time.Time, fn func(tx *sql.Tx, seq int64, t api.Task) (*event, error)) (api.Task, error) {
	var t api.Task
	err := s.write(ctx, func(tx *sql.Tx) error {
		seq, err := lookup(ctx, tx, id)
		if err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		if by != "" {
			if err := register(ctx, tx, by, now); err != nil {
				return err
			}
		}
		ev, err := fn(tx, seq, t)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET updated_at = ? WHERE seq = ?`, stamp(now), seq); err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		if ev == nil {
			return nil
		}
		return appendEvent(ctx, tx, now, ev.typ, t.Project, t.Id, ev.attention, ev.data)
	})
	return t, err
}

// move changes a task's state after checking the §4.1 transition. Leaving failed
// clears the rejection feedback, and any state change clears the stale flag and
// the pending approval wake.
func move(ctx context.Context, tx *sql.Tx, seq int64, t api.Task, to task.State) error {
	if err := task.Transition(task.State(t.State), to, t.CommitInfo != nil); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET state = ?, stale = 0, approval_pending = 0,
		rejection = CASE WHEN ? = 'failed' THEN rejection ELSE NULL END WHERE seq = ?`, to, to, seq)
	return err
}

// Claim creates a task in implementing, with an issue, a title or both. Unless force
// is set, a scope that overlaps another active task's scope is refused with a ConflictError.
func (s *Store) Claim(ctx context.Context, project, owner string, issue *int, title string, entries []api.ScopeEntry, force bool, now time.Time) (api.Task, error) {
	var t api.Task
	err := s.write(ctx, func(tx *sql.Tx) error {
		if !force {
			if conflicts, err := conflicts(ctx, tx, entries, 0); err != nil {
				return err
			} else if len(conflicts) > 0 {
				return &ConflictError{conflicts}
			}
		}
		if err := register(ctx, tx, owner, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO tasks(project, issue, title, owner, state, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			project, deref(issue), nullable(title), owner, task.Implementing, stamp(now), stamp(now)) // issue 0 is none
		if err != nil {
			return err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := insertEntries(ctx, tx, seq, entries); err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "task.claimed", project, t.Id, false, api.TaskClaimedData{Task: t, Owner: &t.Owner})
	})
	return t, err
}

// Conflicts reports the other active tasks' entries that the given entries overlap (a dry run).
func (s *Store) Conflicts(ctx context.Context, entries []api.ScopeEntry) ([]api.Conflict, error) {
	return conflicts(ctx, s.db, entries, 0)
}

// ChangeScope adds and removes scope entries of an active task, refusing overlaps unless forced.
func (s *Store) ChangeScope(ctx context.Context, id string, add []api.ScopeEntry, remove []string, force bool, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if !task.State(t.State).Active() {
			return nil, fmt.Errorf("%w: task %s is %s", task.ErrInvalidTransition, t.Id, t.State)
		}
		if !force {
			if conflicts, err := conflicts(ctx, tx, add, seq); err != nil {
				return nil, err
			} else if len(conflicts) > 0 {
				return nil, &ConflictError{conflicts}
			}
		}
		for _, g := range remove {
			if _, err := tx.ExecContext(ctx, `DELETE FROM scope_entries WHERE task_seq = ? AND glob = ?`, seq, g); err != nil {
				return nil, err
			}
		}
		if err := insertEntries(ctx, tx, seq, add); err != nil {
			return nil, err
		}
		after, err := load(ctx, tx, seq)
		return &event{"task.scope_changed", false, api.TaskScopeChangedData{Scope: after.Scope, Owner: &t.Owner}}, err
	})
}

// ChangeState moves a task to another state following the §4.1 transitions.
// A ref given on the move to awaiting-approval is kept as the task's test reference.
// On that move, ask says the task waits for the user: its agent is woken once to tell
// them, and the event asks for attention.
func (s *Store) ChangeState(ctx context.Context, id string, change api.StateChange, by string, ask bool, now time.Time) (api.Task, error) {
	to := task.State(change.State)
	current, err := s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if by != "service:validator" {
			switch {
			case t.State == api.TaskStateAwaitingTest && (to == task.Testing || to == task.Failed || to == task.AwaitingApproval),
				t.State == api.TaskStateTesting && (to == task.Failed || to == task.AwaitingApproval || to == task.AwaitingTest):
				return nil, ErrValidatorTransition
			}
		}
		if publication := change.TurnPublication; publication != nil {
			if *publication == "" || to != task.AwaitingApproval && to != task.Failed && to != task.AwaitingTest {
				return nil, fmt.Errorf("%w: invalid turn publication", task.ErrInvalidTransition)
			}
			var already bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
				WHERE task = ? AND type = 'task.state_changed' AND json_extract(data, '$.turnPublication') = ?)`, id, *publication).Scan(&already); err != nil {
				return nil, err
			}
			if already || t.State == api.TaskStateDone || t.State == api.TaskStateReleased {
				return nil, errOutcomeAlreadyPublished
			}
			passedWithoutTurn := t.State == api.TaskStateAwaitingTest && to == task.AwaitingApproval
			if t.State != api.TaskStateTesting && !passedWithoutTurn {
				return nil, fmt.Errorf("%w: %s has no test turn to publish", task.ErrInvalidTransition, id)
			}
		}
		if generation := change.RetryBudgetGeneration; generation != nil {
			if to != task.Failed || *generation <= 0 {
				return nil, fmt.Errorf("%w: a retry budget generation requires a failed outcome", task.ErrInvalidTransition)
			}
			var already bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
				WHERE task = ? AND type = 'task.state_changed' AND json_extract(data, '$.retryBudgetGeneration') = ?)`,
				id, *generation).Scan(&already); err != nil {
				return nil, err
			}
			if already || t.State == api.TaskStateDone || t.State == api.TaskStateReleased {
				return nil, errOutcomeAlreadyPublished
			}
			if t.State != api.TaskStateAwaitingTest && t.State != api.TaskStateTesting {
				return nil, fmt.Errorf("%w: %s has no test outcome to publish", task.ErrInvalidTransition, id)
			}
		}
		if grant := change.RetryGrant; grant != nil {
			generation, err := retryGeneration(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if to != task.AwaitingTest || t.State != api.TaskStateImplementing || grant.Budget.Generation != generation ||
				t.Blocker == nil || t.Blocker.RetryGrant == nil || *grant != *t.Blocker.RetryGrant {
				return nil, fmt.Errorf("%w: %s has no matching unused retry grant", task.ErrInvalidTransition, id)
			}
			t.Blocker.RetryGrant = nil
			raw, err := json.Marshal(t.Blocker)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET blocker = ? WHERE seq = ?`, raw, seq); err != nil {
				return nil, err
			}
		} else if to == task.AwaitingTest && !(t.State == api.TaskStateTesting && by == "service:validator") {
			// Ordinary blocks can replace the current blocker. The history
			// keeps the gate in force for every new readiness.
			generation, err := retryGeneration(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if generation > 0 {
				return nil, fmt.Errorf("%w: %s requires a matching unused retry grant", task.ErrInvalidTransition, t.Id)
			}
		}
		if err := move(ctx, tx, seq, t, to); err != nil {
			return nil, err
		}
		ask := ask && to == task.AwaitingApproval
		if to == task.AwaitingApproval {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET test_ref = COALESCE(NULLIF(?, ''), test_ref), approval_pending = ? WHERE seq = ?`,
				deref(change.Ref), ask, seq); err != nil {
				return nil, err
			}
		}
		return &event{"task.state_changed", ask, api.TaskStateChangedData{
			From: t.State, To: change.State, Note: change.Note, Ref: change.Ref, Owner: &t.Owner,
			TurnPublication: change.TurnPublication, RetryGrant: change.RetryGrant, RetryBudgetGeneration: change.RetryBudgetGeneration,
			SkipApproval: change.SkipApproval,
		}}, nil
	})
	if errors.Is(err, errOutcomeAlreadyPublished) {
		return current, nil
	}
	return current, err
}

// retryGeneration includes budget questions issued before failures carried the gate.
func retryGeneration(ctx context.Context, tx *sql.Tx, id string) (int, error) {
	var generation int
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CASE type
		WHEN 'task.state_changed' THEN json_extract(data, '$.retryBudgetGeneration')
		WHEN 'task.blocked' THEN json_extract(data, '$.blocker.retryBudget.generation') END), 0)
		FROM events WHERE task = ? AND type IN ('task.state_changed', 'task.blocked')`, id).Scan(&generation)
	return generation, err
}

// SetCommitInfo stores the task's commit message.
func (s *Store) SetCommitInfo(ctx context.Context, id string, info api.CommitInfo, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if !task.State(t.State).Active() {
			return nil, fmt.Errorf("%w: task %s is %s", task.ErrInvalidTransition, t.Id, t.State)
		}
		raw, err := json.Marshal(info)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET commit_info = ? WHERE seq = ?`, raw, seq)
		return nil, err
	})
}

// Block moves a task to blocked with a reason or a question; questions need a human (§5.10).
func (s *Store) Block(ctx context.Context, id string, b api.Blocker, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if budget := b.RetryBudget; budget != nil {
			generation, err := retryGeneration(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			var usedID bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
				WHERE task = ? AND type = 'task.blocked' AND json_extract(data, '$.blocker.retryBudget.id') = ?)`,
				id, budget.Id).Scan(&usedID); err != nil {
				return nil, err
			}
			if budget.Generation < generation || usedID {
				return nil, fmt.Errorf("%w: stale retry budget question", task.ErrInvalidTransition)
			}
			if t.State == api.TaskStateFailed {
				if err := move(ctx, tx, seq, t, task.Implementing); err != nil {
					return nil, err
				}
				t.State = api.TaskStateImplementing
			}
		}
		if err := move(ctx, tx, seq, t, task.Blocked); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET blocker = ?, unblock_pending = 0 WHERE seq = ?`, raw, seq); err != nil {
			return nil, err
		}
		return &event{"task.blocked", b.Kind == api.Question, api.TaskBlockedData{Blocker: b, Owner: &t.Owner}}, nil
	})
}

// Unblock returns a blocked task to implementing and keeps any answer. When someone
// other than the owner unblocks it, the owner's agent is waiting, so its wait reports it.
func (s *Store) Unblock(ctx context.Context, id, answer string, budget *api.RetryBudget, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if t.State != api.TaskStateBlocked {
			return nil, fmt.Errorf("%w: %s is %s and cannot be unblocked", task.ErrInvalidTransition, id, t.State)
		}
		b := api.Blocker{}
		if t.Blocker != nil {
			b = *t.Blocker
		}
		if budget != nil {
			generation, err := retryGeneration(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			// A generic state change may leave an older blocker on the task.
			var live bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT type = 'task.blocked'
				AND json_extract(data, '$.blocker.retryBudget.id') = ?
				AND json_extract(data, '$.blocker.retryBudget.generation') = ?
				FROM events WHERE task = ? AND type IN ('task.blocked', 'task.unblocked', 'task.state_changed')
				ORDER BY seq DESC LIMIT 1), 0)`, budget.Id, budget.Generation, id).Scan(&live); err != nil {
				return nil, err
			}
			if !live || budget.Generation != generation || b.Kind != api.Question || b.RetryBudget == nil || *budget != *b.RetryBudget {
				return nil, fmt.Errorf("%w: the retry budget question changed", task.ErrInvalidTransition)
			}
		}
		b.RetryGrant = nil
		if b.RetryBudget != nil && answer == "retry" && strings.HasPrefix(by, "human:") {
			if budget == nil {
				return nil, fmt.Errorf("%w: retry requires the current budget question", task.ErrInvalidTransition)
			}
			var granted bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
				WHERE task = ? AND type IN ('task.unblocked', 'task.state_changed')
				AND json_extract(data, '$.retryGrant.budget.id') = ?)`, id, budget.Id).Scan(&granted); err != nil {
				return nil, err
			}
			if granted {
				return nil, fmt.Errorf("%w: the retry budget question already authorized a grant", task.ErrInvalidTransition)
			}
			b.RetryGrant = &api.RetryGrant{Budget: *budget, Responder: by}
		}
		b.Answer = optional(answer)
		if err := move(ctx, tx, seq, t, task.Implementing); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET blocker = ?, unblock_pending = ? WHERE seq = ?`,
			raw, api.ParticipantId(by) != t.Owner, seq); err != nil {
			return nil, err
		}
		return &event{"task.unblocked", false, api.TaskUnblockedData{Answer: optional(answer), Owner: &t.Owner, RetryGrant: b.RetryGrant}}, nil
	})
}

// Reject moves a task awaiting approval to failed and keeps the feedback for its agent.
func (s *Store) Reject(ctx context.Context, id, feedback, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if t.State != api.TaskStateAwaitingApproval {
			return nil, fmt.Errorf("%w: task %s is %s, not awaiting-approval", task.ErrInvalidTransition, t.Id, t.State)
		}
		if err := move(ctx, tx, seq, t, task.Failed); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET rejection = ? WHERE seq = ?`, feedback, seq); err != nil {
			return nil, err
		}
		return &event{"task.rejected", false, api.TaskRejectedData{Feedback: feedback, RejectedBy: api.ParticipantId(by), Owner: &t.Owner}}, nil
	})
}

// Approve moves a task awaiting approval to done with the hash of its commit.
func (s *Store) Approve(ctx context.Context, id, hash, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if err := move(ctx, tx, seq, t, task.Done); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET commit_hash = ? WHERE seq = ?`, hash, seq); err != nil {
			return nil, err
		}
		return &event{"task.approved", false, api.TaskApprovedData{Commit: hash, ApprovedBy: api.ParticipantId(by), Owner: &t.Owner}}, nil
	})
}

// CommitFailed records that a commit made without the user failed: the task keeps
// waiting for approval, and its agent is woken once to tell the user.
func (s *Store) CommitFailed(ctx context.Context, id, reason, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if t.State != api.TaskStateAwaitingApproval {
			return nil, fmt.Errorf("%w: task %s is %s, not awaiting-approval", task.ErrInvalidTransition, t.Id, t.State)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET approval_pending = 1 WHERE seq = ?`, seq); err != nil {
			return nil, err
		}
		return &event{"task.commit_failed", true, api.TaskCommitFailedData{Error: reason, Owner: &t.Owner}}, nil
	})
}

// Release moves a task to released, which frees its scope.
func (s *Store) Release(ctx context.Context, id, by string, reverted bool, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if err := move(ctx, tx, seq, t, task.Released); err != nil {
			return nil, err
		}
		return &event{"task.released", false, api.TaskReleasedData{Reverted: reverted, Owner: &t.Owner}}, nil
	})
}

// Recover hands an active task to another participant.
func (s *Store) Recover(ctx context.Context, id, to, by string, now time.Time) (api.Task, error) {
	return s.change(ctx, id, by, now, func(tx *sql.Tx, seq int64, t api.Task) (*event, error) {
		if !task.State(t.State).Active() {
			return nil, fmt.Errorf("%w: task %s is %s", task.ErrInvalidTransition, t.Id, t.State)
		}
		if err := register(ctx, tx, to, now); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET owner = ?, stale = 0 WHERE seq = ?`, to, seq); err != nil {
			return nil, err
		}
		return &event{"task.recovered", false, api.TaskRecoveredData{From: t.Owner, To: to, Owner: &to}}, nil
	})
}

// SetStale records whether a task is stale and emits an event on either transition.
func (s *Store) SetStale(ctx context.Context, id string, stale bool, since, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		seq, err := lookup(ctx, tx, id)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE tasks SET stale = ? WHERE seq = ? AND stale != ?`, stale, seq, stale)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		t, err := load(ctx, tx, seq)
		if err != nil {
			return err
		}
		if !stale {
			return appendEvent(ctx, tx, now, "task.fresh", t.Project, t.Id, false, api.TaskFreshData{Owner: t.Owner})
		}
		return appendEvent(ctx, tx, now, "task.stale", t.Project, t.Id, true, api.TaskStaleData{Since: since, Owner: &t.Owner})
	})
}

// Wake reports whether a task needs its agent now (§5.7). It signals no subscribers,
// because waits re-check on every signal. An unblock or a wait for approval is
// reported to one wait only.
func (s *Store) Wake(ctx context.Context, id string) (task.WakeResult, bool, error) {
	seq, err := lookup(ctx, s.db, id)
	if err != nil {
		return task.WakeResult{}, false, err
	}
	var (
		state              task.State
		rejection, blocker sql.NullString
		pending, approval  bool
	)
	if err := s.db.QueryRowContext(ctx, `SELECT state, rejection, blocker, unblock_pending, approval_pending FROM tasks WHERE seq = ?`, seq).
		Scan(&state, &rejection, &blocker, &pending, &approval); err != nil {
		return task.WakeResult{}, false, err
	}
	answer := ""
	if pending && blocker.Valid {
		var b api.Blocker
		if err := json.Unmarshal([]byte(blocker.String), &b); err != nil {
			return task.WakeResult{}, false, err
		}
		if b.Answer != nil {
			answer = *b.Answer
		}
	}
	w, ok := task.Wake(id, state, rejection.String, pending, approval, answer)
	flag := map[task.WakeReason]string{task.WakeAnswered: "unblock_pending", task.WakeApproval: "approval_pending"}[w.Reason]
	if ok && flag != "" {
		// Only the wait that clears the flag reports it.
		res, err := s.db.ExecContext(ctx, `UPDATE tasks SET `+flag+` = 0 WHERE seq = ? AND `+flag+` = 1`, seq)
		if err != nil {
			return task.WakeResult{}, false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return task.WakeResult{}, false, nil
		}
	}
	return w, ok, nil
}

// Owned is one scope entry of an active task.
type Owned struct {
	Task  api.TaskRef
	Entry api.ScopeEntry
}

// ActiveEntries lists the scope entries of all active tasks, oldest task first.
func (s *Store) ActiveEntries(ctx context.Context) ([]Owned, error) {
	return activeEntries(ctx, s.db, 0)
}

func activeEntries(ctx context.Context, q querier, exceptSeq int64) ([]Owned, error) {
	rows, err := q.QueryContext(ctx, `SELECT t.seq, NULLIF(t.issue, 0), t.title, t.owner, e.glob, e.mode, e.system
		FROM scope_entries e JOIN tasks t ON t.seq = e.task_seq
		WHERE t.state NOT IN ('done', 'released') AND t.seq != ? ORDER BY t.seq, e.rowid`, exceptSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var owned []Owned
	for rows.Next() {
		var (
			o      Owned
			seq    int64
			system sql.NullString
		)
		if err := rows.Scan(&seq, &o.Task.Issue, &o.Task.Title, &o.Task.Owner, &o.Entry.Glob, &o.Entry.Mode, &system); err != nil {
			return nil, err
		}
		o.Task.Id = fmt.Sprintf("T%d", seq)
		if system.Valid {
			o.Entry.System = &system.String
		}
		owned = append(owned, o)
	}
	return owned, rows.Err()
}

func conflicts(ctx context.Context, q querier, entries []api.ScopeEntry, exceptSeq int64) ([]api.Conflict, error) {
	others, err := activeEntries(ctx, q, exceptSeq)
	if err != nil {
		return nil, err
	}
	found := []api.Conflict{}
	for _, e := range entries {
		for _, o := range others {
			if scope.Conflict(scope.Entry{Glob: e.Glob, Mode: scope.Mode(e.Mode)}, scope.Entry{Glob: o.Entry.Glob, Mode: scope.Mode(o.Entry.Mode)}) {
				found = append(found, api.Conflict{Glob: e.Glob, OtherGlob: o.Entry.Glob, Task: o.Task})
			}
		}
	}
	return found, nil
}

func insertEntries(ctx context.Context, tx *sql.Tx, seq int64, entries []api.ScopeEntry) error {
	for _, e := range entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO scope_entries(task_seq, glob, mode, system) VALUES(?, ?, ?, ?)`,
			seq, e.Glob, e.Mode, e.System); err != nil {
			return err
		}
	}
	return nil
}

// PlaceHold stores a write-hold.
func (s *Store) PlaceHold(ctx context.Context, project string, req api.HoldRequest, by string, now time.Time) (api.Hold, error) {
	var h api.Hold
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := register(ctx, tx, by, now); err != nil {
			return err
		}
		paths, _ := json.Marshal(req.Paths)
		exempt := []string{}
		if req.ExemptTasks != nil {
			exempt = *req.ExemptTasks
		}
		exemptRaw, _ := json.Marshal(exempt)
		var expires *string
		if req.ExpiresAt != nil {
			at := stamp(*req.ExpiresAt)
			expires = &at
			*req.ExpiresAt = req.ExpiresAt.UTC()
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO holds(paths, reason, expires_at, exempt, placed_by) VALUES(?, ?, ?, ?, ?)`,
			paths, req.Reason, expires, exemptRaw, by)
		if err != nil {
			return err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return err
		}
		h = api.Hold{Id: fmt.Sprintf("H%d", seq), Paths: req.Paths, Reason: req.Reason, ExpiresAt: req.ExpiresAt,
			ExemptTasks: &exempt, PlacedBy: api.ParticipantId(by)}
		return appendEvent(ctx, tx, now, "hold.placed", project, "", false, api.HoldPlacedData{Hold: h})
	})
	return h, err
}

// LiftHold removes a write-hold.
func (s *Store) LiftHold(ctx context.Context, project, id string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, ok := strings.CutPrefix(id, "H")
		seq, err := strconv.ParseInt(n, 10, 64)
		if !ok || err != nil {
			return ErrNotFound
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM holds WHERE seq = ?`, seq)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return appendEvent(ctx, tx, now, "hold.lifted", project, "", false, api.HoldLiftedData{HoldId: id})
	})
}

// Holds lists the holds that have not expired; a hold without an expiry lasts until lifted.
func (s *Store) Holds(ctx context.Context, now time.Time) ([]api.Hold, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, paths, reason, expires_at, exempt, placed_by FROM holds WHERE expires_at IS NULL OR expires_at > ? ORDER BY seq`, stamp(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	holds := []api.Hold{}
	for rows.Next() {
		var (
			h             api.Hold
			seq           int64
			paths, exempt string
			expiresAt     sql.NullString
		)
		if err := rows.Scan(&seq, &paths, &h.Reason, &expiresAt, &exempt, &h.PlacedBy); err != nil {
			return nil, err
		}
		h.Id = fmt.Sprintf("H%d", seq)
		if expiresAt.Valid {
			at, err := time.Parse(time.RFC3339Nano, expiresAt.String)
			if err != nil {
				return nil, err
			}
			h.ExpiresAt = &at
		}
		var ex []string
		if err := json.Unmarshal([]byte(paths), &h.Paths); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(exempt), &ex); err != nil {
			return nil, err
		}
		h.ExemptTasks = &ex
		holds = append(holds, h)
	}
	return holds, rows.Err()
}

// RecordEdit records that a participant edited a path.
func (s *Store) RecordEdit(ctx context.Context, project, path, participant string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := register(ctx, tx, participant, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO edits(path, participant, at) VALUES(?, ?, ?)`, path, participant, stamp(now)); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "edit.recorded", project, "", false, api.EditRecordedData{Path: path})
	})
}

// LastEditor returns the participant that last recorded an edit of path, or "".
func (s *Store) LastEditor(ctx context.Context, path string) (string, error) {
	var p string
	err := s.db.QueryRowContext(ctx, `SELECT participant FROM edits WHERE path = ? ORDER BY rowid DESC LIMIT 1`, path).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return p, err
}

// Task returns one task.
func (s *Store) Task(ctx context.Context, id string) (api.Task, error) {
	seq, err := lookup(ctx, s.db, id)
	if err != nil {
		return api.Task{}, err
	}
	return load(ctx, s.db, seq)
}

// Tasks lists tasks in creation order, optionally only active ones and only one owner's.
func (s *Store) Tasks(ctx context.Context, activeOnly bool, owner string) ([]api.Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq FROM tasks WHERE ? = '' OR owner = ? ORDER BY seq`, owner, owner)
	if err != nil {
		return nil, err
	}
	var seqs []int64
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			rows.Close()
			return nil, err
		}
		seqs = append(seqs, seq)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	tasks := []api.Task{}
	for _, seq := range seqs {
		t, err := load(ctx, s.db, seq)
		if err != nil {
			return nil, err
		}
		if !activeOnly || task.State(t.State).Active() {
			tasks = append(tasks, t)
		}
	}
	return tasks, nil
}

// LastSeq is the sequence number of the latest event, or 0.
func (s *Store) LastSeq(ctx context.Context) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq)
	return seq, err
}

// Events returns events after a sequence number, oldest first, optionally for one task only.
func (s *Store) Events(ctx context.Context, after int64, taskID string) ([]api.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, ts, type, project, task, attention, data FROM events WHERE seq > ? AND (? = '' OR task = ?) ORDER BY seq`,
		after, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []api.Event{}
	for rows.Next() {
		var (
			e    api.Event
			ts   string
			tid  sql.NullString
			data []byte
		)
		if err := rows.Scan(&e.Seq, &ts, &e.Type, &e.Project, &tid, &e.Attention, &data); err != nil {
			return nil, err
		}
		if e.Ts, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			return nil, err
		}
		if tid.Valid && tid.String != "" {
			e.Task = &tid.String
		}
		if err := e.Data.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func lookup(ctx context.Context, q querier, id string) (int64, error) {
	n, ok := strings.CutPrefix(id, "T")
	seq, err := strconv.ParseInt(n, 10, 64)
	if !ok || err != nil {
		return 0, ErrNotFound
	}
	if err := q.QueryRowContext(ctx, `SELECT seq FROM tasks WHERE seq = ?`, seq).Scan(&seq); errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	} else if err != nil {
		return 0, err
	}
	return seq, nil
}

func load(ctx context.Context, q querier, seq int64) (api.Task, error) {
	var (
		t                                  api.Task
		created, updated                   string
		commitInfo, blocker, testRef, hash sql.NullString
	)
	err := q.QueryRowContext(ctx,
		`SELECT project, NULLIF(issue, 0), title, owner, state, commit_info, blocker, test_ref, commit_hash, stale, created_at, updated_at FROM tasks WHERE seq = ?`, seq).
		Scan(&t.Project, &t.Issue, &t.Title, &t.Owner, &t.State, &commitInfo, &blocker, &testRef, &hash, &t.Stale, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return api.Task{}, ErrNotFound
	} else if err != nil {
		return api.Task{}, err
	}
	t.Id = fmt.Sprintf("T%d", seq)
	if t.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return api.Task{}, err
	}
	if t.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return api.Task{}, err
	}
	if commitInfo.Valid {
		t.CommitInfo = &api.CommitInfo{}
		if err := json.Unmarshal([]byte(commitInfo.String), t.CommitInfo); err != nil {
			return api.Task{}, err
		}
	}
	if blocker.Valid {
		t.Blocker = &api.Blocker{}
		if err := json.Unmarshal([]byte(blocker.String), t.Blocker); err != nil {
			return api.Task{}, err
		}
	}
	if testRef.Valid {
		t.TestRef = &testRef.String
	}
	if hash.Valid {
		t.Commit = &hash.String
	}
	rows, err := q.QueryContext(ctx, `SELECT glob, mode, system FROM scope_entries WHERE task_seq = ? ORDER BY rowid`, seq)
	if err != nil {
		return api.Task{}, err
	}
	defer rows.Close()
	t.Scope = []api.ScopeEntry{}
	for rows.Next() {
		var (
			e      api.ScopeEntry
			system sql.NullString
		)
		if err := rows.Scan(&e.Glob, &e.Mode, &system); err != nil {
			return api.Task{}, err
		}
		if system.Valid {
			e.System = &system.String
		}
		t.Scope = append(t.Scope, e)
	}
	return t, rows.Err()
}

// register records a participant the first time it is used (§3.5).
func register(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO participants(id, created_at) VALUES(?, ?) ON CONFLICT(id) DO NOTHING`, id, stamp(now))
	return err
}

func appendEvent(ctx context.Context, tx *sql.Tx, now time.Time, typ, project, taskID string, attention bool, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO events(ts, type, project, task, attention, data) VALUES(?, ?, ?, ?, ?, ?)`,
		stamp(now), typ, project, nullable(taskID), attention, raw)
	return err
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// ApprovalMode returns the approval mode a human set at runtime, or "" when none was set.
func (s *Store) ApprovalMode(ctx context.Context) (string, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'approval'`).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return mode, err
}

// SetApprovalMode saves the approval mode and records the change.
func (s *Store) SetApprovalMode(ctx context.Context, project, mode string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES('approval', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, mode); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "approval.changed", project, "", false, api.ApprovalChangedData{Mode: api.ApprovalMode(mode)})
	})
}
