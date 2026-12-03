-- Sessions and terminals left the hub; agents run in their own terminals or a runtime.
DROP TABLE assignments;
DROP TABLE sessions;
DELETE FROM settings WHERE key IN ('scrollbackBytes', 'shell');
