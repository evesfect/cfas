// Package store persists the hub's settings, added GitHub Projects and GitHub
// sync position in SQLite.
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
	"slices"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/evesfect/cfas/hub/internal/api"
	"github.com/evesfect/cfas/hub/internal/workreg"
)

var (
	//go:embed schema.sql
	schemaV1 string
	//go:embed schema_v2.sql
	schemaV2 string
	//go:embed schema_v3.sql
	schemaV3 string
	//go:embed schema_v4.sql
	schemaV4 string
	// migrations[i] upgrades a database from user_version i to i+1.
	migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4}
)

var (
	// ErrNotFound is returned for an unknown Project.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned for adding a Project already added.
	ErrConflict = errors.New("conflict")
	// ErrInvalid is returned for a request the hub's rules do not allow.
	ErrInvalid = errors.New("invalid")
)

// Store is the hub's database.
type Store struct {
	db *sql.DB
}

// Open opens or creates the database at path and upgrades its schema.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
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

// Settings returns the hub's settings.
func (s *Store) Settings(ctx context.Context) (api.Settings, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return api.Settings{}, err
	}
	defer rows.Close()
	var settings api.Settings
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return api.Settings{}, err
		}
		if key == "owner" {
			settings.Owner = value
		}
	}
	return settings, rows.Err()
}

// UpdateSettings changes the settings given and returns them all.
func (s *Store) UpdateSettings(ctx context.Context, u api.SettingsUpdate) (api.Settings, error) {
	changes := map[string]string{}
	if u.Owner != nil {
		name, ok := strings.CutPrefix(*u.Owner, "human:")
		if !ok || name == "" {
			return api.Settings{}, fmt.Errorf("%w: the owner must be a human:<name> participant", ErrInvalid)
		}
		changes["owner"] = *u.Owner
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return api.Settings{}, err
	}
	defer tx.Rollback()
	for k, v := range changes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return api.Settings{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return api.Settings{}, err
	}
	return s.Settings(ctx)
}

// Cursor is the sequence number of the last event from service that the GitHub sync has applied, or 0.
func (s *Store) Cursor(ctx context.Context, service string) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT seq FROM sync_cursor WHERE service = ?`, service).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// SetCursor records that the GitHub sync has applied service's events up to seq.
func (s *Store) SetCursor(ctx context.Context, service string, seq int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_cursor (service, seq) VALUES (?, ?) ON CONFLICT (service) DO UPDATE SET seq = excluded.seq`, service, seq)
	return err
}

// AddProject records a GitHub Project, with no column field or mapping yet.
func (s *Store) AddProject(ctx context.Context, ref api.GitHubProjectRef) (api.GitHubProject, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO github_projects (owner, org, number, title, url) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		ref.Owner, ref.Org, ref.Number, ref.Title, ref.Url)
	if err != nil {
		return api.GitHubProject{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return api.GitHubProject{}, fmt.Errorf("%w: %s's Project %d is already added", ErrConflict, ref.Owner, ref.Number)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return api.GitHubProject{}, err
	}
	return s.Project(ctx, id)
}

const projectColumns = `id, owner, org, number, title, url, status_field, status_map`

// Projects returns the added Projects, in the order they were added.
func (s *Store) Projects(ctx context.Context) ([]api.GitHubProject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectColumns+` FROM github_projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []api.GitHubProject{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// Project returns one added Project.
func (s *Store) Project(ctx context.Context, id int64) (api.GitHubProject, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM github_projects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return api.GitHubProject{}, ErrNotFound
	}
	return p, err
}

// taskStates are the keys a Project's mapping may have.
var taskStates = []workreg.TaskState{
	workreg.TaskStateImplementing, workreg.TaskStateBlocked, workreg.TaskStateFailed, workreg.TaskStateAwaitingTest,
	workreg.TaskStateTesting, workreg.TaskStateAwaitingApproval, workreg.TaskStateDone, workreg.TaskStateReleased,
}

// UpdateProject changes a Project's column field and mapping. Another field
// clears the mapping unless one is given with it: option IDs belong to a field.
func (s *Store) UpdateProject(ctx context.Context, id int64, u api.GitHubProjectUpdate) (api.GitHubProject, error) {
	p, err := s.Project(ctx, id)
	if err != nil {
		return api.GitHubProject{}, err
	}
	if u.StatusField != nil && (p.StatusField == nil || *p.StatusField != *u.StatusField) {
		p.StatusField, p.StatusMap = u.StatusField, api.StatusMap{}
	}
	if u.StatusMap != nil {
		if p.StatusField == nil && len(*u.StatusMap) > 0 {
			return api.GitHubProject{}, fmt.Errorf("%w: choose the field that holds the columns before mapping them", ErrInvalid)
		}
		for state, option := range *u.StatusMap {
			if !slices.Contains(taskStates, workreg.TaskState(state)) {
				return api.GitHubProject{}, fmt.Errorf("%w: %q is not a task state", ErrInvalid, state)
			}
			if option == "" {
				return api.GitHubProject{}, fmt.Errorf("%w: the column for %s is empty", ErrInvalid, state)
			}
		}
		p.StatusMap = *u.StatusMap
	}
	m, _ := json.Marshal(p.StatusMap)
	if _, err := s.db.ExecContext(ctx, `UPDATE github_projects SET status_field = ?, status_map = ? WHERE id = ?`, nullable(p.StatusField), string(m), id); err != nil {
		return api.GitHubProject{}, err
	}
	return p, nil
}

// RemoveProject forgets an added Project.
func (s *Store) RemoveProject(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM github_projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scanProject(row scanner) (api.GitHubProject, error) {
	var (
		p     api.GitHubProject
		field sql.NullInt64
		m     string
	)
	if err := row.Scan(&p.Id, &p.Owner, &p.Org, &p.Number, &p.Title, &p.Url, &field, &m); err != nil {
		return api.GitHubProject{}, err
	}
	if field.Valid {
		p.StatusField = &field.Int64
	}
	return p, json.Unmarshal([]byte(m), &p.StatusMap)
}

func ptr[T any](v T) *T { return &v }

func nullable[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
