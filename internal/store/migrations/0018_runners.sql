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

-- KUR-116, KUR-122, KUR-133: GitHub writes, unapproved installation permissions, CI and conflict wakes.
ALTER TABLE git_accounts ADD COLUMN missing_permissions TEXT NOT NULL DEFAULT '[]';
ALTER TABLE git_accounts ADD COLUMN permissions_url TEXT;

ALTER TABLE git_changes ADD COLUMN fork BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE projects ADD COLUMN agents_ci_attempts BIGINT NOT NULL DEFAULT 3 CHECK (agents_ci_attempts >= 0 AND agents_ci_attempts <= 20);

ALTER TABLE issues ADD COLUMN repo_id TEXT REFERENCES git_repos (id) ON DELETE SET NULL;

ALTER TABLE agent_jobs ADD COLUMN repo_id TEXT REFERENCES git_repos (id) ON DELETE SET NULL;
ALTER TABLE agent_jobs ADD COLUMN branch TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN head_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN pr_number BIGINT;
ALTER TABLE agent_jobs ADD COLUMN merge_default BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN prompt_extra TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN wait_cause TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN restarted_at BIGINT;

CREATE TABLE agent_job_pushes (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  pr_number BIGINT NOT NULL,
  head_sha TEXT NOT NULL,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number, head_sha)
);
CREATE INDEX agent_job_pushes_issue ON agent_job_pushes (issue_id);

CREATE TABLE agent_pr_events (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  pr_number BIGINT NOT NULL,
  head_sha TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('ci', 'conflict', 'review', 'limit')),
  event_key TEXT NOT NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number, head_sha, kind, event_key)
);
CREATE INDEX agent_pr_events_issue ON agent_pr_events (issue_id, kind);
