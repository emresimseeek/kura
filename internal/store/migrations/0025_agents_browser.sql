-- KUR-155: Project setting to enable headless browser tools for agents,
-- and runner capability flag indicating the builder image includes Chromium.
ALTER TABLE projects ADD COLUMN agents_browser BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE projects SET agents_browser = TRUE WHERE agents_build = TRUE;
ALTER TABLE runners ADD COLUMN browser_ready BOOLEAN NOT NULL DEFAULT FALSE;
