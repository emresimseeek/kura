-- Standalone questions, follow-up texts, seen state, close reasons, and mailbox wake claims.

ALTER TABLE questions ALTER COLUMN issue_id DROP NOT NULL;
ALTER TABLE questions ADD COLUMN project_id TEXT REFERENCES projects (id) ON DELETE CASCADE;
ALTER TABLE questions ADD COLUMN holds BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE questions ADD COLUMN waits_for_asker BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE questions ADD COLUMN seen_at BIGINT;
ALTER TABLE questions ADD COLUMN seen_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE questions ADD COLUMN closed_reason TEXT;
ALTER TABLE questions ADD COLUMN asked_talk TEXT REFERENCES project_talks (id) ON DELETE SET NULL;

ALTER TABLE questions ADD CONSTRAINT questions_issue_or_project CHECK ((issue_id IS NULL) = (project_id IS NOT NULL));
ALTER TABLE questions ADD CONSTRAINT questions_plan_issue CHECK (kind <> 'plan' OR issue_id IS NOT NULL);
ALTER TABLE questions ADD CONSTRAINT questions_holds_issue CHECK (NOT holds OR issue_id IS NOT NULL);
ALTER TABLE questions ADD CONSTRAINT questions_waits_open CHECK (NOT waits_for_asker OR (state = 'open' AND kind = 'question'));
ALTER TABLE questions ADD CONSTRAINT questions_closed_reason CHECK (closed_reason IS NULL OR closed_reason IN ('issue_finished', 'issue_taken', 'agent_stopped', 'agent_removed', 'imported'));

DROP INDEX questions_one_open;
CREATE UNIQUE INDEX questions_one_open ON questions (issue_id) WHERE state = 'open' AND holds;
CREATE INDEX questions_project ON questions (project_id, id) WHERE issue_id IS NULL;
CREATE INDEX questions_open_standalone ON questions (to_user, state, created_at) WHERE issue_id IS NULL AND state = 'open';

ALTER TABLE talk_questions ALTER COLUMN issue_id DROP NOT NULL;

CREATE TABLE question_texts (
  id TEXT PRIMARY KEY,
  question_id TEXT NOT NULL REFERENCES questions (id) ON DELETE CASCADE,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  imported_name TEXT,
  body TEXT NOT NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX question_texts_question ON question_texts (question_id, id);

CREATE TABLE mailbox_items (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  item TEXT NOT NULL,
  session TEXT NOT NULL DEFAULT '',
  held_until BIGINT,
  woken_at BIGINT,
  PRIMARY KEY (user_id, item)
);
