-- What API keys do, for the people they belong to.

ALTER TABLE api_keys ADD COLUMN last_used_ip TEXT NOT NULL DEFAULT '';
ALTER TABLE api_keys ADD COLUMN last_used_via TEXT CHECK (last_used_via IN ('api', 'mcp'));
ALTER TABLE api_keys ADD COLUMN last_used_client TEXT NOT NULL DEFAULT '';
ALTER TABLE api_keys ADD COLUMN last_action TEXT NOT NULL DEFAULT '';

-- No foreign key: history stays as it was when the key is gone.
ALTER TABLE events ADD COLUMN api_key_id TEXT;

-- What a call was about has no foreign keys either. A call can delete it, and
-- deleting something must not have to look through all the calls.
CREATE TABLE api_key_calls (
  id TEXT PRIMARY KEY,
  api_key_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  workspace_id TEXT,
  project_id TEXT,
  issue_id TEXT,
  page_id TEXT,
  via TEXT NOT NULL CHECK (via IN ('api', 'mcp')),
  -- The name of a tool, or the method and the pattern of a path.
  action TEXT NOT NULL,
  writes BOOLEAN NOT NULL DEFAULT FALSE,
  -- ok, or the code of the error.
  status TEXT NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  client TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);
CREATE INDEX api_key_calls_key ON api_key_calls (api_key_id, id);
