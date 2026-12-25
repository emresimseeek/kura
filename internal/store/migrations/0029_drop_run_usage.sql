-- Drop the legacy run_usage table filled by kura usage hooks.
-- Tokens are now read solely from agent_job_usage for runner jobs.

DELETE FROM run_usage;
DROP INDEX IF EXISTS run_usage_session;
DROP TABLE IF EXISTS run_usage;
