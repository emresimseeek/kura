-- Each person gets an own team tree per project (KUR-183).

ALTER TABLE team_nodes ADD COLUMN team_of TEXT REFERENCES users (id) ON DELETE CASCADE;

UPDATE team_nodes AS n
SET team_of = COALESCE(u.owner_id, m.owner_id)
FROM users u
LEFT JOIN users m ON m.id = u.program_of
WHERE u.id = n.agent_id;

ALTER TABLE team_nodes ALTER COLUMN team_of SET NOT NULL;

DROP INDEX team_nodes_one_root;
DROP INDEX team_nodes_project;

UPDATE team_nodes
SET parent_id = NULL
WHERE parent_id IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM team_nodes p
    WHERE p.id = team_nodes.parent_id AND p.team_of <> team_nodes.team_of
  );

UPDATE team_nodes
SET parent_id = (
  SELECT r.id FROM team_nodes r
  WHERE r.project_id = team_nodes.project_id
    AND r.team_of = team_nodes.team_of
    AND r.parent_id IS NULL
  ORDER BY r.position, r.id
  LIMIT 1
)
WHERE parent_id IS NULL
  AND id <> (
    SELECT r.id FROM team_nodes r
    WHERE r.project_id = team_nodes.project_id
      AND r.team_of = team_nodes.team_of
      AND r.parent_id IS NULL
    ORDER BY r.position, r.id
    LIMIT 1
  );

CREATE UNIQUE INDEX team_nodes_one_root ON team_nodes (project_id, team_of) WHERE parent_id IS NULL;
CREATE INDEX team_nodes_project ON team_nodes (project_id, team_of, parent_id, position, id);
