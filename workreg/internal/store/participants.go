package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
)

// ErrOwnsActiveTask is returned for unbinding a participant that owns an active task.
var ErrOwnsActiveTask = errors.New("the participant owns an active task")

// ErrNameTaken is returned when a bound participant already uses a name.
var ErrNameTaken = errors.New("display name is already in use")

const participantColumns = `id, agent_session, bound, created_at, unbound_at, name, activity`

// Register binds a participant for an agent session, a shell or a human (PLAN.md §3.5).
// An agent session or human already bound gets its participant back, with created false.
// Agent IDs take a number never used before by any agent ID.
func (s *Store) Register(ctx context.Context, project string, kind api.ParticipantKind, session, name string, now time.Time) (p api.ParticipantRecord, created bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		var agentSession, id string
		switch kind {
		case api.Human:
			id = "human:" + name
			if p, err = participantRecord(ctx, tx, `id = ? AND bound = 1`, id); err == nil || !errors.Is(err, ErrNotFound) {
				return err
			}
		case api.Claude, api.Codex:
			agentSession = string(kind) + "/" + session
			if p, err = participantRecord(ctx, tx, `agent_session = ? AND bound = 1`, agentSession); err == nil || !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if name != "" {
			if _, err := participantRecord(ctx, tx, `name = ? AND bound = 1`, name); err == nil {
				return ErrNameTaken
			} else if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if id == "" {
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(substr(id, instr(id, ':') + 1) AS INTEGER)), 0) + 1
				FROM participants WHERE substr(id, 1, instr(id, ':')) IN ('claude:', 'codex:', 'agent:')`).Scan(&n); err != nil {
				return err
			}
			id = string(kind) + ":" + strconv.FormatInt(n, 10)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO participants (id, created_at, agent_session, bound, name) VALUES (?, ?, ?, 1, ?)
			ON CONFLICT (id) DO UPDATE SET bound = 1, unbound_at = NULL, name = excluded.name`, id, stamp(now), nullable(agentSession), nullable(name)); err != nil {
			return err
		}
		if p, err = participantRecord(ctx, tx, `id = ?`, id); err != nil {
			return err
		}
		created = true
		return appendEvent(ctx, tx, now, "participant.registered", project, "", false, api.ParticipantData{Participant: p})
	})
	return p, created, err
}

// SetParticipantActivity records a transition without changing coordination state.
func (s *Store) SetParticipantActivity(ctx context.Context, project, id string, activity api.ParticipantActivity, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		p, err := participantRecord(ctx, tx, `id = ? AND bound = 1`, id)
		if err != nil {
			return err
		}
		if p.Activity != nil && *p.Activity == activity {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE participants SET activity = ? WHERE id = ?`, activity, id); err != nil {
			return err
		}
		return appendEvent(ctx, tx, now, "participant.activity", project, "", false, api.ParticipantActivityData{ParticipantId: p.Id, Activity: activity})
	})
}

// Unbind ends a participant's binding; a participant not bound is left as it is.
func (s *Store) Unbind(ctx context.Context, project, id string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		p, err := participantRecord(ctx, tx, `id = ?`, id)
		if err != nil || !p.Bound {
			return err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE owner = ? AND state NOT IN ('done', 'released')`, id).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrOwnsActiveTask
		}
		if _, err := tx.ExecContext(ctx, `UPDATE participants SET bound = 0, unbound_at = ? WHERE id = ?`, stamp(now), id); err != nil {
			return err
		}
		p.Bound, p.UnboundAt = false, &now
		return appendEvent(ctx, tx, now, "participant.unregistered", project, "", false, api.ParticipantData{Participant: p})
	})
}

// Resolve returns the participant bound to an agent session ("<kind>/<session-id>").
func (s *Store) Resolve(ctx context.Context, agentSession string) (api.ParticipantRecord, error) {
	return participantRecord(ctx, s.db, `agent_session = ? AND bound = 1`, agentSession)
}

// ResolveName returns the participant that is currently bound under name.
func (s *Store) ResolveName(ctx context.Context, name string) (api.ParticipantRecord, error) {
	return participantRecord(ctx, s.db, `name = ? AND bound = 1`, name)
}

// Bound reports whether a participant is registered and bound.
func (s *Store) Bound(ctx context.Context, id string) (bool, error) {
	p, err := participantRecord(ctx, s.db, `id = ?`, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return p.Bound, err
}

// Participants lists every participant but services, oldest first.
func (s *Store) Participants(ctx context.Context) ([]api.ParticipantRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+participantColumns+` FROM participants WHERE id NOT LIKE 'service:%' ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []api.ParticipantRecord{}
	for rows.Next() {
		p, err := scanParticipant(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func participantRecord(ctx context.Context, q querier, where string, arg any) (api.ParticipantRecord, error) {
	p, err := scanParticipant(q.QueryRowContext(ctx, `SELECT `+participantColumns+` FROM participants WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func scanParticipant(row interface{ Scan(...any) error }) (api.ParticipantRecord, error) {
	var (
		p                                api.ParticipantRecord
		id, created                      string
		session, unbound, name, activity sql.NullString
	)
	if err := row.Scan(&id, &session, &p.Bound, &created, &unbound, &name, &activity); err != nil {
		return p, err
	}
	kind, _, _ := strings.Cut(id, ":")
	p.Id, p.Kind = api.ParticipantId(id), api.ParticipantKind(kind)
	if session.Valid {
		p.AgentSession = &session.String
	}
	if name.Valid {
		p.Name = &name.String
	}
	if activity.Valid {
		value := api.ParticipantActivity(activity.String)
		p.Activity = &value
	}
	var err error
	if p.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return p, err
	}
	if unbound.Valid {
		t, err := time.Parse(time.RFC3339Nano, unbound.String)
		if err != nil {
			return p, err
		}
		p.UnboundAt = &t
	}
	return p, nil
}
