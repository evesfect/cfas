ALTER TABLE participants ADD COLUMN name TEXT;
ALTER TABLE participants ADD COLUMN activity TEXT CHECK (activity IN ('working', 'idle', 'needs-input', 'gone', 'unknown'));
CREATE UNIQUE INDEX participants_bound_name ON participants(name) WHERE bound = 1 AND name IS NOT NULL;