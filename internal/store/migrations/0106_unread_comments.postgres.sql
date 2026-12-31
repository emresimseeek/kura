-- A comment that no agent read is told to its author once the issue is finished. A comment
-- that waited for a job of its own has no input row, so the job says that it was looked at.
-- Add-only so the previous release keeps running during a changeover.

ALTER TABLE agent_jobs ADD COLUMN comment_settled_at BIGINT;

-- What lay unread before comments were followed is history and is told to nobody. Jobs that
-- were handed out may have run before their start was recorded.
UPDATE agent_jobs SET comment_settled_at = CAST(EXTRACT(EPOCH FROM now()) * 1000 AS BIGINT)
WHERE reason IN ('comment', 'mentioned') AND state IN ('canceled', 'done', 'failed', 'stopped') AND first_started_at IS NULL
  AND (attempt > 0 OR issue_id IN (SELECT id FROM issues WHERE resolved_at IS NOT NULL));
UPDATE agent_job_inputs SET delivered_at = CAST(EXTRACT(EPOCH FROM now()) * 1000 AS BIGINT)
WHERE delivered_at IS NULL AND kind IN ('comment', 'mentioned') AND job_id IN (
  SELECT j.id FROM agent_jobs j JOIN issues i ON i.id = j.issue_id
  WHERE j.state IN ('canceled', 'done', 'failed', 'stopped') AND i.resolved_at IS NOT NULL);

-- The sweep of finished issues starts from these two, which hold what nobody looked at yet.
-- The second one leaves out the state, or SQLite takes the index of all jobs by state.
CREATE INDEX agent_job_inputs_unread_comments ON agent_job_inputs (job_id)
  WHERE delivered_at IS NULL AND kind IN ('comment', 'mentioned');
CREATE INDEX agent_jobs_unread_comments ON agent_jobs (id)
  WHERE comment_settled_at IS NULL AND first_started_at IS NULL AND started_by IS NOT NULL
    AND reason IN ('comment', 'mentioned');
