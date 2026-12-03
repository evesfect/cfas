-- The GitHub Projects added to the hub: which single-select field holds each
-- one's columns, and the column (option ID) each task state moves an issue to.
CREATE TABLE github_projects (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  owner        TEXT NOT NULL,
  org          INTEGER NOT NULL,
  number       INTEGER NOT NULL,
  title        TEXT NOT NULL,
  url          TEXT NOT NULL,
  status_field INTEGER,
  status_map   TEXT NOT NULL DEFAULT '{}',
  UNIQUE (owner, org, number)
);

-- Replaced by github_projects.
DELETE FROM settings WHERE key = 'githubProject';
