-- Allow blocker_wait as a lead_stuck_events.cause value.
ALTER TABLE lead_stuck_events DROP CONSTRAINT IF EXISTS lead_stuck_events_cause_check;
ALTER TABLE lead_stuck_events ADD CONSTRAINT lead_stuck_events_cause_check
  CHECK (cause IN ('review_limit', 'ci_limit', 'job_failed', 'blocker_wait'));
