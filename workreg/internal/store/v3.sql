-- Registration (PLAN.md §3.6): an agent ID takes part only while it is bound.
-- agent_session is "<kind>/<session-id>" for a participant bound to an agent CLI session.
ALTER TABLE participants ADD COLUMN agent_session TEXT;
ALTER TABLE participants ADD COLUMN bound INTEGER NOT NULL DEFAULT 0;
ALTER TABLE participants ADD COLUMN unbound_at TEXT;
CREATE UNIQUE INDEX participants_bound_session ON participants (agent_session) WHERE bound = 1;
