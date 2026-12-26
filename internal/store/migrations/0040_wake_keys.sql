-- Narrow wake keys bound to a single connection, and session state for waking one idle session.

CREATE TABLE wake_keys (
  id TEXT PRIMARY KEY,
  connection_id TEXT NOT NULL UNIQUE REFERENCES api_keys (id) ON DELETE CASCADE,
  prefix TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  last_used_at BIGINT,
  created_at BIGINT NOT NULL
);

CREATE TABLE wake_sessions (
  connection_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  session_id TEXT NOT NULL,
  repo TEXT NOT NULL DEFAULT '',
  last_active_at BIGINT NOT NULL,
  PRIMARY KEY (connection_id, session_id)
);
CREATE INDEX wake_sessions_active ON wake_sessions (last_active_at DESC);
