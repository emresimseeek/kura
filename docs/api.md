# API contract

Base path `/api/v1`. JSON in and out, `snake_case` fields. The server also
publishes the generated description at `/api/openapi.json`; when the two differ,
that is a bug.

## Rules

- Browser: cookie `kura_session` (`HttpOnly`, `SameSite=Lax`). Programs:
  `Authorization: Bearer kura_...`. A request with both is judged by the key alone.
- The cookie is `Secure` when `KURA_BASE_URL` is https. A session ends 30 days after its
  last use. A POST, PUT, PATCH or DELETE without a key, and the `/live` handshake, must come from
  the server's own pages: when `Sec-Fetch-Site` or `Origin` names another site, the
  answer is 403 `bad_origin`. A request with neither header does not come from a browser
  and passes.
- IDs are strings. Timestamps are integer milliseconds. Calendar dates are
  `YYYY-MM-DD` strings.
- Creating returns the object with 200. Deleting returns 204. Where one row has GET and
  POST, GET answers the list and POST the new object.
- `PATCH` changes only the fields that are sent. Sending `""` clears an optional
  text, date or reference. `estimate: 0` clears the estimate. `null` counts as not sent,
  except as a value in `fields`, which it clears.
- In answers, empty references, dates and times are `null`, and empty texts are `""`.
- Lists are plain arrays unless noted.
- `revision` of an issue or page rises by one when its title or text (`description`,
  `body`) changes, and by nothing else. A `PATCH` that changes the title or text may send
  the `revision` it started from; if that is not current, the answer is 409 `stale`. The
  web app always sends it. For all other fields the last write wins.
- An `{issue}` in a path is an ID or a key such as `NOVA-12`. A key is looked up among the
  projects the caller can see, former keys included. Keys are unique only within a
  workspace: if several match, the answer is 409 `ambiguous` unless `?workspace_id=` picks
  one. Links the server makes contain the ID.
- Every nested or linked object (parent, link, page, backlink, search hit, notification,
  trash entry) is checked on its own. What the caller cannot read is left out and not
  counted, as if it did not exist.

### Order and paging

`before` is the `id` of the last item received. With `before`, `limit` is 50 by default and
at most 200, and fewer items than `limit` mean the end.

| List | Order |
|---|---|
| Comments, time entries | Oldest first |
| History, activity, notifications, audit log, deliveries, revisions, keys, sessions, invitations | Newest first |
| Projects, statuses, types, fields, sprints, releases, templates, pages | `rank` |
| Workspaces, members, people, labels, filters | Name |
| Search | Relevance, at most 50 |

### Errors

`application/problem+json`: `{"status": 422, "code": "invalid", "detail": "Name is required"}`.
`detail` is English; the app translates by `code`. Only `unauthenticated` means that the
session is over.

| Status | Codes |
|---|---|
| 400 | `oauth_expired` |
| 401 | `unauthenticated`, `two_factor_required`, `bad_credentials`, `bad_code`, `bad_key` |
| 403 | `forbidden`, `session_required` (not possible with a key), `bad_origin`, `bad_password`, `registration_closed`, `email_unverified`, `wrong_email`, `not_linked`, `disabled` |
| 404 | `not_found`, also for things the caller may not know about |
| 409 | `stale`, `exists`, `ambiguous`, `archived` (the project is read-only), `deleted` (in the trash), `not_deleted`, `parent_deleted`, `in_use`, `needed` (the last one of its kind), `transition`, `wrong_state`, `last_owner`, `last_admin`, `last_sign_in`, `already_on`, `already_linked`, `already_set_up`, `no_email` |
| 410 | `expired`, for any link that is unknown, used, withdrawn or too old |
| 413 | `too_large` |
| 422 | `invalid` |
| 429 | `rate_limited` |
| 500, 502 | `internal`, `oauth_failed`, `mail_failed` |

### Limits

| Value | Limit |
|---|---|
| Names | 1 to 80 characters; status and type 40, custom field and key 60, select option 100 |
| Issue and page title | 1 to 300 characters |
| Description, body, comment | 500,000 bytes |
| JSON request | 2 MiB as sent, otherwise 413 |
| Password | 10 to 512 bytes |
| Project key | `[A-Z][A-Z0-9]{1,9}`; upper-cased by the server, made from the name when empty |
| Workspace slug | `[a-z0-9-]`, at most 40 characters |
| `color` | A label color, everywhere. Other names are shown as gray |
| `icon` | A Lucide name in kebab case, at most 40 characters; `""` is the default icon |

## Access

| Level | Workspace role | Project |
|---|---|---|
| read | `viewer` | Project role `viewer`, or workspace `viewer` |
| write | `member` | Project role `member`, or workspace `member` |
| manage | `admin`, `owner` | Project role `lead`; workspace admins and owners manage every project |

- A project role goes before the workspace role, but a workspace `viewer` stays a viewer.
  In a `private` project, people without a project role see nothing.
- Read: every GET, watching, and own filters that are not shared.
- Write: issues, comments, pages, files, links, time, sprints, releases, templates, shared
  filters, labels (deleting one needs manage), moving to the trash and restoring. At
  workspace level also creating projects and agents.
- Manage: project settings, project members, statuses, types, transitions, fields and
  permanent deletion; in a workspace its settings, members and invitations. Only owners
  give or take the role `owner` and delete the workspace.
- Comments are changed by their author. Comments, time entries and shared filters can be
  deleted by their owner or someone with manage; time entries can also be changed by them.
- Keys need the scope `write` for everything but GET, and also `delete` for bulk deletion and
  every DELETE except unwatching and removing an issue from a page. What needs manage, `/live`,
  administration and `/me/*` need a browser session; of `/me/*`, keys may use only GET
  `/me`, `/me/timer` and `/me/notifications`.
- A key limited to projects, and a member limited to projects (`limited`), see only those
  projects in every list. Of the workspace they can read its name, labels and the people in
  these projects. The shared wiki, workspace templates and filters without a project do not
  exist for them, and they cannot create projects.
- An agent never has more access than its owner: its level is the lower of the two.
- `User.email` of someone else is `null` for viewers and for limited keys and members.

## Session and account

| Method and path | Body | Answer |
|---|---|---|
| GET `/instance` | | `{needs_setup, name, registration, workspace_creation, providers: ["google"], email, max_upload_bytes, version}` |
| POST `/setup` | `{name, email, password, workspace, locale, time_zone?}` | Account, sets cookie |
| POST `/auth/login` | `{email, password, code?}` | Account, sets cookie |
| POST `/auth/register` | `{name, email, password, invite?, time_zone?}` | Account, sets cookie |
| POST `/auth/logout` | | 204 |
| POST `/auth/forgot-password` | `{email}` | 204 |
| POST `/auth/reset-password` | `{token, password}` | 204 |
| POST `/auth/verify-email` | `{token}` | 204 |
| GET `/auth/oauth/{provider}` | query `invite` | Redirect |
| GET `/auth/oauth/{provider}/callback` | | Redirect |
| GET `/invitations/{token}` | | `{workspace_name, email, role, has_account, invited_by_name, expires_at}` |
| POST `/invitations/{token}/accept` | | Workspace |
| GET, PATCH `/me` | `{name, email, locale, time_zone, avatar_file_id, password}` | Account |
| POST `/me/delete` | `{password}` | 204, clears cookie |
| POST `/me/verify-email` | | 204, sends the link again |
| GET `/me/invitations` | | `[{id, workspace_name, role, invited_by_name, expires_at}]` |
| POST `/me/invitations/{id}/accept` | | Workspace |
| POST `/me/invitations/{id}/decline` | | 204 |
| POST `/me/password` | `{current, next}` | 204 |
| GET `/me/sessions`, DELETE `/me/sessions/{id}`, DELETE `/me/sessions` | | Session[] |
| POST `/me/two-factor` | `{password}` | `{secret, uri}` |
| POST `/me/two-factor/confirm` | `{code}` | `{recovery_codes}` |
| POST `/me/two-factor/disable` | `{password}` | 204 |
| DELETE `/me/providers/{provider}` | | 204 |
| GET, POST `/me/api-keys` | `{user_id?, name, scopes, project_ids, expires_at?}` | ApiKey[]; POST adds `token` once |
| DELETE `/me/api-keys/{id}` | | 204 |
| GET, PATCH `/me/notification-settings` | `{email, kinds, due_reminder_minutes}` | same, with `workspaces: NotificationRule[]` |
| PUT, DELETE `/me/notification-settings/workspaces/{id}` | `{enabled, email, project_ids}` | NotificationRule |
| GET, POST, DELETE `/me/calendar-feed` | `{project_id?}` | `{active, project_id, url?}` |
| GET `/me/timer` | | TimeEntry & `{issue_key, issue_title}`, or `null` |

`GET /me/api-keys?user_id=` lists the keys of an agent the caller owns.

```ts
User = {id, kind: "human"|"agent", owner_id, email, name, avatar_file_id, locale, time_zone, is_admin, disabled_at, created_at, updated_at}
Account = User & {has_password, two_factor, providers: string[], email_verified: boolean, pending_email: string|null}
Person = {id, kind: "human"|"agent", name, avatar_file_id}
Session = {id, ip, user_agent, last_seen_at, expires_at, created_at, current}
ApiKey = {id, user_id, name, prefix, scopes: ("read"|"write"|"delete")[], limited: boolean, project_ids, last_used_at, expires_at, created_at}
NotificationRule = {workspace_id, enabled: boolean, email: boolean, project_ids: string[]|null}
```

- Sign-in: failed attempts within 15 minutes are limited to 10 per account and address
  together, 50 per address and 100 per account. Two-factor sign-in protects the password.
  A linked Google or GitHub account is a sign-in of its own and does not ask for the code.
- Providers: the callback always redirects, to `/` after sign-in, to
  `/settings/account/security?linked=PROVIDER` after linking, or to the same page (signed
  out: `/sign-in`) with `?error=CODE`. Opened while signed in, the start path links the
  provider. An invitation counts only when its token was sent as `invite` and the
  provider's verified email is the invited one. A provider that is switched off is 404.
- Email: opening a mailed link (verification or password reset) or signing in through a
  provider with the same verified address verifies it. An invitation link does not,
  because the person who invites sees it too. A mailed password reset that verifies an
  address for the first time also unlinks providers and ends API keys and the calendar feed,
  because someone else may have made the account. Notifications are mailed only to verified
  addresses. When the server sends email, a new account is mailed a link, and a new
  address in PATCH `/me` is `pending_email` until its link is opened. Without email a new
  address is used at once, unverified. With
  `require_email_verification`, registering or signing in with an unverified address
  mails a link and answers 403 `email_unverified`; administrators are let in.
- `/me/invitations` lists open invitations to the caller's address once it is verified.
- Invitations: a link lasts 14 days, works once, and is mailed when the server sends
  email. Accepting needs an account with the invited address, otherwise 403 `wrong_email`.
  Registering with `invite` works while registration is closed and joins at once.
- `/me/delete` answers 409 `last_owner` while the caller is the only owner of a workspace
  and `last_admin` for the only administrator. Sessions, keys, agents and saved filters go
  too. Issues, comments, pages, time and history stay without a name.
- `password` and `current` can be left out when `has_password` is false.
- DELETE `/me/sessions` ends all sessions except the current one. In ApiKey, `limited` with
  empty `project_ids` means that the key's projects are gone, not that it sees all of them.
- `time_zone` is an IANA name, `UTC` by default. A due date ends with that day in the zone
  of the person who sees it or is reminded.
- `kinds` is any of `assigned`, `mentioned`, `commented`, `status`, `due`. A kind that is off
  does not reach the inbox either. `due` comes `due_reminder_minutes` (5 to 43200) before
  the due date ends, and once more when the issue is overdue.
- A NotificationRule replaces the personal settings for one workspace: `enabled: false`
  silences it, `email` decides about mail there, `project_ids: null` means all projects.
- Calendar: one feed per person, holding the issues assigned to them that have a due date,
  or with `project_id` all such issues of that project. POST creates or replaces it and is
  the only answer with `url`. Access is checked at every request.

## Workspaces

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces` | `{name, slug?}` | Workspace[] |
| PATCH, DELETE `/workspaces/{id}` | `{name, slug, description}` | Workspace |
| GET `/workspaces/{id}/members` | | Member[] |
| PATCH, DELETE `/workspaces/{id}/members/{user_id}` | `{role, limited, project_ids}` | Member |
| GET `/workspaces/{id}/people` | | Person[] |
| GET `/workspaces/{id}/activity` | `?project_id=&limit=&before=` | `[{event: Event, title, key?}]` |
| POST `/workspaces/{id}/files` | multipart field `file` | File |
| POST `/workspaces/{id}/agents` | `{name}` | Member |
| PATCH `/agents/{id}` | `{name}` | User |
| GET, POST `/workspaces/{id}/invitations` | `{email, role, project_ids?}` | Invitation[]; POST adds `url` once |
| POST `/invitations/{id}/renew` | | Invitation with a new `url`; the old link stops working |
| DELETE `/invitations/{id}` | | 204 |
| GET, POST `/workspaces/{id}/labels` | `{name, color}` | Label[] |
| PATCH, DELETE `/labels/{id}` | `{name, color}` | Label |

```ts
Workspace = {id, slug, name, description, role: "owner"|"admin"|"member"|"viewer", created_at, updated_at}
Member = {user: User, role, limited: boolean, project_ids: string[], joined_at}
Invitation = {id, email, role, limited: boolean, project_ids: string[], invited_by, expires_at, created_at}
Label = {id, workspace_id, name, color}   // color: gray red orange amber green teal blue indigo purple pink
```

- A workspace may have several owners and always keeps one (409 `last_owner`). To hand it
  over, make the other person an owner, then change your own role. Anyone leaves by sending
  DELETE with their own ID. Removing someone also removes their agents there.
- `limited: true` with `project_ids` gives a `member` or `viewer` only these projects; other
  roles cannot be limited. An invitation with `project_ids` does the same on accepting.
  Only people who manage the workspace see `limited` and `project_ids` of others.
- `people` has the current members and everyone else who appears there as an author,
  assignee, reporter or actor, so that names of former members can be shown. An ID that is
  `null` belongs to a deleted account.
- `activity` has the events of issues and pages the caller can read.
- An agent belongs to the person who created it. Its owner or a workspace manager can
  change its role (`member`, `viewer`) or remove it; only the owner can rename it and use
  its keys.
- An open invitation is replaced by a new one for the same address. Inviting a member
  answers 409 `exists`. `role` is `admin`, `member` or `viewer`.
- Deleting a workspace or project is immediate and permanent. An archived project is
  read-only (409 `archived`).
- `/workspaces/{id}/files` is for text that is not saved yet, such as a new issue. Only the
  uploader can read such a file until their issue, comment or page in that workspace uses
  its address; then it belongs there. Unused ones are removed after 24 hours.

## Projects

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces/{id}/projects` | `{name, key?, description, icon}` | Project[] (`?archived=true` includes archived) |
| GET, PATCH, DELETE `/projects/{id}` | `{name, key, description, icon, visibility, sprints_enabled, agent_approval, archived, after_id}` | ProjectDetail |
| POST `/projects/{id}/move` | `{workspace_id, key?}` | `{project: ProjectDetail, unassigned: number}` |
| PUT, DELETE `/projects/{id}/members/{user_id}` | `{role}` | `{user_id, role}` |
| POST `/projects/{id}/statuses` | `{name, category, color, icon}` | Status |
| PATCH, DELETE `/statuses/{id}` | `{name, category, color, icon, after_id}`; DELETE `?move_to=` | Status |
| POST `/projects/{id}/types`, PATCH, DELETE `/types/{id}` | `{name, icon, level, after_id}`; DELETE `?move_to=` | IssueType |
| PUT `/projects/{id}/transitions` | `[{from_status_id, to_status_id, min_role}]` | Transition[] |
| POST `/projects/{id}/fields`, PATCH, DELETE `/fields/{id}` | `{name, type, options, hidden_options, default_value, required, after_id}` | CustomField |

```ts
Project = {id, workspace_id, key, name, description, icon, visibility: "workspace"|"private"|"public", sprints_enabled, agent_approval,
  rank, archived_at, created_at, updated_at, access: "read"|"write"|"manage", issue_count, done_count,
  next_due_date, statuses: Status[], types: IssueType[]}
ProjectDetail = Project & {transitions: Transition[], fields: CustomField[], members: {user_id, role}[], space_id}
Status = {id, project_id, name, slug, category: "backlog"|"todo"|"in_progress"|"done", color, icon, rank}
IssueType = {id, project_id, name, icon, level: "epic"|"standard"|"subtask", rank}
Transition = {id, from_status_id, to_status_id, min_role: "member"|"admin"}
CustomField = {id, project_id, name, type, options: string[], hidden_options: string[], default_value, required, rank}
```

`after_id` moves an item directly after another one; `""` moves it to the front.

- POST `/workspaces/{id}/projects` answers ProjectDetail. `next_due_date` is the earliest due
  date among open issues, or `null`.
- Project roles are `lead`, `member` and `viewer`. Only members of the workspace can have one.
- Moving a project needs manage on it and write in the other workspace. Its wiki, files,
  history, filters and templates move along. Labels are matched by name or created.
  Assignees, project members and webhooks that do not fit there are removed; `unassigned`
  counts the issues that lost their assignee. 409 `exists` when the key is taken.
- Deleting a status or type that issues use needs `move_to` (409 `in_use`). A project keeps
  at least one open status, one `done` status and one `standard` type (409 `needed`).
- Transitions: `from_status_id: null` means any status, and `admin` means people who manage
  the project. They hold for every change of status, also in bulk and through MCP, but not
  for new issues, transfers and deleted statuses. A refused change answers 409 `transition`.
- Custom field values: `text` and `url` (http or https) a string, `number` a number, `date` a
  date, `checkbox` a boolean, `select` the option, `multi_select` a list of options, `user` the
  ID of someone with access. `default_value` has the same form and fills new issues.
  A `required` field cannot be cleared, and a new issue without a value or default is refused;
  issues from before keep working until that field is changed.
- The type of a field cannot change. Removing an option that issues use answers 409 `in_use`.
  Options in `hidden_options` stay on issues that have them but are not offered any more.

## Issues

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/issues` | query below | `{items: Issue[], total}` |
| POST `/projects/{id}/issues` | IssueInput with `title` | IssueDetail |
| GET, PATCH, DELETE `/issues/{issue}` | IssueInput | IssueDetail |
| POST `/issues/{issue}/move` | `{status_id?, after_id?, sprint_id?}` | Issue |
| POST `/issues/{issue}/restore` | | Issue |
| POST `/issues/{issue}/transfer` | `{project_id, status_id?, type_id?}` | Issue |
| POST `/issues/{issue}/duplicate` | `{title?}` | IssueDetail |
| POST `/issues/bulk` | `{ids, change: IssueInput}` or `{ids, action: "delete"\|"archive"}` | `{changed, failed: [{id, code, detail}]}` |
| POST `/issues/{issue}/links`, DELETE `/issue-links/{id}` | `{kind, target}`, target an ID or key | IssueLink |
| GET, POST `/issues/{issue}/urls` | `{url, title?, kind?, state?}` | IssueUrl[] |
| PATCH, DELETE `/issue-urls/{id}` | `{title, state}` | IssueUrl |
| POST `/issues/{issue}/agent/approve`, `/issues/{issue}/agent/resend` | | Issue |
| GET, POST `/issues/{issue}/time` | `{note, started_at, seconds}` or `{note, start: true}` | TimeEntry[] |
| POST `/time/{id}/stop`, PATCH, DELETE `/time/{id}` | `{note, started_at, seconds}` | TimeEntry |

List query: `project_id`, `key`, `q`, `status_id`, `category`, `type_id`, `priority`, `assignee_id`
(`none` and `me` work), `label_id`, `sprint_id` (`none`, `active`), `parent_id` (`none`), `release_id`,
`field.FIELD_ID`, `due_from`, `due_to`, `updated_since`, `archived`, `deleted`, `sort`
(`rank`, `created`, `updated`, `due`, `priority`, `title`, `number`), `order` (`asc`, `desc`),
`limit` (default 200, at most 5000), `offset`.
Multi-value filters are comma separated.

- Values of one filter are alternatives, and all filters must match. A leading `!` turns a
  multi-value filter around: `status_id=!A,B`. In `field.FIELD_ID`, a comma inside a value is
  written `\,`.
- `q` matches words of the title and description, or a key. `key` takes up to 100 current or
  former keys and also finds archived issues; use it to draw mentions. A mention without a
  result stays plain text.
- Archived and trashed issues are left out. `archived=true` and `deleted=true` return only them.
- Without `order`: `rank`, `title` and `number` ascending, `created` and `updated` newest first,
  `due` earliest first, `priority` most urgent first. Issues without a due date come last.
  Ties go by `rank`, then ID.

```ts
IssueInput = {title, description, type_id, status_id, priority, assignee_id, parent_id, sprint_id, estimate, start_date, due_date,
  recurrence, label_ids: string[], add_label_ids: string[], remove_label_ids: string[], fields: {[field_id]: value},
  release_ids: string[], archived: boolean, revision, page_id}
Issue = {id, project_id, number, key, type_id, parent_id, status_id, sprint_id, title, priority: "none"|"low"|"medium"|"high"|"urgent",
  assignee_id, reporter_id, estimate, start_date, due_date, recurrence, agent_state: null|"needs_approval"|"queued"|"working"|"not_started",
  rank, revision, resolved_at, archived_at, deleted_at, created_at, updated_at,
  label_ids: string[], fields: {[field_id]: value}, comment_count, blocked: boolean, child_count, child_done_count,
  checklist_total: number, checklist_done: number, pull_request_state: null|"open"|"draft"|"merged"|"closed"}
IssueDetail = Issue & {description, urls: IssueUrl[], release_ids, links: IssueLink[], children: Issue[], parent: Issue|null,
  pages: {id, title, space_id, origin}[], files: File[], watching: boolean, seconds_spent}
IssueLink = {id, kind: "blocks"|"blocked_by"|"relates"|"duplicates"|"duplicated_by", issue: Issue}
IssueUrl = {id, issue_id, kind: "link"|"pull_request", url, title, state: null|"open"|"draft"|"merged"|"closed", created_by, created_at}
TimeEntry = {id, issue_id, user_id, note, started_at, ended_at, seconds}
```

- New issues: the type is the first `standard` one, the status the first `todo` one, or else
  the first that is not `done`. `page_id` on create links the issue to the page it was made
  from; the caller must be able to read that page.
- Levels: an epic has no parent, a subtask needs one, and a parent is in the same project.
- `label_ids` replaces the whole set. `add_label_ids` and `remove_label_ids` change only the
  labels they name and cannot be sent together with it.
- Bulk takes at most 500 IDs and changes each issue on its own. Issues the caller cannot
  change are in `failed`. `title`, `description`, `revision` and `page_id` are refused.
- `rank` is one order for the whole project; columns and lanes show slices of it. Without
  `after_id` the place stays, `""` is the front of the project, and an ID means directly
  after that issue, whatever its status. If that issue is gone, the rest of the move is
  still done.
- Transfer needs write access to both projects, in the same workspace. Without `status_id`
  and `type_id` the ones with the same name are used, then the first of the same category
  or level. Subtasks move along; an epic that has children is refused (409 `in_use`).
  Sprint, releases, a parent that stays behind and custom fields without one of the same
  name and type are cleared, and so is an assignee without access. The old key keeps working.
- Duplicate copies title, description, type, status, priority, assignee, parent, dates,
  estimate, labels and custom fields. Files used in the description are copied and their
  addresses changed. Comments, history, time, links, subtasks and `recurrence` are not
  copied, and no agent is started.
- `release_ids` are the releases that contain the issue.
- `url` must be http or https. `state` is only for `pull_request` and is `open` unless given;
  `pull_request_state` is that of the pull request added last. `checklist_*` count the
  Markdown checkboxes in the description.
- `relates` is one link in both directions. `blocked` means that an open issue blocks it.
- `recurrence` is a number from 1 to 999 and a unit: `1d`, `2w`, `1m`, `1y`. Weeks may name days:
  `1w:mon,thu`. When the issue reaches `done`, the next one is created in the default
  status with the same title, description, type, priority, assignee, reporter, parent,
  estimate, labels and custom fields. Its due date is the next one in the future, and the
  start date keeps its distance. The rule moves to the new issue, so reopening the old one
  creates nothing. "Today" follows the server's time zone. No agent is started for the copy.
- Assigning an issue to an agent, in any way, sets `queued` and writes `agent.assigned`. If the
  project asks for approval and someone other than the agent's owner assigned it, the state
  is `needs_approval` until the owner approves; to decline, change the assignee. Without a
  matching webhook the state stays `null`. `working` starts with the agent's first change or
  comment. `queued` becomes `not_started` after ten minutes, and people with write access can
  resend from both. The state is cleared when the assignee changes or the issue is `done`.
  Any other approve or resend answers 409 `wrong_state`.
- Time: starting a timer stops the caller's running one. A running entry has
  `ended_at: null` and is not in `seconds_spent`. `ended_at` follows from `started_at` and
  `seconds`, which can be changed on finished entries.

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

- Raw HTML in Markdown is shown as text, never rendered. Links work with `http`, `https`,
  `mailto` and paths that start with one `/`; anything else is plain text. Images from other
  hosts are shown as links.
- Replies go one level deep; a reply to a reply joins the same thread. A deleted comment that
  has replies stays with `body: ""` and `author_id: null`.
- Files: PNG, JPEG, GIF, WebP and AVIF, detected from the content, are shown inline. Everything
  else is sent as `application/octet-stream` with `Content-Disposition: attachment`. Every
  answer has `nosniff`, `Content-Security-Policy: default-src 'none'; sandbox` and
  `Cache-Control: private`. A file can be read by whoever can read its issue or page, an
  avatar by everyone who is signed in. Avatars must be one of these image types.
- People start watching an issue or page when they create it, are assigned, are mentioned or
  comment. Watchers and the assignee hear about comments, status changes and due dates.
  Nobody is notified of their own actions, and `mentioned` counts only names added by the edit.
  Publishing a draft also tells those named in it who could not read it before. Of one text,
  the first 500 different people, issues and pages count as mentions.
- Event kinds are `workspace`, `member`, `project`, `status`, `type`, `field`, `sprint`, `release`,
  `issue`, `page` or `comment` with `.created`, `.updated` or `.deleted`; also `issue.restored`,
  `page.restored`, `issue.resolved`, `issue.reopened`, `issue.due`, `issue.overdue`, `mentioned`,
  `agent.assigned` and `agent.approval_needed`. In `.updated`, `field` is the name used in the
  request (`archived_at` for archiving, `field:ID` for a custom field) and the values are IDs
  or text as stored. Changed descriptions and bodies are named without values. In
  `comment.created`, `new_value` is the comment ID.

## Planning

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/projects/{id}/sprints` | `{name, goal, start_date, end_date}` | Sprint[] |
| PATCH, DELETE `/sprints/{id}` | same, `after_id` | Sprint |
| POST `/sprints/{id}/start` | `{start_date, end_date}` | Sprint |
| POST `/sprints/{id}/close` | `{move_open_to: sprint ID or ""}` | Sprint |
| GET, POST `/projects/{id}/releases` | `{name, notes, release_date}` | Release[] |
| PATCH, DELETE `/releases/{id}` | `{..., state, after_id}` | Release |
| GET `/sprints/{id}/burndown` | | `{unit, total, days: [{date, remaining, ideal}]}` |
| GET `/projects/{id}/velocity` | | `[{sprint_id, name, committed, completed}]` |
| GET, POST `/workspaces/{id}/filters` | `{name, project_id?, query: object, is_shared}` | SavedFilter[] |
| PATCH, DELETE `/filters/{id}` | same | SavedFilter |

```ts
Sprint = {id, project_id, name, goal, state: "planned"|"active"|"closed", start_date, end_date, started_at, closed_at, rank, issue_count, done_count, points, done_points}
Release = {id, project_id, name, notes, state: "planned"|"released"|"archived", release_date, released_at, issue_count, done_count}
SavedFilter = {id, workspace_id, project_id, owner_id, name, query, is_shared}
```

- Starting needs both dates and a `planned` sprint; 409 `exists` while another one is active.
  Closing moves every issue that is not `done` to `move_open_to`; `""` leaves them without a
  sprint and keeps their status. A closed sprint cannot be changed. Deleting a sprint takes
  its issues out of it.
- Reports are computed from the history. `unit` is `points` if an issue had an estimate when
  the sprint started, otherwise `issues`. Epics are not counted, subtasks are. `total` and
  `committed` are the sum at the start, `completed` the sum of what was resolved in the
  sprint when it closed, each with the estimate at that moment.
- `days` runs from `start_date` to `end_date`, or to the day it closed if that is later, in the
  server's time zone. `remaining` is the open sum at the end of the day, so issues added
  later raise it, and `null` for days to come. `ideal` falls evenly from `total` to 0.
- Velocity has the last ten closed sprints, oldest first. The counts of a closed Sprint cover
  the issues that stayed in it.
- `query` of a filter has the names and text values of the issue list query, for example
  `{"priority": "urgent,high"}`, and may add `view` and `group_by`. Only the owner can change
  a filter. A filter with `project_id` is visible to people who can read that project.

## Wiki

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/spaces` | | Space[] |
| GET `/spaces/{id}/pages` | `?archived=true` | PageNode[] flat, ordered by rank |
| POST `/spaces/{id}/pages` | `{title, parent_id?, body?, template_id?, icon?, state?}` | Page |
| GET, PATCH, DELETE `/pages/{id}` | `{title, icon, body, state, archived, revision, note, label_ids}` | Page |
| POST `/pages/{id}/move` | `{parent_id?, after_id?, space_id?}` | PageNode |
| POST `/pages/{id}/restore` | `{revision?}` | Page |
| GET `/pages/{id}/revisions`, `/pages/{id}/revisions/{n}` | | Revision[] |
| POST, DELETE `/pages/{id}/issues/{issue}` | | 204 |
| GET, POST `/workspaces/{id}/templates` | `{name, icon, body, project_id?}` | Template[] |
| PATCH, DELETE `/templates/{id}` | same, `after_id` | Template |
| GET `/spaces/{id}/export` | | ZIP of Markdown files |

```ts
Space = {id, workspace_id, project_id: string|null, name}
PageNode = {id, space_id, parent_id, title, icon, state: "draft"|"published", rank, archived_at, deleted_at, updated_at}
Page = PageNode & {body, revision, created_by, updated_by, created_at, label_ids, files: File[], watching,
  issues: (Issue & {origin})[], linked_from: PageNode[]}
Revision = {page_id, revision, title, body?, author_id, note, created_at}
Template = {id, workspace_id, project_id, name, icon, body}
```

`DELETE` on an issue or page moves it to the trash; `?permanent=true` on a trashed one removes it.

- Trash: a page goes with all pages below it, an issue with its subtasks; the children of an
  epic stay and have no parent while it is gone. Restoring brings back what went together. A
  page whose parent is still in the trash returns to the top level; a subtask then answers
  409 `parent_deleted`. Items are removed 30 days after `deleted_at`. In the trash they can
  be read, and changes answer 409 `deleted`.
- `draft` is the state of a page that is not ready. People who can write in the space see
  it; for everyone else it does not exist, nor do its files. New pages are `published`.
- `?archived=true` returns archived pages as well. `archived` also applies to the pages below.
  A page whose parent is not in the list is shown at the top level.
- A move takes the pages below along, stays in the workspace and needs write access to both
  spaces. `parent_id` that is not sent keeps the parent, or means the top level in a new
  space; `""` is the top level. `after_id` must be a page below the new parent; without it the
  page becomes the last one. Moving a page below itself is 422 `invalid`.
- POST `/pages/{id}/restore` without a body takes a page out of the trash. With `revision`, the
  number of an old version, it saves that version again as the newest one.
- `/pages/{id}/revisions` has every version, the current one included, without `body`.
- A page and an issue have at most one link, with one `origin`. Saving a text adds `mention`
  links and removes those it no longer needs; `manual` and `created_from` links stay. POST
  turns a mention into `manual`. DELETE removes the link, unless the text still mentions the
  issue: then it remains as `mention`.

## Search, inbox, live updates

| Method and path | Answer |
|---|---|
| GET `/workspaces/{id}/search?q=&project_id=&kind=` | `[{kind: "issue"\|"page"\|"comment", id, title, key?, issue_id?, page_id?, project_id?, status_id?}]` |
| GET `/me/notifications?unread=&workspace_id=&before=&limit=` | `{unread, items: [{id, event: Event, actor: Person\|null, title, key?, read_at, created_at}]}` |
| POST `/me/notifications/read` | body `{ids}` or `{all: true}`, with `read: false` to mark as unread; 204 |
| DELETE `/me/notifications?ids=&read=&all=` | the given ones, those already read (`read=true`) or all (`all=true`); 204 |
| GET `/workspaces/{id}/trash` | `{issues: Issue[], pages: PageNode[]}` |
| GET `/live` (WebSocket) | messages `{kind, workspace_id, project_id, issue_id, page_id, actor_id}` |

After any live message the client refetches what it shows. It reconnects with a
growing delay and refetches everything after reconnecting.

`kind` is an event kind, or one that is not in the history: `issue.moved` (new place),
`label.updated`, `filter.updated`, `template.updated` and `notification`, which only its
receiver gets. IDs that do not apply are left out, and clients accept kinds they do not know.
Access is checked for each message. The connection closes when the session ends or access is
taken away.

## Import, export, calendar

| Method and path | Answer |
|---|---|
| GET `/projects/{id}/export?format=csv\|json\|markdown` | file; `markdown` is a ZIP of the wiki |
| POST `/workspaces/{id}/import` | multipart `file` (Kura JSON, or CSV with `project_id`); `{project_id, created: number, failed: [{row?, id?, detail}]}` |
| GET `/calendar/{token}.ics` | calendar feed, no session |
| GET `/public/projects/{id}` | PublicProject, no session |
| GET `/public/projects/{id}/issues?limit=&offset=` | `{items: PublicIssue[], total}`, no session |
| GET `/public/projects/{id}/issues/{issue}` | PublicIssue & `{description}`, no session |

```ts
PublicProject = {id, key, name, description, icon, statuses: Status[], types: IssueType[], labels: Label[]}
PublicIssue = {id, key, number, type_id, parent_id, status_id, title, priority: "none"|"low"|"medium"|"high"|"urgent", start_date, due_date,
  label_ids: string[], child_count, child_done_count, created_at, updated_at, resolved_at}
```

- Public answers never contain people, comments, history, time, custom fields, links, files,
  agents or wiki pages, nor archived and trashed issues. `labels` has only labels used in the
  project. `limit` is at most 200, the order is `rank`, and other parameters are ignored. A
  project that is not `public`, or is archived, answers 404.
- JSON: `{format: "kura", version: 1, project, statuses, types, transitions, fields, labels, sprints,
  releases, people: [{id, name, email}], issues, links, comments, time_entries, pages, templates}`,
  with the shapes in this document. Importing needs the right to create projects and always
  makes a new project with new IDs; IDs in the file only connect its rows. Issue numbers and
  dates are kept. A taken key answers 409 `exists`; send `key` as a form field to change it.
  Files, history, archived members and trashed items are not included. `issues` carry `number`,
  `key` and `urls`, `project` carries `next_issue_number`, and each of `pages` carries `label_ids`,
  `issues: [{id, origin, created_at}]` and `revisions: [{revision, title, body, author_id, note,
  created_at}]`.
- The Markdown ZIP has `Title.md` for each page, the pages below it in a folder `Title/`, the
  files of the pages under `_files/`, and relative links between them.
- An import is one multipart request, at most `max_upload_bytes` plus 1 MiB. CSV takes at most
  5,000 rows.
- CSV header: `key,title,description,type,status,priority,assignee_email,parent_key,sprint,estimate,start_date,due_date,labels`,
  labels separated by commas. Only `title` is required, `key` is ignored except to match
  `parent_key`, and unknown names fall back to the default. Importing needs write access.
- People are matched by email among those with access; others are left empty and named in
  `failed`. Emails are exported only to callers who may see them. Imports are recorded as
  `import` by the importer, notify nobody and start no agent. CSV cells that start with `=`,
  `+`, `-`, `@`, a tab or a carriage return get a leading apostrophe, which importing removes.
- The calendar feed has the key, title and link of each issue, never the description. An
  unknown token or a disabled account answers 404.

## Administration

Only administrators, only with a browser session.

| Method and path | Body or answer |
|---|---|
| GET `/admin/overview` | `{users, agents, workspaces, projects, issues, pages, files_bytes}` |
| GET, PATCH `/admin/users`, `/admin/users/{id}` | `{name, email, is_admin, disabled, email_verified, avatar_file_id: ""}`; AdminUser[], PATCH answers AdminUser |
| POST `/admin/users` | `{name, email, is_admin?}`; answers `{user: AdminUser, url}`, a link to choose a password |
| DELETE `/admin/users/{id}` | 204, with the rules of POST `/me/delete` |
| GET, DELETE `/admin/users/{id}/sessions` | Session[]; DELETE ends all |
| DELETE `/admin/users/{id}/sessions/{session_id}` | 204 |
| GET `/admin/users/{id}/api-keys` | ApiKey[] |
| DELETE `/admin/users/{id}/api-keys/{key_id}` | 204 |
| POST `/admin/users/{id}/reset-password` | `{url}`, a link to hand over |
| GET `/admin/workspaces` | `[{id, name, slug, members, projects, owners: Person[], created_at}]` |
| GET `/admin/workspaces/{id}` | `{id, name, slug, members: Member[], projects: [{id, key, name}]}` |
| DELETE `/admin/workspaces/{id}` | 204 |
| PUT, DELETE `/admin/workspaces/{id}/members/{user_id}` | `{role}`; Member. PUT also adds someone |
| GET `/admin/audit?before=&limit=&action=&actor_id=&target_type=&target_id=` | `[{id, actor_id, actor_name, action, target_type, target_id, target_name, details, ip, created_at}]` |
| GET `/admin/system` | see below |
| GET, PATCH `/admin/settings` | `{name, registration: "closed"\|"open", google: boolean, github: boolean, workspace_creation: "everyone"\|"admins", require_email_verification: boolean}` |
| POST `/admin/test-email` | 204 |
| GET, POST `/admin/webhooks`; PATCH, DELETE `/admin/webhooks/{id}` | Webhook; POST adds `secret` once |
| POST `/admin/webhooks/{id}/rotate-secret` | `{secret}`, shown once; the old one stops working |
| POST `/admin/webhooks/{id}/test` | Delivery |
| GET `/admin/webhooks/{id}/deliveries`, POST `/admin/deliveries/{id}/retry` | Delivery[]; retry answers the Delivery |

```ts
AdminUser = User & {last_seen_at, has_password, two_factor, providers: string[], email_verified: boolean}
System = {checked_at, version, go_version, uptime_seconds, memory_bytes, live_connections,
  database: {ok, engine, version, migrations, size_bytes, latency_ms},
  storage: {ok, backend: "disk"|"s3", bucket, files_bytes, free_bytes, last_backup_at},
  jobs: {waiting, failed}, webhooks: {waiting, failed},
  email: {configured}, sign_in: {password, google, github, registration}}
Webhook = {id, workspace_id, project_id, agent_id, name, url, event_kinds: string[], enabled, created_at}
Delivery = {id, webhook_id, event_id, state, attempts, status_code, last_error, created_at, delivered_at}
```

Webhook requests carry `X-Kura-Event`, `X-Kura-Delivery` and
`X-Kura-Signature: sha256=<hex HMAC-SHA256 of the body>`. Body:
`{"event_id", "kind": "agent.assigned", "project_key", "issue_key", "assignee", "actor", "sent_at"}`.

- `X-Kura-Event` is the event ID, the same as `event_id`, and stays the same when a delivery is
  repeated; `X-Kura-Delivery` is the delivery ID. `assignee` and `actor` are user IDs, `actor`
  is `null` for the system, and `sent_at` is a timestamp.
- A webhook is created with `{workspace_id, project_id?, agent_id?, name, url, event_kinds?,
  enabled?}` and changed with the same fields except `workspace_id`. `event_kinds` can only be
  `agent.assigned`. A test sends the kind `webhook.test` with empty keys, `assignee: null` and an
  `event_id` that is in no history; its Delivery has `event_id: null`.
- `/admin/users` has people and agents, and takes `?q=` for name and email. The last active
  administrator cannot be removed, disabled or demoted (409 `last_admin`). A link to choose a
  password lasts 24 hours, a mailed one an hour; neither switches two-factor sign-in off.
- An administrator can make a member `owner`, for a workspace that lost its own. Being an
  administrator gives no access to the content of a workspace.
- `google` and `github` can be on only when they are configured, and `providers` in `/instance`
  has only those that are on. `require_email_verification` needs email. `name` is shown in the
  page title and in mails, "Kura" when empty. With `workspace_creation: "admins"`, others get 403.
- `storage` tells where files are kept; `bucket` is empty for `disk`. `ok` means that the data
  folder and the bucket can be written. `free_bytes` is always the space for the data folder.
- `action` in the audit log also matches a group: `user` finds every `user.*`. The log keeps the
  names of the actor and the target after they are deleted.

## Web addresses

The server links to these routes of the web app, so they must exist: `/sign-in`, `/setup`,
`/invite/TOKEN`, `/reset-password?token=`, `/verify-email?token=`, `/i/ISSUE_ID_OR_KEY`,
`/p/PAGE_ID`, `/u/USER_ID`, `/settings/account/security` and `/public/PROJECT_ID`.
