-- Per-agent fallback choice at provider limits (and optionally sign-out),
-- actual job model/effort/fallback metadata, carried token counts across
-- mid-job switches, proposal fallback fields, and per-model runner limits.

ALTER TABLE agent_setups ADD COLUMN fallback_program TEXT NOT NULL DEFAULT '' CHECK (fallback_program IN ('', 'claude code', 'codex', 'antigravity', 'opencode'));
ALTER TABLE agent_setups ADD COLUMN fallback_model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_setups ADD COLUMN fallback_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_setups ADD COLUMN fallback_signed_out BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE agent_jobs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN fallback_reason TEXT NOT NULL DEFAULT '' CHECK (fallback_reason IN ('', 'limit', 'signed_out'));
ALTER TABLE agent_jobs ADD COLUMN fallback_from TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN fallback_context TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_jobs ADD COLUMN prior_tokens BIGINT NOT NULL DEFAULT 0 CHECK (prior_tokens >= 0);

ALTER TABLE agent_proposals ADD COLUMN fallback_program TEXT NOT NULL DEFAULT '' CHECK (fallback_program IN ('', 'claude code', 'codex', 'antigravity', 'opencode'));
ALTER TABLE agent_proposals ADD COLUMN fallback_model TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_proposals ADD COLUMN fallback_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_proposals ADD COLUMN fallback_signed_out BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE runner_model_limits (
  runner_id TEXT NOT NULL REFERENCES runners (id) ON DELETE CASCADE,
  program TEXT NOT NULL CHECK (program IN ('claude code', 'codex', 'antigravity', 'opencode')),
  model TEXT NOT NULL,
  limit_until BIGINT,
  limit_hits BIGINT NOT NULL DEFAULT 0 CHECK (limit_hits >= 0),
  limit_detail TEXT NOT NULL DEFAULT '',
  updated_at BIGINT NOT NULL,
  PRIMARY KEY (runner_id, program, model)
);
