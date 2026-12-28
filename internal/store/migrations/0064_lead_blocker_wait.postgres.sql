-- Allow blocker_wait as a lead_stuck_events.cause value.
ALTER TABLE lead_stuck_events DROP CONSTRAINT IF EXISTS lead_stuck_events_cause_check;
ALTER TABLE lead_stuck_events ADD CONSTRAINT lead_stuck_events_cause_check
  CHECK (cause IN ('review_limit', 'ci_limit', 'job_failed', 'blocker_wait'));

-- Add-only on agent_jobs (never read with SELECT *) so previous releases keep running on this schema.
ALTER TABLE agent_jobs ADD COLUMN ignores_blockers BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE agent_jobs ADD COLUMN first_started_at BIGINT;
