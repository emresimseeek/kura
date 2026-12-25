-- Team collaboration: node purpose/duty and project concurrency limit (KUR-168).
ALTER TABLE team_nodes ADD COLUMN purpose TEXT NOT NULL DEFAULT '';
ALTER TABLE team_nodes ADD COLUMN duty TEXT NOT NULL DEFAULT 'auto' CHECK (duty IN ('auto', 'divides', 'works'));
ALTER TABLE projects ADD COLUMN agents_at_once BIGINT NOT NULL DEFAULT 5 CHECK (agents_at_once >= 1 AND agents_at_once <= 50);
