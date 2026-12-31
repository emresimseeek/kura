-- Track when agent_job_inputs rows were sent to a runner and persist owed
-- undelivered agent_message notices so disconnects, crashes, or transient errors
-- never drop a notice and sweeps deliver each exactly once.

ALTER TABLE agent_job_inputs ADD COLUMN sent_at BIGINT;
CREATE INDEX agent_job_inputs_sent_unread ON agent_job_inputs (job_id) WHERE delivered_at IS NULL AND sent_at IS NOT NULL AND kind = 'agent_message';

CREATE TABLE undelivered_agent_message_notices (
  input_id TEXT PRIMARY KEY REFERENCES agent_job_inputs (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  old_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  new_agent_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  sender_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  from_issue_id TEXT NOT NULL DEFAULT '',
  from_issue TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL,
  created_at BIGINT NOT NULL,
  delivered_at BIGINT
);
CREATE INDEX undelivered_agent_message_notices_pending ON undelivered_agent_message_notices (created_at, input_id) WHERE delivered_at IS NULL;
