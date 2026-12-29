-- Tracks top-agent merge jobs queued per pull request head so at most one job
-- runs per head, plus one more after a refusal whose reason clears.
CREATE TABLE agent_merge_wakes (
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  pr_number BIGINT NOT NULL,
  head_sha TEXT NOT NULL,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  attempts BIGINT NOT NULL DEFAULT 1,
  refused_reason TEXT NOT NULL DEFAULT '',
  refused_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, pr_number, head_sha)
);
CREATE INDEX agent_merge_wakes_issue ON agent_merge_wakes (issue_id);
