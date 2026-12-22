-- Projects come first: every request about an issue reads its project too, so
-- waiting for them waits for those requests while nothing else is locked yet.

-- How many minutes an agent may give no sign of life while it works. 0 is off.
ALTER TABLE projects ADD COLUMN agent_quiet_minutes BIGINT NOT NULL DEFAULT 60 CHECK (agent_quiet_minutes >= 0);
-- Takes an issue back by itself after twice that time.
ALTER TABLE projects ADD COLUMN agent_take_back BOOLEAN NOT NULL DEFAULT FALSE;
-- What agents have to know about the project. Only people write it.
ALTER TABLE projects ADD COLUMN agent_text TEXT NOT NULL DEFAULT '';

-- Issues in this status wait for a person.
ALTER TABLE statuses ADD COLUMN waits_for_person BOOLEAN NOT NULL DEFAULT FALSE;

-- Two more states. SQLite cannot change a check, and building the table again
-- would delete every row that refers to an issue. A new column takes the place
-- of the old one instead.
ALTER TABLE issues ADD COLUMN agent_state_new TEXT CONSTRAINT issues_agent_states
  CHECK (agent_state_new IN ('needs_approval', 'queued', 'working', 'not_started', 'quiet', 'waiting'));
UPDATE issues SET agent_state_new = agent_state WHERE agent_state IS NOT NULL;
ALTER TABLE issues DROP COLUMN agent_state;
ALTER TABLE issues RENAME COLUMN agent_state_new TO agent_state;

-- When the agent on the issue last did something with it. Null is unknown, not quiet.
ALTER TABLE issues ADD COLUMN agent_seen_at BIGINT;
-- Since when an agent holds the issue and with which key. No foreign key, as in events.
ALTER TABLE issues ADD COLUMN claimed_at BIGINT;
ALTER TABLE issues ADD COLUMN claimed_key_id TEXT;
CREATE INDEX issues_agent ON issues (agent_state) WHERE agent_state IS NOT NULL;

-- What somebody leaves for whoever goes on with an issue. All of them stay.
CREATE TABLE handovers (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- As in issues.
  imported_name TEXT,
  done TEXT NOT NULL DEFAULT '',
  not_done TEXT NOT NULL DEFAULT '',
  -- Branch, pull request and files.
  location TEXT NOT NULL DEFAULT '',
  watch_out TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);
CREATE INDEX handovers_issue ON handovers (issue_id, id);

CREATE TABLE questions (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  asked_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- As in issues, and the same for the person who answered.
  imported_name TEXT,
  body TEXT NOT NULL,
  explanation TEXT NOT NULL DEFAULT '',
  -- A JSON list of ready answers.
  options TEXT NOT NULL DEFAULT '[]',
  -- withdrawn by the agent, closed because the issue was finished or taken back.
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'answered', 'withdrawn', 'closed')),
  answer TEXT,
  answered_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  answered_name TEXT,
  -- The answer in the thread.
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  closed_at BIGINT,
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'answered') = (answer IS NOT NULL))
);
CREATE INDEX questions_issue ON questions (issue_id, id);
CREATE UNIQUE INDEX questions_one_open ON questions (issue_id) WHERE state = 'open';

-- Saved filters in the sidebar of a person, in their own order.
CREATE TABLE pinned_filters (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  filter_id TEXT NOT NULL REFERENCES saved_filters (id) ON DELETE CASCADE,
  rank TEXT {bytewise} NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (user_id, filter_id)
);

-- What administrators hear about the installation. It belongs to no workspace,
-- so it cannot be an event.
CREATE TABLE system_notices (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  details TEXT NOT NULL DEFAULT '{}',
  read_at BIGINT,
  created_at BIGINT NOT NULL
);
CREATE INDEX system_notices_user ON system_notices (user_id, id);
