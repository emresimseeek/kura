-- Tracks leader notifications and Needs you escalation for no-next-event finds.
-- Add-only so the previous release keeps running during changeover.

ALTER TABLE lead_no_next_events ADD COLUMN step_agent_id TEXT;
ALTER TABLE lead_no_next_events ADD COLUMN step_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE lead_no_next_events ADD COLUMN seen_rounds BIGINT NOT NULL DEFAULT 1;
ALTER TABLE lead_no_next_events ADD COLUMN leader_agent_id TEXT;
ALTER TABLE lead_no_next_events ADD COLUMN woken_at BIGINT;
ALTER TABLE lead_no_next_events ADD COLUMN job_id TEXT;
ALTER TABLE lead_no_next_events ADD COLUMN escalated_at BIGINT;

CREATE INDEX lead_no_next_events_notify ON lead_no_next_events (resolved_at, escalated_at, woken_at, found_at, id) WHERE resolved_at IS NULL;
CREATE INDEX lead_no_next_events_escalated ON lead_no_next_events (project_id, issue_id) WHERE escalated_at IS NOT NULL AND resolved_at IS NULL;
CREATE INDEX lead_no_next_events_issue_woken ON lead_no_next_events (issue_id, woken_at) WHERE woken_at IS NOT NULL;
