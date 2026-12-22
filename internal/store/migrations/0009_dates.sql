-- A workspace can ask new issues of all its projects for a start and a due date.
-- Projects come first, as in 0008.

-- off leaves a project out.
ALTER TABLE projects ADD COLUMN dates TEXT NOT NULL DEFAULT 'inherit' CHECK (dates IN ('inherit', 'off'));
-- When the project came back in or into the workspace. Issues from before are not new.
ALTER TABLE projects ADD COLUMN dates_since BIGINT;

-- Since when the workspace asks. Null while it does not.
ALTER TABLE workspaces ADD COLUMN dates_from BIGINT;
