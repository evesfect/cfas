-- AUTOINCREMENT keeps session IDs, and so agent participant IDs, from ever being reused.
CREATE TABLE sessions (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  kind        TEXT NOT NULL,
  agent       TEXT,
  name        TEXT NOT NULL,
  participant TEXT NOT NULL,
  state       TEXT NOT NULL,
  terminal    TEXT NOT NULL,
  exit_code   INTEGER,
  created_at  TEXT NOT NULL,
  ended_at    TEXT
);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
