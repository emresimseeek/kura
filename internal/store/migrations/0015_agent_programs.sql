-- One key can be used by several programs. Each of them works under a name of its own,
-- which is an account below the agent that the key belongs to.

-- That agent, for the account of a program. No foreign key: a backup is loaded with one
-- reference of a table to itself, and that is owner_id. The code takes the names along
-- when the agent goes.
ALTER TABLE users ADD COLUMN program_of TEXT CHECK (program_of IS NULL OR (kind = 'agent' AND program_of <> id));
CREATE INDEX users_program_of ON users (program_of) WHERE program_of IS NOT NULL;

-- Which account a program works with. The first program of an agent works with the agent
-- itself, and so does one whose name was removed. Merged ones share an account.
CREATE TABLE agent_programs (
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  -- What it calls itself, cleaned and in lower case, without its version.
  program TEXT NOT NULL,
  -- What people see for it.
  label TEXT NOT NULL DEFAULT '',
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  -- Somebody was asked to name the agent after this program, and said no.
  name_declined BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (agent_id, program)
);
CREATE INDEX agent_programs_user ON agent_programs (user_id);

-- Off: every program that uses the key is the agent itself.
ALTER TABLE api_keys ADD COLUMN own_names BOOLEAN NOT NULL DEFAULT TRUE;

-- What the program of an agent counted for a run, as the sums so far. One line for each
-- session, model and whether a helper of the agent used it.
CREATE TABLE run_usage (
  run_id TEXT NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
  -- A hash. The program and its session are not known here.
  session TEXT NOT NULL,
  model TEXT NOT NULL,
  helper BOOLEAN NOT NULL,
  -- In tokens. What was read from the cache or written to it is not part of input.
  input BIGINT NOT NULL DEFAULT 0 CHECK (input >= 0),
  cache_write BIGINT NOT NULL DEFAULT 0 CHECK (cache_write >= 0),
  cache_read BIGINT NOT NULL DEFAULT 0 CHECK (cache_read >= 0),
  output BIGINT NOT NULL DEFAULT 0 CHECK (output >= 0),
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (run_id, session, model, helper)
);
CREATE INDEX run_usage_session ON run_usage (session);
