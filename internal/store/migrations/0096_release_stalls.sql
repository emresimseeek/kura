-- Tracks stalled planned releases (open issues blocked outside the release, or
-- ready with no tag after the ready job ended), leader notices, and Needs you escalation.
-- Add-only so the previous release keeps running during changeover.

CREATE TABLE release_stalls (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('blocked_open', 'ready_unrequested')),
  open_issues_json TEXT NOT NULL DEFAULT '[]',
  since_at BIGINT NOT NULL,
  found_at BIGINT NOT NULL,
  leader_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  woken_at BIGINT,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  ready_wake_id TEXT,
  escalated_at BIGINT,
  resolved_at BIGINT
);
CREATE UNIQUE INDEX release_stalls_open_release ON release_stalls (release_id) WHERE resolved_at IS NULL;
CREATE INDEX release_stalls_project ON release_stalls (project_id, resolved_at, id);
CREATE INDEX release_stalls_escalated ON release_stalls (project_id, release_id) WHERE escalated_at IS NOT NULL AND resolved_at IS NULL;
CREATE INDEX release_stalls_release_woken ON release_stalls (release_id, woken_at) WHERE woken_at IS NOT NULL;
CREATE INDEX release_stalls_resolved ON release_stalls (resolved_at) WHERE resolved_at IS NOT NULL;
