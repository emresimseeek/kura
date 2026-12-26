-- Track per-session polling time, per-conversation writer sessions, and wake retry state.
-- Add-only so the previous release keeps running against this schema during changeover.
ALTER TABLE wake_sessions ADD COLUMN last_polled_at BIGINT;
-- From the wake until the next poll. last_woken_at is gone with the first call the session makes.
ALTER TABLE wake_sessions ADD COLUMN working_since BIGINT;

ALTER TABLE mailbox_items ADD COLUMN tries INT NOT NULL DEFAULT 0;
ALTER TABLE mailbox_items ADD COLUMN last_tried_at BIGINT;
ALTER TABLE mailbox_items ADD COLUMN tried_sessions TEXT NOT NULL DEFAULT '[]';
ALTER TABLE mailbox_items ADD COLUMN opened_at BIGINT;

CREATE TABLE wake_conversation_sessions (
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  question_id TEXT REFERENCES questions (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  connection_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  session_id TEXT NOT NULL DEFAULT '',
  updated_at BIGINT NOT NULL,
  CHECK ((question_id IS NOT NULL AND issue_id IS NULL) OR (question_id IS NULL AND issue_id IS NOT NULL))
);
CREATE UNIQUE INDEX wake_conversation_sessions_question ON wake_conversation_sessions (owner_id, question_id) WHERE question_id IS NOT NULL;
CREATE UNIQUE INDEX wake_conversation_sessions_issue ON wake_conversation_sessions (owner_id, issue_id) WHERE issue_id IS NOT NULL;
CREATE INDEX wake_conversation_sessions_conn ON wake_conversation_sessions (connection_id);
