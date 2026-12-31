-- Generic external import tables shared by Jira, Confluence, and other sources.
-- Add-only so the previous release keeps running during a changeover.

CREATE TABLE import_connections (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  -- Source kind (for example jira_cloud, jira_server, confluence_cloud, confluence_server).
  kind TEXT NOT NULL CHECK (kind <> ''),
  address TEXT NOT NULL,
  account TEXT NOT NULL DEFAULT '',
  -- Encrypted with Service.seal("import:"+id, token). Null once deleted or expired.
  token TEXT,
  -- Set when the token is at rest (unused, stopped, failed, or dry-run only).
  token_expires_at BIGINT,
  -- Monotonic counter incremented on each token set so old finished imports never delete a newer token.
  token_version BIGINT NOT NULL DEFAULT 0,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX import_connections_workspace ON import_connections (workspace_id, id);
CREATE INDEX import_connections_token_exp ON import_connections (token_expires_at) WHERE token IS NOT NULL AND token_expires_at IS NOT NULL;

CREATE TABLE imports (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  -- Null once the connection is deleted; the report and history stay.
  connection_id TEXT REFERENCES import_connections (id) ON DELETE SET NULL,
  -- Null before the target project exists (such as during a dry run) or after it is deleted.
  project_id TEXT REFERENCES projects (id) ON DELETE SET NULL,
  source TEXT NOT NULL CHECK (source <> ''),
  -- Normalized site identity (scheme, lower host, non-default port, path) so sites of the same kind stay separate.
  source_site TEXT NOT NULL CHECK (source_site <> ''),
  source_key TEXT NOT NULL,
  source_name TEXT NOT NULL DEFAULT '',
  target_key TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'import' CHECK (mode IN ('dry_run', 'import')),
  state TEXT NOT NULL CHECK (state IN ('running', 'waiting', 'stopped', 'failed', 'done')),
  -- JSON: mapping chosen for this run (or proposed mapping / dry-run result).
  mapping TEXT NOT NULL DEFAULT '{}',
  -- JSON: source-specific resume cursor and phase.
  place TEXT NOT NULL DEFAULT '{}',
  -- JSON: progress counts by kind, such as {"issues":{"done":3,"total":10}}.
  counts TEXT NOT NULL DEFAULT '{}',
  -- JSON: total count of notes per reason, including those beyond the 1,000 stored rows.
  note_counts TEXT NOT NULL DEFAULT '{}',
  -- Earliest time a waiting import may run again (Unix ms).
  wait_until BIGINT,
  -- Lease held by a running turn (Unix ms).
  locked_until BIGINT,
  -- Unique token for the active turn so a late writer never overwrites a newer state.
  turn_id TEXT,
  -- Last time the import started, resumed, or made progress (Unix ms).
  progress_at BIGINT NOT NULL,
  -- Short structured stop or failure reason code (never remote text or tokens).
  stop_reason TEXT NOT NULL DEFAULT '',
  -- Whether imported content is marked as outside content by default.
  outside BOOLEAN NOT NULL DEFAULT TRUE,
  -- Who started (or last resumed) the import; rights are checked again on every turn.
  started_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- API key used when started by key (no FK so deleting the key stops the import).
  started_key_id TEXT,
  started_via TEXT NOT NULL DEFAULT 'web' CHECK (started_via IN ('web', 'api', 'mcp')),
  -- Connection token_version used by the turn that finished this import.
  token_version BIGINT,
  finished_at BIGINT,
  last_turn_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX imports_workspace ON imports (workspace_id, id);
CREATE INDEX imports_connection ON imports (connection_id);
CREATE INDEX imports_project ON imports (project_id);
CREATE INDEX imports_due ON imports (state, wait_until, last_turn_at, id) WHERE state IN ('running', 'waiting');

CREATE TABLE import_records (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  source TEXT NOT NULL CHECK (source <> ''),
  -- Normalized site identity matching imports.source_site so IDs from different sites never collide.
  site TEXT NOT NULL CHECK (site <> ''),
  kind TEXT NOT NULL CHECK (kind <> ''),
  external_id TEXT NOT NULL,
  -- Local ID in Kura; null while waiting (for example a link to another project) or skipped.
  local_id TEXT,
  state TEXT NOT NULL DEFAULT 'done' CHECK (state IN ('done', 'waiting', 'skipped')),
  data TEXT NOT NULL DEFAULT '{}',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, source, site, kind, external_id)
);
CREATE INDEX import_records_waiting ON import_records (source, site, kind, external_id) WHERE state = 'waiting';
CREATE INDEX import_records_local ON import_records (project_id, kind, local_id) WHERE local_id IS NOT NULL;

CREATE TABLE import_notes (
  id TEXT PRIMARY KEY,
  import_id TEXT NOT NULL REFERENCES imports (id) ON DELETE CASCADE,
  reason TEXT NOT NULL CHECK (reason <> ''),
  external_id TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  data TEXT NOT NULL DEFAULT '{}',
  created_at BIGINT NOT NULL
);
CREATE INDEX import_notes_import_reason ON import_notes (import_id, reason, id);
