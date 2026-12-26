-- Track once-per-episode limit notices sent to agent owners so repeated queued jobs do not spam the inbox.
-- Add-only so Kura 2.4.0 keeps running against this schema during changeover.
CREATE TABLE agent_limit_notices (
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('day_limit', 'month_limit', 'limit')),
  scope_id TEXT NOT NULL,
  notified_for BIGINT,
  notified_at BIGINT NOT NULL,
  PRIMARY KEY (owner_id, kind, scope_id)
);
