-- Each person gets an own team tree per project (KUR-183).
-- Rebuild team_nodes so team_of is NOT NULL with ON DELETE CASCADE while preserving
-- existing rows and agent_proposals.node_id references.

CREATE TEMP TABLE tmp_team_nodes AS
SELECT
  n.id,
  n.project_id,
  n.role,
  n.agent_id,
  n.parent_id,
  n.position,
  n.program,
  n.model,
  n.effort,
  n.instructions,
  n.added_by,
  n.created_at,
  n.updated_at,
  n.purpose,
  n.duty,
  COALESCE(u.owner_id, m.owner_id) AS team_of
FROM team_nodes n
JOIN users u ON u.id = n.agent_id
LEFT JOIN users m ON m.id = u.program_of;

UPDATE tmp_team_nodes
SET parent_id = NULL
WHERE parent_id IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM tmp_team_nodes p
    WHERE p.id = tmp_team_nodes.parent_id AND p.team_of <> tmp_team_nodes.team_of
  );

UPDATE tmp_team_nodes
SET parent_id = (
  SELECT r.id FROM tmp_team_nodes r
  WHERE r.project_id = tmp_team_nodes.project_id
    AND r.team_of = tmp_team_nodes.team_of
    AND r.parent_id IS NULL
  ORDER BY r.position, r.id
  LIMIT 1
)
WHERE parent_id IS NULL
  AND id <> (
    SELECT r.id FROM tmp_team_nodes r
    WHERE r.project_id = tmp_team_nodes.project_id
      AND r.team_of = tmp_team_nodes.team_of
      AND r.parent_id IS NULL
    ORDER BY r.position, r.id
    LIMIT 1
  );

CREATE TEMP TABLE tmp_proposal_nodes AS
SELECT id, node_id FROM agent_proposals WHERE node_id IS NOT NULL;

DROP INDEX team_nodes_one_root;
UPDATE agent_proposals SET node_id = NULL WHERE node_id IS NOT NULL;
UPDATE team_nodes SET parent_id = NULL WHERE parent_id IS NOT NULL;

DROP TABLE team_nodes;

CREATE TABLE team_nodes (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  role TEXT NOT NULL,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  parent_id TEXT REFERENCES team_nodes (id) ON DELETE SET NULL,
  position BIGINT NOT NULL DEFAULT 0,
  program TEXT CHECK (program IS NULL OR program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  model TEXT,
  effort TEXT,
  instructions TEXT,
  added_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  purpose TEXT NOT NULL DEFAULT '',
  duty TEXT NOT NULL DEFAULT 'auto' CHECK (duty IN ('auto', 'divides', 'works')),
  team_of TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  UNIQUE (project_id, agent_id)
);

INSERT INTO team_nodes (id, project_id, role, agent_id, parent_id, position, program, model, effort, instructions, added_by, created_at, updated_at, purpose, duty, team_of)
SELECT id, project_id, role, agent_id, NULL, position, program, model, effort, instructions, added_by, created_at, updated_at, purpose, duty, team_of
FROM tmp_team_nodes;

UPDATE team_nodes
SET parent_id = (SELECT t.parent_id FROM tmp_team_nodes t WHERE t.id = team_nodes.id)
WHERE EXISTS (SELECT 1 FROM tmp_team_nodes t WHERE t.id = team_nodes.id AND t.parent_id IS NOT NULL);

UPDATE agent_proposals
SET node_id = (SELECT p.node_id FROM tmp_proposal_nodes p WHERE p.id = agent_proposals.id)
WHERE EXISTS (SELECT 1 FROM tmp_proposal_nodes p WHERE p.id = agent_proposals.id);

DROP TABLE tmp_proposal_nodes;
DROP TABLE tmp_team_nodes;

CREATE UNIQUE INDEX team_nodes_one_root ON team_nodes (project_id, team_of) WHERE parent_id IS NULL;
CREATE INDEX team_nodes_project ON team_nodes (project_id, team_of, parent_id, position, id);
CREATE INDEX team_nodes_agent ON team_nodes (agent_id);
