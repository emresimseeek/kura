-- Remember which hook session claimed an issue so directed wakes prefer it
-- without overwriting the row on later comments or modifying issues.
CREATE TABLE wake_issue_holders (
  issue_id TEXT PRIMARY KEY REFERENCES issues (id) ON DELETE CASCADE,
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  connection_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  session_id TEXT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX wake_issue_holders_conn ON wake_issue_holders (connection_id);
