-- Repository addresses (any host or owner/name) that identify a project for wake hooks without a GitHub connection.
CREATE TABLE project_repo_addresses (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  address TEXT NOT NULL,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (project_id, address)
);
CREATE INDEX project_repo_addresses_project ON project_repo_addresses (project_id, id);
