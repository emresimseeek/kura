-- Link questions and plans waiting for a person to a project chat without copying their text or answer.
CREATE TABLE talk_questions (
  question_id TEXT PRIMARY KEY REFERENCES questions (id) ON DELETE CASCADE,
  talk_id TEXT NOT NULL REFERENCES project_talks (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL
);
CREATE INDEX talk_questions_talk ON talk_questions (talk_id, created_at DESC, question_id DESC);
CREATE INDEX talk_questions_issue ON talk_questions (issue_id);

ALTER TABLE project_talks ADD COLUMN unread BOOLEAN NOT NULL DEFAULT FALSE;
