-- Team collaboration: node purpose/duty and project concurrency limit (KUR-168).
ALTER TABLE team_nodes ADD COLUMN purpose TEXT NOT NULL DEFAULT '';
ALTER TABLE team_nodes ADD COLUMN duty TEXT NOT NULL DEFAULT 'auto' CHECK (duty IN ('auto', 'divides', 'works'));
ALTER TABLE projects ADD COLUMN agents_at_once BIGINT NOT NULL DEFAULT 5 CHECK (agents_at_once >= 1 AND agents_at_once <= 50);

-- Answers from above: question routing and project setting (KUR-158).
-- Existing projects keep 'people'; new projects default to 'above' in service.createProject.
ALTER TABLE questions ADD COLUMN for_person BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE questions ADD COLUMN passed_on_by TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN agents_answer TEXT NOT NULL DEFAULT 'people' CHECK (agents_answer IN ('people', 'above'));

-- Agent-to-agent messages (KUR-159).
ALTER TABLE projects ADD COLUMN agents_side BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE comments ADD COLUMN agent_message BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE comments ADD COLUMN to_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE comments ADD COLUMN message_waits BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX comments_agent_msg ON comments (issue_id, created_at) WHERE agent_message;
ALTER TABLE agent_job_inputs ADD COLUMN outside BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_job_inputs ADD COLUMN meta TEXT NOT NULL DEFAULT '{}';

-- Plan approvals from above (KUR-162).
ALTER TABLE projects ADD COLUMN agents_plans TEXT NOT NULL DEFAULT 'people' CHECK (agents_plans IN ('people', 'above'));
ALTER TABLE issues ADD COLUMN plan_person BOOLEAN NOT NULL DEFAULT FALSE;

-- External agents of the same owner allowed to direct an agent (KUR-167).
ALTER TABLE agent_setups ADD COLUMN works_for_agents TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agent_jobs ADD COLUMN started_by TEXT REFERENCES users (id) ON DELETE SET NULL;
