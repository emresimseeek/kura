-- KUR-156: Add 'docs' level to projects.agents_internet and make it the default for new projects.
-- Existing projects keep their current value.
ALTER TABLE projects ADD COLUMN agents_internet_new TEXT NOT NULL DEFAULT 'docs' CONSTRAINT projects_agents_internet_known
  CHECK (agents_internet_new IN ('off', 'docs', 'read', 'open'));
UPDATE projects SET agents_internet_new = agents_internet;
ALTER TABLE projects DROP COLUMN agents_internet;
ALTER TABLE projects RENAME COLUMN agents_internet_new TO agents_internet;

-- KUR-157: Per-project build network allowlist. Existing projects keep the list off.
-- New projects enable build_net_list in CreateProject.
ALTER TABLE projects ADD COLUMN build_net_list BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE projects ADD COLUMN build_net_hosts TEXT NOT NULL DEFAULT '[]';
