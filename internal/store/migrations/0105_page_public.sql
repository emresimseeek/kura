-- The public switch of single pages. A row means that visitors can read the page,
-- and with with_children also the pages below it. Nothing has one after an update.
-- Add-only so the previous release keeps running during a changeover.

CREATE TABLE page_public (
  page_id TEXT PRIMARY KEY REFERENCES pages (id) ON DELETE CASCADE,
  with_children BOOLEAN NOT NULL DEFAULT FALSE,
  updated_at BIGINT NOT NULL
);
