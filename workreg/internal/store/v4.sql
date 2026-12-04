-- A hold without expires_at lasts until it is lifted.
CREATE TABLE holds_v4 (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT,
  paths      TEXT NOT NULL,
  reason     TEXT NOT NULL,
  expires_at TEXT,
  exempt     TEXT NOT NULL,
  placed_by  TEXT NOT NULL
);
INSERT INTO holds_v4 SELECT * FROM holds;
-- Keep the id counter, so a lifted hold's id is never given again.
DELETE FROM sqlite_sequence WHERE name = 'holds_v4';
INSERT INTO sqlite_sequence(name, seq) SELECT 'holds_v4', seq FROM sqlite_sequence WHERE name = 'holds';
DROP TABLE holds;
ALTER TABLE holds_v4 RENAME TO holds;
