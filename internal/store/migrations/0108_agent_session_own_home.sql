-- own_home says that the session was saved in the home that a job on outside text has for itself,
-- so that only a job which gets that home again resumes it.
ALTER TABLE agent_sessions ADD COLUMN own_home BOOLEAN NOT NULL DEFAULT FALSE;

-- Every hand-over asks whether such a job wrote the branch.
CREATE INDEX agent_jobs_outside_branch ON agent_jobs (repo_id, branch) WHERE outside_issue;
