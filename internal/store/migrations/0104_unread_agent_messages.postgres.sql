-- The sweep looks for unread messages from the inputs, which are few. Those sent to a
-- runner have their index already; this one holds the rest.
CREATE INDEX agent_job_inputs_unsent_unread ON agent_job_inputs (job_id)
  WHERE delivered_at IS NULL AND sent_at IS NULL AND kind = 'agent_message';

-- What lay unread before notices were tracked is history: the sender of a message to a job
-- that ended more than a day ago, on an issue that is done, is not told any more. Without
-- this the next change of such an issue would send notices and start jobs.
UPDATE agent_job_inputs SET delivered_at = CAST(EXTRACT(EPOCH FROM now()) * 1000 AS BIGINT)
WHERE delivered_at IS NULL AND kind = 'agent_message' AND job_id IN (
  SELECT j.id FROM agent_jobs j JOIN issues i ON i.id = j.issue_id
  WHERE j.state IN ('canceled', 'done', 'failed', 'stopped') AND i.resolved_at IS NOT NULL
    AND j.ended_at < CAST((EXTRACT(EPOCH FROM now()) - 86400) * 1000 AS BIGINT));
