-- Optional cheaper model and effort per agent for conflict and CI jobs,
-- job choice reason metadata, and proposal fields carried on accept.

ALTER TABLE agent_setups ADD COLUMN repair_model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_setups ADD COLUMN repair_effort TEXT NOT NULL DEFAULT '';

ALTER TABLE agent_jobs ADD COLUMN choice_reason TEXT NOT NULL DEFAULT '' CHECK (choice_reason IN ('', 'repair', 'repair_after_fail'));
ALTER TABLE agent_jobs ADD COLUMN repair_cause TEXT NOT NULL DEFAULT '' CHECK (repair_cause IN ('', 'conflict', 'ci'));
ALTER TABLE agent_jobs ADD COLUMN repair_head_sha TEXT NOT NULL DEFAULT '';

ALTER TABLE agent_proposals ADD COLUMN repair_model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_proposals ADD COLUMN repair_effort TEXT NOT NULL DEFAULT '';
