// Package store persists validator's rounds, readiness, results, settings and
// events in SQLite. Each change is written in one transaction together with its events.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/evesfect/cfas/validator/internal/api"
)

//go:embed schema.sql
var schema string

// Table names a table of JSON documents.
type Table string

const (
	Rounds    Table = "rounds"
	Readiness Table = "readiness"
	Results   Table = "results"
)

// Store is validator's database.
type Store struct {
	db      *sql.DB
	project string
	mu      sync.Mutex
	subs    map[chan struct{}]struct{}
}

// Open opens or creates the database at path. project names the events' project.
func Open(path, project string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, err
	}
	if version == 0 {
		if _, err := db.Exec(schema + "PRAGMA user_version = 1;"); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{db: db, project: project, subs: map[chan struct{}]struct{}{}}, nil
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

// Tx is one transaction of Update.
type Tx struct {
	ctx     context.Context
	tx      *sql.Tx
	project string
}

// Put stores doc as JSON under key, replacing what was there.
func (t *Tx) Put(table Table, key any, doc any) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT OR REPLACE INTO `+string(table)+` VALUES(?, ?)`, key, raw)
	return err
}

// Delete removes the document under key, if any.
func (t *Tx) Delete(table Table, key any) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM `+string(table)+` WHERE `+keyColumn(table)+` = ?`, key)
	return err
}

// Set stores a setting.
func (t *Tx) Set(key, value string) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT OR REPLACE INTO settings VALUES(?, ?)`, key, value)
	return err
}

// Event appends an event; data has the schema named after its type.
func (t *Tx) Event(at time.Time, typ api.EventType, task string, attention bool, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var taskID any
	if task != "" {
		taskID = task
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO events(ts, type, project, task, attention, data) VALUES(?, ?, ?, ?, ?, ?)`,
		at.UTC().Format(time.RFC3339Nano), typ, t.project, taskID, attention, raw)
	return err
}

// Update runs fn in one transaction and signals the subscribers once it commits.
func (s *Store) Update(ctx context.Context, fn func(*Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(&Tx{ctx: ctx, tx: tx, project: s.project}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	return nil
}

// Get reads the document under key into doc; false when there is none.
func (s *Store) Get(ctx context.Context, table Table, key any, doc any) (bool, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT doc FROM `+string(table)+` WHERE `+keyColumn(table)+` = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, doc)
}

// All calls fn with every document of table, newest key first.
func (s *Store) All(ctx context.Context, table Table, fn func(raw []byte) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT doc FROM `+string(table)+` ORDER BY `+keyColumn(table)+` DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := fn(raw); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Setting reads a setting; "" when unset.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// LastSeq is the sequence number of the latest event, or 0.
func (s *Store) LastSeq(ctx context.Context) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq)
	return seq, err
}

// Events returns the events after a sequence number, oldest first.
func (s *Store) Events(ctx context.Context, after int64) ([]api.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, ts, type, project, task, attention, data FROM events WHERE seq > ? ORDER BY seq`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []api.Event{}
	for rows.Next() {
		var (
			e    api.Event
			ts   string
			task sql.NullString
			data []byte
		)
		if err := rows.Scan(&e.Seq, &ts, &e.Type, &e.Project, &task, &e.Attention, &data); err != nil {
			return nil, err
		}
		if e.Ts, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			return nil, err
		}
		if task.Valid {
			e.Task = &task.String
		}
		if err := e.Data.UnmarshalJSON(data); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func keyColumn(t Table) string {
	if t == Rounds {
		return "id"
	}
	return "task"
}
