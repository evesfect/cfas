ALTER TABLE tasks ADD COLUMN title TEXT;
ALTER TABLE tasks ADD COLUMN approval_pending INTEGER NOT NULL DEFAULT 0;
-- Commit info becomes the commit message; in-flight tasks keep their type, summary and notes.
UPDATE tasks SET commit_info = json_object('message',
  json_extract(commit_info, '$.type') || ': ' || json_extract(commit_info, '$.summary') ||
  COALESCE(char(10) || char(10) || (SELECT group_concat('- ' || CASE WHEN substr(value, 1, 2) = '- ' THEN substr(value, 3) ELSE value END, char(10))
    FROM json_each(tasks.commit_info, '$.notes')), ''))
WHERE commit_info IS NOT NULL AND json_extract(commit_info, '$.message') IS NULL;
-- Settings a human changes at runtime, such as the approval mode; cfas.yaml gives the start value.
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
