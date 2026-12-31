-- Per-space switch for public wiki (off by default, also after an update).
-- Add-only so the previous release keeps running during a changeover.

CREATE TABLE space_public_wiki (
  space_id TEXT PRIMARY KEY REFERENCES spaces (id) ON DELETE CASCADE,
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at BIGINT NOT NULL
);
