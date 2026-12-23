-- Agents can know which program they run, so lists and avatars can show its mark.
ALTER TABLE users ADD COLUMN program TEXT CHECK (program IS NULL OR kind = 'agent');

-- Names below an agent come from agent_programs.
UPDATE users
SET program = (
  SELECT ap.program FROM agent_programs ap
  WHERE ap.user_id = users.id
  ORDER BY ap.created_at, ap.program
  LIMIT 1
)
WHERE kind = 'agent' AND program_of IS NOT NULL;

-- An agent itself takes the program that matches its name without regard to case.
UPDATE users
SET program = LOWER(TRIM(name))
WHERE kind = 'agent' AND program_of IS NULL
  AND LOWER(TRIM(name)) IN (
    'antigravity', 'claude code', 'cline', 'codex', 'cursor',
    'gemini cli', 'opencode', 'roo code', 'vs code', 'zed'
  );

-- Otherwise, an agent with a single program in agent_programs takes that one.
UPDATE users
SET program = (
  SELECT ap.program FROM agent_programs ap
  WHERE ap.user_id = users.id
)
WHERE kind = 'agent' AND program_of IS NULL AND program IS NULL
  AND (SELECT COUNT(*) FROM agent_programs ap WHERE ap.user_id = users.id) = 1;

-- Scripts and programs that Kura does not know have no mark.
UPDATE users
SET program = NULL
WHERE program NOT IN (
  'antigravity', 'claude code', 'cline', 'codex', 'cursor',
  'gemini cli', 'opencode', 'roo code', 'vs code', 'zed'
);
