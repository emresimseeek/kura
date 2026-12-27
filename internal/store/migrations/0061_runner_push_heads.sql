-- Record exact commit heads reported by worktree push actions and author job ends
-- without overloading agent_jobs.head_sha (which review and PR-comment jobs also set).
-- Add-only with defaults so the previous release keeps running against this schema.

ALTER TABLE runner_worktree_actions ADD COLUMN head_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN pushed_head_sha TEXT NOT NULL DEFAULT '';
