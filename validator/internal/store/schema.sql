-- A round, its members and its current turn, as one JSON document (scheduler.Round).
CREATE TABLE rounds (
  id  INTEGER PRIMARY KEY,
  doc TEXT NOT NULL
);

-- A task that declared ready and is not yet in a compiled round (scheduler.Readiness).
CREATE TABLE readiness (
  task TEXT PRIMARY KEY,
  doc  TEXT NOT NULL
);

-- Each task's latest result (api.TaskResult).
CREATE TABLE results (
  task TEXT PRIMARY KEY,
  doc  TEXT NOT NULL
);

-- priority; workreg_seq, the last workreg event seen.
CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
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
