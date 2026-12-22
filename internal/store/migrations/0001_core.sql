-- People and access

CREATE TABLE users (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL DEFAULT 'human' CHECK (kind IN ('human', 'agent')),
  owner_id TEXT REFERENCES users (id) ON DELETE CASCADE,
  email TEXT UNIQUE,
  email_verified_at BIGINT,
  name TEXT NOT NULL,
  avatar_file_id TEXT,
  locale TEXT NOT NULL DEFAULT 'en',
  time_zone TEXT NOT NULL DEFAULT 'UTC',
  week_start TEXT NOT NULL DEFAULT 'monday' CHECK (week_start IN ('monday', 'sunday', 'saturday')),
  project_view TEXT NOT NULL DEFAULT 'board' CHECK (project_view IN ('board', 'list', 'backlog', 'calendar', 'timeline')),
  is_admin BOOLEAN NOT NULL DEFAULT FALSE,
  disabled_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  CHECK ((kind = 'human' AND email IS NOT NULL) OR (kind = 'agent' AND owner_id IS NOT NULL))
);

CREATE TABLE passwords (
  user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  hash TEXT NOT NULL,
  updated_at BIGINT NOT NULL
);

CREATE TABLE password_resets (
  token_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  expires_at BIGINT NOT NULL
);

-- email differs from the address of the user while a change is pending.
CREATE TABLE email_verifications (
  token_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  email TEXT NOT NULL,
  expires_at BIGINT NOT NULL
);
CREATE INDEX email_verifications_user ON email_verifications (user_id);

CREATE TABLE identities (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  provider TEXT NOT NULL CHECK (provider IN ('google', 'github')),
  subject TEXT NOT NULL,
  email TEXT,
  created_at BIGINT NOT NULL,
  UNIQUE (provider, subject)
);

CREATE TABLE two_factor (
  user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  secret TEXT NOT NULL,
  confirmed_at BIGINT,
  last_used_step BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE recovery_codes (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL,
  used_at BIGINT
);
CREATE INDEX recovery_codes_user ON recovery_codes (user_id);

CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  last_seen_at BIGINT NOT NULL,
  expires_at BIGINT NOT NULL,
  created_at BIGINT NOT NULL
);
CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE workspaces (
  id TEXT PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  logo_file_id TEXT,
  standards_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);

CREATE TABLE workspace_members (
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
  -- Limited members see only the projects they have a role in.
  limited BOOLEAN NOT NULL DEFAULT FALSE,
  joined_at BIGINT NOT NULL,
  PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX workspace_members_user ON workspace_members (user_id);

CREATE TABLE invitations (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  email TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
  -- A JSON list, or null when the invitation is not limited to projects.
  project_ids TEXT,
  token_hash TEXT NOT NULL UNIQUE,
  invited_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  expires_at BIGINT NOT NULL,
  accepted_at BIGINT,
  created_at BIGINT NOT NULL
);
CREATE INDEX invitations_workspace ON invitations (workspace_id);
CREATE INDEX invitations_email ON invitations (email);

-- Projects and workflow

CREATE TABLE projects (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  icon TEXT NOT NULL DEFAULT '',
  visibility TEXT NOT NULL DEFAULT 'workspace' CHECK (visibility IN ('workspace', 'private', 'public')),
  next_issue_number BIGINT NOT NULL DEFAULT 1,
  sprints_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  agent_approval BOOLEAN NOT NULL DEFAULT FALSE,
  standards TEXT NOT NULL DEFAULT 'inherit' CHECK (standards IN ('inherit', 'on', 'off')),
  rank TEXT {bytewise} NOT NULL,
  archived_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (workspace_id, key)
);

-- Former keys, so links made before a project's key changed keep working.
CREATE TABLE project_keys (
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  PRIMARY KEY (workspace_id, key)
);

CREATE TABLE project_members (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('lead', 'member', 'viewer')),
  PRIMARY KEY (project_id, user_id)
);
CREATE INDEX project_members_user ON project_members (user_id);

CREATE TABLE api_keys (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  prefix TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  scopes TEXT NOT NULL,
  -- Stays true after the listed projects are deleted, so a key limited to
  -- projects never becomes an unlimited one.
  limited BOOLEAN NOT NULL DEFAULT FALSE,
  last_used_at BIGINT,
  expires_at BIGINT,
  revoked_at BIGINT,
  created_at BIGINT NOT NULL
);
CREATE INDEX api_keys_user ON api_keys (user_id);

CREATE TABLE api_key_projects (
  api_key_id TEXT NOT NULL REFERENCES api_keys (id) ON DELETE CASCADE,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  PRIMARY KEY (api_key_id, project_id)
);

CREATE TABLE issue_types (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  icon TEXT NOT NULL DEFAULT '',
  level TEXT NOT NULL CHECK (level IN ('epic', 'standard', 'subtask')),
  rank TEXT {bytewise} NOT NULL,
  UNIQUE (project_id, id),
  UNIQUE (project_id, name)
);

-- What a complete issue of one type has. A row of a workspace is found by the
-- name of the type; a row of a type replaces it in the project of that type.
CREATE TABLE issue_standards (
  id TEXT PRIMARY KEY,
  workspace_id TEXT REFERENCES workspaces (id) ON DELETE CASCADE,
  type_name TEXT,
  -- type_name in the form in which names are compared.
  type_key TEXT,
  type_id TEXT UNIQUE REFERENCES issue_types (id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  -- JSON lists: headings from the body, and names of fields.
  required_sections TEXT NOT NULL DEFAULT '[]',
  required_fields TEXT NOT NULL DEFAULT '[]',
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (workspace_id, type_key),
  CHECK ((workspace_id IS NULL) <> (type_id IS NULL)),
  CHECK ((workspace_id IS NULL) = (type_name IS NULL) AND (type_name IS NULL) = (type_key IS NULL))
);

CREATE TABLE statuses (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  slug TEXT NOT NULL,
  category TEXT NOT NULL CHECK (category IN ('backlog', 'todo', 'in_progress', 'done')),
  color TEXT NOT NULL DEFAULT '',
  icon TEXT NOT NULL DEFAULT '',
  rank TEXT {bytewise} NOT NULL,
  UNIQUE (project_id, id),
  UNIQUE (project_id, slug)
);

CREATE TABLE status_transitions (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  from_status_id TEXT REFERENCES statuses (id) ON DELETE CASCADE,
  to_status_id TEXT NOT NULL REFERENCES statuses (id) ON DELETE CASCADE,
  min_role TEXT NOT NULL DEFAULT 'member' CHECK (min_role IN ('member', 'admin'))
);
CREATE INDEX status_transitions_project ON status_transitions (project_id);

-- Issues and planning

CREATE TABLE sprints (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  goal TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'active', 'closed')),
  start_date TEXT,
  end_date TEXT,
  started_at BIGINT,
  closed_at BIGINT,
  rank TEXT {bytewise} NOT NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (project_id, id)
);
CREATE UNIQUE INDEX sprints_one_active ON sprints (project_id) WHERE state = 'active';

CREATE TABLE issues (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  number BIGINT NOT NULL,
  type_id TEXT NOT NULL,
  parent_id TEXT REFERENCES issues (id) ON DELETE SET NULL,
  status_id TEXT NOT NULL,
  sprint_id TEXT,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  priority TEXT NOT NULL DEFAULT 'none' CHECK (priority IN ('none', 'low', 'medium', 'high', 'urgent')),
  assignee_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  reporter_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- Who it was in an imported file, when the import names nobody here.
  imported_name TEXT,
  estimate DOUBLE PRECISION,
  start_date TEXT,
  due_date TEXT,
  recurrence TEXT,
  -- The day of the month a rule in months or years is for, such as 31, while the
  -- due date is the last day of a shorter month.
  recurrence_day BIGINT,
  agent_state TEXT CHECK (agent_state IN ('needs_approval', 'queued', 'working', 'not_started')),
  agent_state_at BIGINT,
  checklist_total BIGINT NOT NULL DEFAULT 0,
  checklist_done BIGINT NOT NULL DEFAULT 0,
  -- A JSON list of what the standard asks for and the issue lacks. Null when
  -- nothing is missing or standards are off.
  standard_missing TEXT,
  rank TEXT {bytewise} NOT NULL,
  revision BIGINT NOT NULL DEFAULT 1,
  resolved_at BIGINT,
  archived_at BIGINT,
  deleted_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE (project_id, number),
  FOREIGN KEY (project_id, type_id) REFERENCES issue_types (project_id, id),
  FOREIGN KEY (project_id, status_id) REFERENCES statuses (project_id, id),
  FOREIGN KEY (project_id, sprint_id) REFERENCES sprints (project_id, id)
);
CREATE INDEX issues_board ON issues (project_id, status_id, rank);
CREATE INDEX issues_rank ON issues (project_id, rank);
CREATE INDEX issues_parent ON issues (parent_id);
CREATE INDEX issues_type ON issues (type_id, id);
CREATE INDEX issues_assignee ON issues (assignee_id);
CREATE INDEX issues_sprint ON issues (sprint_id);
CREATE INDEX issues_due ON issues (due_date);
CREATE INDEX issues_incomplete ON issues (project_id) WHERE standard_missing IS NOT NULL;

CREATE TABLE issue_keys (
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  number BIGINT NOT NULL,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  PRIMARY KEY (project_id, number)
);
CREATE INDEX issue_keys_issue ON issue_keys (issue_id);

CREATE TABLE issue_links (
  id TEXT PRIMARY KEY,
  source_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  target_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('blocks', 'relates', 'duplicates')),
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (source_id, target_id, kind),
  CHECK (source_id <> target_id)
);
CREATE INDEX issue_links_target ON issue_links (target_id);

CREATE TABLE issue_urls (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  kind TEXT NOT NULL DEFAULT 'link' CHECK (kind IN ('link', 'pull_request')),
  url TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  state TEXT CHECK (state IN ('open', 'draft', 'merged', 'closed')),
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  CHECK ((kind = 'pull_request') = (state IS NOT NULL))
);
CREATE INDEX issue_urls_issue ON issue_urls (issue_id);

CREATE TABLE releases (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  notes TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'released', 'archived')),
  release_date TEXT,
  released_at BIGINT,
  rank TEXT {bytewise} NOT NULL,
  created_at BIGINT NOT NULL,
  UNIQUE (project_id, name)
);

CREATE TABLE issue_releases (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('affects', 'fixes')),
  PRIMARY KEY (issue_id, release_id, kind)
);
CREATE INDEX issue_releases_release ON issue_releases (release_id);

CREATE TABLE time_entries (
  id TEXT PRIMARY KEY,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  user_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- As in issues.
  imported_name TEXT,
  note TEXT NOT NULL DEFAULT '',
  started_at BIGINT NOT NULL,
  ended_at BIGINT,
  seconds BIGINT NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL
);
CREATE INDEX time_entries_issue ON time_entries (issue_id);
CREATE UNIQUE INDEX time_entries_one_running ON time_entries (user_id) WHERE ended_at IS NULL;

CREATE TABLE custom_fields (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('text', 'number', 'date', 'checkbox', 'select', 'multi_select', 'user', 'url')),
  options TEXT NOT NULL DEFAULT '[]',
  hidden_options TEXT NOT NULL DEFAULT '[]',
  default_value TEXT,
  required BOOLEAN NOT NULL DEFAULT FALSE,
  rank TEXT {bytewise} NOT NULL,
  UNIQUE (project_id, name)
);

CREATE TABLE custom_field_values (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  field_id TEXT NOT NULL REFERENCES custom_fields (id) ON DELETE CASCADE,
  value TEXT NOT NULL,
  PRIMARY KEY (issue_id, field_id)
);

CREATE TABLE saved_filters (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  owner_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  query TEXT NOT NULL,
  is_shared BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);

-- Wiki

CREATE TABLE spaces (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT UNIQUE REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  vouched BOOLEAN NOT NULL DEFAULT FALSE,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX spaces_one_shared ON spaces (workspace_id) WHERE project_id IS NULL;

CREATE TABLE page_templates (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  icon TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL,
  -- A JSON list of headings from the body.
  required_sections TEXT NOT NULL DEFAULT '[]',
  rank TEXT {bytewise} NOT NULL,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);

CREATE TABLE pages (
  id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
  parent_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  icon TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'published' CHECK (state IN ('draft', 'published')),
  template_id TEXT REFERENCES page_templates (id) ON DELETE SET NULL,
  -- As in issues.
  standard_missing TEXT,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  updated_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  rank TEXT {bytewise} NOT NULL,
  revision BIGINT NOT NULL DEFAULT 1,
  archived_at BIGINT,
  deleted_at BIGINT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL
);
CREATE INDEX pages_tree ON pages (space_id, parent_id, rank);
CREATE INDEX pages_parent ON pages (parent_id);
CREATE INDEX pages_template ON pages (template_id);

CREATE TABLE page_revisions (
  page_id TEXT NOT NULL REFERENCES pages (id) ON DELETE CASCADE,
  revision BIGINT NOT NULL,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- As in issues.
  imported_name TEXT,
  note TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  PRIMARY KEY (page_id, revision)
);

CREATE TABLE page_issues (
  page_id TEXT NOT NULL REFERENCES pages (id) ON DELETE CASCADE,
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  origin TEXT NOT NULL CHECK (origin IN ('mention', 'manual', 'created_from')),
  created_at BIGINT NOT NULL,
  PRIMARY KEY (page_id, issue_id)
);
CREATE INDEX page_issues_issue ON page_issues (issue_id);

CREATE TABLE page_links (
  from_page_id TEXT NOT NULL REFERENCES pages (id) ON DELETE CASCADE,
  to_page_id TEXT NOT NULL REFERENCES pages (id) ON DELETE CASCADE,
  PRIMARY KEY (from_page_id, to_page_id)
);
CREATE INDEX page_links_to ON page_links (to_page_id);

-- Shared by issues and pages

CREATE TABLE comments (
  id TEXT PRIMARY KEY,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  parent_id TEXT REFERENCES comments (id) ON DELETE CASCADE,
  author_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- As in issues.
  imported_name TEXT,
  body TEXT NOT NULL,
  resolved_at BIGINT,
  edited_at BIGINT,
  created_at BIGINT NOT NULL,
  CHECK ((issue_id IS NULL) <> (page_id IS NULL))
);
CREATE INDEX comments_issue ON comments (issue_id, created_at);
CREATE INDEX comments_page ON comments (page_id, created_at);
CREATE INDEX comments_parent ON comments (parent_id);

CREATE TABLE files (
  id TEXT PRIMARY KEY,
  workspace_id TEXT REFERENCES workspaces (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  template_id TEXT REFERENCES page_templates (id) ON DELETE CASCADE,
  standard_id TEXT REFERENCES issue_standards (id) ON DELETE CASCADE,
  uploaded_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  name TEXT NOT NULL,
  mime_type TEXT NOT NULL,
  size BIGINT NOT NULL,
  sha256 TEXT NOT NULL,
  created_at BIGINT NOT NULL,
  -- At most one owner.
  CHECK (CASE WHEN issue_id IS NULL THEN 0 ELSE 1 END + CASE WHEN page_id IS NULL THEN 0 ELSE 1 END
    + CASE WHEN template_id IS NULL THEN 0 ELSE 1 END + CASE WHEN standard_id IS NULL THEN 0 ELSE 1 END <= 1)
);
CREATE INDEX files_issue ON files (issue_id);
CREATE INDEX files_page ON files (page_id);
CREATE INDEX files_template ON files (template_id);
CREATE INDEX files_standard ON files (standard_id);
CREATE INDEX files_sha ON files (sha256);

CREATE TABLE labels (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  color TEXT NOT NULL DEFAULT 'gray',
  UNIQUE (workspace_id, name)
);

CREATE TABLE issue_labels (
  issue_id TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
  label_id TEXT NOT NULL REFERENCES labels (id) ON DELETE CASCADE,
  PRIMARY KEY (issue_id, label_id)
);
CREATE INDEX issue_labels_label ON issue_labels (label_id);

CREATE TABLE page_labels (
  page_id TEXT NOT NULL REFERENCES pages (id) ON DELETE CASCADE,
  label_id TEXT NOT NULL REFERENCES labels (id) ON DELETE CASCADE,
  PRIMARY KEY (page_id, label_id)
);

CREATE TABLE watchers (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL,
  UNIQUE (issue_id, user_id),
  UNIQUE (page_id, user_id),
  CHECK ((issue_id IS NULL) <> (page_id IS NULL))
);

-- IDs are UUIDv7, so ordering by id is ordering by time.
CREATE TABLE events (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  actor_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  via TEXT NOT NULL CHECK (via IN ('web', 'api', 'mcp', 'import', 'system')),
  kind TEXT NOT NULL,
  field TEXT NOT NULL DEFAULT '',
  old_value TEXT,
  new_value TEXT,
  created_at BIGINT NOT NULL
);
CREATE INDEX events_issue ON events (issue_id, id);
CREATE INDEX events_page ON events (page_id, id);
CREATE INDEX events_workspace ON events (workspace_id, id);

CREATE TABLE notifications (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  event_id TEXT NOT NULL REFERENCES events (id) ON DELETE CASCADE,
  -- While unread, news of the same topic replaces the entry. Null stands alone.
  topic TEXT,
  mail_waits BOOLEAN NOT NULL DEFAULT FALSE,
  read_at BIGINT,
  created_at BIGINT NOT NULL,
  UNIQUE (event_id, user_id)
);
CREATE INDEX notifications_user ON notifications (user_id, id);
CREATE INDEX notifications_topic ON notifications (user_id, topic) WHERE read_at IS NULL;

-- When someone was last mailed about an issue or page, or will be next.
CREATE TABLE notification_mails (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  subject_id TEXT NOT NULL,
  mail_at BIGINT NOT NULL,
  PRIMARY KEY (user_id, subject_id)
);

CREATE TABLE notification_settings (
  user_id TEXT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
  email BOOLEAN NOT NULL DEFAULT FALSE,
  kinds TEXT NOT NULL DEFAULT '["assigned","mentioned","commented","status","due"]',
  due_reminder_minutes BIGINT NOT NULL DEFAULT 1440
);

-- Replaces the settings above for one workspace. project_ids is a JSON list,
-- or null for all projects.
CREATE TABLE notification_rules (
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  email BOOLEAN NOT NULL DEFAULT FALSE,
  project_ids TEXT,
  PRIMARY KEY (user_id, workspace_id)
);

-- System

CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE jobs (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  payload TEXT NOT NULL DEFAULT '{}',
  run_at BIGINT NOT NULL,
  attempts BIGINT NOT NULL DEFAULT 0,
  locked_until BIGINT,
  last_error TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);
CREATE INDEX jobs_due ON jobs (run_at);

CREATE TABLE calendar_feeds (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL
);

CREATE TABLE webhooks (
  id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  agent_id TEXT REFERENCES users (id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  secret TEXT NOT NULL,
  event_kinds TEXT NOT NULL DEFAULT '["agent.assigned"]',
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  created_by TEXT REFERENCES users (id) ON DELETE SET NULL,
  created_at BIGINT NOT NULL
);

CREATE TABLE webhook_deliveries (
  id TEXT PRIMARY KEY,
  webhook_id TEXT NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
  -- Null for a test.
  event_id TEXT REFERENCES events (id) ON DELETE CASCADE,
  payload TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'delivered', 'failed')),
  attempts BIGINT NOT NULL DEFAULT 0,
  next_attempt_at BIGINT NOT NULL,
  status_code BIGINT,
  last_error TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL,
  delivered_at BIGINT
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (state, next_attempt_at);
CREATE INDEX webhook_deliveries_webhook ON webhook_deliveries (webhook_id, id);
CREATE INDEX webhook_deliveries_event ON webhook_deliveries (event_id);

CREATE TABLE audit_log (
  id TEXT PRIMARY KEY,
  actor_id TEXT REFERENCES users (id) ON DELETE SET NULL,
  -- The names stay when the account or the target is deleted.
  actor_name TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  target_type TEXT NOT NULL DEFAULT '',
  target_id TEXT NOT NULL DEFAULT '',
  target_name TEXT NOT NULL DEFAULT '',
  details TEXT NOT NULL DEFAULT '{}',
  ip TEXT NOT NULL DEFAULT '',
  created_at BIGINT NOT NULL
);

-- One row per searchable text. The dialect adds its own full-text index.
CREATE TABLE search_documents (
  kind TEXT NOT NULL CHECK (kind IN ('issue', 'page', 'comment')),
  id TEXT NOT NULL,
  workspace_id TEXT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
  project_id TEXT REFERENCES projects (id) ON DELETE CASCADE,
  issue_id TEXT REFERENCES issues (id) ON DELETE CASCADE,
  page_id TEXT REFERENCES pages (id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  PRIMARY KEY (kind, id)
);
CREATE INDEX search_documents_issue ON search_documents (issue_id);
CREATE INDEX search_documents_page ON search_documents (page_id);
