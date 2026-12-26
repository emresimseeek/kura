-- Rebuild search_documents with an explicit INTEGER PRIMARY KEY (seq) so
-- VACUUM cannot renumber FTS5 rowids, add sort_at for cross-dialect parity
-- and ordering, fill rows in last-text-change order, and narrow the update
-- trigger to title and body so metadata updates never rewrite search_fts.
CREATE TEMP TABLE tmp_search_documents AS
SELECT
  d.kind,
  d.id,
  d.workspace_id,
  d.project_id,
  d.issue_id,
  d.page_id,
  d.title,
  d.body,
  COALESCE(i.updated_at, pg.updated_at, cm.edited_at, cm.created_at, 0) AS sort_at
FROM search_documents d
LEFT JOIN issues i ON d.kind = 'issue' AND i.id = d.id
LEFT JOIN pages pg ON d.kind = 'page' AND pg.id = d.id
LEFT JOIN comments cm ON d.kind = 'comment' AND cm.id = d.id;

DROP TRIGGER search_documents_insert;
DROP TRIGGER search_documents_delete;
DROP TRIGGER search_documents_update;
DROP TABLE search_fts;
DROP TABLE search_documents;

CREATE TABLE search_documents (
  seq INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('issue', 'page', 'comment')),
  id TEXT NOT NULL,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  sort_at BIGINT NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
  UNIQUE (kind, id)
);

INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at)
SELECT kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at
FROM tmp_search_documents
ORDER BY sort_at ASC, kind ASC, id ASC;

DROP TABLE tmp_search_documents;

CREATE INDEX search_documents_issue ON search_documents (issue_id);
CREATE INDEX search_documents_page ON search_documents (page_id);

CREATE VIRTUAL TABLE search_fts USING fts5 (
  title, body, content = 'search_documents', content_rowid = 'seq', tokenize = 'unicode61'
);

INSERT INTO search_fts (search_fts) VALUES ('rebuild');

CREATE TRIGGER search_documents_insert AFTER INSERT ON search_documents BEGIN
  INSERT INTO search_fts (rowid, title, body) VALUES (new.seq, new.title, new.body);
END;

CREATE TRIGGER search_documents_delete AFTER DELETE ON search_documents BEGIN
  INSERT INTO search_fts (search_fts, rowid, title, body) VALUES ('delete', old.seq, old.title, old.body);
END;

CREATE TRIGGER search_documents_update AFTER UPDATE OF title, body ON search_documents BEGIN
  INSERT INTO search_fts (search_fts, rowid, title, body) VALUES ('delete', old.seq, old.title, old.body);
  INSERT INTO search_fts (rowid, title, body) VALUES (new.seq, new.title, new.body);
END;
