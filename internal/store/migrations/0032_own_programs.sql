-- New runner agents let the owner's connected programs give work to, message
-- and stop them by default. Existing setups stay FALSE.

ALTER TABLE agent_setups ADD COLUMN own_programs BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE agent_setups SET own_programs = FALSE;
