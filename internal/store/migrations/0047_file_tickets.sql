-- One-use upload and download links, shared across servers during a change-over.
-- Add-only so Kura 2.3.0 keeps running against this schema.

CREATE TABLE file_tickets (
  token_hash TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('upload', 'download')),
  key_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  expires_at BIGINT NOT NULL,
  claimed_at BIGINT,
  actor_workspace_id TEXT NOT NULL DEFAULT '',
  actor_program TEXT NOT NULL DEFAULT '',
  signer_user_id TEXT NOT NULL DEFAULT '',
  signer_name TEXT NOT NULL DEFAULT '',
  file_id TEXT NOT NULL DEFAULT '',
  workspace_id TEXT NOT NULL DEFAULT '',
  project_id TEXT NOT NULL DEFAULT '',
  issue_id TEXT NOT NULL DEFAULT '',
  page_id TEXT NOT NULL DEFAULT '',
  template_id TEXT NOT NULL DEFAULT '',
  standard_id TEXT NOT NULL DEFAULT '',
  file_name TEXT NOT NULL DEFAULT '',
  file_size BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX file_tickets_key_kind_expires ON file_tickets (key_id, kind, expires_at);
CREATE INDEX file_tickets_expires ON file_tickets (expires_at);
