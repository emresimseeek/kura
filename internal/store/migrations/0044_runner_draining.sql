-- Let a retiring or replaced runner process keep polling while finishing its jobs.
-- Add-only so Kura 2.3.0 keeps running against this schema.

ALTER TABLE runners ADD COLUMN instance_can_finish BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE runners ADD COLUMN drain_instance TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN drain_version TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN drain_poll_seq BIGINT NOT NULL DEFAULT 0;
ALTER TABLE runners ADD COLUMN drain_last_seen_at BIGINT;

ALTER TABLE agent_jobs ADD COLUMN instance TEXT NOT NULL DEFAULT '';
CREATE INDEX agent_jobs_runner_instance ON agent_jobs (runner_id, instance) WHERE instance <> '';

ALTER TABLE runner_worktree_actions ADD COLUMN drain_held_at BIGINT;
-- Kura 2.3.0 reads runner_git_actions with SELECT * and fails on a column that it does not know.
CREATE TABLE runner_git_action_holds (
  action_id TEXT PRIMARY KEY REFERENCES runner_git_actions(id) ON DELETE CASCADE,
  held_at BIGINT NOT NULL
);
