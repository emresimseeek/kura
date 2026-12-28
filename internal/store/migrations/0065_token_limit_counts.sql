-- Exclude pre-fix Claude Code and Codex jobs from daily and monthly token limit sums
-- so agents and projects stopped by inflated resumed-session counts can continue after
-- upgrading, while keeping recorded agent_jobs and agent_job_usage rows unchanged.
-- Add-only column (DEFAULT TRUE) keeps previous releases working during changeover.
ALTER TABLE agent_jobs ADD COLUMN counts_in_limits BOOLEAN NOT NULL DEFAULT TRUE;
UPDATE agent_jobs SET counts_in_limits = FALSE
WHERE program IN ('claude code', 'codex') AND tokens_used > 0;
UPDATE agent_jobs SET detail = '', wait_cause = '', not_before = NULL
WHERE state = 'queued' AND handed_at IS NULL AND wait_cause IN ('day_limit', 'month_limit');
