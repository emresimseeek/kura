-- Track red default branch check alerts per project, repository, and commit.
-- Add-only so the previous release keeps running during changeover.

CREATE TABLE default_branch_red_alerts (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  branch TEXT NOT NULL,
  commit_sha TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('pending', 'woken', 'resolved')),
  failed_checks TEXT NOT NULL DEFAULT '[]',
  leader_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  input_id TEXT,
  woken_at BIGINT,
  resolved_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, repo_id, commit_sha)
);

CREATE INDEX default_branch_red_open ON default_branch_red_alerts (repo_id, project_id) WHERE resolved_at IS NULL;
