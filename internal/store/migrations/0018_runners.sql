-- Runners, agent setups, jobs, inputs, steps and sessions.

CREATE TABLE runners (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  -- The connected process, and recently replaced ones so an older process cannot take back over.
  instance TEXT NOT NULL DEFAULT '',
  old_instances TEXT NOT NULL DEFAULT '[]',
  poll_seq BIGINT NOT NULL DEFAULT 0,
  version TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  -- JSON: program name -> {version, signed_in, detail}.
  programs TEXT NOT NULL DEFAULT '{}',
  max_jobs BIGINT NOT NULL DEFAULT 2 CHECK (max_jobs >= 1 AND max_jobs <= 32),
  paused_at BIGINT,
  created_at BIGINT NOT NULL,
  last_seen_at BIGINT
);
CREATE INDEX runners_user ON runners (user_id);

CREATE TABLE runner_codes (
  code_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  expires_at BIGINT NOT NULL,
  used_at BIGINT
);
CREATE INDEX runner_codes_user ON runner_codes (user_id);

CREATE TABLE agent_setups (
  agent_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL,
  program TEXT NOT NULL CHECK (program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL DEFAULT '',
  wakes TEXT NOT NULL DEFAULT '{"assigned":true,"answered":true,"comment":true,"mentioned":true,"ci":true}',
  works_for TEXT NOT NULL DEFAULT 'owner' CHECK (works_for IN ('owner', 'managers', 'members')),
  at_once BIGINT NOT NULL DEFAULT 1 CHECK (at_once >= 1 AND at_once <= 8),
  max_minutes BIGINT NOT NULL DEFAULT 120 CHECK (max_minutes >= 1 AND max_minutes <= 1440),
  git_name TEXT NOT NULL DEFAULT '',
  git_email TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL DEFAULT TRUE
);
CREATE INDEX agent_setups_runner ON agent_setups (runner_id) WHERE runner_id IS NOT NULL;

ALTER TABLE projects ADD COLUMN agents_run BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN agents_rights TEXT NOT NULL DEFAULT 'pull_request' CHECK (agents_rights IN ('local', 'pull_request', 'full'));
ALTER TABLE projects ADD COLUMN agents_build BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN agents_network BOOLEAN NOT NULL DEFAULT FALSE;

-- Ephemeral job keys stay out of the list of keys.
ALTER TABLE api_keys ADD COLUMN hidden BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE agent_jobs (
  id TEXT PRIMARY KEY,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL,
  program TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'waiting', 'done', 'failed', 'stopped', 'canceled')),
  attempt BIGINT NOT NULL DEFAULT 0,
  interrupts BIGINT NOT NULL DEFAULT 0,
  detail TEXT NOT NULL DEFAULT '',
  -- No foreign key, as in agent_runs.
  key_id TEXT,
  handed_at BIGINT,
  handed_seq BIGINT NOT NULL DEFAULT 0,
  not_before BIGINT,
  created_at BIGINT NOT NULL,
  started_at BIGINT,
  ended_at BIGINT
);
CREATE UNIQUE INDEX agent_jobs_one_open ON agent_jobs (agent_id, issue_id) WHERE state IN ('queued', 'running', 'waiting');
CREATE UNIQUE INDEX agent_jobs_one_handed ON agent_jobs (issue_id) WHERE state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL);
CREATE INDEX agent_jobs_runner ON agent_jobs (runner_id, state, id);
CREATE INDEX agent_jobs_issue ON agent_jobs (issue_id, id);
CREATE INDEX agent_jobs_state ON agent_jobs (state, not_before);

CREATE TABLE agent_job_inputs (
  id TEXT PRIMARY KEY,
  job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  event_id TEXT,
  body TEXT NOT NULL DEFAULT '',
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  delivered_at BIGINT
);
CREATE INDEX agent_job_inputs_job ON agent_job_inputs (job_id, delivered_at, id);

CREATE TABLE agent_job_steps (
  job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  seq BIGINT NOT NULL,
  attempt BIGINT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('text', 'tool', 'result', 'message', 'status', 'error')),
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  at BIGINT NOT NULL,
  ms BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (job_id, seq)
);
CREATE INDEX agent_job_steps_at ON agent_job_steps (at);

CREATE TABLE agent_sessions (
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  program TEXT NOT NULL CHECK (program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL,
  session TEXT NOT NULL,
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (agent_id, issue_id, program)
);

-- The projects page counts what was finished lately.
CREATE INDEX issues_project_resolved ON issues (project_id, resolved_at);

-- Wiki skills, brain pages, pinned rules, change history, and job brain stats (KUR-123, KUR-131).
ALTER TABLE pages ADD COLUMN skill_line TEXT;
ALTER TABLE pages ADD COLUMN skill_approved_revision BIGINT;
CREATE INDEX pages_skill ON pages (space_id) WHERE skill_line IS NOT NULL AND deleted_at IS NULL;

CREATE TABLE brain_pages (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('core', 'note')),
  title TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  revision BIGINT NOT NULL DEFAULT 1,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  updated_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  deleted_at BIGINT
);
CREATE INDEX brain_pages_scope ON brain_pages (agent_id, project_id, kind);
CREATE UNIQUE INDEX brain_pages_common_core ON brain_pages (agent_id)
  WHERE project_id IS NULL AND kind = 'core' AND deleted_at IS NULL;
CREATE UNIQUE INDEX brain_pages_project_core ON brain_pages (agent_id, project_id)
  WHERE project_id IS NOT NULL AND kind = 'core' AND deleted_at IS NULL;

CREATE INDEX agent_jobs_key ON agent_jobs (key_id) WHERE key_id IS NOT NULL;
ALTER TABLE agent_jobs ADD COLUMN brain_role_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_common_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_project_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_task_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_skills_bytes BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_new_session BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN brain_outside BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN brain_turn_ran BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN brain_turn_input BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_turn_cache_write BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_turn_cache_read BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN brain_turn_output BIGINT NOT NULL DEFAULT 0;

CREATE TABLE brain_pins (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  rule TEXT NOT NULL,
  pinned_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX brain_pins_scope ON brain_pins (agent_id, project_id);

CREATE TABLE brain_changes (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  issue_id TEXT REFERENCES issues (id) ON DELETE SET NULL,
  page_id TEXT REFERENCES brain_pages (id) ON DELETE CASCADE,
  target TEXT NOT NULL CHECK (target IN ('core', 'note')),
  action TEXT NOT NULL CHECK (action IN ('add', 'update', 'remove', 'core')),
  status TEXT NOT NULL CHECK (status IN ('applied', 'pending', 'rejected', 'undone')),
  title TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  before_title TEXT NOT NULL DEFAULT '',
  before_body TEXT NOT NULL DEFAULT '',
  after_title TEXT NOT NULL DEFAULT '',
  after_body TEXT NOT NULL DEFAULT '',
  before_revision BIGINT,
  after_revision BIGINT,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  decided_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  decided_at BIGINT,
  created_at BIGINT NOT NULL
);
CREATE INDEX brain_changes_agent ON brain_changes (agent_id, project_id, created_at);
CREATE INDEX brain_changes_job ON brain_changes (job_id, created_at);
CREATE INDEX brain_changes_status ON brain_changes (agent_id, status, created_at);
