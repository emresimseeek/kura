-- Records open agent issues that have had no next event for 30 minutes.
-- Add-only so the previous release keeps running during changeover.

CREATE TABLE lead_no_next_events (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  outside BOOLEAN NOT NULL DEFAULT FALSE,
  missing TEXT NOT NULL,
  since_at BIGINT NOT NULL,
  found_at BIGINT NOT NULL,
  resolved_at BIGINT,
  status_id TEXT,
  status_name TEXT NOT NULL DEFAULT '',
  assignee_id TEXT,
  assignee_kind TEXT NOT NULL DEFAULT '',
  last_job_id TEXT,
  last_job_state TEXT NOT NULL DEFAULT '',
  last_job_reason TEXT NOT NULL DEFAULT '',
  pr_repo_id TEXT,
  pr_number BIGINT,
  pr_head_sha TEXT NOT NULL DEFAULT '',
  pr_build_state TEXT NOT NULL DEFAULT '',
  review_verdict TEXT NOT NULL DEFAULT '',
  merge_wake_json TEXT NOT NULL DEFAULT '',
  review_wake_json TEXT NOT NULL DEFAULT ''
);

-- At most one open find per issue so repeated sweeps do not duplicate it.
CREATE UNIQUE INDEX lead_no_next_events_open_issue ON lead_no_next_events (issue_id) WHERE resolved_at IS NULL;
CREATE INDEX lead_no_next_events_project ON lead_no_next_events (project_id, resolved_at, id);
CREATE INDEX lead_no_next_events_resolved ON lead_no_next_events (resolved_at) WHERE resolved_at IS NOT NULL;
