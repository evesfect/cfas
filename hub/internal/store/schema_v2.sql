-- The issues the hub assigned each session; the newest row is its current issue.
CREATE TABLE assignments (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id  INTEGER NOT NULL REFERENCES sessions (id),
  issue       INTEGER NOT NULL,
  assigned_at TEXT NOT NULL
);

-- How far the GitHub Status sync has applied each service's events.
CREATE TABLE sync_cursor (
  service TEXT PRIMARY KEY,
  seq     INTEGER NOT NULL
);
