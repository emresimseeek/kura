-- Standalone questions, follow-up texts, seen state, close reasons, and mailbox wake claims.
-- Rebuild questions and talk_questions so issue_id becomes nullable without losing talk_questions rows via ON DELETE CASCADE.

CREATE TEMP TABLE tmp_questions AS
SELECT
  id,
  issue_id,
  kind,
  asked_by,
  imported_name,
  body,
  explanation,
  options,
  state,
  answer,
  approved,
  answered_by,
  answered_name,
  comment_id,
  for_person,
  passed_on_by,
  to_user,
  created_at,
  closed_at
FROM questions;

CREATE TEMP TABLE tmp_talk_questions AS
SELECT
  question_id,
  talk_id,
  project_id,
  issue_id,
  created_at
FROM talk_questions;

DROP TABLE talk_questions;
DROP TABLE questions;

CREATE TABLE questions (
  id TEXT PRIMARY KEY,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  kind TEXT NOT NULL DEFAULT 'question' CHECK (kind IN ('question', 'plan')),
  asked_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  imported_name TEXT,
  body TEXT NOT NULL,
  explanation TEXT NOT NULL DEFAULT '',
  options TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'answered', 'withdrawn', 'closed')),
  answer TEXT,
  approved BOOLEAN,
  answered_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  answered_name TEXT,
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL,
  for_person BOOLEAN NOT NULL DEFAULT FALSE,
  passed_on_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  to_user TEXT REFERENCES users (id) ON DELETE SET NULL,
  holds BOOLEAN NOT NULL DEFAULT TRUE,
  waits_for_asker BOOLEAN NOT NULL DEFAULT FALSE,
  seen_at BIGINT,
  seen_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  closed_reason TEXT CHECK (closed_reason IS NULL OR closed_reason IN ('issue_finished', 'issue_taken', 'agent_stopped', 'agent_removed', 'imported')),
  asked_talk TEXT REFERENCES project_talks (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  closed_at BIGINT,
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'answered') = (answer IS NOT NULL)),
  CHECK ((approved IS NOT NULL) = (kind = 'plan' AND state = 'answered')),
  CHECK ((issue_id IS NULL) = (project_id IS NOT NULL)),
  CHECK (kind <> 'plan' OR issue_id IS NOT NULL),
  CHECK (NOT holds OR issue_id IS NOT NULL),
  CHECK (NOT waits_for_asker OR (state = 'open' AND kind = 'question'))
);

INSERT INTO questions (
  id, issue_id, project_id, kind, asked_by, imported_name, body, explanation, options,
  state, answer, approved, answered_by, answered_name, comment_id,
  for_person, passed_on_by, to_user,
  holds, waits_for_asker, seen_at, seen_by, closed_reason, asked_talk,
  created_at, closed_at
)
SELECT
  id, issue_id, NULL, kind, asked_by, imported_name, body, explanation, options,
  state, answer, approved, answered_by, answered_name, comment_id,
  for_person, passed_on_by, to_user,
  TRUE, FALSE, NULL, NULL, NULL, NULL,
  created_at, closed_at
FROM tmp_questions;

CREATE INDEX questions_issue ON questions (issue_id, id);
CREATE UNIQUE INDEX questions_one_open ON questions (issue_id) WHERE state = 'open' AND holds;
CREATE INDEX questions_project ON questions (project_id, id) WHERE issue_id IS NULL;
CREATE INDEX questions_open_standalone ON questions (to_user, state, created_at) WHERE issue_id IS NULL AND state = 'open';

CREATE TABLE talk_questions (
  question_id TEXT PRIMARY KEY REFERENCES questions (id) ON DELETE CASCADE,
  talk_id TEXT NOT NULL REFERENCES project_talks (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL
);

INSERT INTO talk_questions (question_id, talk_id, project_id, issue_id, created_at)
SELECT question_id, talk_id, project_id, issue_id, created_at
FROM tmp_talk_questions;

CREATE INDEX talk_questions_talk ON talk_questions (talk_id, created_at DESC, question_id DESC);
CREATE INDEX talk_questions_issue ON talk_questions (issue_id);

DROP TABLE tmp_talk_questions;
DROP TABLE tmp_questions;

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
