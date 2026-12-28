-- Short links for sharing Kura pages with a 7-character code.
-- Add-only in a new table so previous releases keep running during changeover.

CREATE TABLE short_links (
  code TEXT PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);
