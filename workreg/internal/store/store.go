// Package store persists workreg's participants, tasks and events in SQLite.
// Every change is written in one transaction together with its event.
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

	"github.com/evesfect/unity-orchestration/workreg/internal/api"
	"github.com/evesfect/unity-orchestration/workreg/internal/task"
)

//go:embed schema.sql
var schema string

// ErrNotFound is returned for an unknown task.
var ErrNotFound = errors.New("not found")

// Store is workreg's database.
type Store struct {
	db   *sql.DB
	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

// Open opens or creates the database at path.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	// busy_timeout makes a second process wait for the writer instead of failing at once.
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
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
	if version > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if _, err := tx.Exec("PRAGMA user_version = 1"); err != nil {
		return err
	}
	return tx.Commit()
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Subscribe returns a channel that receives a signal after every committed change.
// Signals are coalesced: a reader catches up by reading events after its last sequence number.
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

// Claim creates a task in implementing with the given scope.
func (s *Store) Claim(ctx context.Context, project, owner string, issue int, scope []api.ScopeEntry, now time.Time) (api.Task, error) {
	var t api.Task
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := register(ctx, tx, owner, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO tasks(project, issue, owner, state, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?)`,
			project, issue, owner, task.Implementing, stamp(now), stamp(now))
		if err != nil {
			return err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for _, e := range scope {
			if _, err := tx.ExecContext(ctx, `INSERT INTO scope_entries(task_seq, glob, mode, system) VALUES(?, ?, ?, ?)`,
				seq, e.Glob, e.Mode, e.System); err != nil {
				return err
			}
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "task.claimed", t, api.TaskClaimedData{Task: t})
	})
	return t, err
}

// ChangeState moves a task to another state following the §4.1 transitions.
// A ref given on the move to awaiting-approval is kept as the task's test reference.
func (s *Store) ChangeState(ctx context.Context, id string, to task.State, note, ref, by string, now time.Time) (api.Task, error) {
	var t api.Task
	err := s.write(ctx, func(tx *sql.Tx) error {
		seq, err := lookup(ctx, tx, id)
		if err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		from := task.State(t.State)
		if err := task.Transition(from, to, t.CommitInfo != nil); err != nil {
			return err
		}
		if err := register(ctx, tx, by, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET state = ?, updated_at = ? WHERE seq = ?`, to, stamp(now), seq); err != nil {
			return err
		}
		if to == task.AwaitingApproval && ref != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET test_ref = ? WHERE seq = ?`, ref, seq); err != nil {
				return err
			}
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "task.state_changed", t, api.TaskStateChangedData{
			From: api.TaskState(from), To: api.TaskState(to), Note: optional(note), Ref: optional(ref),
		})
	})
	return t, err
}

// Release moves a task to released, which frees its scope.
func (s *Store) Release(ctx context.Context, id, by string, reverted bool, now time.Time) (api.Task, error) {
	var t api.Task
	err := s.write(ctx, func(tx *sql.Tx) error {
		seq, err := lookup(ctx, tx, id)
		if err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		if err := task.Transition(task.State(t.State), task.Released, t.CommitInfo != nil); err != nil {
			return err
		}
		if err := register(ctx, tx, by, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET state = ?, updated_at = ? WHERE seq = ?`, task.Released, stamp(now), seq); err != nil {
			return err
		}
		if t, err = load(ctx, tx, seq); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "task.released", t, api.TaskReleasedData{Reverted: reverted})
	})
	return t, err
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
		if tid.Valid {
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
		`SELECT project, issue, owner, state, commit_info, blocker, test_ref, commit_hash, created_at, updated_at FROM tasks WHERE seq = ?`, seq).
		Scan(&t.Project, &t.Issue, &t.Owner, &t.State, &commitInfo, &blocker, &testRef, &hash, &created, &updated)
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

// register records a participant the first time it is used (§3.6).
func register(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO participants(id, created_at) VALUES(?, ?) ON CONFLICT(id) DO NOTHING`, id, stamp(now))
	return err
}

func appendEvent(ctx context.Context, tx *sql.Tx, now time.Time, typ string, t api.Task, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO events(ts, type, project, task, attention, data) VALUES(?, ?, ?, ?, 0, ?)`,
		stamp(now), typ, t.Project, t.Id, raw)
	return err
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
