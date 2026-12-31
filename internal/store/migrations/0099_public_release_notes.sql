-- Per-project switch for public release notes (off by default, also after an update).
-- Add-only so the previous release keeps running during a changeover.

CREATE TABLE project_public_release_notes (
  project_id TEXT PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at BIGINT NOT NULL
);
