-- Track automatic deletion of Kura-created branches at GitHub once their work ends.
-- Add-only on agent_jobs (never read with SELECT *) so Kura 2.4.0 keeps running on this schema.

ALTER TABLE agent_jobs ADD COLUMN branch_deleted_at BIGINT;
ALTER TABLE agent_jobs ADD COLUMN branch_delete_tries BIGINT NOT NULL DEFAULT 0;
ALTER TABLE agent_jobs ADD COLUMN branch_delete_next_at BIGINT;
