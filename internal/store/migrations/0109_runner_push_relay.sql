-- Pushes of runners go through the server. A job or action that an older server
-- handed out has no mark, and may still get a token that writes, so that running
-- work is not lost. Add-only so the previous release keeps running during a
-- changeover.

ALTER TABLE agent_jobs ADD COLUMN relay_attempt BIGINT NOT NULL DEFAULT 0;
-- Since when a job waits for its runner to be updated.
ALTER TABLE agent_jobs ADD COLUMN runner_wait_at BIGINT;

-- Tables of their own, because older releases read runner_git_actions with SELECT *.
CREATE TABLE runner_git_action_relays (
  action_id TEXT PRIMARY KEY REFERENCES runner_git_actions (id) ON DELETE CASCADE
);
CREATE TABLE runner_worktree_action_relays (
  action_id TEXT PRIMARY KEY REFERENCES runner_worktree_actions (id) ON DELETE CASCADE
);
