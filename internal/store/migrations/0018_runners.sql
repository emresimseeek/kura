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
ALTER TABLE projects ADD COLUMN agents_internet TEXT NOT NULL DEFAULT 'read' CHECK (agents_internet IN ('off', 'read', 'open'));

-- Ephemeral job keys stay out of the list of keys.
ALTER TABLE api_keys ADD COLUMN hidden BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE agent_jobs (
  id TEXT PRIMARY KEY,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- Nullable for project talks (KUR-130).
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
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
  ended_at BIGINT,
  tokens_used BIGINT NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
  cache_read_tokens BIGINT NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0)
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

-- KUR-116, KUR-122, KUR-133: GitHub writes, unapproved installation permissions, CI and conflict wakes.
ALTER TABLE git_accounts ADD COLUMN missing_permissions TEXT NOT NULL DEFAULT '[]';
ALTER TABLE git_accounts ADD COLUMN permissions_url TEXT;

ALTER TABLE git_changes ADD COLUMN fork BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE projects ADD COLUMN agents_ci_attempts BIGINT NOT NULL DEFAULT 3 CHECK (agents_ci_attempts >= 0 AND agents_ci_attempts <= 20);

ALTER TABLE issues ADD COLUMN repo_id TEXT REFERENCES git_repos (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;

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
  kind TEXT NOT NULL CHECK (kind IN ('ci', 'conflict', 'review', 'limit', 'pr_comment', 'no_checks')),
  event_key TEXT NOT NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number, head_sha, kind, event_key)
);
CREATE INDEX agent_pr_events_issue ON agent_pr_events (issue_id, kind);

-- Limits, quiet hours, runner metrics, team tree, talks, proposals and planned work (KUR-120, KUR-124, KUR-130, KUR-134).
ALTER TABLE agent_setups ADD COLUMN max_job_tokens BIGINT NOT NULL DEFAULT 3000000 CHECK (max_job_tokens >= 0 AND max_job_tokens <= 1000000000);
ALTER TABLE agent_setups ADD COLUMN max_day_tokens BIGINT NOT NULL DEFAULT 15000000 CHECK (max_day_tokens >= 0 AND max_day_tokens <= 1000000000);
ALTER TABLE projects ADD COLUMN agents_month_tokens BIGINT NOT NULL DEFAULT 100000000 CHECK (agents_month_tokens >= 0 AND agents_month_tokens <= 10000000000);

ALTER TABLE runners ADD COLUMN quiet_hours TEXT NOT NULL DEFAULT '{}';
ALTER TABLE runners ADD COLUMN disk_used_bytes BIGINT NOT NULL DEFAULT 0 CHECK (disk_used_bytes >= 0);
ALTER TABLE runners ADD COLUMN memory_bytes BIGINT NOT NULL DEFAULT 0 CHECK (memory_bytes >= 0);

CREATE TABLE agent_job_usage (
  job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  attempt BIGINT NOT NULL,
  model TEXT NOT NULL,
  helper BOOLEAN NOT NULL DEFAULT FALSE,
  input BIGINT NOT NULL DEFAULT 0 CHECK (input >= 0),
  cache_write BIGINT NOT NULL DEFAULT 0 CHECK (cache_write >= 0),
  cache_read BIGINT NOT NULL DEFAULT 0 CHECK (cache_read >= 0),
  output BIGINT NOT NULL DEFAULT 0 CHECK (output >= 0),
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (job_id, attempt, model, helper)
);
CREATE INDEX agent_jobs_agent_started ON agent_jobs (agent_id, (COALESCE(started_at, created_at)), tokens_used);
CREATE INDEX agent_jobs_project_started ON agent_jobs (project_id, (COALESCE(started_at, created_at)), tokens_used);

CREATE TABLE team_nodes (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  role TEXT NOT NULL,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  parent_id TEXT REFERENCES team_nodes (id) ON DELETE SET NULL,
  position BIGINT NOT NULL DEFAULT 0,
  program TEXT CHECK (program IS NULL OR program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  model TEXT,
  effort TEXT,
  instructions TEXT,
  added_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, agent_id)
);
CREATE UNIQUE INDEX team_nodes_one_root ON team_nodes (project_id) WHERE parent_id IS NULL;
CREATE INDEX team_nodes_project ON team_nodes (project_id, parent_id, position, id);
CREATE INDEX team_nodes_agent ON team_nodes (agent_id);

CREATE TABLE project_talks (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  session TEXT NOT NULL DEFAULT '',
  runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL,
  program TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, agent_id)
);
CREATE INDEX project_talks_project ON project_talks (project_id, updated_at, id);

ALTER TABLE agent_jobs ADD COLUMN talk_id TEXT REFERENCES project_talks (id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
CREATE UNIQUE INDEX agent_jobs_talk_one_open ON agent_jobs (agent_id, talk_id) WHERE talk_id IS NOT NULL AND state IN ('queued', 'running', 'waiting');
CREATE UNIQUE INDEX agent_jobs_talk_one_handed ON agent_jobs (talk_id) WHERE talk_id IS NOT NULL AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL));
CREATE INDEX agent_jobs_talk ON agent_jobs (talk_id, id) WHERE talk_id IS NOT NULL;

CREATE TABLE agent_proposals (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  proposed_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  role TEXT NOT NULL,
  program TEXT NOT NULL CHECK (program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  model TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'accepted', 'refused')),
  decided_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  decided_at BIGINT,
  node_id TEXT REFERENCES team_nodes (id) ON DELETE SET NULL,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX agent_proposals_project ON agent_proposals (project_id, state, id);

CREATE TABLE planned_work (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  template_id TEXT REFERENCES issue_templates (id) ON DELETE SET NULL,
  title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  time_zone TEXT NOT NULL DEFAULT 'UTC',
  run_time TEXT NOT NULL DEFAULT '09:00',
  recurrence TEXT,
  recurrence_day BIGINT NOT NULL DEFAULT 0,
  next_run_date TEXT NOT NULL,
  next_run_at BIGINT NOT NULL,
  last_issue_id TEXT REFERENCES issues (id) ON DELETE SET NULL,
  last_run_at BIGINT,
  last_skipped_at BIGINT,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX planned_work_due ON planned_work (enabled, next_run_at, id) WHERE enabled;
CREATE INDEX planned_work_project ON planned_work (project_id, id);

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

-- Automated code review settings and history (KUR-132).
ALTER TABLE projects ADD COLUMN agents_reviewer_id TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN agents_reviewer_set_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN agents_review_rounds BIGINT NOT NULL DEFAULT 3 CHECK (agents_review_rounds >= 1 AND agents_review_rounds <= 10);

CREATE TABLE issue_reviews (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  reviewer_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  head_sha TEXT NOT NULL DEFAULT '',
  verdict TEXT NOT NULL CHECK (verdict IN ('ok', 'changes')),
  findings TEXT NOT NULL DEFAULT '[]',
  comment_id TEXT REFERENCES comments (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX issue_reviews_issue ON issue_reviews (issue_id, id);

-- Error ingestion sources and deduplicated error issues (KUR-44).
CREATE TABLE error_sources (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  token_prefix TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  max_per_hour BIGINT NOT NULL DEFAULT 10 CHECK (max_per_hour >= 1 AND max_per_hour <= 100),
  dropped_count BIGINT NOT NULL DEFAULT 0 CHECK (dropped_count >= 0),
  dropped_since BIGINT,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  last_used_at BIGINT
);
CREATE INDEX error_sources_project ON error_sources (project_id, id);

CREATE TABLE error_issues (
  issue_id TEXT PRIMARY KEY REFERENCES issues (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  source_id TEXT REFERENCES error_sources (id) ON DELETE SET NULL,
  fingerprint TEXT NOT NULL,
  level TEXT NOT NULL DEFAULT 'error' CHECK (level IN ('error', 'warning')),
  count BIGINT NOT NULL DEFAULT 1 CHECK (count >= 1),
  first_at BIGINT NOT NULL,
  last_at BIGINT NOT NULL,
  UNIQUE (project_id, fingerprint)
);
CREATE INDEX error_issues_source ON error_issues (source_id, first_at);

-- Per-owner external documentation MCP servers for agent jobs (KUR-138).
CREATE TABLE agent_mcp_servers (
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  key_sealed TEXT NOT NULL DEFAULT '',
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  builtin TEXT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (owner_id, name)
);
CREATE INDEX agent_mcp_servers_owner ON agent_mcp_servers (owner_id);

-- Handling of issues discovered by agents during a job (KUR-138 part 2).
ALTER TABLE projects ADD COLUMN agents_found TEXT NOT NULL DEFAULT 'backlog' CHECK (agents_found IN ('backlog', 'todo'));
ALTER TABLE agent_jobs ADD COLUMN issues_created BIGINT NOT NULL DEFAULT 0 CHECK (issues_created >= 0);
ALTER TABLE issues ADD COLUMN created_by_job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX issues_created_by_job ON issues (created_by_job_id) WHERE created_by_job_id IS NOT NULL;

-- Runner program state, disk/unpushed reporting, and offline notices (KUR-139).
ALTER TABLE runners ADD COLUMN disk_low BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE runners ADD COLUMN unpushed_worktrees TEXT NOT NULL DEFAULT '[]';
ALTER TABLE runners ADD COLUMN missing_notified_at BIGINT;

CREATE TABLE runner_program_states (
  runner_id TEXT NOT NULL REFERENCES runners (id) ON DELETE CASCADE,
  program TEXT NOT NULL CHECK (program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  signed_out BOOLEAN NOT NULL DEFAULT FALSE,
  signed_out_at BIGINT,
  signed_out_notified_at BIGINT,
  signed_out_hits BIGINT NOT NULL DEFAULT 0 CHECK (signed_out_hits >= 0),
  signed_out_until BIGINT,
  limit_until BIGINT,
  limit_hits BIGINT NOT NULL DEFAULT 0 CHECK (limit_hits >= 0),
  limit_detail TEXT NOT NULL DEFAULT '',
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (runner_id, program)
);

-- Pull request merge policy, draft promotion, PR comments, and delayed job inputs (KUR-141).
ALTER TABLE projects ADD COLUMN agents_merge TEXT NOT NULL DEFAULT 'person' CHECK (agents_merge IN ('person', 'auto', 'top_agent'));
ALTER TABLE git_accounts ADD COLUMN missing_events TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_job_inputs ADD COLUMN available_at BIGINT;
ALTER TABLE agent_job_inputs ADD COLUMN group_key TEXT;
CREATE INDEX agent_job_inputs_group ON agent_job_inputs (job_id, kind, group_key) WHERE delivered_at IS NULL AND group_key IS NOT NULL;

CREATE TABLE agent_pulls (
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  pr_number BIGINT NOT NULL,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  branch TEXT NOT NULL,
  opened_by_kura BOOLEAN NOT NULL DEFAULT FALSE,
  node_id TEXT NOT NULL DEFAULT '',
  head_sha TEXT NOT NULL DEFAULT '',
  head_seen_at BIGINT,
  ready_tried_head TEXT NOT NULL DEFAULT '',
  merge_claimed_head TEXT NOT NULL DEFAULT '',
  merge_claimed_at BIGINT,
  merge_refused_head TEXT NOT NULL DEFAULT '',
  merge_refused_reason TEXT NOT NULL DEFAULT '',
  merged_by_rule TEXT NOT NULL DEFAULT '',
  closed_noticed_at BIGINT,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number)
);
CREATE INDEX agent_pulls_issue ON agent_pulls (issue_id);

-- Isolated build worker places, project build settings, build queue history, and dummy env vars (KUR-140).
ALTER TABLE runners ADD COLUMN build_places BIGINT NOT NULL DEFAULT 1 CHECK (build_places >= 1 AND build_places <= 8);
ALTER TABLE runners ADD COLUMN build_ready BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE projects ADD COLUMN build_minutes BIGINT NOT NULL DEFAULT 10 CHECK (build_minutes >= 1 AND build_minutes <= 60);
ALTER TABLE projects ADD COLUMN build_setup TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN build_order TEXT NOT NULL DEFAULT '[]';

CREATE TABLE agent_builds (
  id TEXT PRIMARY KEY,
  job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL,
  command TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('waiting', 'running', 'done', 'failed', 'time', 'stopped')),
  sort_order BIGINT NOT NULL DEFAULT 0,
  queued_at BIGINT NOT NULL,
  started_at BIGINT,
  ended_at BIGINT,
  exit_code BIGINT
);
CREATE INDEX agent_builds_runner ON agent_builds (runner_id, queued_at, id);
CREATE INDEX agent_builds_project ON agent_builds (project_id, queued_at, id);
CREATE INDEX agent_builds_job ON agent_builds (job_id, queued_at, id);

CREATE TABLE project_env (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  value TEXT NOT NULL,
  updated_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, name)
);

-- Secret-guard allowlists, repo_none flag, unpushed worktree actions, new-issue cap, and web brain gate (KUR-142).
CREATE TABLE project_leak_allows (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  pattern TEXT NOT NULL,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (project_id, pattern)
);
CREATE INDEX project_leak_allows_project ON project_leak_allows (project_id, id);

ALTER TABLE issues ADD COLUMN repo_none BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN agents_new_issues BIGINT NOT NULL DEFAULT 10 CHECK (agents_new_issues >= 0 AND agents_new_issues <= 50);
ALTER TABLE agent_setups ADD COLUMN brain_after_web BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE runner_worktree_actions (
  id TEXT PRIMARY KEY,
  runner_id TEXT NOT NULL REFERENCES runners (id) ON DELETE CASCADE,
  issue_key TEXT NOT NULL,
  branch TEXT NOT NULL DEFAULT '',
  commits BIGINT NOT NULL DEFAULT 0,
  action TEXT NOT NULL CHECK (action IN ('discard', 'push')),
  state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'sent', 'done', 'failed')),
  detail TEXT NOT NULL DEFAULT '',
  requested_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
ALTER TABLE runners ADD COLUMN restart_due BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE runners ADD COLUMN restart_version TEXT NOT NULL DEFAULT '';
CREATE INDEX runner_worktree_actions_runner ON runner_worktree_actions (runner_id, state, id);

-- Runner disk limits, cleanup request state, and split disk usage reporting (KUR-144).
ALTER TABLE runners ADD COLUMN disk_limit_gb BIGINT CHECK (disk_limit_gb IS NULL OR (disk_limit_gb >= 1 AND disk_limit_gb <= 1000));
ALTER TABLE runners ADD COLUMN worktree_days BIGINT CHECK (worktree_days IS NULL OR (worktree_days >= 1 AND worktree_days <= 365));
ALTER TABLE runners ADD COLUMN build_disk_limit_gb BIGINT CHECK (build_disk_limit_gb IS NULL OR (build_disk_limit_gb >= 1 AND build_disk_limit_gb <= 1000));
ALTER TABLE runners ADD COLUMN build_copy_hours BIGINT CHECK (build_copy_hours IS NULL OR (build_copy_hours >= 1 AND build_copy_hours <= 8760));
ALTER TABLE runners ADD COLUMN min_free_gb BIGINT CHECK (min_free_gb IS NULL OR (min_free_gb >= 1 AND min_free_gb <= 500));
ALTER TABLE runners ADD COLUMN clean_request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN clean_requested_at BIGINT;
ALTER TABLE runners ADD COLUMN clean_sent_seq BIGINT NOT NULL DEFAULT 0;
ALTER TABLE runners ADD COLUMN disk_runner_bytes BIGINT CHECK (disk_runner_bytes IS NULL OR disk_runner_bytes >= 0);
ALTER TABLE runners ADD COLUMN disk_build_bytes BIGINT CHECK (disk_build_bytes IS NULL OR disk_build_bytes >= 0);
ALTER TABLE runners ADD COLUMN disk_free_bytes BIGINT CHECK (disk_free_bytes IS NULL OR disk_free_bytes >= 0);
ALTER TABLE runners ADD COLUMN disk_total_bytes BIGINT CHECK (disk_total_bytes IS NULL OR disk_total_bytes >= 0);
