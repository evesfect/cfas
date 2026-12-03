// Package store persists the hub's sessions, settings, issue assignments,
// added GitHub Projects and GitHub sync position in SQLite.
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
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

var (
	//go:embed schema.sql
	schemaV1 string
	//go:embed schema_v2.sql
	schemaV2 string
	//go:embed schema_v3.sql
	schemaV3 string
	// migrations[i] upgrades a database from user_version i to i+1.
	migrations = []string{schemaV1, schemaV2, schemaV3}
)

var (
	// ErrNotFound is returned for an unknown session or Project.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned for adding a Project already added.
	ErrConflict = errors.New("conflict")
	// ErrInvalid is returned for a request the hub's rules do not allow.
	ErrInvalid = errors.New("invalid")
)

// Store is the hub's database.
type Store struct {
	db       *sql.DB
	defaults api.Settings
}

// Open opens or creates the database at path and upgrades its schema.
// Settings never changed read as defaults.
func Open(path string, defaults api.Settings) (*Store, error) {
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
	return &Store{db: db, defaults: defaults}, nil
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

// CreateSession records a new running session. An agent session's participant is
// `<agent>:<id>`; a shell session's is the owner. The name defaults to the participant.
func (s *Store) CreateSession(ctx context.Context, kind api.SessionKind, agent *api.AgentName, name string, terminal api.TerminalKind, now time.Time) (api.Session, error) {
	switch {
	case kind == api.Agent && agent == nil:
		return api.Session{}, fmt.Errorf("%w: an agent session needs an agent", ErrInvalid)
	case kind == api.Shell && agent != nil:
		return api.Session{}, fmt.Errorf("%w: a shell session has no agent", ErrInvalid)
	case kind != api.Agent && kind != api.Shell:
		return api.Session{}, fmt.Errorf("%w: unknown session kind %q", ErrInvalid, kind)
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return api.Session{}, err
	}
	if kind == api.Shell && settings.Owner == "" {
		return api.Session{}, fmt.Errorf("%w: set the owner before starting a shell session", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return api.Session{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO sessions (kind, agent, name, participant, state, terminal, created_at) VALUES (?, ?, '', '', ?, ?, ?)`,
		kind, nullable(agent), api.Running, terminal, now.Format(time.RFC3339Nano))
	if err != nil {
		return api.Session{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return api.Session{}, err
	}
	participant := settings.Owner
	if agent != nil {
		participant = fmt.Sprintf("%s:%d", *agent, id)
	}
	if name == "" {
		name = participant
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET name = ?, participant = ? WHERE id = ?`, name, participant, id); err != nil {
		return api.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return api.Session{}, err
	}
	return s.Session(ctx, id)
}

const sessionColumns = `id, kind, agent, name, participant, state, terminal, exit_code, created_at, ended_at,
	(SELECT issue FROM assignments a WHERE a.session_id = sessions.id ORDER BY a.id DESC LIMIT 1)`

// Sessions returns every session, oldest first.
func (s *Store) Sessions(ctx context.Context) ([]api.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []api.Session{}
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, sess)
	}
	return list, rows.Err()
}

// Session returns one session.
func (s *Store) Session(ctx context.Context, id int64) (api.Session, error) {
	sess, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return api.Session{}, ErrNotFound
	}
	return sess, err
}

// Rename changes a session's name.
func (s *Store) Rename(ctx context.Context, id int64, name string) (api.Session, error) {
	if name == "" {
		return api.Session{}, fmt.Errorf("%w: a name cannot be empty", ErrInvalid)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		return api.Session{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return api.Session{}, ErrNotFound
	}
	return s.Session(ctx, id)
}

// End records that a running session's process has ended.
func (s *Store) End(ctx context.Context, id int64, state api.SessionState, exitCode *int, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET state = ?, exit_code = ?, ended_at = ? WHERE id = ? AND state = ?`,
		state, nullable(exitCode), now.Format(time.RFC3339Nano), id, api.Running)
	return err
}

// CrashRunning marks every session still recorded as running as crashed. The hub
// calls it at start: its sessions' processes ended with the previous hub process.
func (s *Store) CrashRunning(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET state = ?, ended_at = ? WHERE state = ?`,
		api.Crashed, now.Format(time.RFC3339Nano), api.Running)
	return err
}

type scanner interface{ Scan(dest ...any) error }

func scanSession(row scanner) (api.Session, error) {
	var (
		sess            api.Session
		agent, ended    sql.NullString
		exitCode, issue sql.NullInt64
		created         string
		kind, state     string
		term            string
	)
	if err := row.Scan(&sess.Id, &kind, &agent, &sess.Name, &sess.Participant, &state, &term, &exitCode, &created, &ended, &issue); err != nil {
		return api.Session{}, err
	}
	sess.Kind, sess.State, sess.Terminal = api.SessionKind(kind), api.SessionState(state), api.TerminalKind(term)
	if agent.Valid {
		sess.Agent = ptr(api.AgentName(agent.String))
	}
	if exitCode.Valid {
		sess.ExitCode = ptr(int(exitCode.Int64))
	}
	if issue.Valid {
		sess.Issue = ptr(int(issue.Int64))
	}
	var err error
	if sess.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return api.Session{}, err
	}
	if ended.Valid {
		t, err := time.Parse(time.RFC3339Nano, ended.String)
		if err != nil {
			return api.Session{}, err
		}
		sess.EndedAt = &t
	}
	return sess, nil
}

// Settings returns the hub's settings.
func (s *Store) Settings(ctx context.Context) (api.Settings, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return api.Settings{}, err
	}
	defer rows.Close()
	settings := s.defaults
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return api.Settings{}, err
		}
		switch key {
		case "owner":
			settings.Owner = value
		case "scrollbackBytes":
			if settings.ScrollbackBytes, err = strconv.Atoi(value); err != nil {
				return api.Settings{}, err
			}
		case "shell":
			// A fresh slice: unmarshalling into settings.Shell would overwrite the defaults' array.
			var shell api.Command
			if err := json.Unmarshal([]byte(value), &shell); err != nil {
				return api.Settings{}, err
			}
			settings.Shell = shell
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
	if u.ScrollbackBytes != nil {
		if *u.ScrollbackBytes < 1 {
			return api.Settings{}, fmt.Errorf("%w: scrollback must be at least one byte", ErrInvalid)
		}
		changes["scrollbackBytes"] = strconv.Itoa(*u.ScrollbackBytes)
	}
	if u.Shell != nil {
		if !ValidCommand(*u.Shell) {
			return api.Settings{}, fmt.Errorf("%w: the shell needs a program", ErrInvalid)
		}
		shell, _ := json.Marshal(*u.Shell)
		changes["shell"] = string(shell)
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

// Assign records that the hub assigned an issue to a session.
func (s *Store) Assign(ctx context.Context, sessionID int64, issue int, now time.Time) error {
	if _, err := s.Session(ctx, sessionID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO assignments (session_id, issue, assigned_at) VALUES (?, ?, ?)`, sessionID, issue, now.Format(time.RFC3339Nano))
	return err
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

// ValidCommand reports whether c names a program and has no empty arguments.
func ValidCommand(c api.Command) bool {
	return len(c) > 0 && !slices.Contains(c, "")
}

func ptr[T any](v T) *T { return &v }

func nullable[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
