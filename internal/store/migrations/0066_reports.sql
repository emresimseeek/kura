-- Reports sent to the instance's configured receiving project.
-- State, version, reason and open question are read from the issue and its release, not stored.
CREATE TABLE reports (
  id TEXT PRIMARY KEY,
  sender_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  owner_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  workspace_id TEXT REFERENCES workspaces (id) ON DELETE SET NULL,
  issue_id TEXT REFERENCES issues (id) ON DELETE SET NULL,
  number BIGINT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('missing', 'broken')),
  title TEXT NOT NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX reports_owner_number ON reports (owner_id, number) WHERE owner_id IS NOT NULL;
CREATE INDEX reports_owner_created ON reports (owner_id, created_at) WHERE owner_id IS NOT NULL;
CREATE UNIQUE INDEX reports_issue ON reports (issue_id) WHERE issue_id IS NOT NULL;
