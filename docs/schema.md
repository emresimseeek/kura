# Kura data model

Status: approved for version 1.

Kura keeps issues and wiki pages in one database. SQLite is the default;
PostgreSQL is used when a connection URL is configured. Both have the same
tables, column types and constraints, created by the same migrations. Only
full-text search differs.

## Conventions

| Topic | Rule |
|---|---|
| Primary keys | `id TEXT`, UUIDv7 for new rows. Imported rows keep their original ID. |
| Timestamps | `BIGINT`, UTC milliseconds since 1970. |
| Calendar dates | `TEXT` as `YYYY-MM-DD` (due and start dates have no time zone). |
| Booleans, JSON | `BOOLEAN`, and JSON as `TEXT` that Go encodes and validates. |
| Fixed value sets | `TEXT` with a `CHECK`, no database enums. |
| Manual ordering | `rank TEXT`, a fractional index compared byte by byte, so a move updates one row. |
| Rich text | Markdown is the stored form, for issues, comments and pages alike. |
| Concurrent edits | `revision INTEGER`; a write with a stale revision is rejected. |
| Deletion | Issues and pages get `deleted_at` and stay in the trash for 30 days. |
| Secrets | Session tokens, API keys and invitation tokens are stored as hashes only. |
| Foreign keys | Enforced on both databases. |

Rows that can belong to an issue or a page have two nullable foreign keys,
`issue_id` and `page_id`, and a `CHECK` that exactly one is set. This keeps
real foreign keys instead of an untyped `target_id`.

## People and access

| Table | Columns |
|---|---|
| `users` | id, kind (`human`, `agent`), owner_id (agents only), email (unique), name, avatar_file_id, is_admin, disabled_at, created_at, updated_at |
| `passwords` | user_id (PK), hash (argon2id), updated_at |
| `identities` | id, user_id, provider (`google`, `github`), subject, email, created_at; unique (provider, subject) |
| `two_factor` | user_id (PK), secret (encrypted), confirmed_at, last_used_step |
| `recovery_codes` | id, user_id, code_hash, used_at |
| `sessions` | id, user_id, token_hash (unique), ip, user_agent, last_seen_at, expires_at, created_at |
| `api_keys` | id, user_id, name, prefix, key_hash (unique), scopes (`read`, `write`, `delete`), last_used_at, expires_at, revoked_at, created_at |
| `api_key_projects` | (api_key_id, project_id) PK. No rows means every project the user can see |
| `workspaces` | id, slug (unique), name, description, logo_file_id, created_at, updated_at |
| `workspace_members` | (workspace_id, user_id) PK, role (`owner`, `admin`, `member`, `viewer`), joined_at |
| `invitations` | id, workspace_id, email, role, token_hash, invited_by, expires_at, accepted_at, created_at |
| `project_members` | (project_id, user_id) PK, role (`lead`, `member`, `viewer`) |

`project_members` matters only for projects with `visibility = 'private'`.
An agent is a user with its own API keys, so history shows who really acted.

## Projects and workflow

| Table | Columns |
|---|---|
| `projects` | id, workspace_id, key, name, description, icon, visibility (`workspace`, `private`, `public`), next_issue_number, sprints_enabled (default false), rank, archived_at, created_at, updated_at; unique (workspace_id, key) |
| `issue_types` | id, project_id, name, icon, level (`epic`, `standard`, `subtask`), rank |
| `statuses` | id, project_id, name, slug, category (`backlog`, `todo`, `in_progress`, `done`), color, icon, rank; unique (project_id, slug) |
| `status_transitions` | id, project_id, from_status_id (null = any), to_status_id, min_role |

New projects start with the types Epic, Story, Task, Bug and Subtask, and the
statuses Backlog, Todo, In Progress, In Review and Done. A project without
`status_transitions` rows allows every move.

## Issues and planning

| Table | Columns |
|---|---|
| `issues` | id, project_id, number, type_id, parent_id, status_id, sprint_id, title, description, priority (`none`, `low`, `medium`, `high`, `urgent`), assignee_id, reporter_id, estimate, start_date, due_date, recurrence, rank, revision, resolved_at, archived_at, deleted_at, created_at, updated_at; unique (project_id, number) |
| `issue_keys` | (project_id, number) PK, issue_id. Keeps old keys working after an issue moves to another project |
| `issue_links` | id, source_id, target_id, kind (`blocks`, `relates`, `duplicates`), created_by, created_at; unique (source_id, target_id, kind) |
| `sprints` | id, project_id, name, goal, state (`planned`, `active`, `closed`), start_date, end_date, started_at, closed_at, rank |
| `releases` | id, project_id, name, notes, state (`planned`, `released`, `archived`), release_date, released_at, rank |
| `issue_releases` | (issue_id, release_id, kind) PK, kind (`affects`, `fixes`) |
| `time_entries` | id, issue_id, user_id, note, started_at, ended_at, seconds, created_at |
| `custom_fields` | id, project_id, name, type (`text`, `number`, `date`, `checkbox`, `select`, `multi_select`, `user`, `url`), options, default_value, required, rank |
| `custom_field_values` | (issue_id, field_id) PK, value (JSON) |
| `saved_filters` | id, workspace_id, project_id (nullable), owner_id, name, query, is_shared, created_at, updated_at |

- The backlog is every issue whose status category is `backlog`. It does not
  depend on sprints, so projects without sprints work the same way.
- Type, status and sprint use composite foreign keys with `project_id`, so an
  issue cannot point at another project's status.
- Parent rules (a subtask needs a parent, an epic cannot have one, no cycles)
  are checked in the application inside the same transaction.
- One active sprint per project, enforced by a partial unique index.

## Wiki

| Table | Columns |
|---|---|
| `spaces` | id, workspace_id, project_id (nullable, unique), key, name, icon, visibility, rank, archived_at, created_at, updated_at |
| `pages` | id, space_id, parent_id, title, body, state (`draft`, `published`), created_by, updated_by, rank, revision, archived_at, deleted_at, created_at, updated_at |
| `page_revisions` | (page_id, revision) PK, title, body, author_id, note, created_at |
| `page_issues` | (page_id, issue_id) PK, origin (`mention`, `manual`, `created_from`), created_at |
| `page_links` | (from_page_id, to_page_id) PK. Drives the "linked from" list |
| `page_templates` | id, workspace_id, project_id (null = whole workspace), name, icon, body, rank, created_by, created_at, updated_at |

Every project gets a space. A space without a project is shared by the whole
workspace, for example a handbook. Mentions in a page body maintain
`page_issues` and `page_links` when the page is saved.

A new workspace starts with Spec, Decision, Runbook and Meeting notes templates.
A page copies the template's body, so later template edits do not change it.

## Shared by issues and pages

| Table | Columns |
|---|---|
| `comments` | id, issue_id / page_id, parent_id, author_id, body, resolved_at, edited_at, created_at |
| `files` | id, workspace_id, issue_id / page_id (both null for avatars and logos), uploaded_by, name, mime_type, size, sha256, storage_path, created_at |
| `labels` | id, workspace_id, name, color; unique (workspace_id, name) |
| `issue_labels` | (issue_id, label_id) PK |
| `page_labels` | (page_id, label_id) PK |
| `watchers` | id, user_id, issue_id / page_id, created_at |
| `events` | id, workspace_id, project_id, issue_id / page_id, actor_id, via (`web`, `api`, `mcp`, `import`), kind, field, old_value, new_value, created_at |
| `notifications` | id, user_id, event_id, read_at, created_at |
| `notification_settings` | user_id (PK), email, webhook_url, webhook_secret, kinds, due_reminder_minutes |

`events` is append-only and ordered, so a client can resume from the last event
it saw. It feeds the activity list, notifications, burndown
and velocity, so reports need no separate counters.

## System

| Table | Columns |
|---|---|
| `settings` | key (PK), value |
| `calendar_feeds` | id, user_id, token_hash (unique), project_id (null = all), created_at |
| `jobs` | id, kind, payload, run_at, attempts, locked_until, last_error, created_at |
| `webhooks` | id, workspace_id, project_id (nullable), agent_id (nullable), name, url, secret (encrypted), event_kinds, enabled, created_by, created_at |
| `webhook_deliveries` | id, webhook_id, event_id, state (`pending`, `delivered`, `failed`), attempts, next_attempt_at, status_code, last_error, created_at, delivered_at |
| `audit_log` | id, actor_id, action, target_type, target_id, details, ip, created_at |
| `schema_migrations` | version (PK), applied_at |

## Search

One index covers issues, pages and comments.

- SQLite: an FTS5 table, `search_index`.
- PostgreSQL: a `search_index` table with a `tsvector` column (`simple`
  configuration) and a GIN index.

Text is normalized in Go before indexing and before querying, including the
Turkish dotted and dotless i, so both databases return the same matches.

## Import from source

| source | Kura |
|---|---|
| user, account | `users`; passwords are not copied, users set a new one |
| workspace, workspace_member | `workspaces`, `workspace_members` |
| project (slug, last task number) | `projects` (key, next_issue_number) and one space each |
| column | `statuses`; final columns become category `done` |
| task | `issues` with the same number, type Task |
| task_relation | subtask relations become `parent_id`, the rest `issue_links` |
| label, comment, activity | `labels`, `comments`, `events` |
| custom fields, time entries | `custom_fields`, `custom_field_values`, `time_entries` |
| asset | `files`, with contents copied from object storage to disk |

The import only reads from source and can be repeated on an empty Kura database.

Not carried over: integrations, plugins, billing, calendar feeds.
