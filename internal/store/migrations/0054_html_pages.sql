-- Store HTML page markers in a separate table so the previous release (whose
-- `SELECT * FROM pages` fails on unknown columns) keeps running unchanged
-- during changeover and shows HTML pages as text.
CREATE TABLE html_pages (
  page_id TEXT PRIMARY KEY REFERENCES pages (id) ON DELETE CASCADE
);
