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
  kind TEXT NOT NULL CHECK (kind IN ('follow')),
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
