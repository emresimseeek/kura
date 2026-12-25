-- Record whether a runner runs inside a container or on a person's own computer,
-- and track pending agent-move handovers so an online runner can push and hand over.

ALTER TABLE runners ADD COLUMN in_container BOOLEAN;
ALTER TABLE agent_jobs ADD COLUMN move_to_runner_id TEXT REFERENCES runners (id) ON DELETE SET NULL;
ALTER TABLE agent_jobs ADD COLUMN move_to_program TEXT NOT NULL DEFAULT '';
