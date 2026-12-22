-- Control over agents (plans, a stop, their runs), and what a project does by itself.
-- Projects come first, as in 0008.

-- What Kura does when the last open child of an issue is finished.
ALTER TABLE projects ADD COLUMN parent_done TEXT NOT NULL DEFAULT 'off' CHECK (parent_done IN ('off', 'tell', 'finish'));
-- Archives issues this many days after they were finished. 0 is off.
ALTER TABLE projects ADD COLUMN archive_after_days BIGINT NOT NULL DEFAULT 0 CHECK (archive_after_days >= 0);
-- Begins the next sprint on its first day, where the person lives who turned it on.
ALTER TABLE projects ADD COLUMN sprints_auto BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN sprints_auto_by TEXT REFERENCES users (id) ON DELETE SET NULL;

-- Since when an agent needs an approved plan for issues of the type. Null is off.
ALTER TABLE issue_types ADD COLUMN plan_first_at BIGINT;

-- Since when the owner of an agent has stopped all its work.
ALTER TABLE users ADD COLUMN agent_paused_at BIGINT;

-- One more state, as in 0008. The index goes first, because SQLite drops no column that
-- one uses, and the check has another name, because the old column still has its own.
DROP INDEX issues_agent;
ALTER TABLE issues ADD COLUMN agent_state_new TEXT CONSTRAINT issues_agent_state_known
  CHECK (agent_state_new IN ('needs_approval', 'queued', 'working', 'not_started', 'quiet', 'waiting', 'stopped'));
UPDATE issues SET agent_state_new = agent_state WHERE agent_state IS NOT NULL;
ALTER TABLE issues DROP COLUMN agent_state;
ALTER TABLE issues RENAME COLUMN agent_state_new TO agent_state;
CREATE INDEX issues_agent ON issues (agent_state) WHERE agent_state IS NOT NULL;

-- Issues that one call made. The main one has what the call was, project and account
-- included, so that it makes them only once. The others have its ID and their place.
ALTER TABLE issues ADD COLUMN plan_hash TEXT;
CREATE INDEX issues_plan ON issues (plan_hash) WHERE plan_hash IS NOT NULL;

-- A plan waits for a person like a question. Its text is the body, and what the person
-- wrote is the answer, which is empty when they only approved.
ALTER TABLE questions ADD COLUMN kind TEXT NOT NULL DEFAULT 'question' CHECK (kind IN ('question', 'plan'));
ALTER TABLE questions ADD COLUMN approved BOOLEAN CHECK ((approved IS NOT NULL) = (kind = 'plan' AND state = 'answered'));

-- Each time that an agent worked on an issue.
CREATE TABLE agent_runs (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- No foreign key, as in events.
  api_key_id TEXT,
  -- What the program called itself.
  program TEXT NOT NULL DEFAULT '',
  started_at BIGINT NOT NULL,
  last_seen_at BIGINT,
  ended_at BIGINT,
  result TEXT CHECK (result IN ('done', 'review', 'given_back', 'taken_back', 'stopped', 'replaced')),
  -- What the agent said last about what it does, and an address of its session.
  line TEXT NOT NULL DEFAULT '',
  line_at BIGINT,
  url TEXT NOT NULL DEFAULT '',
  CHECK ((ended_at IS NULL) = (result IS NULL))
);
CREATE INDEX agent_runs_issue ON agent_runs (issue_id, id);
CREATE UNIQUE INDEX agent_runs_one_open ON agent_runs (issue_id) WHERE ended_at IS NULL;

-- Work that goes on now has a run, with the ID of its issue. The past is not guessed.
INSERT INTO agent_runs (id, issue_id, agent_id, api_key_id, started_at, last_seen_at)
  SELECT i.id, i.id, i.assignee_id, i.claimed_key_id, i.claimed_at, i.agent_seen_at
  FROM issues i JOIN statuses st ON st.id = i.status_id
  WHERE i.agent_state IN ('working', 'waiting', 'quiet') AND i.claimed_at IS NOT NULL AND i.resolved_at IS NULL AND NOT st.waits_for_person;

-- The same for all that one request of a signed-in person changed on issues, as far as it
-- can be undone.
ALTER TABLE events ADD COLUMN action_id TEXT;
CREATE INDEX events_action ON events (action_id) WHERE action_id IS NOT NULL;

-- When somebody last did something in the web app, and when they had done so before they
-- were away. Only they themselves see it.
CREATE TABLE visits (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  active_at BIGINT NOT NULL,
  away_from BIGINT,
  PRIMARY KEY (user_id, workspace_id)
);
