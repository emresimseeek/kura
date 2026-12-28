-- Allow blocker_wait as a lead_stuck_events.cause value.
-- SQLite rebuilds the table because CHECK constraints cannot be altered in place.
CREATE TEMP TABLE tmp_lead_stuck_events AS
SELECT id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key,
  cause_job_id, cause_kind, detail, woken_at, job_id, passed_on_at, escalated_at,
  resolved_at, created_at
FROM lead_stuck_events;

DROP TABLE lead_stuck_events;

CREATE TABLE lead_stuck_events (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  leader_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  stuck_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  cause TEXT NOT NULL CHECK (cause IN ('review_limit', 'ci_limit', 'job_failed', 'blocker_wait')),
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

INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key,
  cause_job_id, cause_kind, detail, woken_at, job_id, passed_on_at, escalated_at,
  resolved_at, created_at)
SELECT id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key,
  cause_job_id, cause_kind, detail, woken_at, job_id, passed_on_at, escalated_at,
  resolved_at, created_at
FROM tmp_lead_stuck_events;

DROP TABLE tmp_lead_stuck_events;

CREATE INDEX lead_stuck_open ON lead_stuck_events (escalated_at, resolved_at, woken_at) WHERE escalated_at IS NULL AND resolved_at IS NULL;
CREATE INDEX lead_stuck_unresolved ON lead_stuck_events (escalated_at, created_at, id) WHERE resolved_at IS NULL;
CREATE INDEX lead_stuck_issue ON lead_stuck_events (issue_id) WHERE resolved_at IS NULL;
CREATE INDEX lead_stuck_issue_at ON lead_stuck_events (issue_id, created_at);

-- Add-only on agent_jobs (never read with SELECT *) so previous releases keep running on this schema.
ALTER TABLE agent_jobs ADD COLUMN ignores_blockers BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN first_started_at BIGINT;
