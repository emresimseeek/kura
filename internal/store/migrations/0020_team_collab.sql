-- Team collaboration: node purpose/duty and project concurrency limit (KUR-168).
ALTER TABLE team_nodes ADD COLUMN purpose TEXT NOT NULL DEFAULT '';
ALTER TABLE team_nodes ADD COLUMN duty TEXT NOT NULL DEFAULT 'auto' CHECK (duty IN ('auto', 'divides', 'works'));
ALTER TABLE projects ADD COLUMN agents_at_once BIGINT NOT NULL DEFAULT 5 CHECK (agents_at_once >= 1 AND agents_at_once <= 50);

-- Answers from above: question routing and project setting (KUR-158).
-- Existing projects keep 'people'; new projects default to 'above' in service.createProject.
ALTER TABLE questions ADD COLUMN for_person BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE questions ADD COLUMN passed_on_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN agents_answer TEXT NOT NULL DEFAULT 'people' CHECK (agents_answer IN ('people', 'above'));
