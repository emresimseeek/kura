# API contract

Base path `/api/v1`. JSON in and out, `snake_case` fields. The server also
publishes the generated description at `/api/openapi.json`; when the two differ,
that is a bug.

## Rules

- Browser: cookie `kura_session` (`HttpOnly`, `SameSite=Lax`). Programs:
  `Authorization: Bearer kura_...`.
- IDs are strings. Timestamps are integer milliseconds. Calendar dates are
  `YYYY-MM-DD` strings.
- Creating returns the object with 200. Deleting returns 204.
- `PATCH` changes only the fields that are sent. Sending `""` clears an optional
  text, date or reference. `estimate: 0` clears the estimate.
- Lists are plain arrays unless noted.
- Errors: `{"status": 422, "code": "invalid", "detail": "Name is required"}`.
  Codes the UI handles: `unauthenticated`, `two_factor_required`, `stale` (409),
  `not_found`, `forbidden`, `invalid`, `exists`, `rate_limited`.
- An issue or page `PATCH` may send `revision`. If it is not current, the answer
  is 409 `stale`.
- An `{issue}` in a path is an ID or a key such as `NOVA-12`.

## Session and account

| Method and path | Body | Answer |
|---|---|---|
| GET `/instance` | | `{needs_setup, registration, providers: ["google"], email, version}` |
| POST `/setup` | `{name, email, password, workspace, locale}` | Account, sets cookie |
| POST `/auth/login` | `{email, password, code?}` | Account, sets cookie |
| POST `/auth/register` | `{name, email, password, invite?}` | Account, sets cookie |
| POST `/auth/logout` | | 204 |
| POST `/auth/forgot-password` | `{email}` | 204 |
| POST `/auth/reset-password` | `{token, password}` | 204 |
| GET `/auth/oauth/{provider}` | query `invite` | Redirect |
| GET `/invitations/{token}` | | `{workspace_name, email, role, has_account}` |
| POST `/invitations/{token}/accept` | | Workspace |
| GET, PATCH `/me` | `{name, email, locale, avatar_file_id, password}` | Account |
| POST `/me/password` | `{current, next}` | 204 |
| GET `/me/sessions`, DELETE `/me/sessions/{id}`, DELETE `/me/sessions` | | Session[] |
| POST `/me/two-factor` | `{password}` | `{secret, uri}` |
| POST `/me/two-factor/confirm` | `{code}` | `{recovery_codes}` |
| POST `/me/two-factor/disable` | `{password}` | 204 |
| DELETE `/me/providers/{provider}` | | 204 |
| GET, POST `/me/api-keys` | `{user_id?, name, scopes, project_ids, expires_at?}` | ApiKey[]; POST adds `token` once |
| DELETE `/me/api-keys/{id}` | | 204 |
| GET, PATCH `/me/notification-settings` | `{email, kinds, due_reminder_minutes}` | same |
| GET, POST, DELETE `/me/calendar-feed` | `{project_id?}` | `{active, url?}` |

`GET /me/api-keys?user_id=` lists the keys of an agent the caller owns.

```ts
User = {id, kind: "human"|"agent", owner_id, email, name, avatar_file_id, locale, is_admin, disabled_at, created_at, updated_at}
Account = User & {has_password, two_factor, providers: string[]}
Session = {id, ip, user_agent, last_seen_at, expires_at, created_at, current}
ApiKey = {id, user_id, name, prefix, scopes: ("read"|"write"|"delete")[], project_ids, last_used_at, expires_at, created_at}
```

## Workspaces

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces` | `{name, slug?}` | Workspace[] |
| PATCH, DELETE `/workspaces/{id}` | `{name, slug, description}` | Workspace |
| GET `/workspaces/{id}/members` | | Member[] |
| PATCH, DELETE `/workspaces/{id}/members/{user_id}` | `{role}` | |
| POST `/workspaces/{id}/agents` | `{name}` | Member |
| PATCH `/agents/{id}` | `{name}` | User |
| GET, POST `/workspaces/{id}/invitations` | `{email, role}` | Invitation[]; POST adds `url` once |
| DELETE `/invitations/{id}` | | 204 |
| GET, POST `/workspaces/{id}/labels` | `{name, color}` | Label[] |
| PATCH, DELETE `/labels/{id}` | `{name, color}` | Label |

```ts
Workspace = {id, slug, name, description, role: "owner"|"admin"|"member"|"viewer", created_at, updated_at}
Member = {user: User, role, joined_at}
Invitation = {id, email, role, invited_by, expires_at, created_at}
Label = {id, workspace_id, name, color}   // color: gray red orange amber green teal blue indigo purple pink
```

## Projects

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces/{id}/projects` | `{name, key?, description, icon}` | Project[] (`?archived=true` includes archived) |
| GET, PATCH, DELETE `/projects/{id}` | `{name, key, description, icon, visibility, sprints_enabled, agent_approval, archived, after_id}` | ProjectDetail |
| PUT, DELETE `/projects/{id}/members/{user_id}` | `{role}` | |
| POST `/projects/{id}/statuses` | `{name, category, color, icon}` | Status |
| PATCH, DELETE `/statuses/{id}` | `{name, category, color, icon, after_id}`; DELETE `?move_to=` | Status |
| POST `/projects/{id}/types`, PATCH, DELETE `/types/{id}` | `{name, icon, level, after_id}`; DELETE `?move_to=` | IssueType |
| PUT `/projects/{id}/transitions` | `[{from_status_id, to_status_id, min_role}]` | Transition[] |
| POST `/projects/{id}/fields`, PATCH, DELETE `/fields/{id}` | `{name, type, options, default_value, required, after_id}` | CustomField |

```ts
Project = {id, workspace_id, key, name, description, icon, visibility: "workspace"|"private"|"public", sprints_enabled, agent_approval,
  rank, archived_at, created_at, updated_at, access: "read"|"write"|"manage", issue_count, done_count}
ProjectDetail = Project & {statuses: Status[], types: IssueType[], transitions: Transition[], fields: CustomField[], members: {user_id, role}[], space_id}
Status = {id, project_id, name, slug, category: "backlog"|"todo"|"in_progress"|"done", color, icon, rank}
IssueType = {id, project_id, name, icon, level: "epic"|"standard"|"subtask", rank}
Transition = {id, from_status_id, to_status_id, min_role: "member"|"admin"}
CustomField = {id, project_id, name, type, options: string[], default_value, required, rank}
```

`after_id` moves an item directly after another one; `""` moves it to the front.

## Issues

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/issues` | query below | `{items: Issue[], total}` |
| POST `/projects/{id}/issues` | IssueInput with `title` | IssueDetail |
| GET, PATCH, DELETE `/issues/{issue}` | IssueInput | IssueDetail |
| POST `/issues/{issue}/move` | `{status_id?, after_id, sprint_id?}` | Issue |
| POST `/issues/{issue}/restore` | | Issue |
| POST `/issues/{issue}/transfer` | `{project_id}` | Issue |
| POST `/issues/bulk` | `{ids, change: IssueInput}` or `{ids, action: "delete"\|"archive"}` | `{changed, failed: [{id, detail}]}` |
| POST, DELETE `/issues/{issue}/links` | `{kind, target}`; DELETE `/issue-links/{id}` | IssueLink |
| POST `/issues/{issue}/agent/approve`, `/issues/{issue}/agent/resend` | | Issue |
| GET, POST `/issues/{issue}/time` | `{note, started_at, seconds}` or `{note, start: true}` | TimeEntry[] |
| POST `/time/{id}/stop`, PATCH, DELETE `/time/{id}` | `{note, seconds}` | TimeEntry |

List query: `project_id`, `q`, `status_id`, `category`, `type_id`, `priority`, `assignee_id`
(`none` and `me` work), `label_id`, `sprint_id` (`none`, `active`), `parent_id`, `release_id`,
`due_from`, `due_to`, `updated_since`, `archived`, `deleted`, `sort`
(`rank`, `created`, `updated`, `due`, `priority`), `limit` (default 200, at most 5000), `offset`.
Multi-value filters are comma separated.

```ts
IssueInput = {title, description, type_id, status_id, priority, assignee_id, parent_id, sprint_id, estimate, start_date, due_date,
  recurrence, label_ids: string[], fields: {[field_id]: value}, release_ids: string[], archived: boolean, revision, page_id}
Issue = {id, project_id, number, key, type_id, parent_id, status_id, sprint_id, title, priority: "none"|"low"|"medium"|"high"|"urgent",
  assignee_id, reporter_id, estimate, start_date, due_date, recurrence, agent_state: null|"needs_approval"|"queued"|"working"|"not_started",
  rank, revision, resolved_at, archived_at, deleted_at, created_at, updated_at,
  label_ids: string[], comment_count, blocked: boolean, child_count, child_done_count}
IssueDetail = Issue & {description, fields: {[field_id]: value}, release_ids, links: IssueLink[], children: Issue[], parent: Issue|null,
  pages: {id, title, space_id, origin}[], files: File[], watching: boolean, seconds_spent}
IssueLink = {id, kind: "blocks"|"blocked_by"|"relates"|"duplicates"|"duplicated_by", issue: Issue}
TimeEntry = {id, issue_id, user_id, note, started_at, ended_at, seconds}
```

`recurrence` is a number and a unit: `1d`, `2w`, `1m`, `1y`. `page_id` on create links the
issue to the page it was made from.

## Comments, files, history

Each works for issues and pages: `/issues/{issue}/...` and `/pages/{id}/...`.

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `.../comments` | `{body, parent_id?}` | Comment[] |
| PATCH, DELETE `/comments/{id}` | `{body, resolved}` | Comment |
| POST `.../files` | multipart field `file` | File |
| POST `/me/avatar` | multipart field `file` | Account |
| GET `/files/{id}`, DELETE `/files/{id}` | `?download=1` | bytes |
| GET `.../history` | `?limit=&before=` | Event[] newest first |
| PUT, DELETE `.../watch` | | 204 |

```ts
Comment = {id, issue_id, page_id, parent_id, author_id, body, resolved_at, edited_at, created_at}
File = {id, issue_id, page_id, uploaded_by, name, mime_type, size, created_at, url}
Event = {id, workspace_id, project_id, issue_id, page_id, actor_id, via: "web"|"api"|"mcp"|"import"|"system", kind, field, old_value, new_value, created_at}
```

Text is Markdown. People are mentioned as `[@Name](/u/USER_ID)`, pages as
`[Title](/p/PAGE_ID)`, and issues by writing the key, `NOVA-12`. Images point to
`/api/v1/files/ID`.

## Planning

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/projects/{id}/sprints` | `{name, goal, start_date, end_date}` | Sprint[] |
| PATCH, DELETE `/sprints/{id}` | same | Sprint |
| POST `/sprints/{id}/start` | `{start_date, end_date}` | Sprint |
| POST `/sprints/{id}/close` | `{move_open_to: sprint ID or ""}` | Sprint |
| GET, POST `/projects/{id}/releases` | `{name, notes, release_date}` | Release[] |
| PATCH, DELETE `/releases/{id}` | `{..., state}` | Release |
| GET `/sprints/{id}/burndown` | | `{unit, total, days: [{date, remaining, ideal}]}` |
| GET `/projects/{id}/velocity` | | `[{sprint_id, name, committed, completed}]` |
| GET, POST `/workspaces/{id}/filters` | `{name, project_id?, query: object, is_shared}` | SavedFilter[] |
| PATCH, DELETE `/filters/{id}` | same | SavedFilter |

```ts
Sprint = {id, project_id, name, goal, state: "planned"|"active"|"closed", start_date, end_date, started_at, closed_at, rank, issue_count, done_count, points, done_points}
Release = {id, project_id, name, notes, state: "planned"|"released"|"archived", release_date, released_at, issue_count, done_count}
SavedFilter = {id, workspace_id, project_id, owner_id, name, query, is_shared}
```

## Wiki

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/spaces` | | Space[] |
| GET `/spaces/{id}/pages` | `?archived=true` | PageNode[] flat, ordered by rank |
| POST `/spaces/{id}/pages` | `{title, parent_id?, body?, template_id?, icon?, state?}` | Page |
| GET, PATCH, DELETE `/pages/{id}` | `{title, icon, body, state, archived, revision, note, label_ids}` | Page |
| POST `/pages/{id}/move` | `{parent_id, after_id, space_id?}` | PageNode |
| POST `/pages/{id}/restore` | `{revision?}` | Page |
| GET `/pages/{id}/revisions`, `/pages/{id}/revisions/{n}` | | Revision[] |
| POST, DELETE `/pages/{id}/issues/{issue}` | | 204 |
| GET, POST `/workspaces/{id}/templates` | `{name, icon, body, project_id?}` | Template[] |
| PATCH, DELETE `/templates/{id}` | same | Template |

```ts
Space = {id, workspace_id, project_id: string|null, name}
PageNode = {id, space_id, parent_id, title, icon, state: "draft"|"published", rank, archived_at, updated_at}
Page = PageNode & {body, revision, created_by, updated_by, created_at, deleted_at, label_ids, files: File[], watching,
  issues: (Issue & {origin})[], linked_from: PageNode[]}
Revision = {page_id, revision, title, body?, author_id, note, created_at}
Template = {id, workspace_id, project_id, name, icon, body}
```

`DELETE` on an issue or page moves it to the trash; `?permanent=true` on a trashed one removes it.

## Search, inbox, live updates

| Method and path | Answer |
|---|---|
| GET `/workspaces/{id}/search?q=&project_id=&kind=` | `[{kind: "issue"\|"page"\|"comment", id, title, key?, issue_id?, page_id?, project_id?, status_id?}]` |
| GET `/me/notifications?unread=&before=` | `{unread, items: [{id, event: Event, title, key?, read_at, created_at}]}` |
| POST `/me/notifications/read` | body `{ids}` or `{all: true}`; 204 |
| GET `/workspaces/{id}/trash` | `{issues: Issue[], pages: PageNode[]}` |
| GET `/live` (WebSocket) | messages `{kind, workspace_id, project_id, issue_id, page_id, actor_id}` |

After any live message the client refetches what it shows. It reconnects with a
growing delay and refetches everything after reconnecting.

## Import, export, calendar

| Method and path | Answer |
|---|---|
| GET `/projects/{id}/export?format=csv\|json\|markdown` | file; `markdown` is a ZIP of the wiki |
| POST `/workspaces/{id}/import` | multipart `file` (Kura JSON, or CSV with `project_id`); `{created, failed}` |
| GET `/calendar/{token}.ics` | calendar feed, no session |
| GET `/public/projects/{id}`, `/public/projects/{id}/issues` | public projects, no session |

## Administration

Only administrators, only with a browser session.

| Method and path | Body or answer |
|---|---|
| GET `/admin/overview` | `{users, agents, workspaces, projects, issues, pages, files_bytes}` |
| GET, PATCH `/admin/users`, `/admin/users/{id}` | `{is_admin, disabled}` |
| POST `/admin/users/{id}/reset-password` | `{url}`, a link to hand over |
| GET `/admin/workspaces` | `[{id, name, slug, members, projects, created_at}]` |
| GET `/admin/audit?before=` | `[{id, actor_id, actor_name, action, target_type, target_id, details, ip, created_at}]` |
| GET `/admin/system` | see below |
| GET, PATCH `/admin/settings` | `{registration: "closed"\|"open"}` |
| POST `/admin/test-email` | 204 |
| GET, POST `/admin/webhooks`; PATCH, DELETE `/admin/webhooks/{id}` | Webhook; POST adds `secret` once |
| GET `/admin/webhooks/{id}/deliveries`, POST `/admin/deliveries/{id}/retry` | Delivery[] |

```ts
System = {checked_at, version, go_version, uptime_seconds, memory_bytes, live_connections,
  database: {ok, engine, version, migrations, size_bytes, latency_ms},
  storage: {ok, files_bytes, free_bytes, last_backup_at},
  jobs: {waiting, failed}, webhooks: {waiting, failed},
  email: {configured}, sign_in: {password, google, github, registration}}
Webhook = {id, workspace_id, project_id, agent_id, name, url, event_kinds: string[], enabled, created_at}
Delivery = {id, webhook_id, event_id, state, attempts, status_code, last_error, created_at, delivered_at}
```

Webhook requests carry `X-Kura-Event`, `X-Kura-Delivery` and
`X-Kura-Signature: sha256=<hex HMAC-SHA256 of the body>`. Body:
`{"event_id", "kind": "agent.assigned", "project_key", "issue_key", "assignee", "actor", "sent_at"}`.
