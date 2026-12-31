-- own_home says that a job was handed out with a home of its own, and that its session was saved
-- there, so that only a job which gets that home again resumes it.
ALTER TABLE agent_jobs ADD COLUMN own_home BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_sessions ADD COLUMN own_home BOOLEAN NOT NULL DEFAULT FALSE;

-- The branches that a job on outside text was handed to write. Kept apart from the jobs, whose
-- rows are written over when they are retried or detached from a merged pull request.
CREATE TABLE agent_outside_branches (
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  branch TEXT NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (repo_id, branch)
);

INSERT INTO agent_outside_branches (repo_id, branch, created_at)
SELECT repo_id, branch, MIN(created_at) FROM agent_jobs
WHERE outside_issue AND attempt > 0 AND reason NOT IN ('review', 'merge') AND repo_id IS NOT NULL AND branch <> ''
GROUP BY repo_id, branch;
