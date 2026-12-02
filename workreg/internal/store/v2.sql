-- Feedback of the last rejection, shown to the agent while the task is failed.
ALTER TABLE tasks ADD COLUMN rejection TEXT;
-- Unblocked by someone other than the owner; the agent's wait has not reported it yet.
ALTER TABLE tasks ADD COLUMN unblock_pending INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN stale INTEGER NOT NULL DEFAULT 0;

-- A hold's id is "H" followed by seq.
CREATE TABLE holds (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT,
  paths      TEXT NOT NULL,
  reason     TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  exempt     TEXT NOT NULL,
  placed_by  TEXT NOT NULL
);

CREATE TABLE edits (
  path        TEXT NOT NULL COLLATE NOCASE, -- paths compare case-insensitively, like scopes
  participant TEXT NOT NULL,
  at          TEXT NOT NULL
);
CREATE INDEX edits_path ON edits(path);
