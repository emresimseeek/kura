-- Existing projects stay false so their merge policy and reviewer requirement behave as before.
-- New projects set true to opt in to automatic team merge defaults and require a reviewer before merging automatically.
ALTER TABLE projects ADD COLUMN agents_merge_reviewed BOOLEAN NOT NULL DEFAULT FALSE;
