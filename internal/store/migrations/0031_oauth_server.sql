-- Browser OAuth sign-in for MCP programs.

ALTER TABLE api_keys ADD COLUMN kind TEXT NOT NULL DEFAULT 'key' CHECK (kind IN ('key', 'browser'));

CREATE TABLE oauth_codes (
  code_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  -- NULL means all workspaces where the person may write and create agents.
  workspace_id TEXT,
  scopes TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_name TEXT NOT NULL,
  client_program TEXT,
  redirect_uri TEXT NOT NULL,
  code_challenge TEXT NOT NULL,
  computer TEXT NOT NULL,
  expires_at BIGINT NOT NULL,
  used_at BIGINT,
  api_key_id TEXT REFERENCES api_keys (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX oauth_codes_expires ON oauth_codes (expires_at);
CREATE INDEX oauth_codes_key ON oauth_codes (api_key_id) WHERE api_key_id IS NOT NULL;

CREATE TABLE oauth_tokens (
  token_hash TEXT PRIMARY KEY,
  api_key_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
  client_id TEXT NOT NULL,
  expires_at BIGINT NOT NULL,
  replaced_at BIGINT,
  -- The token that followed this one, sealed. Within the grace it is given out again.
  successor TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);
CREATE INDEX oauth_tokens_key ON oauth_tokens (api_key_id);
CREATE INDEX oauth_tokens_expires ON oauth_tokens (expires_at);
