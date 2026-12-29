-- Track held approved pull requests, bounded automatic merge re-wakes,
-- update-merge holds, and per-head idle notice marks on agent_merge_wakes.
-- Add-only so the previous release keeps running during changeover.

ALTER TABLE agent_merge_wakes ADD COLUMN hold_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_merge_wakes ADD COLUMN hold_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_merge_wakes ADD COLUMN wait_release_id TEXT REFERENCES releases (id) ON DELETE SET NULL;
ALTER TABLE agent_merge_wakes ADD COLUMN wait_release_name TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_merge_wakes ADD COLUMN held_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE agent_merge_wakes ADD COLUMN held_at BIGINT;
ALTER TABLE agent_merge_wakes ADD COLUMN follow_action_id TEXT REFERENCES runner_git_actions (id) ON DELETE SET NULL;
ALTER TABLE agent_merge_wakes ADD COLUMN auto_tries BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_merge_wakes ADD COLUMN wake_due_at BIGINT;
ALTER TABLE agent_merge_wakes ADD COLUMN wake_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_merge_wakes ADD COLUMN wake_note TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_merge_wakes ADD COLUMN stopped_by_person BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_merge_wakes ADD COLUMN named_at BIGINT;

CREATE INDEX agent_merge_wakes_release ON agent_merge_wakes (wait_release_id) WHERE wait_release_id IS NOT NULL;
CREATE INDEX agent_merge_wakes_due ON agent_merge_wakes (wake_due_at) WHERE wake_due_at IS NOT NULL;
