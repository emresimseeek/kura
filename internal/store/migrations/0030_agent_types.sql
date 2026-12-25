-- An agent either works on a runner or is a program that connects with a key.
-- An agent with a setup or a place in a team is a runner agent; names below an
-- agent are of its type.

ALTER TABLE users ADD COLUMN agent_type TEXT CHECK (agent_type IN ('runner', 'program'));

UPDATE users
SET agent_type = CASE
  WHEN EXISTS (SELECT 1 FROM agent_setups s WHERE s.agent_id = COALESCE(users.program_of, users.id))
    OR EXISTS (SELECT 1 FROM team_nodes n WHERE n.agent_id = COALESCE(users.program_of, users.id))
  THEN 'runner' ELSE 'program' END
WHERE kind = 'agent';
