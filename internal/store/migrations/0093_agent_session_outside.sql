-- Track whether a saved agent session may have seen outside text so a
-- separate later normal job starts fresh instead of resuming it.
-- Existing sessions default to TRUE so uncertain pre-update sessions are
-- not resumed by normal jobs; add-only so v2.6.0 keeps running.

ALTER TABLE agent_sessions ADD COLUMN outside BOOLEAN NOT NULL DEFAULT TRUE;
