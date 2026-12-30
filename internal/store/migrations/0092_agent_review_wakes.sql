-- Tracks a review that could not start immediately because the reviewer
-- already had another open job on the issue, so it starts once that job ends.
-- Add-only so the previous release keeps running during changeover.

CREATE TABLE agent_review_wakes (
  issue_id TEXT PRIMARY KEY REFERENCES issues (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  reviewer_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  rule_run_id TEXT REFERENCES automation_runs (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX agent_review_wakes_project ON agent_review_wakes (project_id);
