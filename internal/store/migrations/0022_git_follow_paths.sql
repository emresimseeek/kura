-- KUR-161: pull requests follow the default branch without waking the agent when git can merge cleanly.
ALTER TABLE projects ADD COLUMN agents_follow TEXT NOT NULL DEFAULT 'never' CHECK (agents_follow IN ('never', 'needed', 'always'));

ALTER TABLE agent_pulls ADD COLUMN default_red_checks TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN default_red_head TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN default_red_base TEXT NOT NULL DEFAULT '';

CREATE TABLE runner_git_actions (
  id TEXT PRIMARY KEY,
  runner_id TEXT NOT NULL REFERENCES runners (id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES git_repos (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  pr_number BIGINT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('follow', 'retarget')),
  branch TEXT NOT NULL,
  target_branch TEXT NOT NULL,
  expected_head TEXT NOT NULL,
  target_sha TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  author_name TEXT NOT NULL DEFAULT '',
  author_email TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'sent', 'done', 'failed', 'canceled')),
  detail TEXT NOT NULL DEFAULT '',
  not_before BIGINT NOT NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX runner_git_actions_one_queued ON runner_git_actions (repo_id, pr_number, kind) WHERE state = 'queued';
CREATE INDEX runner_git_actions_runner ON runner_git_actions (runner_id, state, not_before, id);

-- KUR-160: changed file paths for open jobs and pull requests.
ALTER TABLE git_changes ADD COLUMN paths_head TEXT NOT NULL DEFAULT '';

CREATE TABLE work_paths (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  repo_id TEXT REFERENCES git_repos (id) ON DELETE CASCADE,
  source_kind TEXT NOT NULL CHECK (source_kind IN ('job', 'pull')),
  source_id TEXT NOT NULL,
  path TEXT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, source_kind, source_id, path)
);
CREATE INDEX work_paths_lookup ON work_paths (project_id, path);
CREATE INDEX work_paths_source ON work_paths (source_kind, source_id);

CREATE TABLE work_path_notices (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  later_job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  other_job_id TEXT NOT NULL REFERENCES agent_jobs (id) ON DELETE CASCADE,
  paths_hash TEXT NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (later_job_id, other_job_id, paths_hash)
);

-- KUR-164: stacked pull requests on top of a green open blocker pull request.
ALTER TABLE projects ADD COLUMN agents_stack BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN base_pr_number BIGINT;
ALTER TABLE agent_jobs ADD COLUMN base_head_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN base_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN base_pr_number BIGINT;
ALTER TABLE agent_pulls ADD COLUMN base_head_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE runner_git_actions ADD COLUMN old_base_sha TEXT NOT NULL DEFAULT '';
