-- Lead watch: let the team agent directly above handle waiting and stuck work before a person.
-- Add-only so Kura 2.4.1 keeps running against this schema during changeover.

CREATE TABLE project_lead_watch (
  project_id TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  updated_at BIGINT NOT NULL
);

CREATE TABLE lead_waiting_wakes (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  leader_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  last_woken_at BIGINT NOT NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  PRIMARY KEY (project_id, leader_agent_id)
);

CREATE TABLE lead_waiting_named (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  leader_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  named_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, leader_agent_id, issue_id)
);
CREATE INDEX lead_waiting_named_at ON lead_waiting_named (named_at);

CREATE TABLE lead_stuck_events (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  leader_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  stuck_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  cause TEXT NOT NULL CHECK (cause IN ('review_limit', 'ci_limit', 'job_failed')),
  cause_key TEXT NOT NULL,
  cause_job_id TEXT,
  cause_kind TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  woken_at BIGINT,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  passed_on_at BIGINT,
  escalated_at BIGINT,
  resolved_at BIGINT,
  created_at BIGINT NOT NULL,
  UNIQUE (issue_id, cause, cause_key)
);

CREATE INDEX lead_stuck_open ON lead_stuck_events (escalated_at, resolved_at, woken_at) WHERE escalated_at IS NULL AND resolved_at IS NULL;
CREATE INDEX lead_stuck_unresolved ON lead_stuck_events (escalated_at, created_at, id) WHERE resolved_at IS NULL;
CREATE INDEX lead_stuck_issue ON lead_stuck_events (issue_id) WHERE resolved_at IS NULL;
CREATE INDEX lead_stuck_issue_at ON lead_stuck_events (issue_id, created_at);
CREATE INDEX agent_jobs_queued_project ON agent_jobs (project_id, agent_id, created_at) WHERE state = 'queued' AND handed_at IS NULL;
CREATE INDEX issues_found_open ON issues (project_id, created_at) WHERE created_by_job_id IS NOT NULL AND resolved_at IS NULL AND archived_at IS NULL AND deleted_at IS NULL;
