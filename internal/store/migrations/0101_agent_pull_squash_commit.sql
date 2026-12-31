-- Record the merge method, squash commit SHA, and squashed pull request head
-- so merging the default branch into a stacked branch can use the narrow --merge-base rule.
-- Add-only so the previous release keeps running during changeover.

ALTER TABLE agent_pulls ADD COLUMN merge_method TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN merge_commit_sha TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_pulls ADD COLUMN merged_head_sha TEXT NOT NULL DEFAULT '';
