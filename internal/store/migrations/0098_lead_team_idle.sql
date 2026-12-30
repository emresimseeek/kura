-- Team idle watch: tracks continuous idle time per working team agent and alerts/holds per team.
-- Add-only so the previous release keeps running during changeover.

CREATE TABLE lead_team_idle_agents (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  team_of TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  idle_since BIGINT NOT NULL,
  PRIMARY KEY (project_id, team_of, agent_id)
);

CREATE TABLE lead_team_idle_state (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  team_of TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  leader_agent_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  episode_at BIGINT,
  woken_at BIGINT,
  last_woken_at BIGINT,
  last_blocker_id TEXT,
  last_blocker_key TEXT NOT NULL DEFAULT '',
  top_blocker_id TEXT,
  top_blocker_key TEXT NOT NULL DEFAULT '',
  job_id TEXT REFERENCES agent_jobs (id) ON DELETE SET NULL,
  input_id TEXT,
  escalated_at BIGINT,
  summary TEXT NOT NULL DEFAULT '',
  hold_reason TEXT NOT NULL DEFAULT '',
  hold_until BIGINT,
  hold_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  hold_at BIGINT,
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (project_id, team_of)
);
CREATE INDEX lead_team_idle_state_escalated ON lead_team_idle_state (escalated_at) WHERE escalated_at IS NOT NULL;
