CREATE TABLE participants (
  id         TEXT PRIMARY KEY,
  created_at TEXT NOT NULL
);

-- A task's id is "T" followed by seq.
CREATE TABLE tasks (
  seq         INTEGER PRIMARY KEY AUTOINCREMENT,
  project     TEXT NOT NULL,
  issue       INTEGER NOT NULL,
  owner       TEXT NOT NULL REFERENCES participants(id),
  state       TEXT NOT NULL,
  commit_info TEXT,
  blocker     TEXT,
  test_ref    TEXT,
  commit_hash TEXT,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);

CREATE TABLE scope_entries (
  task_seq INTEGER NOT NULL REFERENCES tasks(seq),
  glob     TEXT NOT NULL,
  mode     TEXT NOT NULL,
  system   TEXT
);

CREATE TABLE events (
  seq       INTEGER PRIMARY KEY AUTOINCREMENT,
  ts        TEXT NOT NULL,
  type      TEXT NOT NULL,
  project   TEXT NOT NULL,
  task      TEXT,
  attention INTEGER NOT NULL,
  data      TEXT NOT NULL
);
