ALTER TABLE projects ADD COLUMN release_auto BOOLEAN NOT NULL DEFAULT FALSE;

-- Set where a finished issue joined by itself, so that reopening it takes it
-- out again. What somebody chose stays.
ALTER TABLE issue_releases ADD COLUMN automatic BOOLEAN NOT NULL DEFAULT FALSE;
