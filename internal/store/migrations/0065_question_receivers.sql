-- Multiple receivers for a question (rows exist only for two or more receivers)
-- and wait_for mode ('one' or 'all', default 'one'). Single-receiver questions
-- keep living in questions.to_user alone for blue-green compatibility.
ALTER TABLE questions ADD COLUMN wait_for TEXT NOT NULL DEFAULT 'one' CHECK (wait_for IN ('one', 'all'));
ALTER TABLE question_texts ADD COLUMN for_asker BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE question_receivers (
  question_id TEXT NOT NULL REFERENCES questions (id) ON DELETE CASCADE,
  user_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  position INT NOT NULL,
  seen_at BIGINT,
  seen_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  answer TEXT,
  answered_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  answered_at BIGINT,
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX question_receivers_question_user ON question_receivers (question_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX question_receivers_question_pos ON question_receivers (question_id, position);
CREATE INDEX question_receivers_user ON question_receivers (user_id, question_id) WHERE user_id IS NOT NULL;
