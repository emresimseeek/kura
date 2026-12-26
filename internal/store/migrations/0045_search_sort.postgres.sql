-- Add sort_at for bounded newest-first search walks across large workspaces.
-- Constant default avoids rewriting existing rows during ADD COLUMN; backfill
-- runs once before creating indexes, then the live default lets 2.3.0 keep
-- inserting rows during a rolling upgrade.
ALTER TABLE search_documents ADD COLUMN sort_at BIGINT NOT NULL DEFAULT 0;

UPDATE search_documents d
SET sort_at = CASE d.kind
  WHEN 'issue' THEN COALESCE((SELECT i.updated_at FROM issues i WHERE i.id = d.id), 0)
  WHEN 'page' THEN COALESCE((SELECT pg.updated_at FROM pages pg WHERE pg.id = d.id), 0)
  WHEN 'comment' THEN COALESCE((SELECT COALESCE(cm.edited_at, cm.created_at) FROM comments cm WHERE cm.id = d.id), 0)
  ELSE 0
END;

ALTER TABLE search_documents ALTER COLUMN sort_at SET DEFAULT (floor(extract(epoch from clock_timestamp()) * 1000))::bigint;

-- Both indexes are required: workspace_id serves wide searches and project_id
-- serves single-project or small-scope searches without full table scans.
CREATE INDEX search_documents_workspace_sort ON search_documents (workspace_id, sort_at DESC);
CREATE INDEX search_documents_project_sort ON search_documents (project_id, sort_at DESC);
