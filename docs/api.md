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
- The answer to a change of a signed-in person has the header `Kura-Change` when it changed something on issues
  that can be taken back. `/undo` takes its value.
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
| History, activity, notifications, audit log, deliveries, revisions, keys, calls of a key, sessions, invitations | Newest first |
| Projects, statuses, types, fields, sprints, releases, templates, issue templates, pages | `rank` |
| Workspaces, members, people, labels, filters, workspace standards | Name |
| Search | Number/key hits, title matches, open before finished, newer first, replaced pages last; at most 50, `X-Total-Count` up to `1000+` |

### Errors

`application/problem+json`: `{"status": 422, "code": "invalid", "detail": "Name is required"}`.
`detail` is English; the app translates by `code`. Only `unauthenticated` means that the
session is over.

| Status | Codes |
|---|---|
| 400 | `oauth_expired`, `git_expired` |
| 401 | `unauthenticated`, `two_factor_required`, `bad_credentials`, `bad_code`, `bad_key` |
| 403 | `forbidden`, `session_required` (not possible with a key), `bad_origin`, `bad_password`, `registration_closed`, `email_unverified`, `wrong_email`, `not_linked`, `disabled`, `imported_work` (see moving a project) |
| 404 | `not_found`, also for things the caller may not know about |
| 409 | `stale`, `exists`, `ambiguous`, `archived` (the project is read-only), `deleted` (in the trash), `not_deleted`, `parent_deleted`, `in_use`, `needed` (the last one of its kind), `transition`, `wrong_state`, `duplicate_circle`, `from_github`, `not_on_github`, `not_connected`, `git_connected`, `git_sign_in`, `git_no_access`, `git_missing`, `git_account_gone`, `git_permissions`, `git_releases_taken`, `git_issues_taken`, `git_issues_off`, `git_issues_running` (see GitHub), `last_owner`, `last_admin`, `last_sign_in`, `already_on`, `already_linked`, `already_set_up`, `no_email`, and for a claim or a question `held`, `none_ready`, `approval_needed`, `question_open`, and for an agent or runner `stopped`, `agent_paused`, `plan_needed`, `replaced` (see Issues and Runners), `repo_mismatch`, `git_refused` (GitHub refused a push that the server passed on) |
| 410 | `expired`, for any link that is unknown, used, withdrawn or too old, and for an upload link that is unknown, used or expired |
| 413 | `too_large` |
| 422 | `invalid`, `standard_unmet`, `done_unmet` (both with `missing`, see Standards), `git_token`, `git_token_classic`, `git_no_repos`, `git_branch`, `git_refused` (GitHub will not open the pull request; the same call fails again) |
| 429 | `rate_limited`, `too_many_codes` |
| 500, 502, 503, 507 | `internal`, `oauth_failed`, `oauth_unreachable`, `mail_failed`, `git_down`, `git_limited`, `busy`, `database_unavailable` (with `Retry-After`), `no_space` (free space on the local data volume would fall below the floor) |

### Limits

| Value | Limit |
|---|---|
| Names | 1 to 80 characters; status and type 40, custom field and key 60, select option 100 |
| Issue and page title | 1 to 300 characters |
| Description, body, comment | 500,000 bytes |
| JSON request | 2 MiB as sent, otherwise 413 |
| Options of a select field | 500 |
| Import | A file of 64 MiB, 100,000 records, and 1,000 each of statuses, types, fields and standards; CSV 5,000 rows of 1,000 columns |
| Import of Markdown | A ZIP of 256 MiB with 10,000 entries, 5,000 pages, 16 MiB of text, also as it is written here, and 20,000 different issues and pages mentioned; 1 GiB unpacked, each file up to `max_upload_bytes` |
| Issue templates | 50 in a project, with 50 issues below each; titles, descriptions and field values of all together 1,000,000 bytes |
| Reminders to come | 200 for each person |
| Handover note | 2,000 characters for each of its parts |
| Text for agents | 4,000 characters |
| Tokens of runs | 64 KiB and 50 runs in a request; 20 models and 200 sessions for a run |
| MCP batch | 50 messages |
| Open upload links | 20 for each key, each valid for 10 minutes |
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
  workspace level also creating projects and agents. Creating a `public` project needs a browser
  session, and so does transferring an issue to one from a project that is not. An import with a key
  makes a public project visible to the workspace instead.
- Manage: project settings, project members, statuses, types, transitions, fields, standards and
  permanent deletion; in a workspace its settings, standards, members and invitations. Only owners
  give or take the role `owner` and delete the workspace. A template with a required section
  is a standard: making, changing and deleting one needs manage.
- Connecting a GitHub account and choosing a repository for a project need manage on the workspace, because
  the list has the names of private repositories. Whoever manages the project can change and disconnect it.
- Comments are changed by their author. Comments, time entries and shared filters can be
  deleted by their owner or someone with manage; time entries can also be changed by them.
- Keys need the scope `write` for everything but GET, and also `delete` for bulk deletion and
  every DELETE except unwatching and removing an issue from a page. What needs manage, `/live`,
  administration, making workspaces and agents, accepting invitations and `/me/*` need a browser session; of `/me/*`, keys may use only GET
  `/me`, `/me/timer` and `/me/notifications`. Two things that need manage also work with a key
  whose user has that level: changing only `name`, `description` and `icon` of a project (scope
  `write`), and deleting a label (scope `delete`).
- A key limited to projects, and a member limited to projects (`limited`), see only those
  projects in every list. Of the workspace they can read its name, labels and the people in
  these projects. The shared wiki, workspace templates and filters without a project do not
  exist for them, and they cannot create projects.
- An agent never has more access than its owner: its level is the lower of the two.
- `MemberUser.email` of someone else is `null` for viewers and for limited keys and members. Who
  administers the server is told to nobody else, nor are the language and time zone of a person.

## Session and account

| Method and path | Body | Answer |
|---|---|---|
| GET `/instance` | | `{needs_setup, name, registration, workspace_creation, providers: ["google"], oidc_name, email, max_upload_bytes, version, reports_enabled, build}` |
| GET `/ready` | | `{ready: boolean}` (200 once migrations are done and until stopping begins; 503 `not_ready` otherwise) |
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
| GET, PATCH `/me` | `{name, email, locale, time_zone, week_start, project_view, theme_mode, theme_ground, theme_accent, theme_font, theme_code_font, show_github_star, avatar_file_id, password}` | Account |
| GET `/news` | query `locale?` (`en` or `tr`) | ReleaseNews |
| POST `/me/news/seen` | | `{has_unseen_news: boolean}` |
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
| GET, POST `/me/api-keys` | `{user_id?, name, scopes, project_ids, expires_at?, own_names?}` | ApiKey[]; POST adds `token` once |
| PATCH, DELETE `/me/api-keys/{id}` | `{name, limited, project_ids, expires_at, own_names}` | ApiKey |
| GET `/me/api-keys/{id}/calls` | `?only=writes\|errors&limit=&before=` | ApiKeyCall[] |
| GET, POST, DELETE `/me/api-keys/{id}/wake-key` | browser session only | `{exists, connection_id, id?, prefix?, last_used_at?, created_at?}`; POST adds `token` once; DELETE returns 204 |
| POST `/wake/poll` | `{session_id, repo?, wait_seconds?, active?}` (wake key only) | `{items: [{id, kind, key?, project_id?, other_project?}], count, questions, plans, news, replaced?}` |
| POST `/wake/wrote` | `{session_id, repo?, question_id? \| task_id?, claim?}` (wake key only) | 204 |
| GET `/oauth/request` | query of `/oauth/authorize` (browser session only) | `{client: {name, program}, redirect: {host, local}, scopes, workspaces: [{id, name, slug}], computer, connected: string[]}` (`connected`: computers where the program is connected already) |
| POST `/oauth/decision` | `{request, allow, workspace_id, scopes, computer}` (browser session only) | `{redirect_to}` |
| GET, PATCH `/me/notification-settings` | `{email, kinds, due_reminder_minutes}` | same, with `workspaces: NotificationRule[]` |
| PUT, DELETE `/me/notification-settings/workspaces/{id}` | `{enabled, email, project_ids}` | NotificationRule |
| GET, POST, DELETE `/me/calendar-feed` | `{project_id?}` | `{active, project_id, url?}` |
| GET `/me/timer` | | TimeEntry & `{issue_key, issue_title}`, or `null` |

`GET /me/api-keys?user_id=` lists the keys of an agent the caller owns, and `?agents=true` the
caller's own keys together with those of all their agents. With `revoked=true` it also has the keys that
were revoked, until they are removed.

```ts
User = {id, kind: "human"|"agent", owner_id, owner_name: string|null, program_of: id|null, program: string|null, agent_type: "runner"|"program"|null, email, name, avatar_file_id, locale, time_zone, is_admin, disabled_at, created_at, updated_at}
MemberUser = {id, kind: "human"|"agent", owner_id, owner_name: string|null, program_of: id|null, program: string|null, agent_type: "runner"|"program"|null, programs: string[], suggested_name: string|null, email: string|null, name, avatar_file_id, disabled_at, paused_at: time|null,
  created_at, updated_at}
Account = User & {has_password, two_factor, providers: string[], email_verified: boolean, pending_email: string|null,
  week_start: "monday"|"sunday"|"saturday", project_view: "board"|"list"|"backlog"|"calendar"|"timeline",
  theme_mode: "system"|"light"|"dark"|null, theme_ground: "kura"|"neutral"|"stone"|"zinc"|"mauve"|"olive"|"mist"|"taupe",
  theme_accent: "none"|"red"|"orange"|"amber"|"yellow"|"lime"|"green"|"emerald"|"teal"|"cyan"|"sky"|"blue"|"pink"|"rose",
  theme_font: "geist"|"inter"|"ibm-plex-sans"|"source-sans-3"|"figtree"|
    "nunito-sans"|"atkinson-hyperlegible-next"|"source-serif-4"|"system",
  theme_code_font: "geist-mono"|"jetbrains-mono"|"ibm-plex-mono"|"system",
  show_github_star: boolean, has_unseen_news: boolean}
ReleaseNews = {current_version: string, has_unseen: boolean, items: ReleaseNewsEntry[]}
ReleaseNewsEntry = {version: string, date: string, title: string, lines: string[], agents?: string[]}
Person = {id, kind: "human"|"agent", name, owner_name: string|null, avatar_file_id, program: string|null, agent_type: "runner"|"program"|null}
Session = {id, ip, user_agent, last_seen_at, expires_at, created_at, current}
ApiKey = {id, user_id, kind: "key"|"browser", name, prefix, scopes: ("read"|"write"|"delete")[], limited: boolean, project_ids, own_names: boolean, last_used_at, last_used_ip,
  last_used_via: "api"|"mcp"|null, last_used_client, last_action, last_kura_version, expires_at, revoked_at, created_at, last_call: ApiKeyCall|null}
ApiKeyCall = {id, via: "api"|"mcp", action, writes, status, ip, client, workspace_id, project_id, issue_id, page_id, key, title, created_at}
NotificationRule = {workspace_id, enabled: boolean, email: boolean, project_ids: string[]|null}
WakeKeyStatus = {exists: boolean, connection_id, id?, prefix?, last_used_at?, created_at?}
WakeKeyCreated = {id, connection_id, prefix, token, created_at}
```

- Sign-in: failed attempts within 15 minutes are limited to 10 per account and address
  together, 50 per address and 100 per account. The last one does not hold for an address with a
  session of the account, so that nobody keeps its owner out. In the same time an address can register 20
  times and ask for 10 password resets, 5 for one email, and an account can enter its password 10
  times, ask for 5 verification mails (5 for one email from all accounts together) and ask to change its email 4 times, also to one that is
  taken. A right password with a wrong code counts for the account alone, 10 times in 15 minutes
  and 20 times in a day; then the owner gets a mail and signing in with this password answers
  `too_many_codes`. A new password starts again, with 60 wrong codes in a day for all of them. Only
  who knows the password can use up these tries. One person can
  make 50 invitation links and 200 in a day (administrators more), and all together 5 for one email
  and 15 in a day. `name+anything` counts as `name`. A disabled account is refused
  with `bad_credentials`, like a wrong password. Two-factor sign-in protects the password.
  A linked account at a provider is a sign-in of its own and does not ask for the code.
- Providers are `google`, `github` and `oidc`, which is an OpenID Connect server that is called
  `oidc_name` in `/instance`, also while it is switched off. That is empty when no name is set. The callback always redirects, to `/` after sign-in, to
  `/settings/account/security?linked=PROVIDER` after linking, or to the same page (signed
  out: `/sign-in`) with `?error=CODE`. A failure of the start path redirects there too, such as
  `oauth_unreachable` when the server or its keys give no answer. After that it is asked again in 10 seconds at the
  earliest. Opened while signed in, the start path links the
  provider. An invitation counts only when its token was sent as `invite` and the
  provider's verified email is the invited one. With `oidc_join`, somebody new with a verified email gets an account
  through `oidc` without an invitation, and no workspace. With `google_domains` set, somebody new signing in through
  `google` gets an account without an invitation and without a workspace when the verified Google ID token carries a
  matching `hd` claim and `email_verified` is `true` (never by email suffix or a request parameter). An account that
  has the email already is never linked by it: that is `not_linked`, as without an account. A provider that is switched off is `not_found`.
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
- DELETE `/me/sessions` ends all sessions except the current one, and takes back browser sign-ins of programs that have not fetched their tokens yet. A changed or reset password also ends the programs that were connected in the browser; API keys stay. In ApiKey, `limited` with
  empty `project_ids` means that the key's projects are gone, not that it sees all of them.
- PATCH `/me/api-keys/{id}` changes a key without a new secret, for the person who manages it. Its
  scopes stay as they were made. The rules are those of a new key: a time to expire lies in the
  future, and a project that is added must be one the caller can read. `expires_at: 0` means never, also for
  a key that has expired. `project_ids` replaces the projects of the key and limits it to them. An
  empty list is refused on a limited key; `limited: false` lets it work in every project.
- `own_names` of an agent's key, on by default, lets each program that uses it work under a name of its own, see
  [Programs of an agent](#programs-of-an-agent). Switched off, all programs of this key work as the agent, and the open issues that
  names had claimed with this key go to it. When no other valid key of the agent has `own_names`, all open issues of the names do. Switched on again, they have their names again. For the key of a person it changes nothing.
- ApiKeyCall is one call with a key, newest first, written about two seconds after it. `action` is
  the name of an MCP tool, or the method and pattern of a path here, such as `PATCH /issues/{issue}`;
  `(unknown)` stands for a path or tool that does not exist. `status` is `ok` or the `code` of the error,
  and `writes` is true for a call that was there to change something, also when it was refused.
  What was sent, searched or answered is not kept. `client` is the name and version that an MCP
  client gives with the call or when it connected, or the beginning of the `User-Agent`. A program that Kura knows has its usual name there, such as `Claude Code 2.1`. `ip` is found as for a session.
- The IDs, `key` and `title` say what a call was about, as it is now. They are `null` or empty when that is not known,
  when it is gone, when the call changed several issues, or when the caller cannot see it, which an
  agent may. Only the person who manages the key can list its calls, administrators cannot. The
  calls of a revoked key can be listed until it is removed after 30 days. A key keeps
  its calls for 30 days, and at most the newest 5000. Under very heavy load some are left out.
- `last_used_*` and `last_action` of ApiKey tell the last use in the same way. An MCP client that only connects
  counts as a use, but not as an action. `last_call` is the newest call in the record. A file transfer over
  `POST /uploads/{token}` or `GET /downloads/{token}` still counts as a use and keeps its `client` in the call
  record, but leaves `last_used_client` as it was. A deprecated `PUT /usage` (removed in 3.0) changes only `last_used_at`, and is `last_call` or
  `last_action` only while the key did nothing else. Its `kura` version appears in `last_kura_version` while that call is still in the record. Only
  GET `/me/api-keys` fills it, everywhere else it is `null`.
- `time_zone` is an IANA name, `UTC` by default. A due date ends with that day in the zone
  of the person who sees it or is reminded.
- `week_start` (`monday` by default) is the first day in calendars and date pickers and decides what "this
  week" is. `project_view` (`board` by default) is what a project opens with when the address names
  no view. Both are only in the caller's own Account.
- `theme_*` is how the web app looks for this person on every device, also only in the own Account.
  `theme_mode` is light, dark or as the system has it; `null` means that none was chosen yet, and
  works like `system`. `theme_ground` is the shade of surfaces and texts, `theme_accent` the color
  of buttons, links and marks; with `none` they have that of the ground. `theme_font` is the font of
  all texts, `theme_code_font` that of code; `system` is the font of the device.
- `show_github_star` (`true` by default) controls whether the plain "Star on GitHub" link is shown
  at the foot of the sidebar. Only in the caller's own Account.
- `has_unseen_news` is `true` when the installed version has embedded release notes newer than the
  account has opened. `GET /news` returns embedded release notes up to the installed version, newest
  first (works with API keys too; `locale` defaults to the account's locale for people or `en` for
  keys). `POST /me/news/seen` records that the signed-in person opened them and notifies their other
  open tabs over `/live`.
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
| PATCH, DELETE `/workspaces/{id}` | `{name, slug, description, standards_enabled, dates_required}` | Workspace |
| GET `/workspaces/{id}/home` | | Home |
| GET `/workspaces/{id}/needs-you` | | NeedsYou |
| GET `/workspaces/{id}/conversations` | `?tab=you\|others\|finished\|all&project_id=&with=&from=&to=&before=&limit=` | ConversationList |
| GET `/conversations/{id}` | `?before=&limit=` | ConversationMessagesPage (404 for unknown, forbidden, or non-message IDs) |
| GET `/workspaces/{id}/members` | | Member[] |
| GET `/workspaces/{id}/agents` | | WorkspaceAgent[] (runner agents; other people's agents hide runner name, online state, fallback, and talk jobs) |
| GET `/workspaces/{id}/connections` | | Connection[] (caller's own connected programs, own runner agents' legacy keys with `of_runner_agent: true`, and for workspace managers other people's programs without keys) |
| PATCH, DELETE `/workspaces/{id}/members/{user_id}` | `{role, limited, project_ids}` | Member |
| GET `/workspaces/{id}/people` | | Person[] |
| GET `/workspaces/{id}/activity` | `?project_id=&person_id=&since=&limit=&before=` | Activity[] |
| GET `/workspaces/{id}/report` | `?since=&project_id=&person_id=` | Report |
| POST `/workspaces/{id}/visit` | | 204 |
| POST `/workspaces/{id}/files` | multipart field `file` | File |
| POST `/workspaces/{id}/members/{user_id}/merge` | `{into: id}` | Member, the one that it went into |
| POST `/workspaces/{id}/agents` | `{name, program?, agent_type?: "runner"\|"program"}` | Member |
| PATCH `/agents/{id}` | `{name?, program?, keep_name?: true}` | User |
| POST `/agents/{id}/pause`, `/agents/{id}/resume` | `{start_issues}` to resume | `{id, paused_at, issues: number}` |
| GET, POST `/workspaces/{id}/invitations` | `{email, role, project_ids?}` | Invitation[]; POST adds `url` once |
| POST `/invitations/{id}/renew` | | Invitation with a new `url`; the old link stops working |
| DELETE `/invitations/{id}` | | 204 |
| GET, POST `/workspaces/{id}/labels` | `{name, color}` | Label[] |
| PATCH, DELETE `/labels/{id}` | `{name, color}` | Label |

```ts
Workspace = {id, slug, name, description, standards_enabled: boolean, dates_from: number|null, role: "owner"|"admin"|"member"|"viewer", created_at, updated_at}
Member = {user: MemberUser, role, limited: boolean, project_ids: string[], joined_at, connections?: ProgramReach[], runner?: MemberRunner}
ProgramReach = {program?: string, name?: string, last_used_at?: time, reach: "listening"|"asleep"|"no_hook"}
MemberRunner = {program?: string, model?: string, state?: "free"|"working"|"paused"}
WorkspaceAgent = {id, name, owner_id: string, owner_name: string, own: boolean, avatar_file_id, role: "member"|"viewer", paused_at: time|null, disabled_at,
  program: string|null, model: string, fallback_program: string, fallback_model: string, runner_id: string|null, runner_name: string, runner_online: boolean,
  projects: {id, key: string, name}[],
  now: {kind: "working"|"waiting"|"ready"|"away"|"paused"|"disabled"|"no_runner", job_id?: string, issue_id?: string, issue_key?: string, project_id?: string, project_key?: string}}
Connection = {agent_id: string, agent_name: string, program: string|null, agent_type: "runner"|"program", owner_id: string, owner_name: string, own: boolean,
  of_runner_agent: boolean, last_used_at, key: ConnectionKey|null}
ConnectionKey = {id, kind: "key"|"browser", name, prefix, scopes: ("read"|"write"|"delete")[], limited: boolean, project_ids, own_names: boolean, last_used_at,
  last_used_via: "api"|"mcp"|null, last_used_client, last_call: ApiKeyCall|null, expires_at: time|null, created_at}
Invitation = {id, email, role, limited: boolean, project_ids: string[], invited_by, expires_at, created_at}
Home = {week_from, week_to, this_week: Issue[], next: Issue[], activity: Activity[]}
Activity = {event, title, key?, old_name?: string, new_name?: string}
Report = {since: time, until: time, projects: {project_id: id, released: {id, name, released_at: time}[],
  groups: {review: ReportItem[], stuck: ReportItem[], finished: ReportItem[], new: ReportItem[]},
  counts: {review: number, stuck: number, finished: number, new: number}}[], agents: AgentNeed[]}
ReportItem = {id, key, title, status_id, assignee_id, reason: ""|"question"|"plan"|"not_started"|"quiet"|"stopped"|"approval"|"waiting"|"failed",
  detail?: string, next_step?: string, by: id|null, at: time, comment: {author_id, imported_name: string|null, text: string, created_at, github: boolean, automation?: string}|null, github: boolean}
NeedsYou = {total: number, items: {reason: "question"|"plan"|"approval"|"waiting"|"failed"|"not_started"|"quiet"|"status", since: time, wait_cause?: string, detail?: string, next_step?: string, issue: Issue, question: Question|null, talk_agent_id?: id}[],
  questions: (Question & {issue_key?: string, issue_title?: string})[], github: {project_id, issues: number, later: number}[], agents: AgentNeed[], releases: ReleaseNeed[]}
ReleaseNeed = {kind: "announced"|"workflow_blocked"|"tag_failed"|"stalled", release_id: id, release_name: string, project_id, repo_name?: string, tag_name: string, commit_sha: string, tag_at?: time, can_tag_now?: boolean, run_url?: string, failed_jobs?: string[], detail?: string, since: time}
Conversation = {id, type: "question"|"messages", question: Question|null, issue: {id, key, title}|null, project_id, from_id: id|null, to_id: id|null, to_ids?: id[], text: string, outside?: boolean, waits_since: time|null, last_at: time}
ConversationList = {items: Conversation[], next: string|null, counts: {you: number, others: number}}
ConversationMessagesPage = {items: Comment[], next: string|null, issue: {id, key, title}, project_id, agent_a: id|null, agent_b: id|null}
AgentNeed = {kind: "signed_out"|"runner_away"|"disk_low"|"unpushed"|"proposal"|"brain_change"|"team_idle", id, project_id?: id, runner_id?: id, runner_name?: string, agent_id?: id, issue_id?: id, issue_key?: string, program?: string, title?: string, commits?: number, reason: string, next_step: string, since: time}
Label = {id, workspace_id, name, color}   // color: gray red orange amber green teal blue indigo purple pink
```

- A workspace may have several owners and always keeps one (409 `last_owner`). To hand it
  over, make the other person an owner, then change your own role. Anyone leaves by sending
  DELETE with their own ID. Removing someone also removes their agents there.
- `limited: true` with `project_ids` gives a `member` or `viewer` only these projects; other
  roles cannot be limited. An invitation with `project_ids` does the same on accepting.
  Only people who manage the workspace see `limited` and `project_ids` of others.
- `disabled_at` is there for everybody, because disabled accounts are not offered as assignees or
  for mentions.
- `people` has the current members and everyone else who appears there as an author,
  assignee, reporter or actor, so that names of former members can be shown. An ID that is
  `null` belongs to a deleted account.
- `activity` has the events of issues and pages the caller can read. `person_id` leaves those of one person or agent,
  `since` those from a timestamp on. `old_name` and `new_name` are what the values of a status, type or sprint are called; they are
  absent when it is gone.
- `report` says what happened in the projects the caller can read, from `since`, at most 31 days ago (an earlier one counts as
  that), until now. Without `since` it begins with the last visit of the caller, and for an API key 24 hours ago. A project in which
  nothing happened is left out, and so is an archived one. Each issue stands once, in the first group that fits: `review`, it came into a status that waits for a person;
  `stuck`, its agent cannot go on, since whenever, with the `reason`; `finished`; `new`, unless an import made it. `by` is who
  did it, and `comment` the beginning of the last one. `github` marks words that somebody wrote there. A group has at most 50
  issues and all of them 300, but `counts` are whole. `review` and `stuck` begin with what waits longest, the others with the newest.
  `person_id` is who has an issue or finished it; then `released` is empty.
- `visit` is what the web app sends when a person does something, at most every five minutes. An absence is four hours or more.
  Nobody else sees when somebody was there, and a key is refused.
- Home is for the caller: open issues assigned to them in projects of the workspace that are not
  archived, today and the week in their time zone and with their `week_start`. `this_week` has those
  that are overdue or whose start or due date is in the week, by due date, at most 50. `next` has the
  others, at most 10: status category `in_progress` first, then `todo`, then `backlog`; within them by
  due date, priority and rank. `activity` is the first 20 entries of `/activity`.
- `needs-you` has the open issues that cannot go on without the caller, each once with the first `reason` that holds:
  the agent has an open `question`, or a `plan` that waits; it waits for `approval` by the caller, its owner; the issue has a `status` with
  `waits_for_person`; the agent has `not_started` or is `quiet`. Only a change that settles it takes an issue out of the list.
  - It is for the assignee and the reporter of the issue, and for the owner of the agent except with the reason `status`. When neither
    assignee nor reporter is a person who can change the issue, it is for everybody who can. Whoever can only read a project gets nothing from
    it, and an agent gets an empty list.
  - Questions come first, then plans and approvals, then idle agents and statuses; within them the most urgent and then the one that has waited longest,
    `since` a timestamp. `items` holds the first 100, `total` counts all. `question` is there with the reasons `question` and `plan` only.
  - `questions` has every open question that holds no issue and waits for the caller, the longest waiting first: those without an issue, and those
    with `to_user_id` on an issue of somebody else, which `issue_key` and `issue_title` name. It holds the first 100 and `total` counts all. The issue
    itself is not in `items` because of them.
  - A question with `waits_for_asker` waits for the person behind the asker, no longer for the one who asked back.
  - `github` names the projects in which something that strangers wrote at GitHub waits for a look: new issues, and issues that are
    here with a comment or a text that came `later`. It is not in `total`, and empty for API keys and for whoever cannot write there.
  - `releases` holds release tag entries for signed-in people (empty for API keys) and counts in `total`: `announced` for members with write access (`can_tag_now` is `true` for managers), `workflow_blocked` for managers while the release is `planned`, `tag_failed` for managers when a tag-started workflow run failed past the 3 lead wakes (cleared once that workflow's newest run is green, a newer version tag of the same repository is created, the release is archived, or after 14 days), and `stalled` for members with write access when a planned release with top-agent releases stayed stalled without a tag for 2 hours after the lead was told (or while no lead was ready, or directly when no lead is eligible).
- `conversations` lists every question, plan, and agent-to-agent message pair (one conversation per issue and pair, regardless of direction) where the caller or one of their agents (program sub-accounts included) is on either side.
  - Tabs: `you` (open questions and plans waiting for the caller by the same rules as `needs-you`, including asked-back items; for a connected program key, what waits for its owner within the projects the key reaches; empty for job keys), `others` (open questions waiting for somebody else, or agent message pairs with an unanswered `message_waits`), and `finished` (everything else, including open questions and waiting messages on archived projects or resolved issues).
  - The tab `all` lists the conversations of everybody, open and finished, in the projects the caller can read, newest first by when they were asked, answered or last written to. It is for people who are admins or owners of the workspace, also with a key of their own; everybody else, and every agent, gets 403 `forbidden`. Reading is all it adds: whoever is on neither side of a standalone question can neither answer it nor add to it, and hears no live event of it. An unknown `tab` is refused with 422 `invalid` naming all four tabs and noting that `all` is for admins of the workspace only.
  - `with` finds a person or agent on either side, `from` who asked or wrote, `to` who was asked, answered or was written to. A person stands for their agents too. The filters work in every tab and together. A message pair matches `from` and `to` when one of its messages went that way.
  - `you` and `others` sort longest waiting first; `finished` sorts newest first. `before` is an opaque time-and-ID cursor so paging stays gap- and duplicate-free when new entries arrive. `limit` is 1..100 (default 50). `counts` returns `{you, others}` for the active scope/filters; unfiltered `counts.you` equals the question and plan count of `needs-you`.
  - Standalone questions are visible only to the two people and their agents, and for reading to people who are admins or owners of the workspace (never project managers, third members, agents of admins, or confined jobs). Issue conversations require current read access to the issue (project access, trash, limited keys, confined jobs). Job keys may read issue conversations they already have access to, never standalone questions of others. Unknown and forbidden IDs answer 404.
  - `GET /conversations/{id}?before=&limit=` pages agent-message conversations newest page first, oldest first within each page. For questions use `GET /questions/{id}`; answering, asking back, adding a note, correcting, deciding a plan, and marking seen reuse the existing `/questions/{id}/...` endpoints. Nothing sends mail.
  - On type `messages`, `outside: true` marks a newest message written by a job with outside text (`outside_issue` or `brain_outside`); MCP `list_conversations` returns `outside: true`, wraps `text` as untrusted data after cutting it to 200 characters so the closing line stays, and adds a warning `note`.
- An agent belongs to the person who created it. Its owner or a workspace manager can
  change its role (`member`, `viewer`) or remove it; only the owner can rename it and use
  its keys.
- `pause` stops all work of an agent, in every workspace, and each open issue it has as if somebody had stopped it there. From then on
  it can only read, and leave a handover note on what was stopped: anything else is 409 `stopped`. `resume` lets it work again, and with
  `start_issues` also on the issues on which it is stopped, except archived ones and those that lack something. `issues` counts them, and `paused_at` says since when, also in `members`. Only the owner
  of the agent can do both, and not with a key.
- The mail of an invitation has the names of the inviter and the workspace in quotation marks, and
  only in its text. A space behind each `.`, `:` and `@` in them keeps them from becoming links.
- An open invitation is replaced by a new one for the same address. Inviting a member
  answers 409 `exists`. `role` is `admin`, `member` or `viewer`.
- Deleting a workspace or project is immediate and permanent. An archived project is
  read-only (409 `archived`).
- `/workspaces/{id}/files` is for text that is not saved yet, such as a new issue, a template or a
  standard. Only the uploader can read such a file until their issue, comment, page, template
  or standard in that workspace uses its address; then it belongs there. Unused ones are removed
  after 24 hours.
- When files are kept in a local folder (not S3), uploads, avatars, workspace files and `prepare_upload` are refused with 507 `no_space` if storing the file would leave less free space than the smaller of 1 GiB and 5% of the volume.
- `POST /uploads/{token}` is the link that `prepare_upload` gives an agent. It needs no session
  or key, ignores cookies and sends no CORS headers. The body is the raw bytes of exactly the
  announced size; reading stops one byte after it. A link is valid for 10 minutes and has one
  successful use; a failed transfer leaves it open. The same 410 `expired` answers unknown,
  used and expired links. The answer is the `File` as everywhere, with `markdown`:
  `![name](url)` for pictures and `[name](url)` for other files, the name escaped for Markdown.
  The rights of the key are checked again at upload time. Keys may have 20 open links at once,
  and an address may make 30 wrong attempts in 15 minutes.
- `GET /downloads/{token}` is the link that `get_file`, `get_page` (`download: true`), and `get_task` (`download: true`) give an agent for files it cannot show
  inline or for downloading a page's text (Markdown or raw HTML source) or a task's description without putting it into context. It needs no session or key, ignores cookies and sends no CORS headers. It always sends
  the whole content as an attachment with a safe file name, `Cache-Control: no-store`, `Accept-Ranges: none` and the
  same safe headers as `GET /files/{id}`, ignoring `Range` and conditional request headers. A link is valid for 10 minutes and has one `GET`; `HEAD` checks without
  using it up, and parallel uses are refused. Unknown, used, expired and moved links all answer
  410 `expired`. The rights of the key and its owner are checked again at download time, and
  deleted or moved files/pages/issues are refused. Keys may have 20 open links at once, and an address may
  make 30 wrong attempts in 15 minutes.
- A file of a template or standard stays as long as that does. It can be read by whoever can read
  the template, or the standard in any project. When the text of an issue, comment or page is
  saved with its address, the server gives that text its own copy and changes the address.

### Programs of an agent

Several programs can work with one key of an agent. Over MCP each one that Kura knows gets a name of its own, so that issues, comments and
the history say which one it was. **The key decides what is allowed, and the program only signs.** Its name is what the program says
about itself, so it proves nothing and gives no right.

- The program is found in this order: what it says in the request (`_meta`), what it said when it connected, and its `User-Agent`
  when Kura knows it. For the second, the answer to `initialize` has an `Mcp-Session-Id`, which clients send back; it belongs to the
  key, holds nothing but the name and version of the program, and no session is kept. A program that Kura does not know, such as a script,
  works as the agent, unless it got a name before 1.9.1. So does everything that comes over this API.
- A name is an account of kind `agent` whose `program_of` is the agent that the key belongs to. It is made at the first call
  of a tool that writes or deletes (with a key that may write), not when a program connects or only reads, in every workspace of the agent. Once made, the program signs with that name on reads too. It is
  the usual name of the program, such as "Codex", or "Codex · Agent" where somebody has that name already.
- The first program gets no account. It works as the agent, with all that is there: the one that the agent is named after, else the one with the
  most calls that wrote something in the last 30 days, else the first one that comes. This is decided once. When another one gets its name, the open issues of the agent that this
  program claimed last go to it, with the run that goes on. Where the record has no claim, the last change counts, and a comment never does. Nobody is told and nobody is woken.
- `programs` are the programs that work with an account, for the agent and for its names. `suggested_name` is the name of the first one, while the
  agent has a general name such as "Agent". PATCH `/agents/{id}` with a `name` or with `keep_name: true` ends the offer.
- A name can do what its agent can do, and never more. Its role, `limited` and projects are those of the agent, and so are `disabled_at` and `paused_at`. Changing them for a
  name, a pause of it and a key for it are 422 `invalid`: they belong to the agent. A name joins and leaves workspaces with it.
- **All names of an agent are one** for `stop` and `pause`, for `plan_first`, for the rule `other` before done, and for how often it can be woken. Its
  comments, new files, times, questions and filters are open to each of its names. A second look by somebody else needs another agent, with
  a key of its own.
- They are different accounts as assignee, as author, in `me`, in the inbox, in mentions and in runs. An issue that one has is taken for the others (409 `held`).
- `merge` lets a program go on `into` the agent or another of its names, such as after it changed what it calls itself. Open issues go along, and so do
  unread notifications, what the name watches, and webhooks with its `agent_id`. Old entries keep the old name, and that leaves all workspaces. DELETE of a name does the same into the agent, except that its open issues in this workspace are free
  again and nobody watches for it there. DELETE `/admin/users/{id}` of a name is a merge into the agent. Neither program gets a new name later. The owner of the agent can merge, whoever can remove the agent can remove a name, and neither can be done with a key.

## Projects

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces/{id}/projects` | `{name, key?, description, icon, copy_from?}` | Project[] (`?archived=true` includes archived) |
| GET, PATCH, DELETE `/projects/{id}` | `{name, key, description, icon, visibility, sprints_enabled, agent_approval, agent_quiet_minutes, agent_take_back, agents_run, agents_rights, agents_build, agents_browser, agents_coauthor, build_minutes, build_setup, build_net_list, build_net_hosts, agents_internet, agents_found, agents_new_issues, agents_merge, agents_follow, agents_stack, agents_ci_attempts, agents_month_tokens, agents_reviewer_id, agents_review_rounds, release_auto, agent_text, parent_done, archive_after_days, sprints_auto, standards, archived, after_id}` | ProjectDetail |
| POST `/projects/{id}/move` | `{workspace_id, key?}` | `{project: ProjectDetail, unassigned: number}` |
| PUT, DELETE `/projects/{id}/members/{user_id}` | `{role}` | `{user_id, role}` |
| POST `/projects/{id}/statuses` | `{name, category, color, icon, waits_for_person}` | Status |
| PATCH, DELETE `/statuses/{id}` | `{name, category, color, icon, waits_for_person, after_id}`; DELETE `?move_to=` | Status |
| POST `/projects/{id}/types`, PATCH, DELETE `/types/{id}` | `{name, icon, level, plan_first, after_id}`; DELETE `?move_to=` | IssueType |
| PUT `/projects/{id}/transitions` | `[{from_status_id, to_status_id, min_role}]` | Transition[] |
| POST `/projects/{id}/fields`, PATCH, DELETE `/fields/{id}` | `{name, type, options, hidden_options, default_value, required, after_id}` | CustomField |

```ts
Project = {id, workspace_id, key, name, description, icon, visibility: "workspace"|"private"|"public", sprints_enabled, agent_approval, release_auto, public_release_notes: boolean,
  agent_quiet_minutes, agent_take_back, agents_run: boolean, agents_rights: "local"|"pull_request"|"full", agents_build: boolean, agents_browser: boolean, agents_coauthor: boolean, build_minutes: int, build_setup: string, build_net_list: boolean, agents_internet: "off"|"docs"|"read"|"open", agents_found: "backlog"|"todo", agents_new_issues: int, agents_merge: "person"|"auto"|"top_agent", agents_follow: "never"|"needed"|"always", agents_stack: boolean, agents_ci_attempts: number, agents_month_tokens: int, agents_at_once: int, agents_answer: "people"|"above", agents_plans: "people"|"above", agents_side: boolean, agents_lead_watch: boolean, agents_release: "person"|"top_agent", agents_release_minutes: int, agents_reviewer_id: id|null, agents_review_rounds: int, parent_done: "off"|"tell"|"finish", archive_after_days: number, sprints_auto: boolean, sprints_auto_by: id|null, standards: "inherit"|"on"|"off", standards_enabled: boolean, dates: "inherit"|"on"|"off", dates_from: number|null, rank, archived_at, created_at, updated_at, access: "read"|"write"|"manage", issue_count, done_count,
  finished_recently: number, next_due_date, statuses: Status[], types: IssueType[]}
ProjectDetail = Project & {agent_text, agents_month_tokens_used: int, agents_merge_note?: string, build_no_worker: boolean, build_net_hosts: string[], transitions: Transition[], fields: CustomField[], members: {user_id, role}[], space_id,
  required_fields: {[type_id]: string[]}}
Status = {id, project_id, name, slug, category: "backlog"|"todo"|"in_progress"|"done", color, icon, waits_for_person, rank}
IssueType = {id, project_id, name, icon, level: "epic"|"standard"|"subtask", plan_first_at: time|null, rank}
Transition = {id, from_status_id, to_status_id, min_role: "member"|"admin"}
CustomField = {id, project_id, name, type, options: string[], hidden_options: string[], default_value, required, rank}
```

`after_id` moves an item directly after another one; `""` moves it to the front.

- `required_fields` says which fields a new issue of each type needs, such as `start_date` and
  `due_date`, named as in Standards. While standards are off it has only the dates that the project or
  workspace asks for, or is `{}`.
- POST `/workspaces/{id}/projects` answers ProjectDetail. `next_due_date` is the earliest due
  date among open issues, or `null`. `finished_recently` counts the issues finished in the last 28 days,
  archived ones too and without epics.
- `copy_from` is the ID of a project of the same workspace that the caller can read. The new one gets its statuses,
  transitions, types, custom fields, standards, issue templates, page templates, text for agents and switches, all
  under new IDs, and none of the default ones. Issues, pages, members, sprints, releases, filters, webhooks and the
  repository stay behind, and rules that count from a day count from now. The caller is the lead. A copy of a private
  project is private, and one of a public project is not public. What the request says itself wins. Nothing connects
  the two after that. Not with an API key (403 `session_required`).
- `public_release_notes` (default `false`, also after an update) lets visitors read released versions' notes without sign-in at `/public/projects/{id}/releases`. Only a signed-in person who manages the project may change it (agents and API keys are refused). It is not copied by `copy_from` and not carried by project export or import.
- `GET /projects/{id}/public-releases-preview` answers like `GET /public/projects/{id}/releases`, whether `public_release_notes` is on or off, and runs the same code and visitor filter, with links to the release notes of this project counted as public. It is for the one who may change the switch (403 `forbidden`, 403 `session_required` with a key, 409 `archived`). `markdown_url` answers only while the switch is on.
- `agents_stack` (default `false`; managers with a browser session only) allows a blocked issue to start on top of a single open blocker whose pull request has green checks (at most 3 steps). Lower PR moves trigger `follow`, merges (including squash/rebase) trigger `retarget` using `--merge-base` and switch the GitHub PR base to the default branch, closes stop the upper job, and no stacked PR can merge before the one below it.
- `agents_follow` controls when open agent pull requests merge the moved default branch (existing projects `never`, new projects `needed`, or `always`; managers with a browser session only). `needed` merges when PR checks are red (excluding checks also red on the default branch head) or right before an auto or top-agent merge. `POST /runner/git-actions/{id}/git` mints a scoped single-repo token and `POST /runner/git-actions/{id}/result` reports `merged`, `up_to_date`, `conflict`, `remote_moved`, `missing`, `deferred`, or `failed`. Read-only jobs (`review`, `merge`, or divides-only lead jobs) do not take over `follow` actions or `default_moved`/`conflict` inputs; when an action is answered `deferred`, the server re-queues it (once active jobs on the issue end without advancing the head, or after the debounce window when none is active), up to 3 deferred retries per runner and commit pair. `IssueDetail.default_red_checks` names failing checks currently also red on the default branch head.
- `POST /runner/jobs/{id}/paths` accepts `{attempt, paths, commits_count?, files_changed?, lines_added?, lines_removed?}` (at most 500 git-derived non-generated paths relative to the merge base, renames as both names). `IssueDetail.path_overlaps` lists overlapping open jobs or pull requests in the same project.
- `agents_merge` controls who may merge pull requests opened by Kura (default `person`, or `auto`, or `top_agent`; managers with a browser session only). It only takes effect when `agents_rights` is `full`; with any other value only a person merges pull requests and `ProjectDetail.agents_merge_note` states so. When the first agent below the lead is added to a new project and a valid reviewer is set (and neither `agents_merge` nor `agents_rights` was changed before), Kura sets `agents_merge = auto`, `agents_rights = full`, and fills empty `merged_status_id` on enabled repositories with the project's first `done` status; existing projects created before this update keep their settings. In `auto`, Kura merges when the PR was opened by Kura for the issue on the branch Kura records for that issue (`agent_pulls.branch` and `agent_jobs.branch`, never the default branch), targets the default branch, is not a fork or draft, has green CI with at least one real check for the exact current head (a repository without checks never counts as green), is cleanly mergeable, has no open question or `changes` verdict, the issue is not stopped (except that `merge_pull_request` may proceed when an agent whom the caller may stop stopped it via `stop_agent_job`), no author job is running, waiting, or queued on the pull request, the reviewer approved the exact current head or an earlier head reached only by clean merges of the base branch with green CI (conflicts resolved by hand, missing patches, new commits, and unreadable history require a new review; new projects always require a configured reviewer, while existing projects keep green CI alone when no reviewer is configured), and every commit on the branch was pushed by the runner for this issue. Merges send the head SHA as a condition and choose the first allowed method among `squash`, `merge`, and `rebase`. For `squash`, Kura sends the pull request title with `(#<number>)` as `commit_title` and the cleaned pull request description (without checklists, images, links into this board, or trailer lines, cut at 4,000 characters; empty string sent explicitly when nothing remains) as `commit_message`, appending the job program's documented `Co-authored-by` line once when `agents_coauthor` is on. `merge` and `rebase` omit both fields. GitHub refusals (including branch protection) and missing checks or reviewer are reported once per head commit and reason via `issue.merge_refused` (`field: "merge"`), notifying project managers as `assigned` without email. In `top_agent`, the MCP tool `merge_pull_request` enforces the same checks (excluding only the calling job itself and read-only `review`/`merge` jobs, while author and other open jobs still block) for the active job key of the project's top team agent (never the author agent), and calling it again for a previously refused head re-runs every check (merging if the cause is gone or returning the current reason, while still blocking concurrent merges on the same head and keeping automatic merges and merge wakes suppressed for that head). When `agents_merge` is `top_agent` and `agents_rights` is `full`, a review prompt for the top team agent instructs it to call `merge_pull_request` after verdict `ok` (and post any refusal word for word), and when an open approved pull request meets all merge conditions, Kura queues a read-only `merge` job for the top agent of the author's team (at most once per head commit, plus one more after a refusal whose reason clears, or up to two automatic retries after 30 minutes and 2 more hours when a merge job ends unreasoned, a reason-only hold expires, or a queued update merge fails/cancels; never while the lead has an open job on the pull request, when the lead is paused, disabled, missing, or an author, when the issue is stopped or waiting for approval, after a person stopped the merge job, or while a holding question is open). Calling `merge_pull_request` with `wait_for_release` (a planned release of the same project) or `hold_reason` records the hold on the current head's `agent_merge_wakes` row instead of merging (refusing released/archived releases or heads without a wake row). When that release ships, is archived, or is deleted, the hold ends and Kura queues a new merge job for the same head (kept pending until CI is green and merge rules allow; release wakes do not count toward the two automatic tries). Calling `merge_pull_request` without those fields attempts to merge even when a hold exists. `IssueDetail.merge_hold` reports the active hold or retry state on the issue. A new head, closed or merged PR, permanent refusal, or `changes` verdict ends the wait. When a top agent's team is idle, `lead_watch` names open approved PRs held for a planned release or out of automatic tries once per head commit (tracked by `agent_merge_wakes.named_at`, sharing the 30-minute `lead_waiting_wakes` cooldown).
- `agents_release` controls who brings out planned releases (default `person` for existing and new projects, or `top_agent`; browser session + manage only, 403 `session_required` for API keys) and `agents_release_minutes` sets the announcement window before Kura creates the tag (`0..1440`, default `30`; browser session + manage only). Turning `agents_release` off cancels active announcements in the project.
- `agents_run` enables runner jobs for the project (default `false`), `agents_rights` sets runner git rights (`local`, `pull_request` default, or `full`), `agents_build` allows runners to build and test (default `false`), `agents_browser` lets agents inspect rendered screens in the builder container's headless browser (defaults to `agents_build` when created or when `agents_build` is turned on; browser session + manage), `agents_coauthor` adds one `Co-authored-by` line for the job's program to agent commits and squash merge commits when the program documents one (default `false`, managers with a browser session only), `build_minutes` sets the per-run build timeout (`1..60`, default `10`, browser session + manage), `build_setup` is an optional setup command run before the first build and when lock files change (up to 16 KB, browser session + manage), `ProjectDetail.build_no_worker` is `true` when `agents_build` is on and no runner linked to the project has a connected build worker, `build_net_list` restricts builds through `kura build-proxy` to the built-in package server list plus `build_net_hosts` (default `true` for new projects, `false` for existing ones; browser session + manage), `build_net_hosts` holds up to 100 custom host names (no scheme, no IP literal, optional `:443` or `:80`, leading `*.` requires at least two domain labels; browser session + manage), `agents_internet` sets how far agents may reach the internet (`off`, `docs` default for private/unknown repositories, `read` default when the first connected repository is public, or `open`; `docs` allows web search and documentation MCP servers while blocking page fetch and shell network, `read` also allows page fetch with a closed shell sandbox, and `open` also opens the shell; managers with a browser session only), `agents_found` controls where unrelated issues created by an agent job land (`backlog` default, or `todo`; managers with a browser session only; `backlog` keeps found issues unassigned in backlog and refuses 403 if the job key tries to move them out of backlog or assign them to an agent, except sub-issues of the job's own issue and the top team agent in a talk; `todo` assigns complete found issues to the same agent as an ordinary queued job after human-assigned work), `agents_new_issues` sets the max new issues an agent job may create (`0..50`, default `10`, `0` disables creating issues; browser session + manage; further calls return 409 `limit_reached`), `agents_ci_attempts` limits automatic CI and merge-conflict wakes per issue (default `3`, range `0..20`), `agents_at_once` sets how many issues run concurrently per person's team in a project (`1..50`, default `5`; extra issues stay queued with a clear reason), `agents_answer` sets who may answer questions (`people` for existing projects, `above` for new projects; browser session + manage), `agents_side` lets sibling agents message each other (default `false`; browser session + manage), `agents_plans` sets who may approve plans (`people` default, or `above`; browser session + manage), `agents_lead_watch` (default `true`, including existing projects; manageable by signed-in managers and API keys/agents with project `manage` rights and `write` scope) lets the agent directly above look after free-agent waiting work (at most once per 30 minutes; each waiting issue named at most once per 24 hours) and stuck work (review round limit, CI/conflict attempt limit, failed job without parent, refused automated merge, commit from outside on a pull request, and automated review that cannot start because the reviewer is disabled, lacks start permissions, or authored the work; once per cause and head — skipping refused `merge_pull_request` calls made by the lead itself and notifying managers immediately when the lead is the reviewer that cannot start or when the issue is already assigned to a person or another agent; escalating an unwoken event if reassigned while the cause is still open and keeping a woken event open after reassignment to another agent until 2 hours pass or the cause clears (for a review that cannot start, until a review job is queued or running, a verdict is given for that head, the head moves, or the issue leaves review — not merely when the reviewer is enabled, resumed, or replaced) — and at most 3 non-`blocker_wait` stuck events per issue per 24 hours, keeping the issue history unchanged, never hiding unrelated `waiting`, `failed`, or `status` reasons from Needs you or blocking raising `agents_review_rounds`, and falling back to managers/Needs you 2 hours after waking or creation if still unwoken, or when passed on; plus `blocker_wait` once per blocker and issue after 5 minutes when team agents are free and nothing but the blocker holds a queued job, without escalating to Needs you), and `agents_month_tokens` sets the monthly counted token budget across all agents in the project (default `100000000`, `0` = unlimited, up to `10000000000`). `ProjectDetail.agents_month_tokens_used` reports usage for the current month in the project's time zone (`sprints_auto_by` when set, else the workspace owner or first admin, else UTC). Turning `agents_run` off cancels open jobs in the project. `POST /projects/{id}/move` preserves 2.1 settings where people remain in the target workspace and lists cleared items (`reviewer`, `members`, `repos`, `webhooks`, `jobs`, `team_nodes`) in `dropped`.
- `agent_quiet_minutes` is how long an agent may work without a sign of life in the workspace, 60 at first and 0 for
  no limit. While the agent is active elsewhere in the workspace, an untouched issue turns quiet after four times that time
  without a notice. With `agent_take_back` its issue is taken back after twice that time (eight times while active elsewhere).
  `agent_text` is what
  people tell the agents of the project. Only somebody who manages the project and is signed in can write
  it: with an API key it is 403 `session_required`, on creating a project too.
- `plan_first` of a type makes agents hand in a plan first, see Issues. `plan_first_at` says since when. Subtasks have no such switch.
- `parent_done` is what happens when the last open child of an issue is finished. `tell` lets the assignee of the parent know, or
  the reporter when an agent or nobody has it, and who manages the project when that is no person either. `finish` gives the parent the first `done` status, and tells instead, with the reason, when transitions,
  standards or the rules before done refuse that, an agent works on it or was stopped on it, or the last child was finished by an agent and the parent still needs a plan, and without one when a child is a duplicate of the parent, where the work goes on. An archived parent is left alone. Reopening a child changes nothing above it.
  Somebody hears of the parent also when so many issues move at once that nobody gets a message for each.
- `archive_after_days` is 0 for never, or 7, 14, 30 or 90. Finished issues are archived that long after `resolved_at`, except those in the active sprint or
  a planned release, and those with an open child. One that is taken out of the archive stays out until it is finished anew.
- `sprints_auto` begins the next planned sprint on its first day, in the time zone of who turned it on (`sprints_auto_by`). A sprint whose
  last day is over is closed before that, and its open issues move along. While one is not over, the next one waits. A sprint without both dates,
  or whose last day has passed too, never begins by itself.
- `waits_for_person` marks a status whose issues need a person, such as a review. They are in `needs-you`, and their
  agent does not become `quiet`. In the category `in_progress` it makes the status one for review, see the rule `other` in [Standards](#standards).
  A status of the category `done` cannot have it.
- Project roles are `lead`, `member` and `viewer`. Only members of the workspace can have one.
- Moving a project needs manage on it and write in the other workspace. When an import credited
  other people with work in it, or in something moved into it since, it needs manage there as well
  (403 `imported_work`), as crediting them in an import does. Its wiki, files,
  history, filters, templates and own standards move along. Labels are matched by name or created,
  and workspace templates of its pages by name or cleared.
  Assignees, project members and webhooks that do not fit there are removed; `unassigned`
  counts the issues that lost their assignee. What an agent had not finished is taken back. 409 `exists` when the key is taken.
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

## Standards

A standard says what a complete issue of one type has. Page templates do the same for pages.
They are optional and off in a new workspace.

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/workspaces/{id}/standards` | `{type_name, body, sections, fields, done, new_only}` | WorkspaceStandard[], by name |
| PATCH, DELETE `/standards/{id}` | same | WorkspaceStandard |
| GET `/projects/{id}/standards` | | ProjectStandard[], one for each type of the project |
| PUT, DELETE `/projects/{id}/standards/{type_id}` | `{body, sections, fields, done, new_only}` | ProjectStandard; DELETE 204, the workspace's holds again |
| PUT `/projects/{id}/standards/dates` | `{required: boolean}` | ProjectStandard[] |
| GET `/workspaces/{id}/standards/incomplete` | | `{issues, pages, projects: [{project_id, issues, pages}]}` |
| GET `/projects/{id}/standards/incomplete` | | `{issues, pages}` |

```ts
Standard = {body, sections: {heading, required: boolean, guidance}[], fields: string[], done: ("checked"|"boxes"|"code"|"other")[], asks_from}
WorkspaceStandard = Standard & {id, workspace_id, type_name, created_at, updated_at}
ProjectStandard = Standard & {type_id, source: "project"|"workspace"|null, dates_from: number|null}
StandardMissing = {kind: "section"|"field"|"done", name, count?: int, change?: string}
```

**Reading and changing**

- Changing standards, their switches and the two counts need manage. The lists need read:
  the workspace's is for people who can read the whole workspace, a project's for everyone who
  can read the project, keys included.
- `Workspace.standards_enabled` is the switch. `Project.standards` is `inherit`, `on` or `off`, and
  `Project.standards_enabled` is what holds in the end. The shared wiki follows the workspace.
- A type uses the standard of its project for it, or else the workspace standard whose
  `type_name` is the same as its name. Names and headings are compared as in the search:
  without case, accents and punctuation. So a workspace standard also holds for types made or
  renamed later. 409 `exists` when the workspace has one for that name.
- `source: null`, with an empty `body`, means that there is none: nothing is asked for. This is the
  normal case for subtasks. To free one type from a workspace standard, PUT an empty one.
- `body` is Markdown. `sections` has all its headings, in their order, with the text below each one
  as `guidance`. Requests send only `{heading, required}`; headings left out are not required.
  When PATCH sends `body` alone, headings that are still in it keep `required`. In a PUT, what is
  left out is empty. 422 `invalid` when a heading is not in `body`, a required one is there twice
  or has no letter or digit, and for more than 50 sections or fields.
- `fields` can be `assignee_id`, `priority`, `due_date`, `start_date`, `estimate`, `label_ids` and custom
  fields: `field:ID` in a project, `field:NAME` in a workspace. In a ProjectStandard they are always
  `field:ID`, and workspace fields that the project does not have are left out.
- A standard may have fields only, with an empty `body`.
- `new_only: true` checks only issues that are created from now on, and `asks_from` is that time;
  `null` means all issues. Older issues are never marked or held back, whatever is changed on them
  and wherever they move, with one exception: the dates that a key has to give when work begins or ends, see
  below. The time stays when the standard is saved again, and starts anew when it
  asks for a section or field more, and when standards are turned off and on again: issues made in
  between are not new. An imported issue counts with the time in its file, a copy, a row of a CSV
  file and the next one of a recurring issue as new. `new_only: false` asks for all, and left out
  nothing changes.
- PUT `/projects/{id}/standards/dates` with `required: true` asks for `start_date` and `due_date` on issues of a
  project that are created from now on, and for nothing else: `standards`, their text and sections, and page
  templates stay as they are. Every type but those of the level `subtask` needs them; a subtask happens within
  the dates of its parent. `required: false` stops that, and while standards are on it also takes both fields out of
  the standards that hold in the project.
- PATCH `/workspaces/{id}` with `dates_required: true` does the same for every project of the workspace, also for
  those made later. `Workspace.dates_from` is the time from which it holds, `null` while it is off. Turning it
  off and on again starts anew.
- While the workspace asks, PUT `/projects/{id}/standards/dates` decides whether the project goes
  along: `required: false` leaves it out, `required: true` takes it back in. `Project.dates` is `inherit`, `on` for a
  project that asks by itself, also when the workspace stops, or `off` for one that is left out.
- `Project.dates_from` is since when new issues of the project need dates, whoever asks, and `null` when nobody
  does or the project is left out. It is later than that of the workspace when the project came back in or from another
  workspace. A ProjectStandard has it too, `null` for subtasks. There `fields` and `asks_from` are
  only those of the standard, and issues created at or after `dates_from` need both dates as well, also while standards are off.
- While standards are on, clients offer `body` as the starting text of a new issue. While they are
  off, a new issue starts empty. The server never adds `body` to a description itself, and a
  description that is still exactly `body` counts as no text: while standards are on it is saved as `""`.

**What is complete**

- A heading is a Markdown heading of any level outside of code, lists and quotes. A section ends
  at the next heading of the same or a higher level, or at any heading that is another section
  of the standard, and with the folded part it stands in. When a heading is there twice, one complete
  section is enough.
- A section is complete when a line in it, apart from headings, has a letter or digit and is not
  a line of the guidance. List marks, checkboxes, spaces and signs of formatting are ignored in
  this comparison, and so is the ID in the address of a file. Lines in code blocks, tables and task lists count
  like all others. An empty `- [ ]` does not count, nor do the lines that only
  begin a callout or begin and end a folded part. An image does.
- When the guidance is changed later, its old lines count as text.
- A field is complete when it has a value: `priority` other than `none`, at least one label, a custom
  field that is not empty, a checkbox that is checked.

**What is checked** when standards are on and the type has one, or the project or workspace asks for dates. The rules look at the result of
the whole request, so one PATCH can add what is missing and change the status.

| Change | Rule |
|---|---|
| New issue with a `status_id` outside the backlog | Must be complete |
| New issue without `status_id` | As usual when complete, otherwise the first `backlog` status; 422 if there is none |
| Change to a status outside the backlog, `done` included | Must be complete |
| Change to a `backlog` status | Free |
| Assigning an agent, also in the backlog and on creating; approving and resending | Must be complete |
| Any other change of an issue outside the backlog, or assigned to an agent | The list of what is missing must not get a new entry. So an old incomplete issue can be repaired step by step |
| Change of type | Like any other change, against the standard of the new type |
| Any other change in the backlog | Free |
| An API key gives a status of the category `in_progress`, where the standard, the project or the workspace asks for `due_date` | Needs a due date, whatever `asks_from` and `dates_from` say. Subtasks are free. The same request can have it, and with or without a standard it is not before the day of the change. People are not refused; the app asks them afterwards |
| An API key gives a status of the category `done` to an issue that was not done, where `start_date` or `due_date` is asked for | Needs both dates in the same way, also ones that have passed. Subtasks are free |
| An API key clears that due date, or gives such an issue without one a type that needs it | Refused, unless the issue had none before |

- The backlog is every status of the category `backlog`. Sprints do not count: adding issues to a
  sprint and starting it change no status and are free. Before a start, the app shows how many
  are incomplete (`sprint_id=ID&standard=incomplete`).
- Moving on the board follows the same rules. A refused move changes nothing, not even the place.
  A new place alone is free.
- In bulk each issue is checked on its own; those refused are in `failed` with `missing`.
- Transfer: the rules for a new issue hold in the new project, for every subtask too, with the
  status and type each gets there. `detail` names the issue. `status_id` of a backlog status always
  works, unless an agent is assigned.
- Copies (duplicate, recurrence) are never refused. An incomplete one starts in the first
  `backlog` status, if there is one, and without an assignee that is an agent. The next one of a
  recurring issue has at least one date; where its standard asks for both, that day is both.
- Imports are never refused. Issues and pages keep their status and are marked; `incomplete`
  counts them.
- What follows from other changes is never refused and only marked: removing a person, label,
  field, option, status or type, restoring from the trash, archiving, and moving a project.
- A refused transition (409) and a stale revision (409) are reported first.
- The error is 422 with everything that is missing in the result. `name` is the heading, or the
  field; a custom field is `field:ID`. `detail` says the same in words, with names of fields.

```json
{"status": 422, "code": "standard_unmet", "detail": "Missing sections: Steps to reproduce. Missing fields: priority",
  "missing": [{"kind": "section", "name": "Steps to reproduce"}, {"kind": "field", "name": "priority"}]}
```

**Before done**

`done` of a standard has what is asked for before an issue is finished. It is empty in a new standard, holds only
while standards are on, and leaves out the same older issues as the rest (`asks_from`).

| Rule | The issue needs |
|---|---|
| `checked` | A section `How it was checked`, or `Nasıl kontrol edildi`, in its description that is complete as above |
| `boxes` | No unticked box in its description |
| `code` | A merged pull request or a commit in `code` with `moves`, whose build did not fail. In each repository the newest one counts, so a second pull request can repair the build of the first. A build that runs or is unknown is no hindrance. The state in `urls` proves nothing, because anybody can write it, and neither does code that only an API key linked, by its address or by hand: the pull request or commit names the issue itself, or a person links it. Asked for only while a repository is connected to the project |
| `other` | Somebody else who finishes it than the agent that worked on it, see below. A person always can. A merged pull request, or closing the issue at GitHub, does not finish the work of an agent either, because nobody here has looked at it then |

An agent worked on an issue, for `other`, when it

- had it while it was in progress, or began it;
- brought it into review, or had it until then. An issue is in review while its status is of the category `in_progress` and has `waits_for_person`;
- made it in progress, in review or done;
- gave it away itself before the review, or has it when it is finished from another status than one for review.

What happens in review is no work: a reviewer can be assigned, take the issue, give it away and finish it. It can also send the issue back to somebody else,
and finish it once it is in review again. **Without `waits_for_person` no status is a review**, also one called "In Review": whoever has the issue there, or sends it back to a status
in progress, counts as having worked on it. An agent cannot finish an issue that nobody ever took either: a person can, or another agent after somebody took it.

- They hold for every way to a status of the category `done` from another one: a change, a move, in bulk, `move-all`, for a new
  issue, in another project, by a merged pull request, and when the issue is closed at GitHub. Imports, copies, an issue
  that is closed as a duplicate, one that is finished again with `/undo` and one that is already done are free. The rules are those of the type the issue gets. When a key gave it another type, or
  moved it to another project, those of the former type and project go on for keys, and for what a merge, GitHub or `parent_done` finishes.
- When a key takes an issue that is done already to another project, or gives it another type, the rules there hold as they
  would have for whoever finished it. What a person finished, and a duplicate, stay free.
- The answer is 422 `done_unmet` with all that is missing, after everything that `standard_unmet` has to say:
  `{"kind": "done", "name": "boxes", "count": 2}`. `count` is the number of open boxes, and `change` names the pull request
  or commit whose build failed, such as `#12`. `detail` says the same in words.
- A person can finish the issue all the same and sends `done_reason`, a text of 1 to 500 characters on one line. It is kept in
  the history as `issue.updated` with the field `done_reason`. A key gets 403 `session_required` for it. Without need it is
  left out.
- Changing the category of a status to `done`, or deleting one and moving its issues to such a status, is refused with
  `done_unmet` as long as one of its issues lacks something. `detail` begins with its key. Archived ones count, those in the
  trash do not.
- What a merge or GitHub could not finish stays where it is and says why, in `refused` of `code` or `github`.

**Pages**

- A page keeps the `template_id` it was made with; it cannot be changed. The required sections of
  that template hold for the page, also after a move to another space, where the switch of the new
  space decides. Without a template, or once it is deleted, nothing is asked for.
- A draft may be incomplete. Publishing, and creating with `state: "published"`, needs every
  required section. Without `state`, an incomplete new page starts as a draft.
- A change of a published page, going back to an old revision included, must not add a section to
  what is missing. Moving, archiving and unpublishing are free.

**Marks and the switch**

- `standard_missing` of issues and pages is stored and kept current in the same transaction when
  a text, field, type, standard, template or switch changes, in the backlog and for done, archived
  and trashed ones too. This changes neither `updated_at` nor `revision` and writes no history. The checks
  above never use the stored value. While standards are off it has at most the two dates, where the project or workspace asks for them.
- The two counts tell what would be marked with standards on, whatever the switch says, without
  archived and trashed issues and pages. The workspace's leaves out archived projects. `projects` has only projects that are set to `inherit`; the
  shared wiki is only in the total. The app shows the count before someone turns standards on.
- Turning standards on marks what is incomplete and moves or changes nothing. Turning them off
  removes the marks. The standards themselves stay.
- The history has `workspace.updated` or `project.updated` with the field `standards_enabled`,
  `dates_required`, `standards`, `dates` or `standard` (`new_value`: the name or ID of the type). These messages and
  `template.updated` also mean that marks may have changed.

**Defaults** of a new workspace, in English, defined in `internal/service/standards.go` and
`workspaces.go`:

| For | Sections, required ones in bold | Fields |
|---|---|---|
| Epic | **Goal**, **Scope**, Not included, **Done when** | |
| Story | **Need**, How it should work, **Acceptance criteria** | |
| Task | **What to do**, Notes, **Done when** | |
| Bug | **What happens**, **What should happen**, **Steps to reproduce**, Environment | `priority` |
| Page: Spec | **Problem**, **Goals**, Not included, **Solution**, Open questions, **Done when** | |
| Page: Decision | **Context**, Options, Option 1, Option 2, **Decision**, **Consequences** | |
| Page: Runbook | **When to use this**, Before you start, **Steps**, **Check that it worked**, Undo, Who to ask | |
| Page: Meeting notes | Agenda, **Notes**, Decisions, Actions | |

## Issues

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/issues` | query below | `{items: Issue[], total}` |
| POST `/projects/{id}/issues` | IssueInput with `title`, `template?` | IssueDetail & `{sub_issues: {id, key, title, status_id}[], left_out: LeftOut[]}` |
| GET, PATCH, DELETE `/issues/{issue}` | IssueInput | IssueDetail |
| GET `/projects/{id}/similar?title=&except=` | | `{id, key, title, status_id}[]` |
| POST `/issues/{issue}/move` | `{status_id?, after_id?, sprint_id?, done_reason?}` | Issue |
| POST `/issues/{issue}/restore` | | Issue |
| POST `/issues/{issue}/transfer` | `{project_id, status_id?, type_id?, done_reason?}` | Issue |
| POST `/issues/{issue}/duplicate` | `{title?}` | IssueDetail |
| POST `/issues/bulk` | `{ids, change: IssueInput}` or `{ids, action: "delete"\|"restore"\|"archive"}` | `{changed, failed: [{id, code, detail, missing?}]}` |
| GET `/projects/{id}/issues/archive-done?after_days=` | | `{count}`, how many issues `archive_after_days` would archive now with that value |
| POST `/projects/{id}/issues/archive-done` | `{status_id?, resolved_before?}` | as bulk |
| POST `/projects/{id}/issues/move-all` | `{from_status_id, to_status_id, done_reason?}` | as bulk |
| POST `/issues/{issue}/links`, DELETE `/issue-links/{id}` | `{kind, target, close?}`, target an ID or key | IssueLink |
| GET `/projects/{id}/issue-links` | | `{id, kind: "blocks"\|"relates"\|"duplicates", source_id, target_id}[]` |
| GET `/issues/{issue}/handovers` | | Handover[], newest first |
| GET, POST `/issues/{issue}/urls` | `{url, title?, kind?, state?}` (POST updates and returns the existing entry if the issue already has the address, including another spelling such as `www.`, a trailing slash, or `/files`) | IssueUrl[] |
| PATCH, DELETE `/issue-urls/{id}` | `{title, state}` | IssueUrl |
| POST `/issues/{issue}/claim`, `/projects/{id}/claim` | `{due_date?}` or none | Claim |
| POST `/issues/{issue}/agent/approve`, `/issues/{issue}/agent/resend`, `/issues/{issue}/agent/take-back` | | Issue |
| POST `/issues/{issue}/agent/stop` | | Issue (also stops a single open job on a finished or differently assigned issue, refusing with 409 `ambiguous` naming stoppable jobs when several are open; since 2.2, an agent not named in `works_for_agents` or above in the team receives 403 `forbidden`) |
| GET `/issues/{issue}/runs` | | AgentRun[] (`from_job: true` when started by a runner job key), newest first |
| PATCH `/issues/{issue}/run` | `{line?, url?}` | AgentRun |
| POST `/issues/{issue}/questions` | `{body, explanation?, options?: string[], to_user_id?, to_user_ids?: string[], wait_for?: "one"\|"all"}` or `{plan}` | Question |
| POST `/projects/{id}/questions` | `{body, explanation?, options?: string[], to_user_id?, to_user_ids?: string[], wait_for?: "one"\|"all"}` | Question (401 without sign-in; standalone, visible only to the asking side, the receivers and their agents, and for reading to admins of the workspace) |
| GET `/questions/{id}` | | Question (404 for standalone questions if caller is not one of the two people, their agents or an admin of the workspace) |
| POST `/questions/{id}/seen` | | Question (marks `seen_at`/`seen_by` once when a caller who may answer opens it; asker ignored) |
| POST `/questions/{id}/answer` | `{answer, ask_back?}` | Question |
| POST `/questions/{id}/agent-answer` | `{answer, ask_back?, to_person?, to_user_id?}` | Question (401 without sign-in; 403 unless authorized agent) |
| POST `/questions/{id}/agent-plan` | `{decision: "approve"|"send_back"|"pass_on", note?}` | Question (401 without sign-in; 403 unless agent strictly above) |
| POST `/issues/{issue}/agent-messages` | `{to, text, waits?}` | MessageAgentResult (401 without sign-in; 403 unless agent) |
| POST `/questions/{id}/note` | `{text}` | Question (adds a text and tells the other side; `state` and `waits_for_asker` stay) |
| POST `/questions/{id}/withdraw` | | Question |
| POST `/questions/{id}/approve`, `/questions/{id}/send-back` | `{text}`, not needed to approve | Question |
| POST `/projects/{id}/issues/plan` | `{issue: IssueInput, plan: PlannedIssue[]}` | `{already_created: boolean, issues: {ref, id, key, title, status_id, standard_missing}[]}` |
| GET `/projects/{id}/issue-templates` | | IssueTemplate[] |
| POST `/issues/{issue}/template` | `{name}` | IssueTemplate |
| PATCH, DELETE `/issue-templates/{id}` | `{name, is_default}` | IssueTemplate |
| POST `/undo` | `{action_ids}` | `{changed: {id, key, fields: string[]}[], skipped: {id, key, field, reason, by}[]}` |
| GET, POST `/issues/{issue}/time` | `{note, started_at, seconds}` or `{note, start: true}` | TimeEntry[] |
| POST `/time/{id}/stop`, PATCH, DELETE `/time/{id}` | `{note, started_at, seconds}` | TimeEntry |

List query: `project_id`, `key`, `q`, `status_id`, `category`, `type_id`, `priority`, `assignee_id`
(`none` and `me` work), `label_id`, `sprint_id` (`none`, `active`), `parent_id` (`none`), `release_id` (`none`),
`field.FIELD_ID`, `field_from.FIELD_ID`, `field_to.FIELD_ID`, `field_empty.FIELD_ID`, `due_from`, `due_to`, `due_date`
(`none`, `any`), `start_from`, `start_to`, `start_date` (`none`, `any`), `standard` (`incomplete`, `complete`),
`ready` (`true`), `blocked` (`true`, `false`), `agent_state` (a state or `none`), `updated_since`, `activity_since`, `created_from`, `created_to`, `finished_from`, `finished_to`,
`reporter_id` (`none`, `me`), `archived`, `deleted`, `sort`
(`rank`, `created`, `updated`, `due`, `priority`, `title`, `number`), `order` (`asc`, `desc`),
`limit` (default 200, at most 5000), `offset`.
Multi-value filters are comma separated.

- Values of one filter are alternatives, and all filters must match. A leading `!` turns a
  multi-value filter around: `status_id=!A,B`. In `field.FIELD_ID`, a comma inside a value is
  written `\,`.
- Custom fields: `field.ID` takes values of every type. `select`, `multi_select`, `number`, `date` and `checkbox`
  compare the whole value (`false` also finds issues without one), `user` takes IDs and `me`, `text` and
  `url` find values that contain the text, where A to Z match in both cases. `field_from.ID` and
  `field_to.ID` are a range for `number` and `date`, both ends included. `field_empty.ID=true` finds issues
  without a value, `false` those with one. A field finds only issues of its project.
- `due_date=none` and `start_date=none` find issues without the date, `any` those with one.
- `updated_since` compares only `issues.updated_at` (changes to the issue itself and its URLs). `activity_since` finds issues updated or with recorded activity at or after the given Unix ms time: edits, comments (created, edited, resolved, or deleted), agent messages, questions and plans, handovers, reviews, links, files, and status/agent events. Time entries do not count.
  `standard=incomplete` finds issues with something in `standard_missing`, `complete` all others.
- `created_from` and `created_to`, `finished_from` and `finished_to` are days in the time zone of the caller, both included.
  The latter find only issues that are done.
- `ready=true` finds what somebody can take now: category `todo` without `waits_for_person`, no assignee, not blocked, nothing
  in `standard_missing` (a missing assignee does not count), not archived, and no epic. `blocked=true` finds issues with a holding blocker
  (unresolved, without all linked pull requests merged into their repositories' default branches; blockers without a pull request or with only closed ones still hold).
  As in `blocked` of an issue, one that the caller cannot read does not count. For an agent, an issue that somebody without
  write rights wrote at GitHub is not `ready`.
- `q` matches words of the title and description, a key, or an exact issue number (`213`, `#213`).
  `key` takes up to 100 current or former keys and also finds archived issues; use it to draw mentions.
  A mention without a result stays plain text.
- Archived and trashed issues are left out. `archived=true` and `deleted=true` return only them.
- Without `order`: `rank`, `title` and `number` ascending, `created` and `updated` newest first,
  `due` earliest first, `priority` most urgent first. Issues without a due date come last.
  Ties go by `rank`, then ID.

```ts
IssueInput = {title, description, file_id?, type_id, status_id, priority, assignee_id, parent_id, sprint_id, repo_id, repo_none, estimate, start_date, due_date,
  recurrence, label_ids: string[], add_label_ids: string[], remove_label_ids: string[], fields: {[field_id]: value},
  release_ids: string[], archived: boolean, revision, page_id, handover: {done, not_done, location, watch_out}, done_reason}
Issue = {id, project_id, number, key, type_id, parent_id, status_id, sprint_id, repo_id: id|null, repo_none: boolean, active_branch: string, title, priority: "none"|"low"|"medium"|"high"|"urgent",
  assignee_id, reporter_id, estimate, start_date, due_date, recurrence, agent_state: null|"needs_approval"|"queued"|"working"|"not_started"|"quiet"|"waiting"|"stopped",
  open_question: null|"question"|"plan", agent_seen_at, rank, revision, resolved_at, archived_at, deleted_at, created_at, updated_at,
  label_ids: string[], fields: {[field_id]: value}, comment_count, blocked: boolean, child_count, child_done_count,
  checklist_total: number, checklist_done: number, pull_request_state: null|"open"|"draft"|"merged"|"closed",
  build_state: "running"|"passed"|"failed"|null, standard_missing: StandardMissing[],
  epic_id: id|null, run_started_at: time|null, run_line: string, plan_person: boolean,
  waits_for: null|"question"|"plan"|"approval"|"not_started"|"quiet"|"status", waits_since: time|null, waits_for_you: boolean}
IssueDetail = Issue & {description, imported_name: string|null, urls: IssueUrl[], code: IssueCode[], release_ids, links: IssueLink[], children: Issue[], parent: Issue|null,
  pages: {id, title, space_id, origin}[], files: File[], watching: boolean, seconds_spent,
  seconds_taken: number|null, handover: Handover|null, handover_count: number,
  question: Question|null, plan: Question|null, run: AgentRun|null, run_count: number, job: AgentJob|null, review: IssueReview|null, merge_hold?: IssueMergeHold|null, error: IssueError|null, stop: {by: id|null, at: time, handover: boolean}|null,
  github: IssueGitHub|null, outside: boolean, report: IssueReport|null}
IssueMergeHold = {pr_number: number, head_sha: string, kind: "release"|"reason"|"follow"|"retry"|"exhausted"|"stopped",
  reason?: string, wait_release_id?: id|null, wait_release_name?: string, held_by?: id|null, held_at?: time|null,
  next_wake_at?: time|null, auto_tries: number, max_auto_tries: number}
Handover = {id, issue_id, author_id, imported_name: string|null, done: string, not_done: string, location: string, watch_out: string, created_at, outside?: boolean}
Question = {id, issue_id: id|null, project_id: id|null, kind: "question"|"plan", asked_by, imported_name: string|null, body: string, explanation: string, options: string[],
  state: "open"|"answered"|"withdrawn"|"closed", answer: string|null, approved: boolean|null, answered_by, answered_name: string|null, for_person: boolean, passed_on_by: id|null, to_user_id: id|null, wait_for: "one"|"all", receivers: QuestionReceiver[],
  holds: boolean, waits_for_asker: boolean, seen_at: time|null, seen_by: id|null, closed_reason: null|"issue_finished"|"issue_taken"|"agent_stopped"|"agent_removed"|"imported", texts: QuestionText[], comment_id, created_at, closed_at,
  delivery?: QuestionDelivery, outside?: boolean}
QuestionReceiver = {user_id: id|null, seen_at: time|null, seen_by: id|null, answer: string|null, answered_by: id|null, answered_at: time|null, comment_id: id|null, delivery?: QuestionDelivery}
QuestionDelivery = {state: "no_session"|"unopened", tries?: number, reason?: "no_hook"|"asleep"|"no_connection", program?: string, last_used_at?: time, hook_supported?: boolean, next?: string}
QuestionText = {id, question_id: id, author_id: id|null, imported_name: string|null, body: string, created_at}
AgentRun = {id, issue_id, agent_id, program: string, started_at, last_seen_at: time|null, ended_at,
  result: null|"done"|"review"|"given_back"|"taken_back"|"stopped"|"replaced", line: string, line_at: time|null, url: string, usage: RunUsage|null, from_job: boolean}
RunUsage = {tokens: number, input: number, cache_write: number, cache_read: number, output: number, lines: UsageLine[]}
IssueTemplate = {id, project_id, name, title, description, type_id, priority: "none"|"low"|"medium"|"high"|"urgent", assignee_id, estimate,
  label_ids: string[], fields: {[field_id]: value}, sub_issues: string[], left_out: LeftOut[], is_default: boolean, created_by, created_at, updated_at}
LeftOut = {field: "type"|"assignee"|"label"|"field", name}
PlannedIssue = IssueInput & {ref: string, parent: string, blocked_by: string[]}
IssueLink = {id, kind: "blocks"|"blocked_by"|"relates"|"duplicates"|"duplicated_by", issue: Issue}
IssueUrl = {id, issue_id, kind: "link"|"pull_request", url, title, state: null|"open"|"draft"|"merged"|"closed", created_by, created_at, title_outside?: boolean}
Claim = {issue: IssueDetail, already_held: null|{since, key: string|null, this_key: boolean, seen_at}}
TimeEntry = {id, issue_id, user_id, imported_name: string|null, note, started_at, ended_at, seconds}
```

- New issues: the type is the first `standard` one, the status the first `todo` one, or else
  the first that is not `done`. `page_id` on create links the issue to the page it was made
  from; the caller must be able to read that page.
- Levels: an epic has no parent, a subtask needs one, and a parent is in the same project.
- `template` is the ID or name of an issue template of the project. What is given beside it wins, also when it is empty. The issues
  below it are made in the same step, all or none, and are in `sub_issues`; one that lacks what the project asks for waits in the
  backlog, without an agent, and people hear of the whole once. A template that does not exist is 422 `invalid`, and nothing is made.
  Whoever the description mentions is told each time, as with every new issue, and the texts of the issues below tell nobody.
  `left_out` names what the template had and what is gone or no longer allowed, with an empty `name` for an assignee whose account was
  deleted. Without `template` both lists are empty, also where the project has a default one: only the form of the web app starts with that.
- An issue template holds the title, description, type, priority, assignee, labels, estimate and custom fields of an issue and of all
  issues below it, at most 50 of those. Status, dates, sprint, releases, comments, relations and files are not kept: a picture
  in a text becomes its description, and the link to a file its name. POST `/issues/{issue}/template` with the `name` of one that is
  there, whatever its case, replaces it. A project has at most 50, whose texts have at most 1,000,000 bytes together; one more is 422 `invalid`. `sub_issues` of a template are the titles of the issues below.
  `is_default` needs manage and a template without them, so an issue with some cannot replace the default one (422 `invalid`), and at
  most one template of a project has it. A type that is gone gives way to the first one of its level, or else the first `standard`
  one. What was made from a template does not follow it.
- `label_ids` replaces the whole set. `add_label_ids` and `remove_label_ids` change only the
  labels they name and cannot be sent together with it.
- `handover` in a request adds a note for whoever goes on with the issue: what is `done`, what is
  `not_done`, the `location` (branch, pull request, files) and what to `watch_out` for, in Markdown. One part is enough.
  Every note stays. `handover` in an answer is the newest one and `handover_count` counts all.
- Bulk takes at most 500 IDs and changes each issue on its own. Issues the caller cannot
  change are in `failed`. `title`, `description`, `revision`, `page_id` and `handover` are refused. A due date for
  many issues is `change: {due_date}`, and `""` clears it.
- `archive-done` archives every issue of the project whose status category is `done`, only those in
  `status_id` or resolved before a timestamp when given. `move-all` moves every issue of one status to
  another, in their order. Both leave out archived and trashed issues, have no limit of 500,
  need write, and otherwise work like bulk: each issue on its own, with transitions, standards and history.
- `similar` has up to three open issues of the project whose title is close to a new one, the closest first. It is a hint
  while somebody writes, and nothing is refused because of it. Two words in common make a good part of one of the titles, or one
  that hardly any other issue has. A word counts less the more open issues have it, and words such as `add` or `fix` next to nothing, so
  `Fix the login page` and `Fix the settings page` are not similar. Words count as the same when they begin alike, so `page` finds `pages` and `sayfa` finds
  `sayfası`; accents, dotted and dotless i and words such as `the` do not matter. Titles with different numbers are not similar.
  `except` is the ID of an issue to leave out.
- `close: true` with the kind `duplicates` or `duplicated_by` also finishes the duplicate, in the same step: with the first `done`
  status that the caller may give it. It needs write for that issue and read for the other one. Missing dates and the rules before done do not stand in the
  way, because the work goes on in the other issue, and one that repeats does not repeat again. When it is done already, only the
  link is made; when it was linked already, it is only finished. Where no `done` status is allowed, nothing changes (409 `transition`).
  The other issue can be done already, but it cannot be in the trash (409 `deleted`), nor one that was itself finished as a
  duplicate of this one, directly or by way of others (409 `duplicate_circle`): then no work would go on anywhere.
  A key cannot remove such a link while the duplicate is finished by it (409 `wrong_state`). It opens the issue again first.
  The same holds for deleting the other issue.
- `rank` is one order for the whole project; columns and lanes show slices of it. Without
  `after_id` the place stays, `""` is the front of the project, and an ID means directly
  after that issue, whatever its status. If that issue is gone, the rest of the move is
  still done.
- An issue without an assignee is assigned to the agent that gives it a status of the category
  `in_progress`, on creating too, unless the request has `assignee_id` (`""` for nobody).
- An issue without a start date that enters the category `in_progress` from another one starts that day,
  in whatever way it gets there: a change, a move, in bulk, on creating, as a copy, in another project, or
  because its status changed category. The day is that of the caller's time zone, and for an agent that of its
  owner. The history names it as an event `start_date` of `via: "system"`. A start date that is there stays,
  and leaving `in_progress` takes nothing away. An import leaves the start date empty.
- `seconds_taken` is the time from when an issue was `in_progress` for the first time until `resolved_at`,
  by the clock and taken from the history. It is `null` for open issues, for those that were never in
  progress, and where the history does not tell: after an import of finished work, after a transfer before
  the first change of status, through a status that is deleted, or when a status of the project has come
  into or left the category `in_progress` since.
- Transfer needs write access to both projects, in the same workspace. Without `status_id`
  and `type_id` the ones with the same name are used, then the first of the same category
  or level. Subtasks move along; an epic that has children is refused (409 `in_use`).
  Sprint, releases, a parent that stays behind and custom fields without one of the same
  name and type are cleared, and so is an assignee without access. The old key keeps working. The history has the new
  status when it is of another category, and the new type when it has another name.
- Duplicate copies title, description, type, status, priority, assignee, parent, dates,
  estimate, labels and custom fields. Files used in the description are copied and their
  addresses changed. Comments, history, time, links, subtasks and `recurrence` are not
  copied, and no agent is started.
- `release_ids` are the releases that contain the issue. An issue can also join one by itself, see
  "Releases".
- `url` must be http or https. `state` is only for `pull_request` and is `open` unless given;
  `pull_request_state` is that of the pull request added last. `checklist_*` count the
  Markdown checkboxes in the description.
- `relates` is one link in both directions. `blocked` means an unresolved issue the caller can read blocks it without all of its linked pull requests (excluding removed or mention-only links) merged into their repositories' default branches (blockers without a pull request or with only closed ones still hold).
- `issue-links` of a project are those between two of its issues that are not in the trash. The
  source blocks or duplicates the target.
- `recurrence` is a number from 1 to 999 and a unit: `1d`, `2w`, `1m`, `1y`. Weeks may name days:
  `1w:mon,thu`. When the issue reaches `done`, the next one is created in the default
  status with the same title, description, type, priority, assignee, reporter, parent,
  estimate, labels and custom fields. Its due date is the next one in the future, and the
  start date keeps its distance, unless it was only set because the work began. A monthly issue for the 31st is due on the last day of a shorter
  month and on the 31st again after it, as long as nobody moves it to another date there. The rule moves to the new issue, so reopening the old one
  creates nothing. Without a date the next one counts from today in the caller's time zone, and for an
  agent in that of its owner. No agent is started for the copy.
- Assigning an issue to an agent, in any way, sets `queued` and writes `agent.assigned`. If the
  project asks for approval and someone other than the agent's owner assigned it, the state
  is `needs_approval` until the owner approves; to decline, change the assignee. Without a
  matching webhook the state stays `null`. `working` starts with the agent's first change or
  comment. An agent with a running job in the project that assigns an issue to itself holds it as
  `working` without approval or a second job, unless the project has `agent_approval` or the issue
  is from outside. `queued` becomes `not_started` after ten minutes. The state is cleared when the
  assignee changes or the issue is `done`, and open questions of the agent are closed then.
- A claim makes the caller, a person or an agent, the assignee and gives the issue the first status of
  `in_progress` that the transitions allow, in one step, so that of two calls at once only one gets
  the issue. That of a project takes the issue that is `ready` and first by priority, due date and
  `rank`, or answers 409 `none_ready`. `due_date` is set where the issue has none.
  When the first one lacks nothing but a due date that the key has to give, or cannot have the given one, the
  answer is 422 and `detail` begins with its key.
  - An issue that somebody else has is 409 `held`, with their name and since when in `detail`. One
    that the caller's account already works on is no error: `already_held` says since when and
    through which key, because another session of the same account can be at it. If it is not in
    progress yet, it is now.
  - In a project with `agent_approval` an agent can claim only what was approved for it, otherwise
    409 `approval_needed`. The same holds everywhere for an issue that somebody without write rights wrote at GitHub: a
    person assigns it, or approves that the agent takes it. That also goes for a copy of such an issue (`outside`), and for an
    agent that gives it a status of the category `in_progress` in another way. A claim of a finished or archived issue is 409 `wrong_state`.
- `agent_seen_at` is the agent's last sign of life: any call through one of its keys that reads or
  changes the issue, written at most once a minute. After `agent_quiet_minutes` without a non-usage call
  by any of the agent's keys in the workspace, `working` becomes `quiet`, `agent.quiet` is written in the
  issue history without notifying per issue, and each responsible person (the reporter, or the people who
  manage the project when no person reported it) gets one project-level `agent.quiet` inbox entry per agent
  and project (`old_value` holds the count, `new_value` the agent ID). More issues in the same silence update
  that entry even when read; a new entry follows only after a sign of life in between. While the agent stays
  active elsewhere in the workspace, an untouched issue becomes `quiet` after four times `agent_quiet_minutes`
  without a notice (and is included and told if the agent later falls silent everywhere). The next sign makes
  it `working` again without a word.
  `waiting` stays until the question is answered or taken back, and the time without a sign starts anew then. So it does when
  the issue leaves a status that waits for a person, or a status of the project loses that mark.
  While an issue has such a status, `agent_state` is null in place of `working` and `quiet`, also in the filter. The agent
  keeps the issue, and its state is back when the issue leaves that status, whoever moves it.
- Every list of issues says who works and what waits, so nobody has to ask for each issue: `run_started_at` and `run_line` are
  `started_at` and `line` of the open run, and null and empty without one. `waits_for` is why an open issue cannot go on without a person, with
  the words and the order of `reason` in `needs-you`, and `waits_since` when that began. `waits_for_you` says that it is in `needs-you`
  of the caller, and is never true for an agent. Everybody who can read the issue sees the reason; an `approval` is one also for those
  who cannot give it. A run goes on while its agent waits for an answer, so an issue can have both. Issues that are
  finished, archived or in the trash, and those of archived projects, wait for nobody.
- `epic_id` is the nearest epic above an issue, however many others are between, also when a filter leaves those out. It is null for an epic.
- An agent that needs a decision asks one question on the issue it has, with two to four ready answers
  (`options`, 200 characters each), up to 1,000 characters for the question and 4,000 for the `explanation`, both in Markdown.
  When `to_user_id` or `to_user_ids` is set, `options` may be omitted or empty (stored as `[]`) to ask an open question answered with text; without a receiver, two to four ready answers stay required, and one option or more than four is always refused.
  Its state becomes `waiting`, `agent.asked` is written, and those hear of it who are told about a quiet
  agent, and whoever the question mentions. An optional `to_user_id` (or `to_user_ids`, up to 10 entries; both together are refused with 422 `invalid`) names active human members who can write in the project, or on ask active connected program agents (`agent_type: "program"`) that can read the project when their owners are active and can write in the project (stored as each owner's ID so the owner or any of their agents may answer; runner agents are refused naming `message_agent`, and passing on stays for people only). One receiver without access refuses the whole call naming that receiver (only what the caller wrote for accounts outside the workspace or project), writing nothing. Duplicates and an agent with its owner count once; when one receiver remains, the question is stored as a single-receiver question (`to_user_id` set, `receivers: []`, `wait_for: "one"`). With two or more receivers, `to_user_id` holds the first, `wait_for` is `"one"` (default) or `"all"`, and `receivers` holds one row per receiver (`seen_at`, `seen_by`, `answer`, `answered_by`, `answered_at`, `comment_id`, and `delivery` for unseen unanswered receivers instead of `Question.delivery`), while `Conversation` adds `to_ids`. A plan keeps one receiver (`to_user_ids` and `wait_for: "all"` are refused with 422 `invalid`). It sets `for_person`, sends `agent.asked` only to the receivers (without duplicate mention notifications), and restricts `needs-you` to them while at least one can still write in the project (and has not answered yet under `wait_for: "all"`, falling back to the usual rule if none remain eligible). Passing on a question (`agent-answer` with `to_person: true`) or plan (`agent-plan` with `decision: "pass_on"`) accepts `to_user_id` too, recording `agent.passed_question` or `agent.passed_plan` and notifying only the named person; passing on a question with several receivers is refused with 409 `wrong_state`. With `wait_for: "one"`, anyone who may answer a question for a person can still answer so absences do not block work; with `wait_for: "all"`, only receivers and their agents may answer (others get 403 `forbidden` naming who is missing and pointing to a comment on the issue, or `note` on a standalone question).
  - Only agents ask, and only the assignee; else 403 `forbidden`, 409 `held` or `wrong_state`. While a question is open
    another one is 409 `question_open`.
  - Only people with write access answer, and not with a key (403 `session_required`), with one of the `options` or any other text of up to 4,000 characters. The
    answer becomes a comment below a quotation of the question (`comment_id`), the state goes back to `working`, `agent.answered`
    is written, and the agent is woken as if it was assigned. With several receivers and `wait_for: "one"`, the first answer ends the question for all (clearing it from `needs-you`, notices, and wakes of the others, and recording it on the answering receiver's row when the answerer is a receiver or their agent); of two answers at once the second is 409 `wrong_state`. With `wait_for: "all"`, each receiver answers once (a second answer is 409 `wrong_state` pointing to `note`), the answer goes into that receiver's row (plus a comment on the issue), `questions.answer`, `answered_by`, and `comment_id` stay null while open, and the question leaves `needs-you`, waiting notices, and wakes of that receiver only (other receivers stay in `needs-you` and are not woken again). The asker is woken for each answer once (`question.answered` with `field: "partial"` while open, which wakes a holding runner job like an ask-back with one job and `reason: "answered"` without calling `recordAnswer` or setting `agent_state` to `working`). A person may correct their own agent's answer while open or after settlement, changing only their own row (unless it ended the question) and notifying the asker again (`question.corrected`). Receivers who are disabled, deleted, or lose write access are no longer waited for when an answer arrives; when the last missing one leaves afterwards, the asker withdraws. The last eligible answer ends the question normally and populates `questions.answer`, `answered_by`, and `comment_id`; two last answers at once are serialized by the question row lock so exactly one ends it.
  - With `ask_back` the text goes below the question (`texts`) and `waits_for_asker` is set for single-receiver questions. What the asking side writes then is always a reply: it turns the
    question round again and never ends it, whatever `ask_back` says. That side is the agent that asked, and when the question waits for somebody else also its
    owner and the other agents of that owner. The owner who asked their own agent back can still answer. With several receivers, asking back keeps `waits_for_asker: false` (so others can still answer), wakes only the asker with `question.asked_back` (starting a runner agent if holding), and does not increment the receivers' mailbox text count; when the asking agent then replies with `answer_question` (or the asker's owner when not a receiver), it never ends the question and wakes unanswered receivers. When the owner of the asker is a receiver too, their own words count as an answer.
  - The agent that asked can take the question back (`withdraw`, writes `agent.withdrew`, ending it for all receivers while keeping written texts and any answers already recorded in `receivers`). When the issue is taken back,
    finished or given to somebody else, its question is `closed` without an answer (keeping answers already in `receivers`).
  - `question` of an issue is the newest one, whatever became of it.
- With `plan`, up to 10,000 characters in Markdown, an agent says what it is going to do. That is a question of the `kind` `plan`: the
  issue is `waiting`, there is one open question or plan at a time, and the events are the same, with `plan`, `approved` or
  `sent_back` as `old_value`. An agent can hand in a plan for any issue it has.
  - People with write access approve it, with a `text` if they like, or send it back with a `text` that says what to change, and not with a key (403 `session_required`).
    `answer` refuses a plan. What they write becomes a comment, and both wake the agent. `plan` of an issue is the newest one that
    waits or was decided about, so not one that was taken back or closed, and `approved` says how it went.
  - For a type with `plan_first` an agent needs an approved plan before it can give the issue a status of the category `done`, one that waits
    for a person, or another one in progress, and before it can change the type: 409 `plan_needed`. That also holds for a new issue, for a
    row of a CSV that the agent imports, and for an issue in such a status that it gives this type or takes to a project that asks for one. A copy that the
    agent makes begins in the first `todo` status instead. It does
    not hold for an issue that the agent took before the switch was turned on. An issue without a plan cannot go to another project either,
    but it can be closed as a duplicate.
    One approved plan is enough for good, and Kura
    itself, such as with a merge, is not held back. What it does because of an agent is: `parent_done` after the last child that an agent finished, and
    a pull request that is opened for an issue that no person has.
- `stop` makes the agent of an open issue `stopped`, in any state but `needs_approval`. It keeps the issue, its open question is closed, `agent.stopped`
  is written, and nothing wakes it. Every change of that agent on the issue, under any of its names, is then 409 `stopped`, except an update with nothing but
  `handover`. So is what would change it from elsewhere: a transfer or deletion of its parent, a link from another issue or a page, and closing,
  releasing or deleting the sprint or release that it would leave. `stop` of the issue says who did it, when, and whether a note has come since.
  - Only signed-in people stop, and only they end it: with `resend`, `take-back`, another assignee or another status. With a key, or
    for another agent, that is 409 `held`. What Kura does by itself, such as with a merge, is not held back, but `parent_done` leaves a stopped issue open, and an
    opened pull request does not move it.
  - An issue assigned to an agent whose work is paused is `stopped` at once, unless its owner has to approve first. That sends no
    `agent.stopped` to webhooks, because nothing had begun. Until its owner lets it work again, approve and `resend` are 409 `agent_paused`.
  - Kura refuses what an agent writes. It cannot end the program.
- `runs` are the newest 50 times that an agent worked on the issue, and `run` the one that goes on. `run_count` counts all. Kura makes them from what it sees: a run begins with
  the first change of the agent and ends when the issue is finished (`done`), waits for a person (`review`), is given back, taken
  back or stopped, or when another session or agent takes it (`replaced`). A quiet run goes on. Two sessions with the same key are one run.
  The agent that has the issue can say in `line`, one line of up to 200 characters, what it is doing, and its program in `url`
  where the session is (https). Here a key speaks for the name that has the issue. That makes no event and tells nobody. `""` clears it. Both are words of a program, so show them as text.
- `resend` asks an agent again, from `queued`, `not_started`, `quiet` and `stopped`, and sets `queued`. `take-back`
  takes the issue from the agent in any state: no assignee, and back to the first `todo` status when it was in
  progress, whatever the transitions and standards say. Both need write. With `agent_take_back` the
  system does it when an agent has been silent everywhere for twice the time (or eight times while active
  elsewhere), and `quiet` for at least once the time. Any other approve, resend or
  take-back answers 409 `wrong_state`.
- When an agent leaves the workspace, also with its owner or a deleted account, or a project moves to a workspace without it, every issue it had not finished is taken
  back in the same way, and `agent.removed` is written before that with the agent as `old_value`.
- `/projects/{id}/issues/plan` makes an `issue` and up to 50 more of its `plan`, all of them or none, under the same rules as one alone. `parent` is
  the `ref` of an entry above, an ID or a key; without it the main issue, and `none` for no parent. `blocked_by` takes refs in any order, IDs and
  keys, at most 500 in all entries together. `parent_id` is refused in an entry. All that is wrong comes in one 422 `invalid`, whose `detail` has a line for each entry with every
  input that is wrong. What a rule says about a whole entry, such as the standard of its type, comes once its inputs are right. How an entry fits below
  a refused one is not checked, and the last line says so. The same call by the same account again makes nothing and answers with the same issues and
  `already_created: true`, while the main one is neither finished nor in the trash. Those that are in the trash meanwhile are left out. `file_id` is refused in `plan` (and in `/issues/bulk`). Whoever got one of
  the issues, and the owner of an agent that needs approval first, is told once (`issue.planned`),
  agents are asked to start as always, and mentions in the texts tell nobody.
- `/undo` takes back what the caller changed within the last hour, by up to 20 values of the header `Kura-Change`: status, priority, assignee, sprint, dates,
  labels and `archived`. It works by issue and field, and also takes back what Kura did because of the change. An issue that was closed as a duplicate is open again and repeats again, and keeps the link. An issue that
  is finished again has the `resolved_at` that it had, and is in the planned release that it had left. An agent that was stopped, or waited for approval, is
  so again: not asked to start, and the stop is by the caller, from now on. A field is skipped with a `reason`: `changed`
  again since (`by` says by whom), what it was is `gone`, an agent has `begun`, the next issue of a series is there (`repeated`), or
  `no_access`, which also counts for an archived project. `id` and `key` are empty for an issue that the caller can no longer see. The fields have the
  names of the history, such as `archived_at`. Labels go back one by one, so a skipped field can be in `changed` too. An unknown value is ignored. Transitions, standards and the rules before done are not asked again. An
  undo is a change like any other in the history and for webhooks, cannot be undone itself, and is refused with a key.
- Time: an entry has 1 second to 31 days and ends at most a day from now. Starting a timer stops the caller's running one. A running entry has
  `ended_at: null` and is not in `seconds_spent`. `ended_at` follows from `started_at` and
  `seconds`, which can be changed on finished entries. When an issue is archived or moved to the trash,
  in any way and with the subtasks that go along, or its project is archived, running timers on
  it are stopped at that moment, whoever started them, and their time is kept. Restoring does not
  start them again.

### Tokens of runs

Reports and run token totals count only `agent_job_usage` recorded by the server for jobs of the runner.
Runs of programs connected over MCP have `usage: null` and are not counted in reports.

| Method and path | Body | Answer |
|---|---|---|
| PUT `/usage` (deprecated; removed in 3.0) | `{session, runs: {id, lines: UsageLine[]}[]}` | `{saved: 0, refused: []}` |
| GET `/projects/{id}/usage` | | UsageReport |
| GET `/projects/{id}/usage/pulls?since=&until=` | | PullUsageReport |
| GET `/workspaces/{id}/usage` | | UsageReport |

```ts
UsageLine = {model: string, helper: boolean, input: number, cache_write: number, cache_read: number, output: number}
UsageReport = {runs: number, weeks: {start: date, runs: number, input: number, cache_write: number, cache_read: number, output: number}[],
  models: UsageShare[], agents: UsageShare[], epics?: UsageShare[], projects?: UsageShare[]}
UsageShare = {id: string|null, name, runs: number, input: number, cache_write: number, cache_read: number, output: number}
PullUsageReport = {since: time, until: time, valid_from: date, valid_from_version: string, older_jobs: int, merged_pulls: int,
  pulls: PullUsageModel[], standalone: PullUsageModel[], other_issues: PullUsageModel[]}
PullUsageModel = {model: string, jobs: int, input: number, cache_write: number, cache_read: number, output: number, per_pull?: PullUsagePerPull, kinds: PullUsageKind[]}
PullUsageKind = {kind: "build"|"review"|"review_changes"|"conflict"|"ci"|"merge"|"messages"|"lead_watch"|"other", jobs: int, input: number, cache_write: number, cache_read: number, output: number, per_pull?: PullUsagePerPull}
PullUsagePerPull = {jobs: number, input: number, cache_write: number, cache_read: number, output: number}
```

- `GET /projects/{id}/usage/pulls` breaks runner tokens in a project down by merged pull requests, model, and kind of job (`build`, `review`, `review_changes`, `conflict`, `ci`, `merge`, `messages`, `lead_watch`, `other`). Rewritten reasons (`resume`, `limit`, `retry`) recover their original kind where the database still keeps it: for `ignores_blockers` jobs with `pr_number`, the earliest matching `agent_pr_events` row (`ci`, `conflict`, `pr_comment`, falling back to the first `agent_job_inputs` row for those kinds); for `ignores_blockers` jobs without `pr_number`, carried `agent_job_inputs` rows (`input.created_at <= job.created_at`) in follow-up priority order (`review_changes`, `pr_comment` → `messages`, `conflict`, `ci`), and when none match, `other` for retried jobs (`reason = 'retry'` or `restarted_at` set) or `review_changes` otherwise; for standalone jobs, the first `agent_job_inputs` row (`lead_waiting`/`lead_stuck`/`lead_team_idle` → `lead_watch`, `message`/`talk_answer`/`talk_no_answer` → `messages`); and for other issue jobs, `self_assigned` first input → `build`. Everything that stays unknown, plus unrecognized reasons such as `release_ready`/`release_tag`, counts under `other` (never silently `build`). Different models are never added into one sum; each model has its own entry and `per_pull` averages (`jobs` rounded to 2 decimals, tokens rounded to the nearest integer).
- `since` (inclusive) and `until` (exclusive) are Unix ms timestamps; when omitted, `until` defaults to now and `since` to 7 days before `until`. Negative values, `since >= until`, and periods longer than 366 days return 422 `invalid`.
- Job start time is `COALESCE(first_started_at, started_at, created_at)` so limits and interruptions keep a job at its original start time for pull-request matching, period filtering, and `older_jobs`. `pulls` counts merged pull requests (`git_changes.state = 'merged'`, `merged_at` in `[since, until)`, linked via `agent_pulls` or moving non-removed `git_change_issues` to non-trashed project issues) that have at least one matched runner job with rows in `agent_job_usage`, together with all matched jobs on those issues (including jobs started before `since`). Jobs with `pr_number` match that pull request; jobs without `pr_number` match the earliest merged pull request on the issue whose `merged_at` (with 999 ms grace for whole-second GitHub timestamps) is at or after the job start. Human-only merged pull requests without runner usage are excluded.
- `standalone` holds jobs with no pull request (`talk_id IS NOT NULL` or `issue_id IS NULL`) started in `[since, until)`, such as lead chat and lead watch, never divided by `merged_pulls`. Talk jobs are visible only to the owner of the agent and to the agent itself. `other_issues` holds issue jobs started in `[since, until)` that did not match a merged pull request in the period (including jobs begun after the merge).
- `valid_from` (`2026-12-28`) and `valid_from_version` (`2.5.4`) mark when runners stopped double-counting resumed chats; `older_jobs` counts how many jobs in the answer started before `valid_from`. Confined outside jobs receive 403 `outside_scope`.

- The four numbers are tokens and exclude each other: new `input`, what was written to the cache (`cache_write`), what was read
  from it (`cache_read`), and `output` with what the model thought. `helper` marks what helpers of the agent used. `tokens` of a run is
  the sum without `cache_read`, which is often ten times as much as the rest.
- PUT `/usage` is deprecated and will be removed in 3.0. It keeps the 64 KiB body limit, requires an agent key with scope `write` (else 403 `forbidden`), validates the legacy body (else 422 `invalid` or 413 `too_large`), stores nothing, emits no event, and answers `{saved: 0, refused: []}`.
- On `GET /issues/{issue}/runs`, a run started by a runner job returns `usage` summed from `agent_job_usage` for that job (all attempts and helpers). A run connected over MCP returns `usage: null`.
- The reports cover the last 12 weeks, as Flow does, by the week in which a job began (`COALESCE(started_at, created_at)`), include only jobs with rows in `agent_job_usage`, and leave out issues in the trash. Helper work counts toward the job and its model; a fallback program counts under its own model. Talks count toward the project, workspace, agent, model, and week, not toward `epics`, and only for the owner of the agent.
- `models`, `agents`, and `epics` or `projects` each split the same sum, most tokens first. In `models`, a job counts once for each of its models. The epic is the one that an issue has now; an `id` of `null` stands for issues without an epic and for deleted agents. For a workspace only projects that the caller can read are counted. Whoever can read an issue can read what it used; public pages never show it.

## Automations

A rule of one project: when something happens and the issue matches a condition, Kura
does what the rule says. Everybody who can write in the project may make, change, try
and switch on rules, agents too.

| Method and path | Body | Answer |
|---|---|---|
| GET `/projects/{id}/automations` | — | Automation[] |
| POST `/projects/{id}/automations` | `{name, trigger, actions, condition?, enabled?, after_rules?, max_per_hour?}` | Automation |
| GET `/projects/{id}/automations/{automation_id}` | — | Automation |
| PATCH `/projects/{id}/automations/{automation_id}` | any of them, and `revision?` | Automation |
| DELETE `/projects/{id}/automations/{automation_id}` | — | 204. Keys need the scope `delete` |
| GET `/projects/{id}/automations/{automation_id}/runs?state=&before=&limit=` | — | AutomationRun[], newest first |
| POST `/projects/{id}/automations/try` | the fields of a rule, or `{automation_id, ...}` | AutomationTrial. Changes nothing |

```ts
Automation = {id, project_id, name, enabled, trigger: AutomationTrigger, condition: {[name]: string}, actions: AutomationAction[], after_rules: boolean, max_per_hour: int,
  runs_as: id|null, runs_as_time_zone: string|null, created_by: id|null, off_reason: string|null, failures: int, next_run_at: time|null, last_run_at: time|null, revision, created_at, updated_at}
AutomationTrigger = {on: "issue.created"|"issue.changed"|"issue.resolved"|"issue.reopened"|"comment.created"|"issue.overdue"|"pull.merged"|"pull.failed"|"pull.opened"|"release.released"|"schedule",
  field?: string, from?: string[], to?: string[],   // issue.changed only
  by?: "people"|"agents",   // issue.created, changed, resolved, reopened and comment.created only
  author?: string,   // pull.opened only: GitHub login, or name[bot] for a bot account (such as dependabot[bot])
  every?: string, time?: string, date?: date}   // schedule only: 1d, 2w, 1m or 1w:mon,thu; HH:MM; the first day
AutomationAction = {do: "set"|"comment"|"create_issue"|"link"|"notify"|"start_agent",
  status_id?: id, type_id?: id, priority?: "none"|"low"|"medium"|"high"|"urgent", assignee_id?: string, sprint_id?: string, add_label_ids?: id[], due_in_days?: int,   // set and create_issue
  remove_label_ids?: id[],   // set
  title?: string, description?: string, child?: boolean,   // create_issue. With child it is below the issue of the run
  kind?: "blocks"|"blocked_by"|"relates"|"duplicates"|"duplicated_by", issue_id?: id,   // link
  to?: string[],   // notify: user IDs, "assignee", "reporter" or "managers"
  agent_id?: string,   // start_agent: an agent, or "assignee" for the one that has the issue
  text?: string}   // comment, notify and start_agent
AutomationRun = {id, automation_id: id, issue_id: id|null, issue_key?: id, title?: string, state: "queued"|"done"|"skipped"|"failed", reason: string, steps: {do: string, note: string, issue_id?: id}[],
  on: string, field?: string, actor_id: id|null, automation?: string, more?: int, depth: int, starts_at?: time, created_at, ended_at: time|null}  // automation: the automation that made the change that started it (actor_id is whose rights it used); starts_at: when a run begins that waits for a later hour
AutomationTrial = {days: int, matched: int, runs: int, issues: {issue_id: id, key: id, title, at: time}[], partly: boolean, note?: string}
```

- **Names.** Wherever an ID of a status, type, label, sprint, release, custom field, person
  or agent is asked for, its name works too. It is stored as the ID.
- **Trigger.** `field` is a field of an issue or `field:ID` (or `field:NAME`) for a custom one, and any field when
  absent: `title`, `description`, `type_id`, `status_id`, `priority`, `assignee_id`, `parent_id`, `sprint_id`,
  `estimate`, `start_date`, `due_date`, `label_ids`, `release_ids` or `links`. `from` and `to` are lists of values, of which one has to fit. For `label_ids`,
  `release_ids` and `multi_select` custom fields they are what was taken away and what was added. `none` means empty. An
  import starts no rule.
- **Condition.** The names and values of the issue list query, without those that choose the
  project or shape the list. `me` is whoever the rule acts for. It is judged when the run
  begins, a moment after the change. A `schedule` with a condition acts on each issue that
  matches, at most `max_per_hour` of them at once. Without one it has no issue, like
  `release.released` and `pull.opened`, and can only `create_issue` and `notify`.
- **pull.opened** fires once per same-repository pull request opened after the repository was
  connected, when its changed files are first read from GitHub (re-reads, edits, rebases, and
  reopens do not fire it again). Forks, outside pull requests, and pull requests tracked in
  `agent_pulls` (opened for Kura agent jobs) never match. `author` matches the GitHub account
  case-insensitively: a value ending in `[bot]` (such as `dependabot[bot]`) matches only a
  `Bot` account, and any other value matches only a non-`Bot` account. It takes no condition
  and has no issue (`create_issue` and `notify` only). `create_issue` appends the pull request
  link, author, any `.github/workflows/` paths touched (or a truncation warning if over 500
  files), and the scrubbed, link-neutralized title, branch, base, workflow file names, and
  description inside a randomized untrusted data block so pull request text cannot mention
  people or link pages and files; `notify` cuts the rule text first so the link and workflow
  warning always stay. Created issues are marked `from_outside_job`, so runner jobs started
  on them stay confined (an agent-owned rule cannot assign such a new issue directly to an
  agent; a person must own/enable the rule for that). When a run meets the hourly limit, a
  paused agent owner, an archived project, or the daily limit of agent starts, it waits in
  `queued` state instead of being skipped or switching the rule off. No extra GitHub App
  permission is needed.
- **issue.overdue** comes shortly after midnight for issues whose due date has passed since
  the rule was switched on. What was overdue before stays as it is. Of more than `max_per_hour`
  issues the rest waits for the next hours, and is left out when it is not overdue by then.
  While the agent is paused or the project archived they wait. Switching a rule off or giving it
  another trigger ends the runs that wait.
- **Texts.** `{{key}}`, `{{date}}`, and in the title of a new issue `{{title}}`.
- **Rights.** A rule acts for `runs_as`: the last one who changed what it does or switched it on.
  `runs_as_time_zone` gives only the IANA time zone it runs in (for an agent, its owner's), or
  `null` without `runs_as`.
  What they may do is asked at each run. A rule cannot delete, merge, release or change
  settings, and what the project asks for before an issue is done holds as for an API key.
  When they lose access, their account is disabled or the API key of the change is
  revoked, the rule is switched off. The key of a runner job ends with the job, so there
  only the agent has to stay. A program that signs in again on the same computer keeps its rules.
  A new password ends the programs that were connected in the browser, and with them their rules. It also ends a change of the address that was not confirmed yet.
- **Text from outside.** On an issue from GitHub, from an error report, or made by a job on
  one, a rule reaches as far as a job there would: the issue, those above and below it and what
  a person related to it. What it creates is marked in the same way. A run that is refused for this is `skipped`.
- **All or nothing.** The actions of a run are one change: when one is refused, none is made,
  and the run is `failed` with the number of the action and the reason.
- **Limits.** 50 rules in a project and 10 actions in a rule. More than `max_per_hour` runs (60 when
  not given, at most 500) or 5 failures in a row switch a rule off, and `off_reason` says why. A rule
  starts an agent at most 10 times within a day. That includes the reviewer agent, when the rule of an
  agent sets a review status; after the tenth, the lead or a manager hears that the review has to be started.
- **Chains.** A change by a rule starts others only when they have `after_rules`. What an
  agent changes that a rule started does start rules. Both count: after 3 in a row the
  chain ends. Only runner jobs are known by what started them. What a connected program changes, and
  what GitHub reports (`pull.merged`, `pull.failed`, `pull.opened`), begins a new chain.
- **Agents.** `start_agent` gives the issue to an agent and starts it, as an assignment by
  `runs_as` would: an approval that is needed stays needed. A comment or mention by a rule wakes no agent.
- **Jobs on text from outside** can neither read nor write rules (403 `outside_scope`).
- Kept are runs for 90 days, skipped ones for 7. Project managers hear of a new rule in their
  inbox (`automation.created`), and whoever a rule acted for when somebody else changes it
  or Kura switches it off (`automation.changed`, `automation.on`, `automation.off`, `automation.stopped`).
  `notify` arrives as `automation.notice` with the text in `new_value` and the name of the rule in `old_value`. No mails are sent for these.

## Comments, files, history

Each works for issues and pages: `/issues/{issue}/...` and `/pages/{id}/...`.

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `.../comments` | `?order=asc\|desc&since=` (Unix ms), or body `{body, parent_id?}` | Comment[] |
| PATCH, DELETE `/comments/{id}` | `{body, resolved}` | Comment |
| POST `.../files` | multipart field `file` | File |
| POST `/uploads/{token}` | raw bytes, no session or key | File & {markdown: string} |
| GET `/downloads/{token}` | no session or key; HEAD checks without using it | bytes |
| POST `/me/avatar` | multipart field `file` | Account |
| GET `/files/{id}`, DELETE `/files/{id}` | `?download=1` | bytes |
| GET `.../history` | `?limit=&before=` | Event[] newest first |
| PUT, DELETE `.../watch` | | 204 |

```ts
Comment = {id, issue_id, page_id, parent_id, author_id, imported_name: string|null, body, resolved_at, edited_at, agent_message: boolean, to_agent_id?: id|null, message_waits?: boolean, outside?: boolean, created_at,
  automation?: string}  // in lists: the automation that wrote it
File = {id, issue_id, page_id, uploaded_by, name, mime_type, size, created_at, url}
Event = {id, workspace_id, project_id, issue_id, page_id, actor_id, via: "web"|"api"|"mcp"|"import"|"system", kind, field, old_value, new_value, created_at,
  automation?: string,  // the automation that made the change; actor_id is whose rights it used
  old_key?: string, new_key?: string}  // current key of the linked issue in old_value or new_value, when readable and not trashed
```

Text is Markdown. People are mentioned as `[@Name](/u/USER_ID)`, pages as
`[Title](/p/PAGE_ID)`, and issues by writing the key, `NOVA-12`. Images point to
`/api/v1/files/ID`, and `/api/v1/files/ID#width=320` shows one 320 pixels wide.

- Raw HTML in Markdown is shown as text, never rendered. The one exception is `<u>underlined</u>`,
  written exactly so, without attributes. Links work with `http`, `https`, `mailto` and paths
  that start with one `/`; anything else is plain text. Images from other hosts are shown as links.
- A code block with the language `mermaid` is drawn as a diagram, up to 20,000 characters and 300
  connections. Its own theme, font and layout settings are ignored.
- A code block with the language `issues` in a wiki page is a live list of issues. Each line is `name: value`, with the names and
  values of the issue list query, where a comma stands between several values and `!` before them leaves them out. `sort` and `order`
  are possible as well, and `limit` up to 50, which is 10 without it. Not possible are `key`, `updated_since`, `activity_since`, `archived`, `deleted` and
  `offset`: with a line that cannot be read an error stands in place of the list, which names the line.

  ````
  ```issues
  project_id: PROJECT_ID
  category: !done
  assignee_id: me
  sort: due
  limit: 10
  ```
  ````

  The answers of the API have this text and not the issues. Whoever shows it asks for them with the rights of the reader, who is
  also `me`. Kura draws the first 20 lists of a page. In issues and comments it stays code.
- A quote with `[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]` or `[!CAUTION]` alone on its first line is
  a callout. In a list or another quote it stays a normal quote.
- A folded part is written exactly so, with empty lines around its text and `<details open>` when it
  starts open. The label is plain text. Folded parts are not in each other, in lists or in quotes; every
  other form of this HTML is shown as text:

  ```
  <details>
  <summary>Label</summary>

  Markdown

  </details>
  ```
- `/p/PAGE_ID#the-heading` leads to a heading of a page: its text in small letters, `-` for each space,
  without other signs, and with `-1`, `-2` for more headings with the same text. Letters of all alphabets
  stay, and a heading of only signs is `section`. A page opens at the top when it has no such heading.
- `imported_name` is set where an imported file named somebody who does not get the credit here, see
  "Import, export, calendar". Then `author_id` is null, as are `reporter_id` of an issue, `user_id`
  of a time entry and `updated_by` of a page. Show it as imported, because nobody has checked it.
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
  `agent.assigned`, `agent.approval_needed`, `agent.quiet`, `agent.asked`, `agent.answered`, `agent.withdrew`, `agent.stopped` and
  `agent.removed`; `issue.children_done`, when the last open child is finished, with an error code in `new_value` when the
  issue itself could not be; and `issue.planned`, with how many issues were made in one call in `new_value`. Three belong to a project and have a number in `new_value`: `repository.moved`, how many issues pull
  requests moved at once, `release.taken_over`, how many releases of GitHub from before the connection were taken
  over, and `issue.taken_over`, the same for its issues. They are in `/live`, and neither in the activity nor for webhooks. In `.updated`, `field` is the name used in the
  request (`archived_at` for archiving, `field:ID` for a custom field) and the values are IDs
  or text as stored. For `field: "links"`, an added link stores the other issue ID in `new_value`,
  while a removed link stores `<kind>:<issue ID>` in `old_value` from that issue's side
  (`blocks`, `blocked_by`, `relates`, `duplicates`, or `duplicated_by`; older entries hold a plain
  issue ID), and `GET /issues/{issue}/history` resolves readable, non-trashed keys in `old_key` and
  `new_key` (omitted for hidden or trashed issues). Changed descriptions and bodies are named without values. `recurrence_day` is only there: the 31 of a monthly
  issue in a shorter month, which a move to another date takes away. In
  `comment.created`, `new_value` is the comment ID, and in `issue.reopened`, `old_value` is the `resolved_at` that the issue had,
  when one issue was changed.

## Planning

| Method and path | Body | Answer |
|---|---|---|
| GET, POST `/projects/{id}/sprints` | `{name, goal, start_date, end_date}` | Sprint[] |
| PATCH, DELETE `/sprints/{id}` | same, `after_id` | Sprint |
| POST `/sprints/{id}/start` | `{start_date, end_date}` | Sprint |
| POST `/sprints/{id}/close` | `{move_open_to: sprint ID or ""}` | Sprint |
| GET, POST `/projects/{id}/releases` | `{name, notes, release_date, add?: string[], remove?: string[], add_done?: boolean}` | Release[], `Release & {skipped: string[]}` |
| GET `/projects/{id}/public-releases-preview?limit=&offset=` | | `{project: PublicReleaseProject, items: PublicRelease[], total}` |
| GET, PATCH, DELETE `/releases/{id}` | `{..., state, after_id, notes_from?: "github"}` | Release |
| POST `/releases/{id}/issues` | `{add: string[], remove: string[], add_done: boolean}` | `Release & {skipped: string[]}` |
| GET `/releases/{id}/notes` | | `{notes}` |
| GET `/releases/{id}/github-form` | | `{url, notes_left_out: boolean}` |
| POST `/releases/{id}/release` | `{move_open_to: release ID or "none"}` | Release |
| POST `/releases/{id}/tag` | `{repo?: string}` | ReleaseTag |
| POST `/releases/{id}/tag/stop` | `{note?: string}` | ReleaseTag |
| POST `/releases/{id}/tag/now` | | ReleaseTag |
| POST `/projects/{id}/releases/publish` | `{name, notes?, issue_keys?, release_date?, include_done?}` | `Release & {published: boolean, skipped: string[]}` |
| GET `/sprints/{id}/burndown` | | `{unit, total, days: [{date, remaining, ideal}]}` |
| GET `/projects/{id}/velocity` | | `[{sprint_id, name, committed, completed}]` |
| GET `/projects/{id}/flow` | | Flow |
| GET, POST `/workspaces/{id}/filters` | `{name, project_id?, query: object, is_shared}` | SavedFilter[] |
| PATCH, DELETE `/filters/{id}` | same | SavedFilter |
| GET `/workspaces/{id}/pinned-filters` | | PinnedFilter[] |
| PUT, DELETE `/filters/{id}/pin` | `{after_id?}` | |

```ts
Sprint = {id, project_id, name, goal, state: "planned"|"active"|"closed", start_date, end_date, started_at, closed_at, rank, issue_count, done_count, points, done_points}
Release = {id, project_id, name, notes, state: "planned"|"released"|"archived", release_date, released_at, issue_count, done_count,
  notes_from: "own"|"draft"|"github", change_count, git: ReleaseGit|null, tag?: ReleaseTag}
ReleaseTag = {repo_id: id, repo_name: string, tag_name: string, commit_sha: string, default_branch: string, state: "waiting_ci"|"announced"|"tagging"|"done"|"stopped"|"cancelled"|"workflow_blocked"|"refused", requested_by: id|null, requested_at: time, tag_at: time, ended_by: id|null, ended_at, end_reason?: string, end_note?: string, tagged_at: time|null, note?: string}
ReleaseGit = {tag, title, url, draft: boolean, prerelease: boolean, published_at, gone: boolean, other_notes, build_state: "running"|"passed"|"failed"|null, build_url, compare_url}
SavedFilter = {id, workspace_id, project_id, owner_id, name, query, is_shared}
PinnedFilter = SavedFilter & {count: number|null}
Flow = {from: date, weeks: {start: date, finished: number, created: number, seconds: number|null, is_open: boolean}[],
  finished: number, seconds: number|null, due: {kept: number, total: number},
  statuses: {id: string|null, name, seconds: number, issues: number}[], unknown: number}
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
  caller's time zone. `remaining` is the open sum at the end of the day, so issues added
  later raise it, and `null` for days to come. `ideal` falls evenly from `total` to 0.
- Flow covers the last 12 weeks, with or without sprints. Weeks begin on the first day of the week of the caller, days are
  those of their time zone, and `is_open` marks the present week. Every `seconds` is a median, and `null` where fewer than 5 issues
  tell it. The time is `seconds_taken` of the issues, counted in the week in which they were finished last. Archived issues count,
  epics and issues in the trash do not. `due` compares the due date that an issue has now with the day it was finished.
- `statuses` says how long the finished issues stood in each status, all stays added up, the longest first, without `backlog` and `done`
  and without those that fewer than 5 issues were in. An `id` of `null` stands for all deleted statuses. `unknown` is the number of
  finished issues that are left out of the times, or of a part of them: nobody saw their work begin, a status has changed its
  category since, or they stood in a status of another project, which is not told here. With more than 5,000 finished issues
  `from` is later: the first week that is complete, or a day when it is the present one. It never tells anything about a person.
- Velocity has the last ten closed sprints, oldest first. The counts of a closed Sprint cover
  the issues that stayed in it.
- `query` of a filter accepts the `query` keys of the issue list except `limit` and `offset` (plus `field.<id>`, `field_from.<id>`, `field_to.<id>`, `field_empty.<id>`, `view` and `group_by`), and the `*_id` keys without `_id` (`project`, `status`, `type`, `assignee`, `reporter`, `label`, `sprint`, `release`, `parent`) with names resolved to IDs on write within what the caller may see; `me` stays `me`, `none` and `active` stay as sent, a leading `!` and comma lists work, and `sprint`/`release` names need a project (from the filter's `project_id` or a single `project`/`project_id` in `query`). `category`, `priority` and `agent_state` are trimmed, lower-cased and validated against their allowed values (keeping a leading `!` and comma lists); `updated_since` and `activity_since` accept an RFC 3339 time or positive Unix milliseconds and are stored as milliseconds; `ready`, `archived`, `deleted` and `blocked` must be `true` or `false`; `due_date` and `start_date` must be `none` or `any`; `standard` must be `incomplete` or `complete`; `sort` and `order` accept the values of the issue list (`rank`, `created`, `updated`, `due`, `priority`, `title`, `number`; `asc`, `desc`); all of these are trimmed and lower-cased. `due_from`, `due_to`, `start_from`, `start_to`, `created_from`, `created_to`, `finished_from` and `finished_to` are trimmed and must be dates like `2026-01-31`. Unknown keys (including `limit` and `offset`) and invalid values are refused with 422 `invalid` naming the valid ones or form. Validation runs on write only, so filters stored earlier still list, open and accept a rename. Only the owner can change a filter. A filter with `project_id` is visible to people who can read that project.
- Pinned filters stand in the sidebar of the caller, at most 8 in each workspace, in their own order.
  `count` is the number of issues that the filter finds, without finished ones unless it names a `status_id` or
  `category`, and `null` when something it names is gone. `after_id` is the pinned filter to follow, `""`
  puts it first; without it a new one goes to the end. Unpinning needs no scope `delete`. A pin of a filter that
  is no longer shared, or whose project is archived, is not listed.

### Releases

A release is a version that you ship, and issues belong to it. An issue can be in several.

- Issues get into a release in three ways: with `release_ids` of the issue, with `/releases/{id}/issues`
  or `publish`, and by themselves. A new release can start with some: `add` and `add_done` mean the same
  when it is created, and `remove` leaves finished issues out that `add_done` would take.
- By themselves only where the project has `release_auto`, which is off at first. Then an issue that
  becomes done, whatever way that happens, and is in no release joins the next planned one: the one with the
  earliest `release_date`, then the first in the list. Reopening it takes it out again, unless
  somebody chose the release or it is no longer planned. Issues that were done before are not added,
  nor are imported ones.
- `add` and `remove` have IDs or keys, at most 500 each. `add_done` also adds every finished issue of the
  project that is in no release and not archived, as the list query `release_id=none&category=done` finds
  them; it needs a `planned` release (409 `wrong_state`). An issue that is added by hand leaves other
  planned releases that it had joined by itself. `skipped` has the ones that are not in the project, are in the
  trash or cannot be seen by the caller; they are no error.
- `release` is for a `planned` release (409 `wrong_state`). `move_open_to` says where its open issues
  go: another planned release of the project, or `none`. Without it they stay.
- When a release becomes `released` for the first time, by any of these ways, `released_at` is set, and
  `release_date` too if it has none: the present day in the caller's time zone. If `notes` are
  neither sent nor there, they become the draft that `/releases/{id}/notes` gives: its finished
  issues, one line each with key and title, below the names of their types.
- `publish` is for builds and agents, and an API key with the scope `write` may use it. It takes the
  release with this name, or else the only one of the same version (`1.4`, `v1.4` and `1.4.0` are one), or
  creates it, adds the issues, with `include_done` like `add_done`, and releases it. When it was released before,
  nothing changes and `published` is `false`, so it can be repeated. One that was archived without being released
  answers 409 `wrong_state`.
- Issues can still be added and removed by hand after the release, to correct it.

Where a project follows the releases of a GitHub repository, they come by themselves. Kura only reads there.

- One that is published at GitHub releases the planned release that it means: the one named like its tag, then the
  only one of the same version (`1.4`, `v1.4` and `1.4.0` are one), then the one named like its title. Otherwise
  it becomes a release of its own, named by its tag. With `release_auto` such a one gets the issues that were
  finished since the release before and are in none. A draft is a `planned` release. When it gets another
  tag or title, it is matched anew, and the one that it no longer means stays planned.
- `git` is what GitHub says, or `null`. `gone` means that it is no longer there, and nothing else changes here
  then. A pre-release never collects finished issues. `compare_url` is `null` until the code was read.
- The date is the day on which it was published, in the time zone of the person who connected the repository (for an
  agent that of its owner, `UTC` when that person is gone). It is decided once: when the person changes the time zone
  later, only releases that come after that go by the new one. Another `release_date` is refused with 409 `from_github`.
- `notes_from` says who wrote the notes: somebody here (`own`), Kura from the finished issues (`draft`), or
  `github`. Only the last two follow GitHub. When somebody wrote others here, `other_notes` has those of GitHub,
  and a PATCH with `notes_from: "github"` takes them. Emptying the notes does the same. 409 `not_on_github` when
  there are none.
- One that was deleted here does not come back by itself.
- `publish` also finds the release that GitHub has under this tag or one of the same version. When GitHub was first,
  `published` is `false`, and the given issues and notes are still added. The date stays that of GitHub.
- `change_count` is the number of merged pull requests and commits in a release that came out.
- `github-form` is the address of GitHub's own form with tag, title, branch and notes filled in, for a planned
  release (409 `wrong_state`, or `not_connected`). Notes that are too long for an address are left out.

```sh
curl -fsS https://kura.example.com/api/v1/projects/PROJECT_ID/releases/publish \
  -H "Authorization: Bearer $KURA_KEY" -H "Content-Type: application/json" \
  -d '{"name": "1.4.0", "issue_keys": ["NOVA-12", "NOVA-15"]}'
```

The release settings of a project have a complete GitHub Actions workflow with this call to copy.

### GitHub

A workspace connects GitHub accounts, and a project then follows repositories of them. Existing reader tokens stay read-only; the GitHub App manifest asks for `contents: write`, `pull_requests: write`, and `actions: read` for runner jobs and CI failure logs.

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/git-accounts` | | GitAccount[] |
| POST `/workspaces/{id}/git-accounts/app` | `{organization?}` | `{action, manifest}` |
| GET `/workspaces/{id}/git-accounts/token` | | `{url}` |
| POST `/workspaces/{id}/git-accounts/token` | `{token}` | GitAccount |
| DELETE `/git-accounts/{id}` | | 204 |
| GET `/git-accounts/{id}/repos` | | GitRepoChoice[] |
| POST `/projects/{id}/repos/preview` | `{account_id, external_id}` | RepoPreview |
| GET, POST `/projects/{id}/repos` | `{account_id, external_id, branch?, follows_releases?, release_source?, take_past?, opened_status_id?, merged_status_id?}` | ProjectRepo[] |
| GET `/projects/{id}/repo-addresses` | | ProjectRepoAddress[] |
| POST `/projects/{id}/repo-addresses` | `{address}` (owner/name or URL on any host; project manage, API keys allowed with `write`, max 50, max 300 bytes) | ProjectRepoAddress |
| DELETE `/projects/{id}/repo-addresses/{address_id}` | (project manage, API keys allowed with `write` and `delete`) | 204 |
| PATCH, DELETE `/project-repos/{id}` | `{branch, follows_releases, release_source, take_past, follows_issues, opened_status_id, merged_status_id}` | ProjectRepo |
| POST `/project-repos/{id}/read` | | ProjectRepo |
| POST `/project-repos/{id}/issues/preview` | `{state: "none"\|"open"\|"all", labels?, since?, make_labels?}` | GitIssuePreview |
| POST `/project-repos/{id}/issues` | same | ProjectRepo |
| GET `/projects/{id}/github-issues?state=&limit=&offset=` | `state` is `waiting` or `declined` | GitBox |
| POST `/github-issues/{id}/accept` | `{revision, comments?: {id, revision}[], type_id?}` | IssueDetail |
| POST `/github-issues/{id}/decline` | | 204 |
| POST `/github-issues/{id}/duplicate` | `{issue}`, an ID or key | 204 |
| POST `/github-comments/{id}/accept` | `{revision}` | 204 |
| POST `/github-comments/{id}/decline` | | 204 |
| GET, DELETE `/issues/{issue}/github` | | GitHubText |
| POST `/issues/{issue}/github/text` | `{title?: boolean, body?: boolean, revision}` | IssueDetail |
| GET `/projects/{id}/code`, `/releases/{id}/code` | | Code |
| POST `/changes/{id}/issues/{issue}` | | CodeChange |
| DELETE `/changes/{id}/issues/{issue}` | | 204 |
| GET `/git/github/created`, `/git/github/installed` | | redirect to the settings, with `?account=ID` or `?error=CODE` |
| POST `/git/github/{account}/events` | a message of GitHub | 204 |

```ts
GitAccount = {id, workspace_id, kind: "app"|"token", name, state: "pending"|"ok"|"expired"|"no_access"|"paused", state_at: number, expires_at: number|null,
  messages: boolean, last_message_at: number|null, repo_count: number, url: string|null, install_url: string|null, missing_permissions: string[], missing_events: string[], permissions_url: string|null, created_by, created_at}
GitRepoChoice = {external_id: number, name, private: boolean, archived: boolean, default_branch: string}
RepoPreview = {release_source: "releases"|"tags", releases: number, matched: number, added: number, drafts: number, prereleases: number,
  wider_readers: boolean, opened_status_id: string|null, merged_status_id: string|null}
ProjectRepo = {id, project_id, repo_id: string, connected_at: number, name, url, private: boolean, default_branch: string, branch: string|null,
  follows_releases: boolean, release_source: "releases"|"tags", opened_status_id: string|null, merged_status_id: string|null,
  opened_status_gone: boolean, merged_status_gone: boolean, past: "off"|"waiting"|"running"|"done", past_done: number, past_total: number,
  follows_issues: boolean, issues_past: "off"|"waiting"|"running"|"done", issues_done: number, issues_total: number,
  state: "ok"|"no_access", account_state: "pending"|"ok"|"expired"|"no_access"|"paused"|null, account_kind: "app"|"token"|null,
  missing_permissions: string[], missing_events: string[], permissions_url: string|null,
  messages: boolean, last_message_at: number|null, read_at, failing_since: number|null, last_error: string,
  build_state: "running"|"passed"|"failed"|null, build_url: string|null}
ProjectRepoAddress = {id, project_id, address: string, created_by: string|null, created_at: number}
GitIssuePreview = {issues: number, open: number, closed: number, known: number, comments: number, outside: number,
  labels: {name, color, issues: number, label_id: string|null}[], people: {login: string, issues: number, user_id}[],
  milestones: {title, issues: number, release_id: string|null}[], wider_readers: boolean}
IssueGitHub = {repo: string, number: number, url: string, author: string, follows: boolean, state: "open"|"closed", state_reason: string,
  closed_at: number|null, title_from: "github"|"own", text_from: "github"|"own", differs: boolean, refused: string|null,
  gone: "deleted"|"moved"|"hidden"|null, gone_at: number|null, waiting: number}
GitBox = {issues: GitBoxIssue[], total: number, more: number, later: {issue_id, key, title, text: boolean, comments: number}[]}
GitBoxIssue = {id, repo: string, number: number, url: string, title, body, revision, author: string, bot: boolean, labels: string[],
  state: "open"|"closed", place: "waiting"|"declined", comments: GitComment[], more_comments: boolean, decided_by: string|null, decided_at: number|null, created_at, changed_at: number}
GitComment = {id, url: string, body, revision, author: string, bot: boolean, place: "waiting"|"declined", comment_id: string|null, created_at, changed_at: number}
GitHubText = {title, body, revision, waits: boolean, comments: GitComment[], more_comments: boolean}
Code = {release_id: string|null, state: "none"|"waiting"|"listed"|"cut"|"unrelated"|"later", since: string|null, until: string|null, compare_url: string|null,
  build_state: "running"|"passed"|"failed"|null, build_url: string|null, changes: CodeChange[], related: CodeChange[],
  no_code: string[], comes_with: ComesWith[]}
ComesWith = {issue_id: string, release: ReleaseName}
ReleaseName = {id, name}
CodeChange = {id, repo_id: string, repo: string, number: number|null, sha: string|null, title, url: string, author: string, bot: boolean,
  state: "open"|"draft"|"merged"|"closed", build_state: "running"|"passed"|"failed"|null, build_url: string|null, merged_at: number|null,
  issues: CodeIssue[], hidden_issues: number}
CodeIssue = {id, project_id, key, title, status_id, resolved_at, release_ids: string[], found_in: "title"|"branch"|"text"|"address"|"hand",
  moves: boolean, refused: string|null, later: ReleaseName|null}
IssueCode = {id, repo_id: string, repo: string, number: number|null, sha: string|null, title, url: string, author: string, bot: boolean,
  state: "open"|"draft"|"merged"|"closed", build_state: "running"|"passed"|"failed"|null, build_url: string|null, merged_at: number|null,
  found_in: "title"|"branch"|"text"|"address"|"hand", moves: boolean, refused: string|null, url_id: string|null, release_id: string|null, title_outside?: boolean}
```

- An account is connected by an app of its own or by a token. For an app, a browser sends `manifest` as the
  only field, named `manifest`, of a form to `action`. GitHub creates the app, sends the person back to
  `created`, and then lets them choose repositories. `pending` is an app before that. `created` needs the
  browser that began, within an hour (`git_expired`). An app that works is not replaced (409
  `git_connected`).
- The app asks to read contents, pull requests, checks, statuses and issues, and nothing else. A token has to
  be a fine-grained one (`github_pat_...`), because all others could also write (`git_token_classic`). `token` answers the
  form for one with the rights filled in. A token gets no build results.
- Keys and tokens are stored encrypted and never in an answer. `expires_at` is when a token ends, `url` the
  page of the app and `install_url` where its repositories are chosen; a token has neither.
- `messages` tells whether GitHub was asked to send messages, which needs a `KURA_BASE_URL` with https. A
  message is checked by its signature and only makes Kura look at once. It looks every 5 minutes anyway.
- What connecting would do is in the preview: `matched` releases are in the project already, `added` ones
  would be new. `wider_readers` warns that titles of a private repository would be shown to more people.
- A repository is read by one account for all its projects. One that an app reads stays with it when somebody
  chooses it with a token.
- Several projects can use one repository, and one project several, but its releases come from one (409
  `git_releases_taken`). `take_past` takes over the releases from before; sending it again also brings back
  those that were deleted here. `past_done` of `past_total` says how far that is.
- What happened before `connected_at` moves no issue and tells nobody. It begins anew when the connection
  starts to follow releases or takes them from another source.
- `opened_status_id` and `merged_status_id` are where a pull request moves its issues, `""` leaves them. For new projects with automated team merging (`agents_merge` other than `person`), `merged_status_id` defaults to the project's first `done` status when omitted (`POST /projects/{id}/repos`) and is offered in `RepoPreview`; existing projects leave it empty. Their
  `_gone` says that the status was deleted, and then nothing moves.
- `branch` is `""` for the default one. All projects of the repository share it, so changing it needs manage on
  the workspace.
- `failing_since` is when reading began to fail, and `last_error` is empty for those who cannot manage the
  project. `account_state` is `null` when the account was disconnected.
- Disconnecting an account deletes its key or token at once. What was read stays, there and when a repository
  is disconnected. The app itself can only be deleted at GitHub.
- When another project goes on reading a repository, the one that was disconnected, or moved to another workspace, gets
  nothing new from it: a pull request that changes later leaves the `code` of its issues, keeps its entry in `urls` as
  it was, and has only its number as the title in the lists of releases. Results of builds are gone. An issue that moves to a
  project without the repository keeps the entry in `urls` as it was too.

Pull requests and commits are linked to the issues that they are about.

- One entry of `Code` is a merged pull request, or a commit on the branch that came without one. Everything after
  the last final release belongs to the next planned release, or stands alone in `/projects/{id}/code`. When a
  release comes out, its list is written once: from the version before it, by number and not by date, to its
  tag. A pre-release counts from the version before it, and is listed anew when it becomes final.
- `state` says why there is no list: `none` when the project follows no releases, or the release is not at GitHub
  or from long before the connection; `waiting` while it was not read; `unrelated` when there is no common
  history; `later` when the code goes to a planned release before this one. With `cut` there are more than 2,000,
  and `compare_url` shows all.
- These link a change to an issue: its key in the title, in the first line of a commit, or in the name of the
  branch, there also in lower case; in other texts only behind `closes`, `fixes`, `resolves` or `refs`; the
  address of the pull request or commit in `/issues/{issue}/urls`; and a POST to `/changes/{id}/issues/{issue}`. Only
  issues of projects that are connected to the repository count, and former keys work too. A POST for an issue of
  another project answers 409 `not_connected`.
- Kura keeps the entry of a pull request in `urls` with its title and state, and one with the same address that
  was there becomes that entry. Another state can be sent, but the next look corrects it. An address of
  something that Kura has not read yet becomes such an entry with the next look; that of a commit does so once it is on the branch.
  An address with a former name of a repository works too. Removing the entry
  removes the link. A link that was removed by hand comes back only by hand.
- A pull request from a fork of somebody who may not write to the repository appears once it is merged. The merge
  accepts the keys that it names then. Its author can still edit it, but keys that are added or taken out later count for
  nothing; the address or a POST links it all the same.
- An opened pull request moves its issues to `opened_status_id`, and a merged one, into the branch that is read, to
  `merged_status_id` as soon as no other pull request for the issue is open that was there before and no question is open on the issue. Only forward: an issue that is
  further on stays. A key behind `refs`, or in a pull request whose title begins with `Revert`, links and moves nothing (`moves`),
  and a link by hand moves nothing that has happened already.
- The rules for statuses and the standards hold as for a member. An opened pull request does not move an issue whose agent is stopped, nor one that
  still needs a plan, unless a person has it. A merged one does. When they refuse, `refused` says why, there is no
  second try, and a refused merged move is also recorded once on the issue as `issue.merge_refused` (`field: "move"`), notifying project managers as `assigned` without email. The history names Kura and the pull request: `issue.updated` with the field `pull_opened` or `pull_merged` and
  the address. When more than 20 issues of a project move at once, nobody gets a message for each. Whoever would have gets one
  notification, an event `repository.moved` with their number.
- When a release comes out that is no pre-release, the finished issues in its code join it if they are in no release, or
  joined a planned one by themselves.
- `later` and `comes_with` are the same fact from two sides: an issue is planned for one release and its code
  goes out with an earlier one. `no_code` are finished issues of the release without code in it, and none was merged in
  another repository. It is empty while no issue of the release has code, and for a list that is `cut`.
- `build_state` is the last result of all checks of a commit together. For an issue it is that of the pull request in
  `pull_request_state`, while that is open. A repository that is read with a token has none.

Issues of a repository become issues of one project (409 `git_issues_taken`), and people work on them there. Nothing is
written back to GitHub.

- `follows_issues` takes the issues that are opened from then on. POST `/project-repos/{id}/issues` switches it on and also takes over
  those from before that fit: `state`, any of `labels`, opened at or after `since`. The preview counts the same choice and
  changes nothing. 409 `git_issues_off` when the repository has no issues, `git_issues_running` while the last choice is still on
  its way. `wider_readers` warns that others will read the issues of a private repository, in a public project everybody. Another choice later only adds. Pull requests are never issues. A repository is read up to its first 10,000
  issues and pull requests; what changes or is opened from then on is always seen.
- Taking over is quiet: no notification, no webhook, no agent is woken. Times stay those of GitHub, and an author is
  `imported_name` unless a member signs in with the account. `issues_done` of `issues_total` says how far it is; those that wait
  for a look are not counted. What was declined
  or deleted here does not come back. Its end is one event `issue.taken_over` with their number in `/live`, not in the activity. A server that
  stops in between goes on where it was, and switching `follows_issues` off ends it.
- Labels go by name. Those of `make_labels` are created, and others that the workspace lacks are left out. A milestone becomes the
  release with that name or version, and the first assignee who is a member the assignee, never an agent. An issue below another one
  becomes its child, where the levels of the types allow it. All of this happens once, when an issue comes.
- `#12` in a text becomes the key of that issue when it is here already, and a link to GitHub otherwise. Nothing in a text from there
  mentions anybody. The tag `<img>`, which GitHub writes for a pasted picture, becomes a picture in Markdown. Like every one from
  another site it is shown as a link.
- Title and text follow GitHub until somebody changes them here (`title_from`, `text_from`). After that a later one from there is only
  offered: `differs`, GET `/issues/{issue}/github`, and `text` with what to take, or with neither to keep what is here. A
  part that was taken follows again. Labels that are added or taken away there change here too. Status, priority, dates,
  sprint and release belong to Kura.
- An issue that is closed at GitHub is finished here, in the first `done` status that the rules for a member allow. `refused` says
  why not, and there is no second try. That is only said half a minute after the closing, because GitHub can name the code behind
  it a moment late. The history names it: `issue.updated` with the field `github_closed` and the address. One that
  was closed as not planned gets the label "Not planned". One that is opened again there stays as it is here; `state` is `open` then and
  `state_reason` `reopened`. One that was closed and opened again between two looks was never closed for Kura.
- An issue that is deleted, moved or hidden at GitHub stays here (`gone`). DELETE `/issues/{issue}/github` ends following for one
  issue, with the field `github_follows` in the history, and so does moving it to another project while it is there: nothing new is read, and what waits for it is neither
  shown nor decided there (404). The same holds for what waited in a project that moved to another workspace. One that comes back
  from the trash or from another project catches up. Its address is a link of the issue in an export.
- On a public repository, issues, comments and later texts of people without write rights wait for a look, those of bots
  too, and those of everybody while GitHub does not say who may write. They are in no list, search, export, history, webhook or tool. GitBox has them, for signed-in people who can write to the
  project; a key gets 403 `session_required`.
- `accept` takes the `revision` that was shown and answers 409 `stale` when the author changed the text since. `comments`
  names the ones that come along. A declined one can still be accepted. `duplicate` keeps the issue out and adds its
  address to the one named. GitHub learns of none of this. 200 issues can wait at once. Of others only the number is kept, `more`
  counts them, and they come when there is room.
- At most 50 comments wait at one issue, with 200,000 characters in all. `more_comments` says that there are more at GitHub, which come
  when some were decided or the issue was accepted. Comments of a declined issue are not read until it is accepted. A page of the box can end before
  `limit` when the texts are long, so go on until `total`.
- `later` lists the issues of the project where a comment or a later text waits. They are decided about at the issue.

## Wiki

| Method and path | Body | Answer |
|---|---|---|
| GET `/workspaces/{id}/spaces` | | Space[] |
| PATCH `/spaces/{id}` | `{public_wiki?: boolean}` | Space |
| GET `/spaces/{id}/public-preview` | `?with_page=&with_children=` | `{space: PublicSpace, items: PublicPageNode[]}` |
| GET `/spaces/{id}/public-preview/pages/{page}` | `?with_page=&with_children=` | PublicPage |
| GET `/spaces/{id}/pages` | `?archived=true` | PageNode[] flat, ordered by rank |
| POST `/spaces/{id}/pages` | `{title, parent_id?, kind?, body?, file_id?, template_id?, icon?, state?}` | Page |
| GET, PATCH, DELETE `/pages/{id}` | `{title, icon, body, file_id, state, archived, revision, note, label_ids, replaced_by}` | Page |
| GET `/html-pages/{id}` | | HTML document (`text/html`, sandboxed CSP) |
| PUT `/pages/{id}/public` | `{public: boolean, with_children?: boolean}` | Page |
| PUT, DELETE `/pages/{id}/confirmation` | `{revision}` | Page |
| POST `/pages/{id}/move` | `{parent_id?, after_id?, space_id?}` | PageNode |
| POST `/pages/{id}/restore` | `{revision?}` | Page |
| GET `/pages/{id}/revisions`, `/pages/{id}/revisions/{n}` | | Revision[] |
| POST, DELETE `/pages/{id}/issues/{issue}` | | 204 |
| GET, POST `/workspaces/{id}/templates` | `{name, icon, body, sections, project_id?}` | Template[] |
| PATCH, DELETE `/templates/{id}` | same, `after_id` | Template |
| GET `/spaces/{id}/export` | | ZIP of Markdown files |

```ts
Space = {id, workspace_id, project_id: string|null, name, public_wiki: boolean}
PageNode = {id, space_id, parent_id, title, icon, kind: "markdown"|"html", state: "draft"|"published", rank, archived_at, deleted_at, updated_at, revision,
  standard_missing: StandardMissing[], confirmed: Confirmation|null, replaced_by: Replacement|null, skill_line?: string, skill_approved?: boolean,
  is_public?: boolean, public_by_switch?: boolean, public_below?: boolean}
Confirmation = {by: id|null, at: time, revision, changed: boolean}
Replacement = {id: string|null, title: string|null}
Page = PageNode & {body, template_id, created_by, updated_by, imported_name: string|null, created_at, label_ids, files: File[], watching,
  issues: (Issue & {origin})[], linked_from: PageNode[], public: PageVisitors}
PageVisitors = {readable: boolean, wiki: boolean, own: PageSwitch|null, above: PageAbove|null}
PageSwitch = {with_children: boolean}
PageAbove = {id: string|null, title: string|null}
Revision = {page_id, revision, title, body?, author_id, imported_name: string|null, note, created_at}
Template = {id, workspace_id, project_id, name, icon, body, sections: {heading, required: boolean, guidance}[]}
```

`DELETE` on an issue or page moves it to the trash; `?permanent=true` on a trashed one removes it.

- Trash: a page goes with all pages below it, an issue with its subtasks; the children of an
  epic stay and have no parent while it is gone. Restoring brings back what went together. A
  page whose parent is still in the trash returns to the top level; a subtask then answers
  409 `parent_deleted`. Items are removed 30 days after `deleted_at`. In the trash they can
  be read, and changes answer 409 `deleted`.
- `draft` is the state of a page that is not ready. People who can write in the space see
  it; for everyone else it does not exist, nor do its files. New pages are `published`, unless
  a standard asks for more (see Standards).
- `confirmed` says that a person read the version `revision` and calls it right. Only somebody who is signed in and can write
  may say so, never a key (403 `session_required`), and only of the present version (409 `stale`). A later change of the title or
  text makes it `changed`; ticked boxes do not, and `revision` moves along with them. Everybody who may confirm can take it back.
- `replaced_by` names the page to read instead: a published one of the same workspace that the caller can read, not the page itself, and none that is
  replaced by it, directly or by way of others (422 `invalid`). `""` takes it back. Whoever cannot read that page gets `{id: null, title: null}`. While it is
  in the trash the mark is not shown, and when it is deleted for good the mark is gone.
- In the history both are `page.updated`: `confirmed` with the version before and now, and `replaced_by` with `true` or null, because not everybody
  who reads it can open the other page. Nobody is notified and no webhook is called.
- Moving a project to another workspace ends every `replaced_by` between its wiki and the pages that stay.
- `sections` of a template work as in a standard. While standards are off, a template only gives the
  text to start with.
- `?archived=true` returns archived pages as well. `archived` also applies to the pages below.
  A page whose parent is not in the list is shown at the top level.
- A move takes the pages below along, stays in the workspace and needs write access to both
  spaces. `parent_id` that is not sent keeps the parent, or means the top level in a new
  space; `""` is the top level. `after_id` must be a page below the new parent; without it the
  page becomes the last one. Moving a page below itself is 422 `invalid`.
- A move that would newly make the page, or one below it, readable without an account (below a page switched with `with_children`, or into a public wiki), in whatever state the page is, needs a signed-in person: a key or an agent gets 403 `session_required` and nothing moves. Creating a page there stays open to them. When published pages become readable by a person's move, the audit log has `page.public_by_move` with their number.
- POST `/pages/{id}/restore` without a body takes a page out of the trash. With `revision`, the
  number of an old version, it saves that version again as the newest one.
- `/pages/{id}/revisions` has every version, the current one included, without `body`. Changes by one
  person that follow each other within 10 minutes and only tick or clear checkboxes are one version with
  the last of their numbers, so numbers can be missing. In the history of an issue they are one entry,
  unless a webhook hears of its changes. There, changes with a key are kept apart from those of its person.
- `GET /spaces/{id}/export` exports Markdown pages as `.md` files and HTML pages as standalone `.html` files (with optional `_meta.json` for HTML page metadata).
- `file_id` on `POST /spaces/{id}/pages`, `PATCH /pages/{id}`, `POST /projects/{id}/issues` and `PATCH /issues/{issue}` reads an uploaded text file (a waiting upload of the caller in the same workspace, or a file attached to the exact page or issue being updated) as `body` or `description` and consumes the file row when saved (rolling back keeps the file on error, such as 409 `stale`). A key without `delete` keeps a file that is attached to the page or issue: its text is taken and the attachment stays. For Markdown pages and issues, the filename must end in `.md`, `.markdown` or `.txt` (case-insensitive), the content must be valid UTF-8 without NUL bytes and at most 500,000 bytes (a leading UTF-8 BOM is dropped), and `file_id` cannot be combined with `body`/`description`, `edits`, or `section`. `file_id` is refused on `/issues/bulk` and `/projects/{id}/issues/plan`.
- `public_wiki` (default `false`, also after an update) lets visitors read published, non-archived, non-deleted pages of the wiki (including the shared workspace wiki) without sign-in at `/public/spaces/{id}/pages`. Only a signed-in person who manages the wiki may change it (project lead or workspace owner/admin for a project wiki; workspace owner/admin for the shared wiki); agents and API keys are refused. It is not carried by wiki or project export/import or `copy_from`. Published HTML pages are served as saved without visitor link or comment filtering; see the public routes below.
- `PUT /pages/{id}/public` switches a single page, beside `public_wiki`. With `public: true` people without an account can read the page, and with `with_children: true` also every page below it, the ones added or moved there later included; `public: false` ends both. The rights and refusals are those of `public_wiki` (403 `forbidden`, 403 `session_required` with a key, never an agent); a page in the trash answers 409 `deleted`. A draft or archived page can be switched and is read once it is published and not archived. It writes the audit entry `page.public` and tells readers of the wiki with `space.updated`.
- A page is read by visitors when it is published, not archived, not in the trash, its project is not archived, and one holds: the wiki is public; the page is switched on; or a page above it in the same wiki is switched on with `with_children`. A draft or archived page between the switched page and a sub-page does not stop this: the sub-page is read when it is published itself, and the page between is not read. A page in the trash counts for nothing: nothing above it includes what is below it. So a page that is created or moved below a page with `with_children` is public without another switch.
- The switch of a page ends when the page goes to the trash (a restore never publishes it again) and when it moves to another wiki (for all pages that move with it). It is not carried by wiki or project export/import, `copy_from` or duplicating a page.
- `Page.public` says whether visitors can read the page (`readable`) and why: `wiki` (the whole wiki is public), `own` (its switch) and `above` (the nearest page above whose switch includes it; `id` and `title` are null when you cannot read that page). In `GET /spaces/{id}/pages` a page that visitors can read has `is_public: true`; `public_by_switch: true` says that it stays readable with `public_wiki` off; and `public_below: true` says that a switch of this page or of one above includes what is published below it.
- The preview has what visitors get once `public_wiki` is on. With `with_page` (a page of this wiki, `with_children` as in the switch) it has what they get once that page is switched on instead, beside what is public already. Without it, `GET /spaces/{id}/public-preview` and `.../pages/{page}` answer like `GET /public/spaces/{id}/pages` and `.../pages/{page}`, whether the switch is on or off. Both forms run the same code and visitor filter as the public routes, with links to what would then be public kept. A preview with no page to show answers an empty list. They are for the one who may change the switch (403 `forbidden`, 403 `session_required` with a key, 409 `archived`). The addresses in the answer (`markdown_url`, `html_url`, `files[].url`, links into the wiki) are those of the public routes and answer only while the switch is on; a signed-in caller reads the same files at `/files/{id}` and HTML pages at `/html-pages/{id}`.
- Standalone HTML pages are created with `kind: "html"` (chosen at creation and never changed) using `body` (up to 2 MB UTF-8) or `file_id` (an uploaded HTML file in the same workspace, consumed when saved). `POST /spaces/{id}/pages` and `PATCH /pages/{id}` allow JSON bodies up to 6 MB for escaped HTML. HTML pages cannot use templates, skills, or `edits`/`section` updates, never get `standard_missing` marks, do not parse Markdown mentions/links, and are served from `GET /html-pages/{id}` with the same read rights as `GET /pages/{id}`, `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: SAMEORIGIN`, `Referrer-Policy: no-referrer`, `Cache-Control: private, no-store`, and no cookies. A browser request with `Sec-Fetch-Dest: document` redirects (302) to `/p/{id}` so HTML pages open inside Kura rather than as a bare top-level tab; iframe and non-document requests receive the HTML document, followed by a small script of Kura that reports a click on a link to the app with `postMessage` (`{type: "kura:open-link", href, newTab}`): the app opens its own screens itself and asks before it opens another site in a new tab, while jumps within the page stay in the frame. `GET /pages/{id}` has the document as it was saved. Markdown pages answer 404 there. The app's CSP sets `frame-src` only to `<base_url>/api/v1/html-pages/` and `<base_url>/api/v1/public/html-pages/`.
- A page and an issue have at most one link, with one `origin`. Saving a text adds `mention`
  links and removes those it no longer needs; `manual` and `created_from` links stay. POST
  turns a mention into `manual`. DELETE removes the link, unless the text still mentions the
  issue: then it remains as `mention`.

## Search, inbox, live updates

| Method and path | Answer |
|---|---|
| GET `/workspaces/{id}/search?q=&project_id=&prefer_project_id=&kind=` | `[{kind: "issue"\|"page"\|"comment", id, title, key?, issue_id?, page_id?, project_id?, status_id?, title_parts?: TextPart[], passage?: TextPart[], state?: "draft"\|"published", confirmed?: Confirmation, replaced_by?: Replacement}]` |
| GET `/me/notifications?unread=&workspace_id=&project_id=&include_system=&kind=&before=&limit=` | `{unread, unread_by_workspace, unread_system, items: [{id, event: Event, actor: Person\|null, title, key?, read_at, created_at, details?, note?, status_id?, question_id?: id, question_state?: string, question_body?: string, question_outside?: boolean, closed_reason?: string, approved?: boolean, comment_id?: id, comment_body?: string, comment_deleted?: boolean, comment_edited_at?: time, comment_outside?: boolean, automation_id?: id}]}` |
| POST `/me/notifications/read` | body `{ids}` or `{all: true}`, with `read: false` to mark as unread; 204. Agent keys with `write` scope may mark their own visible notifications only |
| DELETE `/me/notifications?ids=&read=&all=` | the given ones, those already read (`read=true`) or all (`all=true`); 204 |
| GET `/me/reminders` | Reminder[], the next one first |
| PUT `/issues/{issue}/reminder`, `/pages/{id}/reminder` | body `{date, time, note?}`; Reminder |
| DELETE `/issues/{issue}/reminder`, `/pages/{id}/reminder` | 204 |
| GET `/workspaces/{id}/trash` | `{issues: (Issue & {count: int})[], pages: (PageNode & {count: int})[]}` |
| GET `/live?back=` (WebSocket) | messages `{kind, workspace_id, project_id, issue_id, page_id, actor_id, build}` |

```ts
TextPart = {text, match?: boolean}   // match: a word that was found
Reminder = {id, issue_id, page_id, note, remind_at: time}
```

A search hit says where its words stand. `title_parts` is the title in parts, when it has one of them.
`passage` is the sentence of the description, page or comment with the most of them, at most about
160 characters, without the signs of Markdown and with `…` where it was cut. A word that is only in what is not
shown, such as the address of a link, gives the sentence as it was written, signs included. Put the `text` of all
parts together to get the whole. It is what people wrote, so show it as text and never as HTML.
`state`, `confirmed` and `replaced_by` are those of a page, and replaced pages come after all other hits.
There is no `passage` when the title says it all, or when the issue was found by its key or number. The title
of a comment is that of its issue or page and has no parts.

Each issue or page appears at most once: when a match is in a comment, the issue or page is returned with the
winning comment's `passage`. With `kind=comment`, hits stay comments, at most one per issue or page. With
`kind=issue` or `kind=page`, matches in comments of that issue or page fold into it as well.
After key and number hits, results are ordered by matches in the title (all query words before some, then
text-only or comment matches), open issues before finished ones, and newer before older by last text change;
replaced pages stay last.

When up to 5,000 documents match the text query in the workspace, all matches are ranked; above 5,000, the
search walks back from the newest matching readable documents (stopping at 200) and separately looks up up to
200 readable matches in titles so old titled items are not lost. The response header `X-Total-Count` gives
the number of readable matching results up to `1000`, and `1000+` above it.

When exact matching finds fewer than 10 results in total (key/number hits plus exact text hits), tolerant
results follow strictly below them without repeating any exact result:

1. Known words that are strict beginnings of a typed word (at least 4 letters), longest first (for example,
   `surumleri` finds `surum`).
2. Words within edit distance 1 (for 4 to 7 letters) or 2 (from 8 letters), with distance 1 before distance 2.
   Shorter words and words containing digits must match exactly. Queries of more than 6 words skip this step.
3. For multi-word queries, OR instead of AND, with results matching more query words first.

`title_parts` and `passage` mark the words that were actually found in the readable item. The vocabulary used
for steps 1 and 2 is internal to search and is never returned, logged, or suggested; words from unreadable
projects never appear in results, totals, or marks, and never crowd out readable matches. Paging,
`X-Total-Count`, and `cut` cover both exact and tolerant results together.

A key or number query (`213`, `#213`, `KUR-213`, and prefixes such as `21`, `#21` or `KUR-21`) looks up
issues by `(project_id, number)` and former keys of moved issues and renamed projects. Exact matches come
first, then up to 10 issues whose number begins with those digits; within each group, issues whose current
number matches come before those matching only by a former number, then `prefer_project_id` first, then
newer issues first. Text hits follow below without repeating issues already returned by key or number.
`prefer_project_id` puts that project first and searches other readable non-archived projects for numbers and
keys while keeping text hits limited to `project_id` when given (if `project_id` is an archived project the
caller may read, it stays included for numbers and keys). Without `prefer_project_id`, `project_id` limits
both number/key and text hits to that project. An unreadable `project_id` or `prefer_project_id` returns 404.

The first message on every connection is `{kind: "build", build}`, the same `build` as in GET `/instance`. It names the
web app that the server has, by its files: another build of the same version has another name. An open page
compares it with its own and offers to reload when they differ. It also asks `/instance` when its tab is looked at
again. A server without a web app sends no such message, and `build` in `/instance` is empty.

With `back`, the milliseconds since the client began to load what it shows, `/live` then sends the
messages of that time, so nothing is lost between loading and connecting. When they are no longer
all there, it sends one of the kind `missed` instead: load everything again. The server keeps
messages for 30 seconds.

The trash has one entry for what went there together: the page or issue that was deleted, with
`count` for itself and all pages below or subtasks that went along and are not listed. Restoring or
removing it does the same to all of them.

While a notification is unread, the next change of the same sort by the same person takes its place, at
the top and with a new `id`: another status or assignee of an issue, or another mention in one
text. Comments, approvals and reminders are always entries of their own. About one issue or page
a person gets at most one mail an hour; the next one tells of everything that came in the
meantime and is still unread.

Administrators also find notices about the installation here, and people who manage a workspace those about
its GitHub accounts, in a browser session and without `workspace_id` or `kind` (or with `workspace_id` and `include_system=true`, without `kind`). They have `details`, and an `event` whose kind is `backup.failed` or
`backup.good`, `version.security`, or `git.expires`, `git.expired`, `git.no_access` or `git.paused`, and whose `workspace_id` is empty. `details` is `{place, name, problem?, error?}` as in
`System`, `{version, url}` of the newest version, or `{name, workspace_id, workspace, expires_at}` of the account. They are marked and deleted like
notifications.

A person can be reminded of an issue or a page: `date` and `time` (`2030-01-07`, `09:00`) are those of their time zone, at least a minute
and at most two years ahead, and `note` is one line of up to 300 characters. There is one reminder to come for each issue or
page, which the next one replaces, and at most 200 in all. At that time it is an entry on top of the inbox: its `event` has the kind `reminder`,
`note` is there, and `status_id` says what the issue is now. `created_at` of the entry is when it came, that of its event
when it was meant to, which is earlier when the server was off. It is marked and deleted like the others, has no `kind` to
ask for, and is mailed to those who get mail. What is in the trash at that time comes after it is restored, and what the
person cannot read any more never comes. A time that clocks skip becomes the next one they show. Reminders are private. They are in no history, webhook or export, and a key never gets one, neither in the
list nor in `unread` or `unread_by_workspace` (403 `session_required` for the addresses above).

A notification with the event `repository.moved` is about a project: `title` is its name and `key` its key. It counts as `status`.

`kind` of `/me/notifications` is one or more of `assigned`, `mentioned`, `commented`, `status`, `due`, `question.answered`, `question.corrected`, `question.plan_decided`, `question.asked_back`, `question.noted`, `question.closed` or `agent.messaged`, comma
separated, with the meaning they have in the notification settings. An unknown `kind` is refused with 422 `invalid` naming the valid kinds. `project_id` limits listed items and `unread` to entries currently belonging to that project (including private reminders for browser sessions, and excluding notices without a project). `unread`, `unread_by_workspace` and `unread_system`
always count all kinds. `unread_by_workspace` maps each workspace ID with unread entries (including private reminders
for browser sessions) to its count, and `unread_system` counts unread notices without a workspace (always 0 for API
keys), regardless of `workspace_id` or `project_id`. `unread` counts the matching scope (plus `unread_system` when
`workspace_id` and `project_id` are empty, or `workspace_id` is set with `include_system=true` and `project_id` is empty).
Entries for `comment.created`, comment mentions (`mentioned`), and `agent.messaged` carry `comment_id` and the comment's
current state checked at read time (only when the entry's issue or page is still readable): `comment_body` (up to 200
characters, with `…` when cut, and `comment_edited_at` if edited since; `comment_outside: true` when written by a job
with outside text) or `comment_deleted: true` if deleted.

A change of many issues at once, such as closing a sprint, sends one message for the project, without `issue_id`.
A client can keep what it has loaded for as long as the connection is open, because each change
sends a message. The web app then loads the one issue a message names and puts it into the lists it
holds. For other kinds, or many issues at once, it refetches what it shows. It reconnects with a
growing delay and refetches everything after reconnecting.

`kind` is an event kind, or one that is not in the history: `issue.moved` (new place),
`issue.usage` (an agent's program told what a run used), `label.updated`, `filter.updated`, `space.updated` (a wiki was made
public or private; those who read it hear of it), `template.updated`, `issue_template.updated`, `git.updated` (a GitHub account, or with `project_id` a
connected repository) and `notification`, which only its
receiver gets. IDs that do not apply are left out, and clients accept kinds they do not know.
Access is checked for each message. The connection closes when the session ends or access is
taken away.

One person can have 50 connections. One more is opened and closed at once with the code 4429, and
the client tries again after its longest delay.

## Import, export, calendar

| Method and path | Answer |
|---|---|
| GET `/projects/{id}/export?format=csv\|json\|markdown` | file; `markdown` is a ZIP of the wiki |
| POST `/workspaces/{id}/import` | multipart `file` (Kura JSON, or CSV with `project_id`); `{project_id, created: number, incomplete: number, failed: [{row?, id?, detail}]}` |
| POST `/spaces/{id}/import` | multipart `file` (a Markdown file or a ZIP of them), `parent_id`, `new_page`, `dry_run`; WikiImport |
| GET `/workspaces/{id}/import-connections` | ImportConnection[] |
| POST `/workspaces/{id}/import-connections` | `{kind: "jira_cloud"\|"jira_server", address: string, account?: string, token: string}`; ImportConnection |
| GET `/import-connections/{id}` | ImportConnection |
| PUT `/import-connections/{id}/token` | `{token: string}`; ImportConnection |
| DELETE `/import-connections/{id}` | 204 |
| GET `/import-connections/{id}/projects` | ImportSourceProject[] |
| POST `/import-connections/{id}/check` | `{source_key: string, target_key?: string, mapping?: JiraMappingInput, outside?: boolean}`; ImportRun |
| GET `/workspaces/{id}/imports` | ImportRun[] (`dry_run` is `null` in list entries; read `GET /imports/{id}` for the full result) |
| GET `/imports/{id}` | ImportRun |
| PATCH `/imports/{id}/mapping` | `{target_key?, types?, statuses?, priorities?, points_field?, start_date_field?, people?, credit_others?, include_history?, outside?}`; ImportRun |
| GET `/imports/{id}/notes?reason=&limit=&before=` | ImportNote[] |
| POST `/imports/{id}/start` | `{project_id?, target_key?, types?, statuses?, priorities?, points_field?, start_date_field?, people?, include_history?, outside?}`; ImportRun |
| POST `/imports/{id}/stop` | ImportRun |
| POST `/imports/{id}/resume` | ImportRun |
| DELETE `/imports/{id}` | 204 |
| GET `/imports/{id}/report` | JiraImportReport |
| GET `/calendar/{token}.ics` | calendar feed, no session |
| GET `/public/projects/{id}` | PublicProject, no session |
| GET `/public/projects/{id}/issues?limit=&offset=` | `{items: PublicIssue[], total}`, no session |
| GET `/public/projects/{id}/issues/{issue}` | PublicIssue & `{description}`, no session |
| GET `/public/projects/{id}/releases?limit=&offset=` | `{project: PublicReleaseProject, items: PublicRelease[], total}`, no session |
| GET `/public/projects/{id}/releases/{release}` | PublicRelease & `{project: PublicReleaseProject}`, no session |
| GET `/public/projects/{id}/releases/{release}/markdown` | `text/markdown; charset=utf-8`, no session |
| GET `/public/spaces/{id}/pages` | `{space: PublicSpace, items: PublicPageNode[]}`, no session |
| GET `/public/spaces/{id}/pages/{page}` | PublicPage, no session |
| GET `/public/spaces/{id}/pages/{page}/markdown` | `text/markdown; charset=utf-8`, no session |
| GET `/public/spaces/{id}/files/{file}` | file bytes, no session |
| GET `/public/html-pages/{id}/{page}` | HTML document (`text/html`, sandboxed CSP), no session |

```ts
PublicProject = {id, key, name, description, icon, statuses: Status[], types: IssueType[], labels: Label[]}
PublicIssue = {id, key, number, type_id, parent_id, status_id, title, priority: "none"|"low"|"medium"|"high"|"urgent", start_date, due_date,
  label_ids: string[], child_count, child_done_count, created_at, updated_at, resolved_at}
PublicReleaseProject = {id, key, name, icon}
PublicRelease = {id, name, release_date, released_at, notes, markdown_url: string}
PublicSpace = {id, name}
PublicPageNode = {id, space_id, parent_id: id|null, title, icon, kind: "markdown"|"html", rank, updated_at}
PublicFile = {id, name, mime_type: string, size: int, url: string}
PublicPage = {space: PublicSpace, id, space_id, parent_id: id|null, title, icon, kind: "markdown"|"html", body, author_name: string, updated_at, files: PublicFile[], markdown_url: string, html_url: string}
WikiImport = {pages: {path: string, parent: string|null, title, icon, state: "draft"|"published", archived: boolean, page_id: id|null}[], files: int, page_id: id|null,
  missing: {path: string, target: string}[], missing_count: int, left_out: {path: string, reason: "unused"|"hidden"|"too_large"|"not_text"|"name"|"encoding"|"deep"|"twice"|"link"|"encrypted"|"broken"}[], left_out_count: int, wiki_links: int, settings: int, confirmed: int}
ImportConnection = {id, workspace_id: id, kind: string, address: string, account: string, has_token: boolean, token_expires_at: time|null, created_by: id|null, created_at, updated_at}
ImportSourceProject = {id: id, key: string, name: string, description: string, project_type_key: string, archived: boolean, key_valid: boolean, key_issue: string, suggested_key: string}
ImportCount = {done: int, total: int}
ImportNote = {id, import_id: id, reason: string, external_id: id, detail: string, data: value, created_at}
JiraPersonChoice = {user_id: string, add_to_project: boolean}
JiraMapping = {target_key: string, types: {[key]: string}, statuses: {[key]: string}, priorities: {[key]: string}, points_field: string, start_date_field: string, people: {[key]: JiraPersonChoice}, credit_others: boolean, include_history: boolean}
JiraMappingInput = {target_key?: string, types?: {[key]: string}, statuses?: {[key]: string}, priorities?: {[key]: string}, points_field?: string, start_date_field?: string, people?: {[key]: JiraPersonChoice}, credit_others?: boolean, include_history?: boolean, outside?: boolean}
JiraStartInput = {project_id?: id, target_key?: string, types?: {[key]: string}, statuses?: {[key]: string}, priorities?: {[key]: string}, points_field?: string, start_date_field?: string, people?: {[key]: JiraPersonChoice}, credit_others?: boolean, include_history?: boolean, outside?: boolean}
JiraReportRow = {kind: string, jira_count: int, imported_count: int, existing_count: int, skipped_count: int, difference: int, detail: string}
JiraReportDiff = {kind: string, count: int, detail: string}
JiraImportReport = {import_id: id, project_id: string, source: string, source_key: string, target_key: string, state: "running"|"waiting"|"stopped"|"failed"|"done", second_run: boolean, rows: JiraReportRow[], differences: JiraReportDiff[], note_counts: {[key]: int}, restricted_issue_keys: string[], incomplete_count: int, vouched: boolean, withheld: boolean, priority_merges: JiraPriorityMerge[], relates_links: {[key]: int}}
JiraDryRunCounts = {issues: int, restricted_issues: int, too_large_issues: int, comments: int, internal_comments: int, restricted_comments: int, worklogs: int, restricted_worklogs: int, links: int, cross_project_links: int, epic_as_relates: int, subtasks_promoted: int, remote_links: int, dropped_remote_links: int, files: int, restricted_files: int, oversized_files: int, file_bytes: int, labels: int, components: int, versions: int, sprints: int, earlier_sprints: int, demoted_sprints: int, watchers: int, votes: int, custom_fields: int, unsupported_fields: int, field_overflows: int, invalid_estimates: int, start_after_due: int, max_issue_number: int}
JiraDryRunType = {id: id, name: string, kura_name: string, subtask: boolean, hierarchy_level: int, level: "epic"|"standard"|"subtask", truncated?: boolean}
JiraDryRunStatus = {id: id, name: string, kura_name: string, jira_category: string, category: "backlog"|"todo"|"in_progress"|"done", unknown_category?: boolean, added?: boolean, name_truncated?: boolean}
JiraDryRunPriority = {id: id, name: string, priority: "none"|"low"|"medium"|"high"|"urgent", known: boolean}
JiraPriorityMerge = {priority: "none"|"low"|"medium"|"high"|"urgent", names: string[]}
JiraFieldCandidate = {id: id, name: string, schema: string}
JiraSpecialFields = {sprint_field_id?: string, epic_link_field_id?: string, rank_field_id?: string, points_field_id?: string, start_date_field_id?: string, points_candidates?: JiraFieldCandidate[], start_date_candidates?: JiraFieldCandidate[]}
JiraDryRunField = {id: id, name: string, kura_name: string, schema_type: string, schema_custom?: string, kura_type?: string, mode: "direct"|"as_text"|"unsupported", issue_count: int, overflow_count?: int, option_count?: int, too_many_options?: boolean}
JiraDryRunLabel = {name: string, reused: boolean}
JiraDryRunRelease = {id: id, name: string, notes: string, release_date: date|null, state: "planned"|"released"|"archived", truncated?: boolean}
JiraDryRunSprint = {id: int, name: string, goal: string, jira_state: string, state: "planned"|"active"|"closed", start_date: date|null, end_date: date|null, activated_date?: string, complete_date?: string, demoted?: boolean, truncated?: boolean}
JiraDryRunPerson = {jira_key: string, display_name: string, email: string, email_state: "missing"|"masked"|"present", proposed_user_id: string, proposed_user_name: string, match_reason: string, user_id: string, add_to_project: boolean, issue_count: int, comment_count: int, worklog_count: int}
JiraDryRunItem = {kind: string, count: int, detail: string}
JiraDryRunRefusal = {code: string, target: string, detail: string, size_bytes?: int, limit_bytes?: int, suggested_key?: string}
JiraDryRun = {ready_to_start: boolean, project: {source_key: string, name: string, description: string, visibility: string, archived: boolean, has_lead: boolean, lead_name?: string}, key_valid: boolean, key_issue: string, suggested_key: string, counts: JiraDryRunCounts, types: JiraDryRunType[], statuses: JiraDryRunStatus[], added_statuses: string[], priorities: JiraDryRunPriority[], priority_merges: JiraPriorityMerge[], special_fields: JiraSpecialFields, custom_fields: JiraDryRunField[], has_resolution: boolean, has_components: boolean, has_original_estimate: boolean, has_rank: boolean, labels: JiraDryRunLabel[], releases: JiraDryRunRelease[], sprints: JiraDryRunSprint[], people: JiraDryRunPerson[], relates_links: {[key]: int}, max_upload_bytes: int, disk_free_bytes: int|null, left_out: JiraDryRunItem[], warnings: JiraDryRunItem[], refused: JiraDryRunRefusal[]}
ImportRun = {id, workspace_id: id, connection_id: id|null, project_id: id|null, source: string, source_site: string, source_key: string, source_name: string, target_key: string, mode: "dry_run"|"import", state: "running"|"waiting"|"stopped"|"failed"|"done", mapping: JiraMapping, dry_run: JiraDryRun|null, counts: {[key]: ImportCount}, note_counts: {[key]: int}, wait_until: time|null, progress_at: time, stop_reason: string, outside: boolean, started_by: id|null, started_via: "web"|"api"|"mcp", finished_at: time|null, last_turn_at: time|null, created_at, updated_at}
```

- The Jira import endpoints need the right to create projects in the workspace (workspace `owner`, `admin` or unrestricted `member`, not `viewer`, limited callers or outside-confined jobs). Connections and runs are visible only to their starter or a workspace manager in a browser session. An agent is one starter under all its names.
- The token of a connection is deleted once every check and import on it is done and at least one of them is an import, and at once with the connection. A token that is stopped, failed or unused is deleted after 7 days.
- `stop_reason` of a run that is `stopped` or `failed` is `user`, `no_progress` (24 hours without a new record), `auth_failed`, `token_missing`, `access_lost` (whoever started it lost the right), `connection_deleted`, `source_missing`, `no_space`, `key_taken`, `too_large` (more than 500 statuses, 200 issue types or 5,000 versions, counting those that the project lists and those that only its issues name), `address_blocked`, `redirect_refused`, `not_implemented` or `failed`.
- `POST /workspaces/{id}/import-connections` verifies the address policy (`KURA_IMPORT_PRIVATE_HOSTS` for private hosts or plain `http`, cloud metadata always refused), never follows redirects, checks credentials with Jira, and seals the token. It never returns or logs the token. A refused Jira credential answers 422 `invalid` (not 401), rate limits answer 429 `rate_limited`, and unreachable or unexpected Jira responses answer 502 (`import_unreachable` or `import_bad_response`). Connecting and `PUT /import-connections/{id}/token` try Jira at most 10 times in 15 minutes for a person and their agents together; then they answer 429 `rate_limited`.
- `POST /import-connections/{id}/check` queues a background dry run (`mode: "dry_run"`) that reads Jira with the same reading and mapping code as an import and writes only its own result (`imports` and capped `import_notes`). From a self-hosted Jira it takes the issue types that the project lists and those that its issues use, not every type of the instance. Restricted issues (those with a security level) are counted and their keys stand only in `import_notes`; their titles, texts, files and people are never stored or returned. Comments and work logs with `visibility`, and files referenced only by them, are left out. A visible filename proves a file is visible only when it is unique on the issue or the visible reference matches by attachment ID; when names collide and a restricted reference matches only by name, or when a restricted media reference is unmatched (Jira Cloud ADF media IDs are Media Services UUIDs rather than numeric attachment IDs), matching or unreferenced files not proven visible are left out and reported as `unmatched_restricted_files` and `restricted_file_unmatched`. `counts.file_bytes` counts only kept files within `max_upload_bytes` and is what `no_space` compares against. Initial mapping choices that Jira does not know or that have the wrong field kind are dropped and reported as `mapping_invalid` refusals; explicit empty `points_field` or `start_date_field` values are preserved. If no issue type maps to `standard`, the dry run reports `no_standard_type` and sets `ready_to_start: false`.
- In `dry_run.people`, Kura proposes an account only when the account is active, a member of the workspace, has a verified email address matching an unmasked Jira email, and either a workspace manager started the check in the browser or the email matches the caller's own account. Masked emails are never guessed back. Email addresses are returned only to callers who may see workspace email addresses, and are cleared from the database when the connection token is deleted or expires. `proposed_user_id` and `user_id` are empty while nobody is proposed or chosen, and a mapping with an empty `user_id` keeps the name as text. The `project_id` of a report is empty while the import has made no project.
- `PATCH /imports/{id}/mapping` edits `target_key`, issue type levels, status categories, priorities, `points_field`, `start_date_field`, `people`, `credit_others`, `include_history` and `outside` on a completed or stopped dry run without calling Jira again, and recomputes dependent fields, counts, `left_out`, `warnings` and `refused`. Invalid choices are refused with the reason and next step (422 `invalid`, 409 `exists` for a taken key, 409 `needed` when no issue type would remain `standard`, 403 `forbidden` for matching other users or setting `credit_others: true`/`outside: false` outside a browser manager session, 403 `session_required` for a manager's API key setting `credit_others: true` or `outside: false`).
- `POST /imports/{id}/start` creates and queues a real background import (`mode: "import"`) from a finished dry run (or starts a second run from a finished import, or into an existing `project_id` imported from the same Jira site and project key). It creates a private project with statuses, types, fields, releases and sprints, commits each issue with its comments, work logs, web links and `import_records` in one transaction, resolves parents, same-project and cross-project links (leaving a Jira `/browse/` link until the other project arrives in the same workspace), streams issue attachments (leaving out restricted-only files, enforcing `KURA_MAX_UPLOAD_MB` and free disk space, retrying broken downloads, linking a file from issue texts and comments when its name is unique on the issue, and recording skipped files with name and size in `import_notes`; a download has up to 10 minutes even when the turn ends meanwhile, and a single file that Jira refuses with 403 is recorded while the token still reads the project), sets backlog order from Jira rank (or issue number), rewrites Jira keys and `/browse/` links, writes compressed change-history JSON Lines parts (unless `include_history` is `false`; without email addresses and without any item that could name a left-out issue, comment, work log or file, counted as `history_items_left_out`; issues whose history Jira no longer returns are `history_missing`, with their keys in `import_notes`) onto the project's `"Moved from Jira"` wiki page alongside counts only, and marks standards without sending notifications or starting webhooks, automations or agents. A full disk stops the import with `stop_reason: "no_space"` so it can be resumed after freeing space. Only a workspace manager in a browser session may credit other accounts, add matched people to the project, or set `outside: false` (service projects and customer reporters stay `outside: true`). A taken key answers 409 `exists`, a missing standard type answers 409 `needed`, and a missing or expired token answers 409 `import_token_missing`.
- `POST /imports/{id}/stop` stops a running or waiting import (`state: "stopped"`), `POST /imports/{id}/resume` resumes a stopped or failed import under the caller's rights, `DELETE /imports/{id}` deletes an import run and its notes while keeping `import_records`, and `GET /imports/{id}/report` returns `JiraImportReport` comparing counts on both sides and listing every difference (restricted issue keys appear only in the report and `import_notes`, never with titles).
- Public release notes require `public_release_notes: true` on a non-archived project (independent of `visibility`). When switched off, archived, or missing, all three routes answer the same 404 `not_found` without the project name. Only `released` versions appear (newest first; `limit` defaults to 50 and is at most 200, `offset` defaults to 0; when the notes are together longer than 1 MiB the list ends early, with fewer than `limit` versions and at least one, and `offset` plus their number reads on); `planned` and `archived` versions answer 404. The list of issues in a release is never returned, and unedited Kura-generated draft notes (`notes_from: "draft"`) are returned empty. The JSON `notes` and the Markdown endpoint pass through the same visitor filter: HTML comments are removed, links, images, mentions, reference definitions and usages, HTML tags, short links, bare Kura URLs/paths, query-only `?issue=` links, and bare keys of non-public issues, pages or files become a sign-in placeholder without title, status, or file name (a list item that begins with a non-public issue key or link becomes only the placeholder), and user mentions `[@Name](/u/id)` keep `@Name` without the link or ID. Responses carry `Cache-Control: no-store` and `X-Robots-Tag: noindex` (as does the link card for `/public/{id}/releases` and `/public/{id}/releases/{release}`), and public release-note routes are limited to 120 requests per minute per client address (IPv6 `/64`).
- The public wiki routes serve a wiki with `public_wiki: true` and single pages switched with `PUT /pages/{id}/public` (with a non-archived project when `project_id` is set; see the rule under Wiki). What is not public, is archived or is missing answers the same 404 `not_found` on all five routes, without the wiki name. While only single pages are public, `space.name` is empty, the tree lists those pages only (404 when there are none), their `rank` says nothing about other pages, and a link to the wiki itself counts as private. A public page below one that is not public reports the nearest public ancestor above as `parent_id` (or `null`), never a hidden title or ID. Visitor page reads go through one dedicated service path returning the standalone `PublicPage` type (never `Page`), with author name only and never drafts, archived or deleted pages, older revisions, comments, linked issues, watchers, or confirmations. Markdown JSON and plain Markdown pass through the same visitor filter; links to other public wiki pages in the same workspace rewrite to `/public/spaces/{id}/pages/{page}` (preserving safe fragments), links to files shown in a public Markdown page of the same space rewrite to `/api/v1/public/spaces/{id}/files/{file}`, and links to anything non-public (including in tables, code-wrapped links, short links, reference links, HTML tags, bare URLs/paths, and bare keys) become a sign-in placeholder. `GET /public/spaces/{id}/files/{file}` serves a file only when it belongs to a published, non-archived, non-deleted Markdown page of that space and is referenced by an active link, image, or used reference definition that remains in that page's filtered current text (outside HTML comments, code, and passages removed by the visitor filter); files omit `ETag`, `Last-Modified`, and byte ranges so switching off works immediately. Published HTML pages have empty `body`, `files: []`, and `html_url` pointing to `GET /public/html-pages/{id}/{page}` (404 on `/markdown`), served with the same sandbox CSP and isolation headers as `GET /html-pages/{id}` (plus `Cache-Control: no-store` and `X-Robots-Tag: noindex`) and redirecting `Sec-Fetch-Dest: document` requests to `/public/spaces/{id}/pages/{page}`. HTML page documents are sent as saved, without the visitor filter, so links to private issues or pages (including their words) and HTML comments inside them reach visitors unfiltered. All public wiki routes and the neutral link cards for `/public/spaces/{id}` and `/public/spaces/{id}/pages/{page}` carry `Cache-Control: no-store` and `X-Robots-Tag: noindex`, and share the 120 requests per minute per client address (IPv6 `/64`) limit with public release notes.
- A page shows files of at most 10 other pages, and of 1 MiB of their text together; the files beyond that read as `Sign in to view file`.
- A page and release notes are prepared for visitors on each read, in time that grows with the length of the text. A link, a picture or an address longer than 8192 bytes reads as `Sign in to view`. Only a few texts are prepared at once; a request that waits 2 seconds for its turn, or that arrives while the server stops, answers 503 `busy`, and the work ends when the client leaves.
- The public routes of a project and of a wiki share 120 reads a minute for each address; the next one
  answers 429 `rate_limited`. The public board asks once for the project, once for each 200 issues and
  once for an open issue, when it is opened and again when its window gets the focus after 30 seconds.
- Public answers never contain people, comments, history, time, custom fields, links, files,
  agents or wiki pages, nor archived and trashed issues. Comments in HTML are left out of descriptions,
  because nobody sees them while reading. `labels` has only labels used in the
  project. `limit` is at most 200, the order is `rank`, and other parameters are ignored. A
  project that is not `public`, or is archived, answers 404.
- JSON: `{format: "kura", version: 1, project, statuses, types, transitions, fields, labels, sprints,
  releases, people: [{id, name, email}], issues, links, comments, time_entries, handovers, questions, pages, templates, issue_templates}`,
  with the shapes in this document. Importing needs the right to create projects and always
  makes a new project with new IDs; IDs in the file only connect its rows. Issue numbers and
  dates are kept. A taken key answers 409 `exists`; send `key` as a form field to change it.
  Files, history, archived members and trashed items are not included. `issues` carry `number`,
  `key` and `urls`, `project` carries `next_issue_number`, and each of `pages` carries `label_ids`,
  `issues: [{id, origin, created_at}]` and `revisions: [{revision, title, body, author_id, imported_name, note,
  created_at}]`. Issues are in their releases as if somebody had chosen them.
  An issue has `outside: true` when somebody without write rights wrote it at GitHub, so that no agent takes the copy without a person
  either; CSV does not say so. A link has `resolved_at`, that of an issue that was finished as a duplicate through it, otherwise `null`.
  Each of `releases` that is public at GitHub has `github: {tag, url, published_at, prerelease}`. That is only for
  the reader: an import connects nothing and leaves it out. Accounts and connected repositories are never in a file.
  `project` carries `release_auto`, `standards`, `dates` and `dates_since`, the time from which that holds, and `standards: [{type_id, body, sections, fields, done, asks_from}]` are the
  project's own ones. It also carries `parent_done`, `archive_after_days` and `sprints_auto`. `templates` are those of the project; `template_id` of a page is `null` when its
  template is not among them. A file without these is still accepted. API keys cannot set standards:
  the switches, own standards and required sections in their file are left out, and `failed` says so.
- `issue_templates: [{id, name, issue, sub_issues, is_default, rank, created_at, updated_at}]` are the issue templates of the project. `issue` and each
  of `sub_issues` are `{title, description?, type: {id, name, level}, priority, assignee?: {id, name}, labels?: [{id, name}], estimate?, fields?: [{id, name,
  value}], outside?, above?}`, where `above` is the place in `sub_issues`, from 1, of the one it stands below. What such an ID names and is not in the file
  arrives as something that is gone, so using the template names it in `left_out`. With an API key none becomes the default, and `failed` says so.
- A page has `replaced_by`, the ID of another one in the file, otherwise `null`. Its `confirmed` is a Confirmation or `null`, only for the
  reader: an import leaves it out, because nobody confirmed the page there. Reminders are in no file.
- `handovers: [{id, issue_id, author_id, imported_name, done, not_done, location, watch_out, created_at}]` are the
  handover notes of the issues, and `questions: [{id, issue_id, project_id, kind, asked_by, imported_name, body, explanation,
  options: string[], state, answer, approved, answered_by, answered_name, holds, waits_for_asker, seen_at, seen_by, closed_reason, texts, comment_id, created_at, closed_at}]` what agents
  asked and planned. Questions without an issue are included in an export only when the exporting person is one of the two sides. `state` is `open`, `answered`, `withdrawn` or `closed`; an open question arrives as `closed`, because an
  import starts no agent, and so does an approved plan that an API key imports, because no key approves one; `failed` says so. `project` carries `agent_quiet_minutes`, `agent_take_back` and `agent_text`; the text
  is left out when an API key imports, and `failed` says so. Who works on an issue right now is not included, and neither are the runs of agents.
- Anybody can write such a file, so it proves nothing about others. Issues, comments, time entries,
  handover notes, questions, page versions and links in it count as the work of their people only when someone who manages the
  workspace imports it in a browser session. Otherwise only the importer's own do. The rest belongs
  to nobody, with the name from the file as `imported_name`, and `failed` says so. The same goes for
  people who are not found. An export carries `imported_name` along.
- The Markdown ZIP has `Title.md` for each page, the pages below it in a folder `Title/`, the
  files of the pages under `_files/`, and relative links between them. Archived pages are in the
  folder `_archived/`, in a tree of their own: one whose parent is not archived is at its top.
  The comment of the ZIP is `kura-wiki 1`, and the entries stand in the order of the pages. What the name and the place of a file cannot say is in a
  block on top of its text, between two lines `---`, with only those of these that are needed: `title`, `icon`, `state: "draft"`, `parent` (the path of a page
  in the other tree), `replaced_by` (a path too), `files` (the paths of those that the text does not use), `file_names` (the exact names of files, by path, where the path cannot say them), and `confirmed` with `confirmed_by`, the day and the person, when
  the page is unchanged since. Every value is JSON, except the bare day. Links to what is not in the ZIP have their full address.
  Names are in NFC. Links with the full address of a page or file in the ZIP become relative too, except those without words (`<…>`).
- An import of Markdown makes a page of each `.md` and `.markdown` in a ZIP, all or none, and needs write access to the wiki. A file whose own
  name ends so is one page. `parent_id` is the page
  below which they come, `new_page` the title of a page that is made to hold them. With `dry_run=true` the answer is the same, but nothing is
  stored and every `page_id` is null. Send the file again to import it. `dry_run` is a boolean (`true`, `True`, `1`, `false` …); anything else is
  422 `invalid`, and nothing is imported.
  - The pages in a folder are below the page with the name of the folder beside it (`Guides.md` and `Guides/`), otherwise below the `README.md` or `index.md` in it,
    otherwise below an empty page made for it. One folder around everything is taken off. The order is by name, `2` before `10`.
  - The title is `title` in the block on top, otherwise a heading of level 1 with which the text begins, which is then taken out of it, otherwise the name of the file. Of the
    block `title`, `icon` and `state` are read; `settings` counts the pages that lose something else in it.
  - Relative links and pictures lead to the new pages and files, with what is behind `#`. They are found without regard to case when there is no exact name, and a link without
    `.md` finds the page too. Code stays as it is. A link that leads nowhere stays too and is in `missing`. `[[Page]]` stays text and is counted in `wiki_links`.
  - Files are taken when a page uses them, and each page gets its own. SVG pictures are attached, but not shown. The rest is in `left_out` with the reason: `unused`; `hidden`, once for a
    folder with a dot in front; `too_large`, also a text above 500,000 bytes; `not_text`, not UTF-8; `name`, a path that leads out of the ZIP; `encoding`, a name that is not
    UTF-8; `deep`, more than 20 levels, except in an export, or 2,500 bytes; `twice`; `link`; `encrypted`; `broken`.
  - In a ZIP with the comment of an export the order of the entries counts, headings stay where they are, and everything in the block counts. Only `confirmed` does not, because nobody
    confirmed the page here: it counts the pages that say so. Packed again without the comment it is a ZIP like any other.
  - `missing` and `left_out` name at most 1,000 each, and the counts are of all.
- An import into a workspace is one multipart request with a file of at most 64 MiB, whatever `max_upload_bytes` is.
  Who can write nowhere in the workspace, or not in the wiki, is refused before the file is read. Imports and dry runs go one after
  another.
- CSV header: `key,title,description,type,status,priority,assignee_email,parent_key,sprint,estimate,start_date,due_date,labels`,
  labels separated by commas. Only `title` is required, `key` is ignored except to match
  `parent_key`, and unknown names fall back to the default. Importing needs write access. With an API key, a
  row in progress without a due date is in `failed` where the standard asks for one.
- People are matched by email among those with access, also as assignees, in mentions and in fields.
  Others are left empty there and named in `failed`. Emails are exported only to callers who may see them. Imports are recorded as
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
| DELETE `/admin/users/{id}` | 204, with the rules of POST `/me/delete`. For the name of a program see [Programs of an agent](#programs-of-an-agent) |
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
| GET, PATCH `/admin/settings` | `{name, registration: "closed"\|"open", google: boolean, google_domains: string[], github: boolean, workspace_creation: "everyone"\|"admins", require_email_verification: boolean, oidc: boolean, oidc_join: boolean, version_check: boolean, job_steps_days: int, auto_update_mode: "off"\|"minor"\|"major", auto_update_wait_hours: int, auto_update_quiet_start: string, auto_update_quiet_end: string, auto_update_quiet_tz: string, auto_update_paused: boolean, reports_project_id: string, reports_enabled: boolean, reports_reason: string}` |
| GET `/admin/settings/providers` | AuthProvider[] |
| PUT `/admin/settings/providers/{provider}` | AuthProviderInput; answers AuthProvider |
| DELETE `/admin/settings/providers/{provider}` | 204 |
| POST `/admin/autoupdate/allow` | `{version}`; answers AutoUpdateStatus |
| POST `/admin/autoupdate/install-now` | `{version?}`; answers AutoUpdateStatus |
| POST `/admin/test-email` | 204 |
| GET, POST `/admin/webhooks`; PATCH, DELETE `/admin/webhooks/{id}` | Webhook; POST adds `secret` once |
| POST `/admin/webhooks/{id}/rotate-secret` | `{secret}`, shown once; the old one stops working |
| POST `/admin/webhooks/{id}/test` | Delivery |
| GET `/admin/webhooks/{id}/deliveries`, POST `/admin/deliveries/{id}/retry` | Delivery[]; retry answers the Delivery |

```ts
AdminUser = User & {last_seen_at, has_password, two_factor, providers: string[], email_verified: boolean}
AuthProvider = {provider: "google"|"github"|"oidc", source: "none"|"env"|"db", configured: boolean, enabled: boolean, client_id: string, has_secret: boolean, redirect_url: string, issuer: string, name: string, trust_email: boolean, join: boolean, allowed_domains: string[]}
AuthProviderInput = {client_id, client_secret?, issuer?, name?, trust_email?: boolean, enabled?: boolean}
System = {checked_at, version, go_version, uptime_seconds, memory_bytes, live_connections,
  database: {ok, engine, version, migrations, size_bytes, latency_ms},
  storage: {ok, backend: "disk"|"s3", bucket, files_bytes, free_bytes, last_backup_at,
    backups: [{place: "disk"|"s3", name, last_success_at, last_error, last_error_at,
      problem: ""|"failed"|"late"|"damaged"|"unchecked", check: BackupCheck|null}]},
  jobs: {waiting, failed}, webhooks: {waiting, failed},
  email: {configured}, sign_in: {password, google, github, oidc: boolean, registration},
  update: {state: "off"|"unknown"|"current"|"available", version, url: string, released_at, security: boolean, checked_at: number|null},
  auto_update: AutoUpdateStatus}
AutoUpdateStatus = {mode: "off"|"minor"|"major", wait_hours: int, quiet_start: string, quiet_end: string, quiet_tz: string, paused: boolean,
  last_next_at: number|null, last_action: ""|"nothing"|"wait"|"install"|"installing"|"watching"|"bad_signature", last_reason: string, last_candidate: string, wait_until: number|null,
  approved_version: string, install_now_version: string, bad_signature: AutoUpdateBadSig|null, reports: AutoUpdateReport[]}
AutoUpdateBadSig = {version: string, error: string, at: number}
AutoUpdateReport = {state: "started"|"installed"|"rolled-back"|"failed", version: string, detail: string, at: number}
BackupCheck = {archive, checked_at, state: "good"|"damaged"|"unchecked", error, issues, pages, files,
  skipped: ("rows"|"load")[]}
Webhook = {id, workspace_id, project_id, agent_id, name, url, event_kinds: WebhookKind[], enabled, created_at}
Delivery = {id, webhook_id, event_id, kind, state, attempts, status_code, last_error, created_at, delivered_at}
```

`check` is what reading the last nightly backup back found. `issues` and `pages` count the rows of the
database, with the trash. `skipped` names what was not checked: `load`, when a dump of PostgreSQL was
read but not loaded into a database (for lack of disk space or time, which is `unchecked` at once, or
in a `good` check saved by an older version before dumps were loaded, which becomes `unchecked` after
36 hours from server start or from `checked_at`, whichever is first), and `rows`, when an archive does
not say how many rows it has to have. `problem` is what administrators are told about; a backup is `late`
after 36 hours.

`last_action` in `AutoUpdateStatus` reflects the running version and the latest report: a candidate
that is not newer than the running version is never returned as `install` (it becomes `nothing` with
`last_reason: "up_to_date"`). A `started` or `installed` report recorded at or after `last_next_at`
overrides the stored decision (`started` returns `installing` before the switch and `watching` once
that version runs; `installed` returns `nothing` with `last_reason: "up_to_date"`). A `rolled-back`
or `failed` report holds until a later check stores a decision (`rolled-back` returns `wait` with
`last_reason: "rolled_back"`; `failed` returns `wait` with `last_reason: "failed_before"`, with
`wait_until` while retrying), and a failed check does not clear it. A version requested with Install
now can show as `install` again once a check stores that decision.

### Webhooks

Requests carry `X-Kura-Event`, `X-Kura-Delivery` and
`X-Kura-Signature: sha256=<hex HMAC-SHA256 of the body>`. The body has IDs, keys and names of fields,
never text that people wrote:

```ts
WebhookBody = {event_id, kind, project_key, issue_key, assignee, actor, sent_at,
  workspace_id, project_id, issue_id, page_id, comment_id, sprint_id, release_id,
  mentioned, status_id, status_category, fields: string[]}
```

- Every body has all of these. What does not apply is `null`, `project_key` and `issue_key` are `""`,
  and `fields` is `[]`. More fields may be added.
- `X-Kura-Event` is the event ID, the same as `event_id`, and stays the same when a delivery is
  repeated; `X-Kura-Delivery` is the delivery ID. `assignee`, `actor` and `mentioned` are user IDs, `actor`
  is `null` for the system, and `sent_at` is a timestamp. `assignee`, `status_id` and `status_category` are
  those of the issue after the change, for every kind about an issue.
- A webhook is created with `{workspace_id, project_id?, agent_id?, name, url, event_kinds?,
  enabled?}` and changed with the same fields except `workspace_id`. `event_kinds` has at least one
  kind and is `["agent.assigned"]` unless given. A test sends the kind `webhook.test` with an `event_id`
  that is in no history; its Delivery has `event_id: null`.

| Kind | Sent when |
|---|---|
| `agent.assigned` | An agent is to start or go on: assigned, approved, resent, its question was answered, or its plan approved or sent back. Then `comment_id` is what the person wrote |
| `agent.approval_needed` | An agent was assigned and its owner has to approve |
| `agent.stopped` | A person stopped the agent of an issue, or all work of the agent: then once for each of its open issues |
| `issue.created` | An issue was created, copies included |
| `issue.assigned` | The assignee changed, also to nobody, or a new issue has one |
| `issue.status` | The status changed |
| `issue.updated` | Anything else changed. `fields` names it: `title`, `description`, `due_date`, `field:ID`, `archived_at` and so on, `deleted_at` when it came back from the trash. Once per request, not per field |
| `issue.deleted` | Moved to the trash. Permanent deletion sends nothing |
| `issue.due`, `issue.overdue` | 24 hours before the due date ends, and when it ends, in the server's time zone; once for each due date of an open issue, whatever people chose for their reminders |
| `comment.created` | A new comment or reply. `issue_id` or `page_id` says where |
| `mentioned` | Someone is newly named in an issue, page or comment, once for each person or agent |
| `page.published` | A page was published, created as published or, being published, restored from the trash |
| `page.updated` | The title or text of a published page changed; `fields` names them |
| `page.deleted` | A published page was moved to the trash |
| `sprint.started`, `sprint.closed` | A sprint started or closed |
| `release.released` | The state of a release became `released` |

- One change can match several kinds and then sends one delivery for each that the webhook asks
  for. Drafts, comments and mentions in them, imports and changes of place send nothing.
- `project_id` limits a webhook to events of that project; without it the shared wiki is included.
- `agent_id` makes the webhook a wake-up call for that agent and for all names of its programs; `assignee` in the payload says for
  which. With the ID of a name it is for that name alone. It can only have the kinds
  `agent.assigned`, `agent.stopped`, `comment.created` and `mentioned` (422 `invalid`), and they then mean exactly this:
  - `agent.assigned`: the agent was assigned to an issue, or its owner approved, or someone resent, or a person answered its question or decided about its plan.
  - `agent.stopped`: a person stopped it on an issue. That is no wake-up and does not count as one. When it is asked to start again
    before this could be sent, it is not sent any more.
  - `comment.created`: a person commented on an issue assigned to the agent, done ones included. A
    comment by another agent does not count, so that two agents do not keep each other busy.
  - `mentioned`: a saved description, comment or published page newly names the agent, by a person or
    by another agent.
- An agent is never woken by its own actions, by the system, by an import or by a copy, nor while
  it is disabled, cannot read the issue or page, or its state on that issue is `needs_approval` or `stopped`.
  Assigning itself sends no `agent.assigned` to any webhook; its state is `working` at once, or
  `needs_approval` where the project asks for that. In a project
  with `agent_approval`, a comment wakes it only on an issue it was approved for, and a mention there
  or by its owner.
- One request wakes an agent at most once for each webhook and issue or page: `agent.assigned` goes
  before `mentioned`, and that before `comment.created`, among the kinds the webhook asks for.
- Other agents, and the names of one agent among themselves, can wake an agent 10 times on one issue or page within 24 hours, counted anew after a
  person did something there in the web app, and 60 times an hour in one workspace. Comments and
  assignments of people through an API key or MCP can wake it 10 times in the same way, and so can
  their mentions, because the key may be in the hands of the agent itself. An
  assignment beyond that sets `not_started` at once, sends no `agent.assigned` to any webhook, and
  people can resend it.
- Deliveries of one webhook about one issue or page are sent in the order of the events. A failed one
  holds back later ones during its first three retries, about six minutes.
- Comments and mentions do not change `agent_state`. Only `agent.assigned` sets `queued`.

### Other rules

- `/admin/users` has people and agents, without the names that no program uses any more, and takes `?q=` for name and email. The last active
  administrator cannot be removed, disabled or demoted (409 `last_admin`). A link to choose a
  password lasts 24 hours, a mailed one an hour; neither switches two-factor sign-in off.
- An administrator can make a member `owner`, for a workspace that lost its own. Being an
  administrator gives no access to the content of a workspace.
- `google` and `github` can be on only when they are configured (either by environment variables or
  through `/admin/settings/providers/{provider}`), and `providers` in `/instance`
  has only those that are on. The same holds for `oidc` and `oidc_join`, which lets new people join
  through it, and for `google_domains` (at most 100 ASCII domain names, empty by default; also editable
  when Google is configured by environment variables), which lets Google Workspace accounts whose
  verified ID token has a matching `hd` claim and `email_verified: true` join without an invitation and
  without a workspace. Existing accounts are never linked by email. Removing `google` through
  `/admin/settings/providers/google` clears `google_domains`. `require_email_verification` needs email. `name` is shown in the
  page title and in mails, "Kura" when empty. With `workspace_creation: "admins"`, others get 403.
- `/admin/settings/providers` manages `google`, `github` and `oidc` for signed-in administrators
  only (agents, API keys and connected programs get 403 `session_required`). Environment variables
  always win for a provider as a whole; such a provider has `source: "env"` and returns 409
  `managed_by_env` on PUT or DELETE. Secrets are encrypted at rest and never returned (`has_secret`
  only), never logged, audited or exported. Changing `client_id` or `issuer` requires sending
  `client_secret` again (422 `invalid` otherwise). For `oidc`, the issuer entered through the API
  must be a public `https://` address without a query, fragment or credentials, and its discovery
  document is fetched before saving (a failure returns 422 `invalid` and saves nothing). Removing a
  provider leaves account links intact (`oidc_identities` belongs to an issuer).
- `version_check` looks once a day for a newer Kura. `update` compares what was found with the running
  version: `state` is `off` also for a build without a version, and `unknown` when there was no answer for
  7 days. `version`, `url` and `released_at` are those of the newest version, and empty unless it is `available`. `security` says that a version since the
  running one repairs a security fault.
- `storage` tells where files are kept; `bucket` is empty for `disk`. `ok` means that the data
  folder and the bucket can be written. `free_bytes` is always the space for the data folder.
- `action` in the audit log also matches a group: `user` finds every `user.*`. The log keeps the
  names of the actor and the target after they are deleted.

## Runners and jobs

Runners execute agents on external machines for a single owner. People endpoints require a browser session for mutations (read endpoints accept a session or API key). Runner endpoints under `/runner/*` require `Authorization: Bearer kura_runner_...` except `POST /runner/pair`. A runner token opens nothing else, and no session cookie or API key opens `/runner/*`.

### People's endpoints

| Method and path | Body | Answer |
|---|---|---|
| POST `/runners/code` | — | `{code, command, expires_at}` |
| GET `/runners` | — | Runner[] |
| PATCH `/runners/{id}` | `{name?, max_jobs?, build_places?, paused?, quiet_hours?, disk?: {disk_limit_gb?, worktree_days?, build_disk_limit_gb?, build_copy_hours?, min_free_gb?}}` | Runner |
| POST `/runners/{id}/clean` | — | Runner |
| POST `/runners/{id}/check` | — | Runner |
| DELETE `/runners/{id}` | — | 204 |
| GET `/runners/{id}/worktrees/actions` | — | RunnerWorktreeAction[] |
| POST `/runners/{id}/worktrees/{key}/discard` | `{confirm_issue_key, confirm_commits, branch?}` | RunnerWorktreeAction |
| POST `/runners/{id}/worktrees/{key}/push` | `{branch?}` | RunnerWorktreeAction |
| GET `/runners/{id}/builds` | — | AgentBuild[] |
| GET `/projects/{id}/builds` | — | AgentBuild[] |
| PUT `/projects/{id}/builds/order` | `{task_ids: string[]}` | string[] |
| GET `/projects/{id}/env` | — | ProjectEnvVar[] |
| PUT `/projects/{id}/env/{name}` | `{value}` | ProjectEnvVar |
| DELETE `/projects/{id}/env/{name}` | — | 204 |
| GET `/projects/{id}/leak-allows` | — | ProjectLeakAllow[] |
| POST `/projects/{id}/leak-allows` | `{pattern}` | ProjectLeakAllow |
| DELETE `/projects/{id}/leak-allows/{allowId}` | — | 204 |
| GET `/agents/{id}/setup` | — | AgentSetup \| null |
| PUT `/agents/{id}/setup` | `{runner_id, program, model, effort, fallback_program?, fallback_model?, fallback_effort?, fallback_signed_out?, repair_model?, repair_effort?, instructions, wakes, works_for, at_once, max_minutes, max_job_tokens?, max_day_tokens?, git_name, git_email, brain_after_web?, stop_running?, enabled}` | AgentSetup |
| GET `/agents/{id}/jobs?state=&cursor=&limit=` | — | JobsPage |
| GET `/projects/{id}/jobs?state=&cursor=&limit=` | — | JobsPage |
| GET `/issues/{issue}/jobs` | — | AgentJob[] |
| GET `/jobs/{id}` | — | AgentJob |
| GET `/jobs/{id}/summary` | — | JobSummary |
| GET `/jobs/{id}/steps?after=seq` | — | JobStep[] |
| POST `/jobs/{id}/message` | `{body}` | AgentJob |
| POST `/jobs/{id}/stop` | — | AgentJob |
| POST `/jobs/{id}/retry` | `{fresh?}` | AgentJob |
| GET `/projects/{id}/teams` | — | ProjectTeamSummary[] |
| GET `/projects/{id}/team?of=` | — | TeamNode[] |
| GET `/projects/{id}/team/status?since=` | — | TeamStatusResult |
| POST `/projects/{id}/team` | `{role, agent_id, parent_id?, position?, program?, model?, effort?, instructions?}` | TeamNode |
| POST `/projects/{id}/team/agents` | `{program, model?, effort?, name?, runner_id?, parent_id?}` | `{agent, setup, node, project_changed: string[], needs_manager?: string[]}` |
| PATCH `/projects/{id}/team/{node_id}` | `{role?, agent_id?, parent_id?, position?, program?, model?, effort?, instructions?}` | TeamNode |
| DELETE `/projects/{id}/team/{node_id}` | — | 204 |
| GET `/projects/{id}/talks` | — | ProjectTalk[] |
| GET `/projects/{id}/talks/{agent_id}` | — | ProjectTalk |
| GET `/projects/{id}/talks/{agent_id}/jobs` | — | AgentJob[] |
| GET `/projects/{id}/talks/{agent_id}/messages?before=&limit=` | — | TalkMessage[] newest first |
| POST `/projects/{id}/talks/{agent_id}/messages` | `{body}` | AgentJob |
| POST `/projects/{id}/talks/{agent_id}/read` | — | 204 |
| GET `/projects/{id}/proposals?state=` | — | AgentProposal[] |
| POST `/projects/{id}/proposals/{proposal_id}/accept` | `{runner_id?, name?, fallback_program?, fallback_model?, fallback_effort?, fallback_signed_out?, repair_model?, repair_effort?, works_for?, at_once?, max_minutes?, max_job_tokens?, max_day_tokens?, enabled?}` | AcceptedProposal |
| POST `/projects/{id}/proposals/{proposal_id}/refuse` | — | AgentProposal |
| GET `/projects/{id}/planned-work` | — | PlannedWork[] |
| POST `/projects/{id}/planned-work` | `{template?, title?, description?, agent_id?, date, time, recurrence?, enabled?}` | PlannedWork |
| PATCH `/projects/{id}/planned-work/{work_id}` | `{template?, title?, description?, agent_id?, date?, time?, recurrence?, enabled?}` | PlannedWork |
| DELETE `/projects/{id}/planned-work/{work_id}` | — | 204 |

```ts
QuietHours = {enabled: boolean, days?: ("mon"|"tue"|"wed"|"thu"|"fri"|"sat"|"sun")[], from?: string, to?: string}
RunnerDiskDefaults = {disk_limit_gb, worktree_days, build_disk_limit_gb, build_copy_hours, min_free_gb}
RunnerDisk = {disk_limit_gb: number|null, worktree_days: number|null, build_disk_limit_gb: number|null, build_copy_hours: number|null, min_free_gb: number|null, defaults: RunnerDiskDefaults, clean_request_id?: string, clean_requested_at?: time}
RunnerFinishing = {version: string, running_jobs: int, last_seen_at: time|null}
Runner = {id, name, version, restart_due: boolean, restart_version?: string, platform, programs: {[name]: {version, signed_in, detail, signed_out?: boolean, signed_out_at?: time, limit_until?: time, sandbox_ok?: boolean, sandbox_detail?: string, models?: {id, label?: string, efforts?: string[], default?: boolean}[]}}, programs_checked_at?: time, check_request_id?: string, check_requested_at?: time, max_jobs, build_places, build_ready, browser_ready: boolean, paused_at, quiet_hours: QuietHours, in_quiet_hours, disk_used_bytes, disk_runner_bytes?: number, disk_build_bytes?: number, disk_free_bytes?: number, disk_total_bytes?: number, disk_low, disk: RunnerDisk, unpushed_worktrees: {issue_key, branch?, reason, bytes, commits?, removes_at?: time}[], memory_bytes, created_at, last_seen_at, online, state: "online"|"offline"|"paused"|"quiet", running_jobs, finishing?: RunnerFinishing}
RunnerWorktreeAction = {id, runner_id, issue_key, branch, commits, action: "discard"|"push", state: "queued"|"sent"|"done"|"failed", detail, requested_by: string|null, created_at, updated_at}
AgentBuild = {id, job_id, issue_id: string|null, issue_key, project_id, runner_id: string|null, command, state: "waiting"|"running"|"done"|"failed"|"time"|"stopped", sort_order, queued_at, started_at: number|null, ended_at: number|null, exit_code: number|null}
ProjectEnvVar = {name, value, updated_by: string|null, updated_at}
ProjectLeakAllow = {id, project_id, pattern, created_by: string|null, created_at}
AgentSetup = {agent_id, runner_id, program: "claude code"|"codex"|"antigravity"|"opencode", model, effort,
  fallback_program: ""|"claude code"|"codex"|"antigravity"|"opencode", fallback_model, fallback_effort, fallback_signed_out, repair_model, repair_effort, instructions,
  wakes: {assigned, answered, comment, mentioned, ci}, works_for: "owner"|"managers"|"members", works_for_agents: id[], own_programs: boolean, at_once, max_minutes, max_job_tokens, max_day_tokens, day_tokens_used, git_name, git_email, brain_after_web, enabled}
JobsPage = {jobs: AgentJob[], next_cursor: string|null}
AgentJob = {id, agent_id, issue_id: string|null, talk_id: string|null, project_id, runner_id, program, model?: string, effort?: string, fallback_reason?: "limit"|"signed_out"|"", choice_reason?: "repair"|"repair_after_fail"|"", reason, state: "queued"|"running"|"waiting"|"done"|"failed"|"stopped"|"canceled",
  attempt, detail, wait_cause?: string, branch?, talk_title?: string, started_by?: id|null, not_before, created_at, started_at, ended_at, tokens_used, cache_read_tokens, runner_away, brain: JobBrainStats}
JobBrainStats = {role_bytes, common_bytes, project_bytes, task_bytes, skills_bytes, total_bytes, new_session, outside,
  turn_ran, turn_input, turn_cache_write, turn_cache_read, turn_output, turn_tokens}
JobStep = {job_id, seq, attempt, kind: "text"|"tool"|"result"|"message"|"status"|"error", title, body, at, ms}
JobSummary = {job_id, state, empty, pull_request?: {number, title, url, state, build_state?, build_url?}, code?: {commits, files_changed?, lines_added?, lines_removed?},
  issues: {items: {id, key, title, action: "created"|"changed", status_from?, status_to?, changes?: string[]}[], total, more, hidden},
  comments: {items: {id, target_kind: "issue"|"page", target_id, target_key?, target_text, project_key?}[], total, more, hidden},
  pages: {items: {id, space_id, project_key?, title, action: "created"|"updated"}[], total, more, hidden},
  brain: {items: {id, target, action, status, title}[], total, more, hidden},
  builds?: {total, failed, items: {id, command, state, exit_code?}[], more},
  tokens_used, cache_read_tokens, work_ms, open_ends: {kind: "question"|"plan"|"unpushed", count?, detail?}[]}
TeamNode = {id, project_id, team_of, role, purpose: string, duty: "auto"|"divides"|"works", agent_id, agent_name, owner_id, parent_id: string|null, position, program: string|null, model: string|null, effort: string|null, instructions: string|null,
  created_at, updated_at, effective_program, effective_model, effective_effort, effective_instructions, effective_duty: "divides"|"works", has_children: boolean, has_setup, setup_enabled, has_runner, active_job?: AgentJob, limit_wait?: AgentLimitWait, tokens_today}
AgentLimitWait = {cause: "day_limit"|"month_limit"|"limit"|"signed_out"|"program_missing"|"sandbox", used?: int, allowed?: int, resume_at?: time, waiting: int}
TeamMemberStatus = {agent_id, name, role, purpose, duty: "auto"|"divides"|"works", effective_duty: "divides"|"works", program, model?: string, state, limit?: AgentLimitWait, issue_key?: string, waiting: int, parent_id?: id|null, has_children: boolean}
TeamStatusResult = {project_key: id, since: time, members: TeamMemberStatus[], finished?: {key: id, title, assignee?: string, resolved_at: time}[], waiting_for_person?: {key: id, reason, for_person?: boolean, for?: string}[], ready_pull_requests?: {key: id, url, title, build_state?: string}[]}
MessageAgentResult = {comment: Comment, job_id?: id, queued: boolean, note?: string, delivery?: QuestionDelivery}
ProjectTeamSummary = {user_id, name, agent_count, working}
TalkWaiter = {id, agent_id, agent_name: string, issue_id, issue_key: string, since}
ProjectTalk = {id, project_id, agent_id, agent_name, unread: boolean, open_questions: number, has_setup: boolean, created_at, updated_at, job: AgentJob|null, waiting_for: TalkWaiter[]}
TalkMessage = {id, job_id, kind: "message"|"answer"|"agent_answer"|"no_answer"|"question"|"plan", author_id: string|null, agent_id?: string, agent_name?: string, issue_id?: string, issue_key?: string, reason?: "paused"|"no_runner"|"runner_away"|"job_ended"|"timeout", late?: boolean, body, question?: Question, created_at, delivered_at: number|null}
AgentProposal = {id, project_id, proposed_by: string|null, role, program: "claude code"|"codex"|"antigravity"|"opencode", model, effort, fallback_program, fallback_model, fallback_effort, fallback_signed_out, repair_model, repair_effort, instructions, reason,
  state: "open"|"accepted"|"refused", decided_by: string|null, decided_at: number|null, node_id: string|null, agent_id: string|null, created_at}
AcceptedProposal = {proposal: AgentProposal, agent: Member, setup: AgentSetup, node: TeamNode}
PlannedWork = {id, project_id, template_id: string|null, title, description, agent_id: string|null, created_by: string|null, time_zone, run_time, recurrence: string|null,
  next_run_date, next_run_at, last_issue_id: string|null, last_run_at: number|null, last_skipped_at: number|null, enabled, created_at, updated_at}
```

- `POST /issues/{issue}/agent-messages` accepts any active connected program in the workspace that can read the issue's project when called by a connected program without a job (not confined); unreadable or disabled receivers return `404 not_found` and are omitted from multiple-match choices. It saves a marked comment, creates an `agent.messaged` inbox entry (no runner job, no mail), wakes listening sessions, refuses outside issues (`403 forbidden`), keeps the 20/hour and 60/day limits (429 `limit_reached` names when the next message is allowed in UTC RFC3339 and says another issue for the same work can be used), and fills `note` and `delivery` (`QuestionDelivery`, omitted when a session is listening) with the same reach rule as questions. For runner agent receivers, messages do not wait for open blockers (the prompt names holding blockers and tells the agent not to begin the blocked work); when a message waits for another reason (paused or switched-off agent, `agents_run` off, missing/unavailable runner, runner paused or away, quiet hours, backlog, busy issue, project/agent/runner concurrency limits, token or program limits, outdated runner, waiting open job, or delayed `not_before`), `note` explains which reason holds and what helps, hiding private runner details (name, quiet-hours end) and limit counts from other owners. Runner jobs keep replying only to connected programs that wrote to them on that issue. A confined runner job (from a report, self-error, imported/error issue, `from_outside_job`, or `outside_job` input) may also send on its own issue (`is.ID == job.issue_id`, when `issues.outside` is false) to an active connected program of the same owner that manages the project (`canManage`: both program and owner hold admin/owner/lead access); other owners' programs, non-managing programs that did not write first, people, and connected programs that did not write first on other issues return `404 not_found` (foreign issues still return `403 outside_scope`). Messages from jobs with outside text (`outside_issue` or `brain_outside`) carry `outside: true` on `Comment` and `Conversation` and `comment_outside: true` on notifications (and no runner job starts from the message or any mention inside it).
- `POST /projects/{id}/team/agents` creates an enabled runner agent (`agent_type: "runner"`, `own_programs: true`) and adds it to the caller's project team in one transaction (people only, project write access). Without `runner_id`, it picks an online runner of the caller where `program` is signed in, else the one seen last; no runner returns 409 `no_runner`. Without `model`/`effort`, it reuses what the caller used last with that program, else the runner's default model. `name` defaults to the program label and appends ` 2`, ` 3`, ... when the caller already has an agent with that name in the workspace. Role is `Team lead` for the top node and `Coder` below another node. When the caller manages the project, untouched default values (never recorded in `project.updated` events) turn on `agents_run` (first agent) and `agents_plans = "above"`, `agents_side = true`, `agents_reviewer_id = <top agent>` (first agent placed below another). Non-managers receive `needs_manager` listing what a manager would have to switch on.
- `GET /projects/{id}/talks/{agent_id}/messages` returns human messages (`kind: "message"`, `author_id` set), the talk agent's own answers (`kind: "answer"`, `author_id: null`, stored as delivered rows when a talk job ends or read from `agent_job_steps` for older ended talk jobs while steps exist), replies from other agents asked via `message_agent` from the talk (`kind: "agent_answer"`, `author_id: null`, `agent_id`, `agent_name`, `issue_id`, `issue_key`, optional `late: true`), notes when an asked agent did not answer (`kind: "no_answer"`, `author_id: null`, `agent_id`, `agent_name`, `issue_id`, `issue_key`, `reason`), and questions or plans waiting for a person (`kind: "question"` or `"plan"`, `author_id: null`, `agent_id`, `agent_name`, `issue_id`, `issue_key`, `question` read live from `questions` with no copy stored), sorted newest first by `(created_at, id)` with `before` paging across all kinds. A question or plan for a person goes into the chat with the direct parent agent in the owner's project team tree when one exists, or into the asking agent's own chat (creating the empty chat row without starting a job) when there is none above; a question naming a person other than the asking agent's owner stays out of chats (and leaves `talk_agent_id` empty). `ProjectTalk.open_questions` counts visible open linked questions and plans in the chat (excluding moved/deleted issues and questions naming another person), `ProjectTalk.has_setup` reports whether the agent has a runner setup, and `POST /projects/{id}/talks/{agent_id}/read` clears `unread` for the owner (browser session only). `ProjectTalk.waiting_for` lists open requests (`id`, `agent_id`, `agent_name`, `issue_id`, `issue_key`, `since`), oldest first. When the asked agent replies with `message_agent` on that issue, the answer returns to the chat (into its open job, or as the next turn gathered over a short window so close replies share one turn; late answers after `no_answer` still reach the chat) and does not start an issue job for the asker; an answer from a job with outside text or confinement marks and confines the chat turn the same way as an issue input (`outside`, `outside_job`). It returns `[]` for an agent on the caller's project team before the first message when the caller owns the agent; agents outside the team and projects the caller cannot access return `404` (non-owners receive `403`, including admins). On `TeamNode`, `team_of` is the owning person's user ID, `has_runner` reports whether the setup has a runner, `active_job` carries the newest open job in this project (talk jobs only for the owner), `limit_wait` reports an active token or program wait keeping queued jobs from starting (`cause`, optional `used`/`allowed` omitted for other owners, optional `resume_at`, and `waiting` count), and `tokens_today` sums counted tokens of that agent in this project today in the caller's time zone (talk tokens only for the owner). `GET /projects/{id}/teams` lists people with a team in the project (`user_id`, `name`, `agent_count`, `working`), caller first then by name; reading needs project read access. `GET /projects/{id}/team` accepts optional `of` (default: caller, or owner of calling agent; agent keys are refused `403` for another person's team). On `AgentJob`, `model` comes from the latest non-helper `agent_job_usage` row when reported, `effort` comes from the team node override or agent setup, and `talk_title` holds the first line of the starting message of a talk job. When returned to callers, queued unhanded jobs compute live `wait_cause` and `detail` values with numbers in batched queries (zero per-job queries): `runner_paused`, `runner_away`, `quiet_hours`, `project_full`, `agent_full`, and `runner_full` (for example `"2 of 2 jobs run on VPS"`). On `JobStep`, `tool` steps carry compact redacted JSON input in `body` when the program supplies arguments, and failed tool results are recorded with `kind: "error"`.
- Pairing codes work once and expire after 10 minutes. `max_jobs` is 1..32 (default 2). `build_places` is 1..8 (default 1); `build_ready` reports whether a separate build worker container is connected. Each entry in `programs` may include `sandbox_ok` and `sandbox_detail`; when `sandbox_ok` is `false`, queued jobs for that program wait with `wait_cause: "sandbox"` and show `sandbox_detail`. Each entry may also include `models` (at most 200 sanitized entries with `id`, optional `label`, optional `efforts`, and optional `default`); omitted when unknown or sent by older runners. `DELETE /runners/{id}` moves the runner's queued and running jobs to `waiting` (`wait_cause: "runner_deleted"`), sets their issues to `waiting`, and revokes their keys; when their agent setup gets a runner again while enabled, those jobs return to `queued`.
- `PATCH /runners/{id}` accepts an optional `disk` object (owner browser session only, never an API key or agent) where a number sets an override and `null` clears it back to the default: `disk_limit_gb` (`1..1000`, default `20`), `worktree_days` (`1..365`, default `3`), `build_disk_limit_gb` (`1..1000`, default `15`), `build_copy_hours` (`1..8760`, default `24`), and `min_free_gb` (`1..500`, default `5`). `POST /runners/{id}/clean` (owner browser session only, at most once a minute per runner, refused with 409 when offline) stores a new cleanup request ID; the next poll receives `disk.clean_now: true` with `disk.clean_request_id` until the runner polls once after receiving it or 10 minutes pass. `POST /runners/{id}/check` follows the same rules (owner browser session only, at most once a minute per runner, refused with 409 when offline, audited as `runner.check_requested`); the next poll receives `check_programs: true` with `check_request_id` until delivered once or 10 minutes pass, and `programs_checked_at` records when the runner last ran a full program check (omitted when older runners do not report it). `disk_runner_bytes`, `disk_build_bytes`, `disk_free_bytes`, and `disk_total_bytes` are optional fields omitted when the runner does not report them; `disk_used_bytes` stays for compatibility.
- `GET /projects/{id}/env` is readable by anyone who can write in the project; `PUT` and `DELETE` require manage rights in a browser session. At most 100 entries, 4 KB each, 64 KB total (names plus values). Secret-like values (private keys, known token prefixes, JWTs, non-local DB URLs) and reserved variable names (`PATH`, `HOME`, `LD_*`, `DYLD_*`, `GIT_*`, `KURA_*`, etc.) are rejected with 400. Values are passed only to the build worker container.
- `GET /runners/{id}/builds` and `GET /projects/{id}/builds` return waiting, running, and recent finished builds without build output. `PUT /projects/{id}/builds/order` (`{task_ids: string[]}`, browser session + project manage rights) sets the waiting build order for issues of the project (returning the resolved issue IDs). Live message `build.changed` carries `project_id`, `issue_id`, `id`, and `runner_id` so clients refresh only the affected runner list.
- `GET /projects/{id}/leak-allows` lists secret-guard allowlist patterns (manage rights). `POST` and `DELETE` require manage rights in a browser session (at most 100 relative paths or globs per project).
- `POST /runners/{id}/worktrees/{key}/discard` requires the runner owner's browser session and matching `confirm_issue_key` and `confirm_commits`; `POST .../push` also requires write access and `agents_rights != "local"`. Both refuse while a job for the issue is running, need `branch` when the issue has more than one worktree, and end as `failed` when the runner does not take them within an hour.
- `POST /jobs/{id}/retry` accepts optional `{fresh: true}` to clear saved sessions for the issue and create a new branch (`-2`, `-3`, ...; neutral `kura/<12-char id tail>` in public repositories, `kura/<key>` in private ones), leaving older branches and pull requests untouched. `RunnerJobRepo` and `RunnerGitActionRef` include optional `private` (missing counts as public) and optional `squash_bases: [{pr_number?, head_sha, squash_sha}]` (recorded squash merges for non-read-only, non-`merge` jobs, `retarget`, and `follow` targeting the default branch; never for `follow` targeting an open lower pull request, with the stacked base pull request ordered first when present), and `RunnerJobRepo` includes `expect_new_branch` when Kura has no recorded work on the branch yet, `pushed_head_shas` with a short list (up to 20) of commit SHAs Kura recorded pushing for that issue, repository, and branch across `agent_job_pushes`, `agent_jobs.pushed_head_sha`, and finished `runner_worktree_actions` push actions (never `agent_jobs.head_sha`), and for review jobs against a linked, open or draft, non-fork pull request in the same repository `review_head_sha`, `review_pr_number`, and (when non-empty and not the default branch) `review_branch` so the runner checks out that exact commit detached without granting push access. `Issue.active_branch` shows the branch of the newest job.
- `GET /jobs/{id}/summary` returns a record-derived summary of what a job created or changed (at most 20 items per kind, with `more` and `hidden` counts for entries the caller may not read). Brain changes follow `brainViewer` rules; API keys receive only the `hidden` count. `changes` holds field names (`due_date`) and `resolved`, `reopened`, `deleted`, `restored`. Code counts are those of the job itself; when the default branch came into the branch meanwhile, those of the whole branch. `work_ms` leaves out the time a job waited. Old jobs show what existing records hold. The same compact summary (capped at 1.5 KB, titles inside a randomized untrusted data block) is attached to `child_done` inputs for the parent team agent and available via the `get_job_summary` MCP tool.
- `GET /agents/{id}/jobs` and `GET /projects/{id}/jobs` return newest-first cursor-paginated `JobsPage` slices filtered by optional comma-separated `state` and caller visibility.
- `AgentSetup.brain_after_web` (owner only, default `false`) makes brain changes wait for owner approval when `agents_internet` is `read` (`open` always waits).
- `UndoBrainChange` requires the page revision to still match `after_revision`, else returns 409 `stale` with `conflict: {page_id, expected_revision, current_revision, current_title, current_body, before_title, before_body, after_title, after_body}`. Undo never deletes `brain_pins`.
- `quiet_hours` pauses starting new jobs on the runner in the owner's `time_zone` (off by default, `from`/`to` as `HH:MM`, wrapping past midnight when `from > to`). Running work continues. `GET /runners` reports `state` (`online`, `offline`, `paused`, `quiet`), `version`, `restart_due`, `restart_version`, `programs` (including `signed_out`, `signed_out_at`, and `limit_until` from per-runner program state), `disk_used_bytes`, `disk_low`, `unpushed_worktrees` (up to 50 entries, returned only to the owner; `removes_at` is the moment at which Kura orders the removal by itself, see [runner.md](runner.md#disk-limit-and-cleanup)), and `memory_bytes`.
- Token limits count **fresh input, cache writes, and output**; **cached reads are stored (`cache_read_tokens`) but not counted**. Defaults protect newcomers: `max_job_tokens` `3000000`, `max_day_tokens` `15000000` (per agent per day in the owner's time zone), and `projects.agents_month_tokens` `100000000` (per project per month in the project's time zone); `0` disables a limit. Reaching the per-job limit stops the running job through the normal stop with a clear `detail` and notifies the parent team agent with `child_failed`. Reaching the daily or monthly limit mid-run revokes the job key so the runner ends cleanly (saving local changes), re-queues the job with `not_before` at the next period without notifying the parent agent, and wakes it immediately if the limit is raised.
- Only the owner of an agent may read or change its setup (including `fallback_program`, `fallback_model`, `fallback_effort`, `fallback_signed_out`, `repair_model`, and `repair_effort`; API keys and agents receive 403 `session_required`). `fallback_program` may equal `program` only with a different `fallback_model`; `fallback_signed_out` applies only when `fallback_program` is a different program. `repair_model` and `repair_effort` (empty by default) set a cheaper choice used on the first try of `conflict` and `ci` jobs when the active program matches the setup's program (empty fields reuse the normal model or effort); the cause and cheap choice persist across interrupts, limits, sign-outs, moves, and retries of the same try (a waiting repair job replaced by `review_changes` is canceled to keep its cheap-try history while a fresh normal `review_changes` job starts, and a job detached from a merged pull request clears repair fields and uses the normal choice), and a later try on the same issue, starting head, and cause—or after an unresolved cheap try or overlapping CI check for the same cause—runs with the normal choice and sets `AgentJob.choice_reason: "repair_after_fail"` (first try sets `"repair"`). A solved conflict that pushed a new commit or a different failing CI check after a pushed fix starts cheaply again. A usage limit on `repair_model` is tracked per model even without a same-program fallback. `instructions` allows up to 20,000 characters; `max_minutes` is 1..1440 (default 120). Changing the runner or disabling the setup revokes running/handed job keys and moves those jobs to `waiting`. Tightening `works_for` removes the agent from project team trees where another person added it (reparenting its children).
- `works_for` limits who may start the agent (`owner`, `managers` of the project, or anyone who can write there). In a project's team tree, an agent strictly above another may start it by assignment (checked in `mayStartAgentSetup`). Team agents do not wake each other in circles: only above-to-below by assignment, and below-to-above on sub-issue completion (`child_done`), decision (`child_question`), or failure (`child_failed`). Multiple sub-issue events while the parent job is open collapse into one job with several inputs naming which sub-issue keys are finished, need a decision, failed, or remain open.
- Each person has an own team tree per project (`team_of`), made only of their own agents (`agent.owner_id = team_of = caller`), with at most one root node (`parent_id: null`) per `(project_id, team_of)`, no cycles, and each agent at most once per project (but across multiple projects). Creating, changing, or moving nodes requires a browser session and project `write` access, and only the person of that team may change or move its nodes (project managers cannot change another person's team). Deleting a node is allowed for that person and for project managers. Agents of different teams never give work, answers, messages, plans, or summaries to each other and never wake each other by comments; `works_for` still governs human-triggered runs on issues. Node `program`, `model`, `effort`, and `instructions` override the agent's setup for that project when non-null (empty string in PATCH clears an override); readers who do not own the node's agent receive only role, agent, program, and place (`model`, `effort`, `instructions`, and their effective counterparts are omitted/empty).
- Project talks give one direct conversation per `(project_id, agent_id)` without an issue or worktree. Only the owner of the agent (who can read the project) may read talks, talk jobs, messages, steps, summaries, and live talk events, or post, message, stop, or retry a talk (browser session required); non-owners including admins receive `403`. Jobs on issues remain visible to everybody who can read the issue. Messages are returned newest first with `before` (ID of the last item received) and `limit` (default 50, max 200). Talk job keys have `read,write` scope limited to the project (never delete, never manage), `project.rights` is `local`, and `repo` is `null`.
- Agent proposals let the top agent of a person's team propose a new agent for that team (at most 5 open proposals per team per project; nothing runs until accepted). Proposals are returned only to the owner of the proposing or created agent. Accepting requires a browser session, project `write` access, and ownership of the proposing agent, and creates the agent, setup, and team node under the owner's current root using the acceptor's runner. Refusing requires the owner (or a manager when the proposing agent was deleted).
- Planned work creates issues at a scheduled date/time or recurrence (`internal/recurrence`, optional issue template) assigned to an agent, skipping creation while the previous issue is still open. Mutations require a browser session and project `manage` access.
- An agent runs at most `at_once` jobs at a time (default `1`, range `1..8`), within `max_jobs` of its runner. Queued jobs run in order: message or answer first, then begun work, then issue priority, then board rank, then age. A job whose issue has an open blocker or is in the `backlog` category stays queued with `detail` explaining why, and wakes automatically when the last blocker finishes or the issue is planned. Finishing a job wakes the runner for the next queued job immediately.
- Live updates send `job.changed` (`{kind, id, issue_id?, talk_id?, workspace_id, project_id}`), `job.steps` (`{kind, id, issue_id?, talk_id?, seq, workspace_id, project_id}`), and `talk.changed` (`{kind, talk_id, workspace_id, project_id}`, when a talk's `waiting_for` list, `unread` flag, agent answers, no-answer notes, or linked questions/plans change) only to people who can read the issue (or, for talks, only the owner of the agent while they can read the project).
- Step logs are purged after `job_steps_days` (admin setting, default 30 days, range 1..3650).
- `IssueDetail.job` contains the current or newest runner job for the issue (or `null`), with `runner_away` true when queued and its runner is offline, paused or removed, or when running and its runner has not been seen for 15 minutes. After 24 hours without seeing its runner, clean-up moves a running or handed-out job to `waiting` (`wait_cause: "runner_gone"`) and revokes its key; a late `/runner/jobs/{id}/end` from the same runner and attempt is still accepted idempotently unless a person stopped, retried, or reassigned the issue in the meantime. An issue with a queued, waiting, or running job (whose runner was seen within 15 minutes) is not marked `not_started` or `quiet`, and an issue with any open runner job is never taken back automatically.
- Inbox notices and events fire once per actionable cause only: `runner.signed_out`, `runner.away` (15 min unseen while work runs or waits), `runner.disk_low`, `runner.unpushed`, `runner.limit_reached` (when a daily, monthly, or program usage limit stops waiting work; again only after the limit is lifted and reached anew, with no mail, opening the agent's Runs tab), and `runner.brain_pending` (for non-issue brain changes) go to `system_notices` for the owner in a browser session (visible to non-admins for `runner.*` kinds only); `agent.job_failed` and `agent.ci_exhausted` go to `responsibleFor`; `agent.proposal_created` goes to the proposing agent's owner; and `agent.brain_pending` goes to the agent's owner. `NeedsYou` counts both issue `items` and `agents` in `total`, and `NeedsYou` and `Report` surface these causes alongside waiting and newest failed issue jobs (with `runner_name`, `title`, `program`, `commits`, `detail`, and `next_step`), removing each entry automatically once resolved.
- Each job handoff creates a hidden ephemeral API key (`read,write`, limited to the project, `own_names: false`, name `Job KEY-1`), excluded from key listings and revoked when the job ends, stops, is canceled, paused, reassigned, or its runner is deleted.

### Documentation MCP servers (`/me/mcp-servers`)

External documentation MCP servers belong to one signed-in person and are passed to every runner job of agents they own when the project's `agents_internet` is `read` or `open`. All four endpoints require a browser session; API keys receive 403 `session_required`.

| Method and path | Body | Answer |
|---|---|---|
| GET `/me/mcp-servers` | — | `AgentMCPServer[]` |
| POST `/me/mcp-servers` | `{name, url, key?, enabled?}` | `AgentMCPServer` |
| PATCH `/me/mcp-servers/{id}` | `{name?, url?, key?, enabled?}` | `AgentMCPServer` |
| DELETE `/me/mcp-servers/{id}` | — | `204` |

```ts
AgentMCPServer = {id, name, url, has_key: boolean, enabled: boolean, builtin: string|null, created_at: int, updated_at: int}
```

- Responses expose `has_key` only, never the stored key. Keys are sealed at rest with purpose `mcp-server:<id>`.
- Context7 (`https://mcp.context7.com/mcp`, `Authorization: Bearer`) appears as `builtin: "context7"` and enabled without a database row (`created_at` and `updated_at` are `0`) until disabled or given a key via `PATCH /me/mcp-servers/context7`. Built-in servers cannot be deleted (409 `builtin`), renamed, or repointed.
- Names must match `[a-z0-9-]{1,32}` and cannot be `kura`. URLs must use `https`, have no userinfo or fragment, and reject `localhost`, private, loopback, link-local, and reserved addresses (same rules as webhooks). Command-started MCP servers are not accepted. At most 10 servers per person (including built-in Context7; 409 `limit_reached`).
- `PATCH` with `key: ""` removes the stored key. Changing `url` clears the stored key unless a new `key` arrives in the same request, so a key cannot be redirected to another host.

### Runner endpoints

| Method and path | Body | Answer |
|---|---|---|
| POST `/runner/pair` | `{code, name, platform, version}` | `{token, runner}` |
| POST `/runner/poll` | `{instance, finishing?, version, restart_due?, restart_version?, platform, programs, programs_checked_at?, running: [{job, attempt, holds?}], free, disk_used_bytes?, disk_runner_bytes?, disk_build_bytes?, disk_free_bytes?, disk_total_bytes?, disk_low?, unpushed_worktrees?, memory_bytes?, build_ready, browser_ready?, in_container?}` | `{jobs, inputs, stop, max_jobs, paused, build_places?, build_order?, worktree_actions?, check_programs?, check_request_id?, finishing?, disk}` |
| POST `/runner/builds` | `{builds: [{id, job_id, issue_id, command, state, sort_order, queued_at, started_at?, ended_at?, exit_code?}]}` | `{}` |
| POST `/runner/jobs/{id}/inputs` | `{delivered: [id], attempt?}` | `{}` |
| POST `/runner/jobs/{id}/session` | `{attempt, session}` | `{}` |
| POST `/runner/jobs/{id}/steps` | `{attempt, steps: [{seq, kind, title, body, at, ms}], usage?: UsageLine[]}` | `{}` |
| GET `/runner/jobs/{id}/open-question?attempt=` | — | `{open: boolean}` |
| POST `/runner/jobs/{id}/paths` | `{attempt, paths}` | `{}` |
| POST `/runner/git-actions/{id}/git` | `{for, through_server?}` | `{token: id, expires_at: time, push_path?: string}` |
| POST `/runner/git-actions/{id}/result` | `{outcome, head_oid?, target_oid?, conflict_files?, detail?}` | `{}` |
| POST `/runner/jobs/{id}/end` | `{attempt, outcome: "done"|"failed"|"signed_out"|"limit"|"time"|"stopped"|"waiting", detail, wait_cause?, until?, last_messages?, usage, session_full?, brain_turn?, commits_count?, files_changed?, lines_added?, lines_removed?, unpushed_commits?, unpushed_after_merge?, unpushed_files?, unpushed_files_more?, head_sha?, pushed_head_sha?}` | `{}` |
| POST `/runner/jobs/{id}/git` | `{attempt, for: "read"|"push", through_server?}` | `{token: id, expires_at: time, push_path?: string}` |
| POST `/runner/jobs/{id}/artifacts` | `{attempt, repo?, tag?, run_id?, workflow?, name?}` | `{repo, tag?, commit_sha?, artifacts, unfinished_runs?, truncated_runs?, message?}` |
| POST `/runner/jobs/{id}/artifacts/download` | `{attempt, repo?, tag?, run_id?, workflow?, name}` | `application/zip` (`X-Kura-Artifact-Digest`, `X-Kura-Artifact-Meta`) |
| POST `/runner/jobs/{id}/ci` | `{attempt, repo?, pull_request?, commit?, run_id?, workflow?}` | `{repo, pull_request?, commit_sha?, runs, runs_total, runs_truncated?, logs_truncated?, message?, notice}` |
| POST `/runner/jobs/{id}/pull-request` | `{attempt, branch, head, commits?, title, body, explicit?}` | `{number, url}` |
| POST `/runner/jobs/{id}/screenshot` | `multipart/form-data` (`attempt`, `name?`, `text?`, `image`) | `{comment_id, file_id, file_url, markdown}` |
| POST `/runner/worktrees/{id}/git` | `{through_server?, repo?}` | `{token: id, expires_at: time, push_path?: string, repo?: string}` |
| GET `/runner/jobs/{id}/push/{attempt}/repo.git/info/refs`, `/runner/git-actions/{id}/push/repo.git/info/refs`, `/runner/worktrees/{id}/push/{repo}/repo.git/info/refs` | `?service=git-receive-pack` | bytes |
| POST `/runner/jobs/{id}/push/{attempt}/repo.git/git-receive-pack`, `/runner/git-actions/{id}/push/repo.git/git-receive-pack`, `/runner/worktrees/{id}/push/{repo}/repo.git/git-receive-pack` | the message of `git-receive-pack`, plain or gzip, up to 2 GiB | bytes |
| POST `/runner/worktrees/{id}/result` | `{ok, detail?, head_sha?}` | `{}` |

- `POST /runner/pair` needs no token and is rate-limited like sign-in. Invalid, used or expired codes return 410 `expired`.
- `POST /wake/poll` and `POST /wake/wrote` accept only a `kura_wk_...` wake key created for a connection via `POST /me/api-keys/{id}/wake-key` (every other API and MCP route refuses wake keys with `401 bad_key`, and browser sessions, API keys, OAuth tokens, and runner tokens are refused here). `POST /wake/poll` waits up to `wait_seconds` (default and max 25, uncompressed) until a waiting item from the mailbox can wake the session, the wait expires, a newer poll replaces the same `(connection_id, session_id)` (`replaced: true`), the server is stopping (empty answer at once without claiming items), or the parent connection ends (`401 bad_key`). `repo` is normalized with any user name, token, port, query, fragment, and trailing `.git` stripped, keeping the host (when it contains a dot or is a bracketed IPv6 literal) and the full path; hosts without a dot (such as SSH aliases) are treated as unknown; non-empty values that cannot be normalized (such as single-segment URLs, `file://` remotes, relative paths, or strings over 300 characters) are stored as a fixed marker without credentials so they never match a project repository and are not treated as repository-less. A session counts as open for 60 seconds after its last poll (`wake_sessions.last_polled_at`), and is busy (still open) from a wake until its next poll (`wake_sessions.working_since`), for at most 2 hours, so a gap between two polls, an active woken turn, a restart, or a second server during a change-over does not drop a higher-priority session. For directed entries (questions, plans, `question.answered`, `question.corrected`, `question.plan_decided`, `question.asked_back`, `question.noted`, `question.closed`, `agent.messaged`, and `mentioned`), selection checks: (1) for questions, plans, and question notifications, the session that wrote last on the receiver's side of the question, then the session holding the issue (`wake_issue_holders` matching `issues.claimed_key_id` on the open issue); for `agent.messaged` and `mentioned` on an issue, the holder first, then the last writer on the issue — waiting up to 10 minutes after entry creation if a preferred session is busy, (2) an open session whose folder matches a connected GitHub repository (including former names, on `github.com`) or `project_repo_addresses` entry of the project, newest `last_active_at` first (`active: false` preserves it), (3) once the entry is 2 minutes old and neither (1) nor (2) is open or busy, an open session without a repository when the project has at least one repository (never a session in another repository, including on retries), or any other open session when the project has no repository, of the same person whose connection can read the project, newest `last_active_at` first, or (4) waiting until one opens. Other wakeable items (self-assignments and `issue.review_needed`) use only step (2). Entries without a project wake nobody. When an item wakes a session in a folder that does not match its project, `other_project` carries the project key. Directed entries retry up to 3 different sessions, 10 minutes apart, when neither opened nor closed; step (3) does not apply to a retry either while a session of (1) or (2) is open or busy; reading (`get_task` with the question or issue) or writing in the conversation (answer, ask-back, note, plan decision, comment, message) with a non-job key of the receiver marks all waiting directed entries of that conversation opened, including entries not yet woken (keeping the first `opened_at` for the current item on repeated reads). When an open question or plan on a held issue was opened but remains unanswered at the same text count 10 minutes after `opened_at`, the holder session has not been tried yet, and the newest words are not from the holder session itself (the reminder is skipped only when the holder is the recorded last writer and the author of the newest `question_texts` row, or `asked_by` when there are no texts, matches the holder connection's main user), only that holder session wakes once (without restarting retries or keeping other sessions waking; an answer, plan decision, ask-back, note, withdraw, or close ends it). After the third try and 10 more minutes they stay in the inbox with no email. Open, unseen (for the receiver; `seen_at` is ignored on `waits_for_asker`) questions and plans with a single receiving owner carry `delivery: {state: "no_session" | "unopened", tries?, reason?: "no_hook" | "asleep" | "no_connection", program?, last_used_at?, hook_supported?, next?}` on API reads, `POST /issues/{issue}/questions`, `POST /projects/{id}/questions`, `ask_question`, and `get_task`, counting busy sessions as open. `no_session` uses `connectionReach` with the same `wakeSessionEligible` rule as session selection (batched across receivers, projects, last writers, and issue holders in `attachQuestionDelivery`, and per issue in `message_agent`; only connections whose owner account can reach the workspace and project, omitting agent-only details for personal keys). When a project has repositories, a connection whose only open session is in another repository (and is neither writer nor holder) reports `asleep` rather than `listening` or `no_hook`; the projectless members view still counts any open session as `listening`. When several connections exist, it prefers a named program and the most recently used one (so an active connection without a hook beats an older asleep hook). `hook_supported` is `true` only when `reason` is `no_hook` and the program supports a Kura wake hook (Claude Code, Codex, OpenCode); it is omitted for Antigravity and other clients so they never get hook setup advice. `unopened` keeps only `state`, `tries`, and `next`. Empty fields are omitted, and IP addresses, session IDs, folder or repository names, key prefixes, and other workspace or project names are never exposed. Entries created before `wake_keys.created_at` do not wake (for an asked-back or passed-on question or plan, the time of its newest text or `agent.passed_question`/`agent.passed_plan` event counts). Multiple waiting items for the same issue are merged into one entry (question over plan over news), while every merged item is marked claimed and `count`, `questions`, `plans`, and `news` match the merged list. After a wake, the hook session is paused (`last_woken_at` in `wake_sessions`, surviving restarts) until a call to Kura arrives on the same connection later than that wake (`POST /wake/poll`, `POST /wake/wrote`, `PUT /usage`, and bare protocol messages do not lift it); two sessions on the same connection cannot be told apart, so a call from either may lift the pause.
- `POST /wake/wrote` records `session_id` as the last writer on the wake key owner's side of `question_id` or `task_id` (key or ID, including closed questions) only when this wake key's own connection wrote last in that conversation (`ask_question`, `answer_question`, `decide_plan`, `note`, `message_agent`, or issue comment). With `claim: true` (requiring `task_id`, rejecting `question_id` with 422), it records `session_id` as the holder of the open issue in `wake_issue_holders` only when `issues.claimed_key_id` equals the wake key's connection. Another connection, missing target, or unreadable target returns 404. Length limits match `/wake/poll` (`session_id` and IDs up to 128 chars, `repo` up to 300 chars).
- `POST /runner/poll` waits up to 25 seconds when there is nothing to return, woken in memory on changes without holding a database transaction (including when a job ends on that runner or when disk settings, a cleanup request, or a program check request change), and answers empty at once without claiming new jobs or actions when the server is stopping (still returning any work already claimed by that poll). Each response includes `disk: {disk_limit_gb?, worktree_days?, build_disk_limit_gb?, build_copy_hours?, min_free_gb?, clean_now?, clean_request_id?}` (empty object when all overrides are null and no cleanup is pending; `null` only on stale/superseded empty responses or when stopping), and includes `check_programs: true` with `check_request_id` once when a manual program check was requested. Each poll takes a single sequence number when it begins; if a newer poll has begun, every transaction of the older poll checks the sequence under the runner lock, changes nothing, and returns an empty answer. Canceling a waiting poll releases its waiting slot immediately, and a newer poll supersedes any older waiting poll for the same runner. A new `instance` replaces the older one. Older runners omit `finishing` and receive 409 `replaced` immediately as before. A runner that sent `finishing: false` (and was seen within 15 minutes with running jobs) moves into the runner's single finishing slot instead, or a process may enter it directly by sending `finishing: true` (unknown instances still receive 409 `replaced`). While finishing, responses carry `finishing: true` and only inputs, stops, and move orders for jobs owned by that instance, using an independent poll sequence (`drain_poll_seq`); new jobs, disk cleanup, program checks, worktree actions, and git actions go only to the active process, and actions on a copy held by a finishing job wait without expiring (getting a fresh 1-hour window once that job ends, while server-side stops, reassignments, closed pull requests, and access changes keep ownership until the finishing process polls without the job or is evicted/expired). Limits (`max_jobs`, `agents_at_once`, `at_once`, one job per issue/talk) count both processes together. A third process moving a second one into the finishing slot evicts the oldest into `old_instances` (409 `replaced`) and re-queues its jobs once (or `waiting` after a second interruption), and a finishing process silent past 15 minutes is expired the same way. `GET /runners` includes `finishing: {version, running_jobs, last_seen_at}` while finishing jobs remain. Against a 2.3.0 server, `finishing` is rejected with 422 `invalid` (`unexpected property`), so newer runners omit it and fall back to legacy replacement. Handed-out jobs include `next_seq` (the next step sequence number, highest stored `seq` + 1 or `1` when none exist), `issue: {id, key, former_keys?, title, description?, outside?, url}` (with `description` cleaned and shortened for pull request fallback), `project: {id, key, rights, build, internet}`, optional `mcp_servers: [{name, url, key?}]` (when `project.internet` is `read` or `open`), `own_home?: true` (set only by the server, for a job on text from outside, which includes every job on a branch that such a job wrote: the runner gives it a home, session folders and a build home that no other job of the project uses; runners before 2.7.1 ignore it; a job that would get it is not handed out with `program: "opencode"` and stays queued with the reason in `detail`), `repo.merge_default` (boolean, `true` when the job's pull request conflicts with the default branch), and a prompt asking the agent to follow `CONTRIBUTING.md` and recent commits, not to commit, and to end with `Commit:`, `PR-Title:`, and `PR-Body:` ... `End-PR` when files changed.
- `POST /runner/jobs/{id}/git` answers a one-hour, single-repository GitHub App installation token with `contents:read`. No route gives a runner a token that can write: with `for: "push"` and `through_server: true` it checks the right to push and adds `push_path`, the address below `/runner` where git pushes (see the next point); the same holds for `POST /runner/git-actions/{id}/git` and `POST /runner/worktrees/{id}/git`. Without `through_server`, a `push` is refused with 403 `runner_outdated`, except for a job or action that was handed out before the server was updated, which still gets a token with `contents:write`. Projects with `agents_rights: "local"` refuse `push` with 403 `forbidden`, and branches whose pull request is already merged refuse `push` (and `POST /runner/jobs/{id}/pull-request`) with 409 `branch_merged`; `for: "read"` remains allowed for a job canceled or stopped because its issue was resolved or its pull request was merged (while the runner, agent, and project still allow reading) so the runner can refresh the default branch before reporting unpushed commits. The repository is chosen by `issues.repo_none` (no repository, empty folder, no commit instructions), else `issues.repo_id` (manager-only field; `"none"` sets `repo_none = true`), else the repository of an active link on the issue, else the sole connected enabled repository. When more than one repository is enabled and none is chosen, the job moves to `waiting` (`wait_cause: "repo"`).
- For a worktree, `through_server` needs `repo`, the `owner/name` of the repository of that worktree (422 `invalid` without it). The server takes it only when that repository is enabled for the project and a job or a pull request of the issue has had the branch of the action there; otherwise 409 `repo_mismatch`. It answers `repo` and puts the ID of the repository into `push_path`, and the runner pushes only when the answer names the repository of its worktree. Without `through_server` the repository is that of the newest job of the issue.
- Pushing goes through the server, by git smart HTTP below `push_path`. git signs in with HTTP Basic, the runner token as the password; every other caller and way of signing in gets 401. `GET …/info/refs?service=git-receive-pack` passes on the advertisement of the repository (no other service: 403). `POST …/git-receive-pack` reads the commands up to the flush packet, at most 8 KiB, and passes on exactly one update of the branch of that job, git action or worktree action; the objects are streamed as they arrive. Another ref, more than one, a deletion, push options, shallow or signed-push lines are refused, and nothing is sent to GitHub. Both requests check the same conditions as the token request did, so a job that ended or rights that were taken away refuse the push. A refusal of the first request is a plain text with the status, one of the second the report of `git-receive-pack` (`ng <ref> <reason>`) where git asked for one. One push runs at a time for each job or action, a push may take 10 minutes. When GitHub does not answer the first request with success, the server answers 409 `git_refused` for a refusal (a 4xx status but 429) and 502 `git_down` otherwise. A runner tries a push again, up to 10 times with the pauses of its token request, when it broke off on the way (no connection, 502, 503, 504) or an earlier try still runs or has moved the branch in between; a refusal is final.
- A runner before 2.7.1 gets no job that may push (a job on an issue with a repository that is not read-only, in a project whose `agents_rights` is not `local`) and no git action that was not sent to it yet. The job stays `queued` with a `detail` that says to update the runner; after 25 hours the wait counts as a standstill of the team and of the issue. Read-only jobs and jobs without a repository are handed out as before.
- `POST /runner/jobs/{id}/pull-request` opens pull requests as draft (falling back to non-draft if a private repository refuses drafts and no open question is waiting on the issue) or finds the open pull request for the job's branch, links it to the issue as Kura links pull requests, records whether Kura opened it and hashes of the title/body it wrote, and records the pushed head commit plus optional runner-created `commits`. Its scoped token includes `contents:read` alongside `pull_requests:write`; when no open pull request exists and the branch has no commits ahead of its base (or ahead of its recorded stacked base head when the stacked base was removed, or when GitHub refuses creation with "no commits between"), it opens no pull request (and does not fall back to the default branch) and returns `{number: 0, url: ""}`. Temporary, rate-limit, and access errors while comparing commits return the same `git_*` errors as open pull request lookup so the runner retries instead of failing. Runner paths and `file://` links are rewritten to repository-relative paths. The key of the issue is not written into the text. While the issue has an open question, a newly created draft says an answer is pending (refusing non-draft fallback with 409 `wrong_state`) and existing drafts are not marked ready for review. When `explicit: true` is sent for an open pull request that Kura opened (and no question is open), Kura updates only the title or body fields whose GitHub text still matches the hash Kura last wrote, never overwriting edits made by a person. `branch` must match the job's branch; projects with `agents_rights: "local"` receive 403 `forbidden`. Draft pull requests become ready for review when CI is green for the head commit, or after a 2-minute grace period when the repository has no checks (unless an open question is waiting).
- `POST /runner/jobs/{id}/screenshot` accepts a PNG or JPEG image up to `min(max_upload_bytes, 2 MiB)` (verified by content and decoded dimensions up to `4096 px`), requires `agents_build` and `agents_browser` on a running non-review issue job, enforces the job key's own `write` rights, and attaches the image plus comment text strictly to that job's own issue.
- `POST /runner/jobs/{id}/artifacts` and `POST /runner/jobs/{id}/artifacts/download` require a runner token matching a running, non-review, writable issue job and accept only repositories enabled in `project_repos` for that job's own project (defaulting to the job's repository; other repositories return 404). A job handling text from outside reads only the artifacts of its own repository, as with CI runs (another repository returns 403 `outside_scope`). Exactly one of `tag` or `run_id` is required (422 otherwise). Only runs with `event` `push` or `workflow_dispatch`, `repository.id == head_repository.id == repo.external_id`, and a safe `.github/workflows/...` `path`, and artifacts whose `workflow_run` matches that run and repository, are allowed (403 on explicit disallowed runs/artifacts, 404 when no allowed run matches a tag). Unfinished runs return 409 `wrong_state` (on `tag` listings where some runs completed, completed runs' artifacts are returned alongside `unfinished_runs`); expired artifacts return 410 `expired`; missing artifacts return 404 `not_found`. Downloads follow GitHub's `302` redirect without forwarding the token, `Accept`, or API version headers (restricting redirect hosts like job logs and never returning tokens or redirect addresses), enforce a `64 MiB` archive cap (`413 too_large`), and verify GitHub's `sha256:...` `digest` when provided (`502 artifact_invalid` on mismatch or unsupported format) before streaming raw `application/zip` bytes with `X-Kura-Artifact-Digest` and base64url JSON `X-Kura-Artifact-Meta` (`{repo, tag?, commit_sha?, artifact, size, digest}`). Minting uses the GitHub App's existing `actions: read` permission (plus `contents: read` when resolving `tag`).
- `POST /runner/jobs/{id}/ci` requires a runner token matching a running issue job (including `review`, `merge`, and divides-only jobs with a repository) and accepts repositories enabled in `project_repos` for that job's own project (defaulting to the job's repository; other repositories return 404). Exactly one of `pull_request`, `commit` (7–40 hex SHA), or `run_id` is required (422 otherwise); `workflow` filters by workflow path or filename and `job_id` narrows to a single job ID (422 if negative). Pull request lookups work for open, draft, closed, and merged pull requests. Jobs handling text from outside are restricted to their own repository and pull request (matching `pr_number`, `agent_pulls`, or the issue's open/draft review pull request and its head commit; other repositories, pull requests, commits, or runs return 403 `outside_scope`). Returns newest runs first (capped at 10 runs, 40 jobs per run, 60 steps per job, keeping failed jobs and failed steps first) with each job's status, conclusion, `created_at`, `started_at`, `completed_at`, `steps` with `started_at`/`completed_at`, and `failure_log` for completed failed jobs (using `JobFailureLogWithScrub`, scrubbing lines and multi-line private key blocks before any cut, capped at 8 KiB per job, 16 KiB total, up to 6 failed jobs, within a log fetch time budget under the runner timeout, and wrapped in nonce-tagged untrusted data markers alongside `notice`), plus `runs_total`, `runs_truncated`, `logs_truncated`, and `message` describing what was left out. Single-run job lookup errors on multi-run queries are reported in `jobs_error` instead of failing the whole call. The serialized response is capped at 32 KiB, dropping steps of non-failed jobs first, then non-failed runs, then non-failed steps of failed jobs, then non-failed jobs (reporting how many were left out in `message`), then remaining steps of failed jobs, then shrinking failure logs from the front (keeping the end and preserving untrusted markers), then oldest failed runs, and trailing jobs of the last remaining run last. Uses the GitHub App's `actions: read` permission (plus `pull_requests: read` for `pull_request` or outside jobs, and `contents: read` when resolving short commit SHAs).
- If a GitHub App installation has not approved the required permissions or webhook events (`pull_request_review`, `pull_request_review_comment`) yet, `missing_permissions`, `missing_events`, and `permissions_url` appear on `GitAccount` and `ProjectRepo` (and workspace managers receive a `git.events` notice when events are missing). Missing permissions move jobs to `waiting` and return 409 `git_permissions`; missing events work without extra polling.
- Pull request review comments (`pull_request_review`, `pull_request_review_comment`, and plain `issue_comment` on a pull request) wake the agent working on that pull request in the same session with reason `pr_comment` only when the GitHub author is a non-bot linked to a Kura user who can write in the project (subject to `wakes.comment` and `works_for`). Comments are coalesced per review (or a 30-second window) and wrapped as untrusted data with author, file, and line.
- A pull request closed without merging stops the open job, moves the issue to `waiting` with `"The pull request was closed without merging"`, and emits `issue.pull_closed`. Reopening, retry, or a human comment continues the work. When a pull request is merged, waiting and unhanded queued unstarted pull-request jobs (`ci`, `conflict`, `pr_comment`, `review`, `review_changes` with `attempt` 0) tied to it (matching `pr_number`, or `review`/`review_changes` jobs on its branch when no open/draft pull request remains on that branch) are canceled with `"The pull request was merged"`, including at handoff before branch switching, clearing `issues.agent_state` from `queued`/`waiting` when no open job or open holding question remains; if such a job holds unread non-pull-request inputs (messages, agent messages, comments, mentions, answers, assignments, or child/talk notices), it stays open with `pr_number`, `branch`, `head_sha`, and `merge_default` cleared (and `reason` updated for non-review jobs) so it continues on the next branch. Retried jobs, interrupted author jobs (`attempt > 0`), and unbranched follow-up jobs stay open and keep their existing behavior.
- Human edits to an issue's title or description coalesce for 2 minutes into a single `issue_changed` input on a running job (agent edits, labels, rank, and dates send nothing). Moving an issue to backlog or adding an open blocker sends `issue_backlog` or `issue_blocked` to a running job while queued jobs wait as before.
- When a job with a repository ends `done` without any commit and without a pull request, its `detail` is `"Done without changes to code"`.
- Completed failing CI suites and merge conflicts on open non-fork pull requests whose head commit was pushed by a runner job wake the same agent in the same session (reasons `ci` and `conflict`, `repo.merge_default: true` for conflicts), once per `(head, check_suite)` and `(head, conflict)`, up to `agents_ci_attempts` per issue (then the issue and job move to `waiting`). Failed CI prompts and mid-job `ci` inputs wrap check names, URLs, and sanitized logs inside nonce-tagged untrusted external data markers (at most 8 KB total, extracted from the failed workflow step(s) by API step timestamps with error lines first, or the log tail when timestamps do not match, streaming at most 512 KB in memory). Green CI moves the issue to review once per head commit, except that after a `changes` verdict it does not move the issue back to review or count a round while every first-parent commit since that verdict's head is a clean merge of the base branch (a commit of work, a merge with manual conflict resolutions, or unknown history/errors count as new work); a new push while already in review with a stale `ok` verdict queues another review once for that head (within `agents_review_rounds`, which counts only `changes` verdicts).
- At most one job of an issue is handed out at a time across all agents and runners; other queued jobs of that issue wait with `detail` explaining why and wake automatically when the handed-out job ends, stops, or is canceled.
- A handed-out job counts as `running` only when the next poll names it in `running`; otherwise (including after a canceled poll response) it is handed out again with the same `attempt` and a new key (revoking the old one). A running job absent from `running` is re-queued once with reason `resume`, and moved to `waiting` on the second interruption.
- Changes made with the key of a running or handed-out job (such as resolving the issue or reassigning it to a reviewer) never end that job; it stays active until `/runner/jobs/{id}/end`. Changes by anyone else, trash, lost access, and pause still end it.
- Undelivered inputs are returned on every poll for a running job until acknowledged via `POST /runner/jobs/{id}/inputs` or listed in `running[].holds` (which suppresses resending and lets the poll keep waiting without marking them delivered).
- Permanent refusals on runner endpoints return 4xx with a machine-readable `code`, never 5xx.
- `POST /runner/jobs/{id}/steps` accepts at most 100 steps and 256 KiB (413 `too_large`), truncates each `body` to 4 KB on a UTF-8 boundary, and ignores duplicate `seq` values (logging one warning per request without titles or bodies when the stored row has a different attempt or content, ignoring `at`). Optional `usage` carries cumulative per-model totals for the running attempt (also accepted with an empty `steps` array); totals only grow per `(job_id, attempt, model, helper)`, so repeating a report changes nothing. Exceeding a token limit stops the job immediately through the normal stop and returns 409 `stopped`. Cached reads are stored and never counted against limits.
- `POST /runner/jobs/{id}/end` is idempotent for the same attempt and outcome. When `outcome` is `failed` or `time` on an issue job whose branch's pull request is already merged (and no open/draft pull request remains on that branch), the server records `stopped` (preserving any detail, or `"The pull request was merged"`) and does not emit `agent.job_failed` or start the parent agent; on `stopped`, `failed`, or `time` for an already-merged branch, any unread non-pull-request inputs left on the job spawn a follow-up queued job on the next branch (without the old `pr_number`, `branch`, `head_sha`, or `merge_default`, keeping `reason: "review"` for review jobs) unless the job was already stopped by a person or lost access. When `unpushed_commits > 0` and `unpushed_files` (at most 10 paths, plus optional `unpushed_files_more`) is non-empty on an eligible issue job, the server stores the report on the job (cleared when pushed, discarded, or delivered); once the pull request is merged (or `unpushed_after_merge: true` and no pull request on the branch was closed without merging), it records `agent.unpushed_after_merge` and notifies the direct parent team agent (or `responsibleFor` as an inbox-only notice without email when none is eligible) atomically once per job (even if the job was already canceled or stopped, returning 5xx if delivery fails so the runner retries, and delivering saved stopped-job reports when the pull request merges later). `signed_out` pauses that `(runner, program)` queue, notifies the runner owner once until `signed_in: true` is reported again, and re-queues the job without counting it as a failed attempt (or incrementing interrupts). `limit` pauses that `(runner, program)` queue until `until` (or `(runner, program, model)` when the agent configures a same-program fallback model; without a reset time, backing off 15, 30, 60, and 120 minutes, reset after a job ends `done`). When the agent has a usable `fallback_program` on the same runner (for `limit`, or for `signed_out` when `fallback_signed_out` is true and the fallback is another program), the same job is queued again at once with that program: its next attempt runs on the same branch in a fresh session, with the scrubbed `last_messages` of the ended one (max 4 KB, marked as untrusted data in the prompt). Kura's token caps count both programs together and are checked before the switch. The job keeps the second program while that one is available and goes back to the first only when the second is itself at a limit or signed out; when both are at their limit, it waits for whichever opens first. New jobs start with the first program again as soon as it is free. A signed-out program is told to the owner once, also when the job goes on. Changing the program emits one quiet `agent.program_changed` event on the issue with no notification. `session_full: true` deletes the stored program session so the next job starts fresh. `brain_turn: {ran, input, cache_write, cache_read, output}` records token usage of the closing handover and brain turn. Optional `pushed_head_sha` carries only the commit SHA that this job actually pushed (never a head that was only fetched or fast-forwarded to); the server stores `agent_jobs.pushed_head_sha` solely from `pushed_head_sha` on non-review issue jobs (including after a stop/cancel), never from `head_sha`, so older runners that omit it leave the column empty. Undelivered inputs on a `done` job create the next queued job; on `failed`, `time` or `stopped` they stay noted in `detail` and move to the new job on retry or message. Missing, signed-out, or rate-limited programs are never handed queued jobs; other programs on the same runner continue.
- Calls with an old `attempt`, missing job, wrong runner, or revoked access return 409 `stopped` (except late `inputs` and `session` calls for a job canceled because its issue was resolved or stopped on a resolved issue, which succeed without saving the session so pending input acknowledgements still arrive; for a job canceled because its agent no longer holds the issue, `session` succeeds the same way and `inputs` records the acknowledgement before it returns 409 `stopped`).

## Agent brain and wiki skills

An agent brain stores a common part and one part per project in its own `brain_pages` table, with history derived from `brain_changes` and no shared wiki search index. The brain never touches `pages`, wiki listings, exports, imports, trash, activity, reminders, standards counts, admin counts, or `/pages/*`; a project's brain part is deleted with the project while the common part does not depend on any workspace. All people endpoints for the brain require a browser session (API keys receive 403 `session_required`).

| Method and path | Body | Answer |
|---|---|---|
| GET `/agents/{id}/brain?project_id=` | — | BrainView |
| GET `/agents/{id}/brain/notes/{noteID}` | — | BrainNoteDetail |
| PUT `/agents/{id}/brain/core` | `{project_id?, body, revision?}` | BrainCore |
| POST `/agents/{id}/brain/notes` | `{project_id?, title, body}` | BrainNoteDetail |
| PATCH `/agents/{id}/brain/notes/{noteID}` | `{title?, body?, revision?}` | BrainNoteDetail |
| DELETE `/agents/{id}/brain/notes/{noteID}` | — | 204 |
| POST `/agents/{id}/brain/pins` | `{project_id?, rule}` | BrainPin |
| DELETE `/agents/{id}/brain/pins/{pinID}` | — | 204 |
| GET `/agents/{id}/brain/changes?project_id=&job_id=&status=` | — | BrainChange[] |
| GET `/jobs/{id}/brain-changes` | — | BrainChange[] |
| POST `/agents/{id}/brain/changes/{changeID}/undo` | — | BrainChange |
| POST `/agents/{id}/brain/changes/{changeID}/accept` | — | BrainChange |
| POST `/agents/{id}/brain/changes/{changeID}/reject` | — | BrainChange |
| PUT `/pages/{id}/skill` | `{line}` | SkillPage |
| DELETE `/pages/{id}/skill` | — | 204 |
| POST `/pages/{id}/skill/approve` | — | SkillPage |
| GET `/projects/{id}/skills` | — | SkillPage[] |

```ts
BrainNoteRef = {id, title, revision, bytes: int, updated_at}
BrainNoteDetail = {id, scope: "common"|"project", project_id: id|null, kind: "core"|"note", title, body, revision, bytes: int, updated_at, revisions: Revision[]}
BrainCore = {page_id: id|null, body, revision, bytes: int, limit: int, updated_at: int}
BrainPin = {id, agent_id: id, project_id: id|null, rule: string, pinned_by: id|null, created_at}
BrainScopeView = {scope: "common"|"project", project_id: id|null, core: BrainCore, pins: BrainPin[], notes: BrainNoteRef[], pending_count: int}
BrainProjectSummary = {project_id: id, project_key: string, project_name: string, note_count: int, pending_count: int}
BrainUsageSummary = {jobs: int, turn_jobs: int, total_bytes: int, turn_input: int, turn_cache_write: int, turn_cache_read: int, turn_output: int, turn_tokens: int}
BrainView = {agent_id: id, common: BrainScopeView|null, project: BrainScopeView|null, projects: BrainProjectSummary[], usage: BrainUsageSummary|null}
BrainChange = {id, agent_id: id, project_id: id|null, job_id: id|null, issue_id: id|null, issue_key: string, page_id: id|null, target: "core"|"note", action: "add"|"update"|"remove"|"core", status: "applied"|"pending"|"rejected"|"undone", title, reason: string, before_title: string, before_body: string, after_title: string, after_body: string, diff: string, before_revision: int|null, after_revision: int|null, author_id: id|null, decided_by: id|null, decided_at: time|null, created_at}
SkillPage = {page_id: id, space_id: id, project_id: id|null, title, line: string, revision, approved_revision: int|null, approved: boolean, needs_approval: boolean, updated_at}
```

- The owner of an agent may read and write its common and project brain parts, pin or unpin core rules, undo applied changes, and accept or reject pending changes. A manager of a project may read that project's brain part and changes only (never the common part).
- At job handoff, the server composes `prompt` in order: role and rules (`<= 4 KB`), common brain core and note list (`<= 4 KB`), project brain core and note list with a line explaining `brain_read`/`brain_search` (`<= 6 KB`), task with key, title, reason, and last handover (`<= 6 KB`), and up to 30 approved wiki skills (`title` and one-line trigger, with a search hint if more exist). Open messages from authorized people are delivered once as runner inputs in the same handoff (`Message from <name>`) rather than repeated in `prompt` as untrusted data. Oversized layers are cut at line ends with a line naming what was omitted and which tool reads the full text. `setup.instructions` stays in `RunnerJob.instructions`.
- The server resumes `agent_sessions` only for the same agent, issue, program, and runner when updated within 24 hours; otherwise `session` is empty and `brain.new_session` is `true`. A normal job without `outside_issue` also starts a fresh session (with the project's full values) instead of resuming a session marked `outside`, including sessions saved before migration `0093_agent_session_outside.sql`; outside jobs may still resume it with narrowed values. A runner from 2.7.1 only gets a session back that was saved in the same home: a job with `own_home` resumes only sessions of earlier such jobs, and a chat turn with `own_home` always starts fresh and its session is not saved. A job on a branch that a job with outside text wrote is itself a job on outside text (reviews and merges write no branch).
- Only active job keys receive the MCP tools `brain_read`, `brain_search`, and `brain_change`. They reach only the job agent's common brain and the job's project brain; `brain_search` matches all query words case-insensitively across those two scopes with title matches first. `brain_change` allows at most 3 changes per job (409 `limit_reached`), requires `issue` to belong to the job's project (403 `forbidden`), rejects notes over 8 KB and cores (including note list) over 4 KB common / 6 KB project (422 `too_large`), forbids changing or removing pinned rules (409 `pinned`), and rejects known secret/private-key patterns (422 `invalid`).
- If the project opens shell internet access (`agents_internet: "open"`), if the job carries a failed CI check log in its prompt or a `ci` input, or if the job's issue, a comment on it, or a linked page (or its revisions/comments) contains text from outside the team (GitHub, public form, imported author, non-member, or deleted author), changes from that job are stored as `pending`, are not loaded into prompts, `brain_read`, or `brain_search`, and wait for owner approval. `agents_internet: "read"` alone does not set `brain_outside`, so lessons learned while checking documentation do not wait for approval.
- A job started on an issue from outside (imported from GitHub, created from an error source, flagged `outside`, created by a confined job via `from_outside_job`, or handed a waiting message or comment of a confined job) confines its job key for its whole lifetime to that issue, its ancestors and descendants, issues related to it by a human user, issues created by that job, pages linked to it by a human user (or pre-migration manual/created_from links), its own brain, and project metadata/members. On its own issue (when `issues.outside` is false), it may also send `message_agent` to its owner's active connected program that manages the project (marked `outside`/`comment_outside`, framed as data in MCP, no runner job). Reading or changing any other issue or page returns `403` (`outside_scope`); search, lists, reports, agent job lists, single job/step/summary lookups for talk or foreign jobs, activity, team views, notification reads and updates, and pinned-filter counts cover only allowed items, and template and filter lists omit bodies, titles, sub-issues, and queries. Project and wiki exports, build variables, repository listings and code views, release details, sprint reports, velocity, flow and usage reports, workspace agent listings, proposals, planned work, archive counts, and workspace-level file uploads return `403` (`outside_scope`). A confined job may not change `parent_id` on an existing issue, reference foreign issues as parent or `blocked_by` when creating or planning issues, or run project-wide or workspace-wide writes (archive done, move all, releases, sprints, templates, standards, labels, filters, imports, project/workspace changes, `propose_agent`, build ordering). Relations or links created by agents do not widen access.
- After a clean main turn and final commit/push, if the job ran for at least 3 minutes and at least 1 minute remains before timeout, the runner asks one closing handover and brain turn (timeout 2 minutes, no commit, skipped on stopped/failed jobs). After the closing turn exits, any worktree changes it made are reset to the committed branch head (or reported with a step line if reset fails). Failures in the closing turn never leave a job open or change a finished job to failed.
- Only managers with a browser session may mark, clear, or approve wiki skills. A skill whose revision changed from outside the team (import, non-member, or agent edit) is not listed until a manager calls `/pages/{id}/skill/approve`. The same holds when one of them takes `replaced_by` back, changes its draft state or archive, moves it to another wiki, takes it out of the trash, or adds or removes a file of it (also one that a comment or a text brings to the page, or one that `file_id` reads and removes). A change by a person of the workspace keeps the approval. Naming a page in `replaced_by` ends the approval whoever does it, and a page with `replaced_by` is never listed. Labels, the icon and the place within its wiki leave the approval as it is. `PageNode` includes optional `skill_line` and `skill_approved`.

## MCP OAuth endpoints

Kura acts as an OAuth 2.1 authorization server for `/mcp` so MCP clients can sign in through the
browser without copying an API key. These endpoints live outside `/api/v1`:

| Method and path | Request | Answer |
|---|---|---|
| GET `/.well-known/oauth-protected-resource`, `/.well-known/oauth-protected-resource/mcp` | | RFC 9728 metadata for `{base}/mcp` |
| GET `/.well-known/oauth-authorization-server` | | RFC 8414 metadata (`S256`, `none`, `authorization_response_iss_parameter_supported: true`; no client ID metadata documents) |
| POST `/oauth/register` | JSON (max 8 KB): `{client_name?, redirect_uris, grant_types?, response_types?, token_endpoint_auth_method?}` | 201 stateless RFC 7591 registration with `token_endpoint_auth_method: "none"` |
| GET `/oauth/authorize` | Authorization request query | Web app index (`Cache-Control: no-store`, `Referrer-Policy: no-referrer`) |
| POST `/oauth/token` | Form (max 8 KB): `authorization_code` or `refresh_token` | `{access_token, token_type: "Bearer", expires_in: 3600, refresh_token, scope}` (`Cache-Control: no-store`) |
| POST `/oauth/revoke` | Form (max 8 KB): `token` | 200 (revokes the whole connection; 200 for unknown tokens too) |

- 401 answers on `/mcp` include `WWW-Authenticate: Bearer resource_metadata="{base}/.well-known/oauth-protected-resource/mcp"` (with `error="invalid_token"` when credentials were sent). Only `/mcp` carries that header.
- Allowed redirect URIs: `http` on `localhost`, `127.0.0.1`, or `[::1]` (any port and path, port ignored when matching per RFC 8252 §7.3), plus an exact allowlist of documented client callbacks (`https://antigravity.google/oauth-callback`, `https://antigravity.google.com/oauth/callback`, `https://claude.ai/api/mcp/auth_callback`, `https://claude.com/api/mcp/auth_callback`, `https://vscode.dev/redirect`).
- `GET /api/v1/oauth/request` and `POST /api/v1/oauth/decision` require a browser session (API keys are refused with 403 `session_required`) and never redirect on invalid requests. On `allow: false`, `decision` returns a redirect with `error=access_denied`, `state`, and `iss`.
- Access tokens (`kura_at_`, 1 hour) work only at `/mcp` and are refused at `/api/v1`. Refresh tokens (`kura_rt_`, 90 days sliding, rotated on refresh) work only at `/oauth/token`. For 60 s a replaced refresh token still answers with a new access token and the same successor, for several sessions that renew at once. Reusing a code, or a replaced refresh token after that window or after its successor was used, revokes the whole connection and writes an audit entry.
- A browser connection is stored in `api_keys` with `kind = "browser"`, `own_names = false`, `name = computer`, and a random unreturned hash. Revoking the connection or losing access ends all tokens at once. Reconnecting the same program and computer name replaces the old connection row.
- `register`, `token`, `revoke`, `request`, and `decision` are limited to 50 requests per 15 minutes per client address.

## MCP tools

`/mcp`, described in docs/agents.md. These tools and inputs come on top of the ones there. All tools
follow the rules of this document and call the same services. `task_id` takes an ID or key, with
`workspace` when a key is ambiguous.

| Tool | Input | Scope |
|---|---|---|
| `add_task_link` | `task_id, workspace?, url, title?, kind?: link\|pull_request, state?: open\|draft\|merged\|closed` | write |
| `update_task_link` | `link_id, title?, state?` | write |
| `delete_task_link` | `link_id` | delete |
| `claim_task` | `task_id?, project?, workspace?, due_date?`; without `task_id` the next ready task of `project` | write |
| `ask_question` | `task_id?, project?, question_id?, workspace?, question, explanation?, options`, `plan`, or `withdraw`; optional `for_person?, to?` (`to` accepts a person/connected agent or a list of up to 10 for questions; lets any writable agent ask on any task or without a task using `project`; `"me"` refused for agents) | write |
| `duplicate_task` | `task_id, workspace?, title?` | write |
| `update_tasks` | `task_ids` (at most 100), `workspace?, status?, priority?, assignee?, sprint?, parent?, start_date?, due_date?, add_labels?, remove_labels?, archived?` | write |
| `update_project` | `project, workspace?, name?, description?, icon?, agents_lead_watch?, team_idle_hold?: {reason, until}` | write (manage, or team top agent for `team_idle_hold` alone) |
| `update_time_entry` | `time_entry_id, minutes?, started_at?, note?` | write |
| `delete_task_comment` | `comment_id` | delete |
| `update_label` | `label` (name or ID), `workspace?, name?, color?` | write |
| `delete_label` | `label` (name or ID), `workspace?` | delete |
| `get_project_standards` | `project, workspace?, type?` | read |
| `save_page_template` | `project?, workspace?, space_id?, template?, name?, body?` | write |
| `update_sprint` | `sprint, project?, workspace?, name?, goal?, start_date?, end_date?` | write |
| `get_sprint_report` | `project, workspace?, sprint?` | read |
| `list_releases` | `project, workspace?, state?: planned\|released\|archived` | read |
| `get_release` | `project, workspace?, release, draft_notes?` | read |
| `save_release` | `project, workspace?, release?, name?, notes?, release_date?, state?: planned\|archived, add_tasks?, add_done?, remove_tasks?` | write |
| `publish_release` | `project, workspace?, release, notes?, release_date?, add_tasks?, add_done?, move_open_to?` | write |
| `list_page_versions` | `page_id, revision?` | read |
| `list_filters` | `project?, workspace?` | read |
| `save_filter` | `project?, workspace?, filter?, name?, shared?, query?` | write |
| `list_automations` | `project, workspace?, automation?` | read. With `automation` its last 20 runs too |
| `save_automation` | `project, workspace?, automation?, rule?, try?`; `rule` has the fields of a POST or PATCH above | write. With `try` it changes nothing |
| `list_activity` | `project?, workspace?, page_id?, before?, limit?` or `since, project?, workspace?, limit?` | read |
| `mark_notifications_read` | `ids?` or `all?` (agents only; own visible notifications) | write |
| `watch` | `task_id?` or `page_id?`, `workspace?, stop?` | write |
| `team_status` | `project, workspace?, since?` (fresh team states including active limit waits with `limit` — numbers hidden from other owners — waiting counts, finished work since ISO timestamp, waiting items with optional `for`, ready PRs) | read |
| `stop_agent_job` | `task_id, job_id?, workspace?` (stops an open job even on a finished or differently assigned issue; `job_id` picks one when several are open; external agent in `works_for_agents` or team ancestor) | write |
| `answer_question` | `task_id?` or `question_id?`, `workspace?, answer, ask_back?, to_person?, to?` (owner's connected program or non-confined chat job, agent above on active job when `agents_answer=above`, or asker replying when `waits_for_asker`; 10 agent follow-ups max) | write |
| `decide_plan` | `task_id?` or `question_id?`, `workspace?, decision: approve\|send_back\|pass_on, note?, to?` (owner's connected program or non-confined chat job even when `plan_person`; agent above on active job when `agents_plans=above` unless `plan_person`; `to` only with `pass_on`) | write |
| `message_agent` | `to, task, text (<=4000), waits?` (marked comment + fenced input; above/below, or siblings when `agents_side=true`; runner agents can also reply to a connected program that wrote to them on that issue, and confined jobs on their own non-`outside` issue can message their owner's managing connected program, marked as outside data; replies to messages from a talk return to that talk; does not wait for blockers; `note` names wait reason and what helps; 20/h, 60/d per issue with reset time and workaround on refusal) | write |
| `jira_import` | `do: check\|progress\|start\|stop\|resume\|report`, `import?, jira_key?, connection?, mapping?, workspace?`; see [Move from Jira](agents.md#move-from-jira) | write |
| `propose_agent` | `project, workspace?, role, program, model?, effort?, repair_model?, repair_effort?, instructions?, reason?` (top team agent only, max 5 open) | write |
| `order_builds` | `project, workspace?, task_ids: string[]` (top team agent only; project issues only) | write |
| `get_file` | `file` (address or ID), `offset?` | read |
| `prepare_upload` | `task_id?`, `page_id?`, `workspace?`, `name`, `size` | write |
| `list_trash` | `workspace?` | read |
| `restore_item` | `task_id?` or `page_id?`, `workspace?, revision?` | write |
| `delete_item` | `kind: page\|sprint\|release\|filter\|page_template\|time_entry\|automation\|file, id` | delete |
| `report_to_kura` | `kind?: missing\|broken, title?, body?, number?, answer?, question_id?` (omit all to list; `number`+`answer` replies to `open_question`, pass `question_id` when several are open; listed while reporting is on, not for confined job keys) | write (read to list) |

- `create_task` and `update_task` take `recurrence` (`1d`, `2w`, `1m`, `1y`, `1w:mon,thu`; empty clears) and
  `releases` (names or IDs, the whole set). Tasks in answers have `recurrence` and, when something is
  missing, `missing`. `urls` of `get_task` have `id` and `kind`, `files` have `url`, `type` and `size`.
- `get_task` takes `include`, a list of `handover`, `handovers`, `comments`, `blockers`, `pages` and `code`.
  `handover` adds the newest handover note `{by, at, done, not_done, where, watch_out}`; `handovers` adds all notes
  newest first in `handovers` (in place of `handover`). `comments` adds the comments, `blockers` the open tasks that block it with their
  descriptions, which are then not in `relations`, and `pages` the `body` of the linked pages. The answer then has about
  12 KB at most, its description included. `cut` says for each part that did not fit how much is there
  and which tool reads the rest. Without `include` nothing is cut, and `handover_at` and `handover_count` say when there are notes.
- `update_task` takes `handover: {done, not_done, where, watch_out}`, a new note.
- `get_task` accepts `task_id` or standalone `question_id` (marking seen when an answering agent opens it), or `task_id` with `download: true` (cannot be combined with `include` or `question_id`) to answer with `{..., size, download_url, expires_at, method, next}` for its description instead of the text. On tasks, `question` is `{id, project_id?, state, by, at, question, explanation?, options?, for_person?, for?, wait_for?, receivers?, passed_on_by?, holds?, waits_for_asker?, seen_at?, seen_by?, closed_reason?, delivery?, texts?, answer?, answered_by?, answered_at?}` (the open holding one, else newest open, else newest; `wait_for` and `receivers` are omitted for a single receiver, and with several receivers `delivery` moves to each receiver), with `open_questions` listing all open questions when more than one exists, and `next` while a `wait_for: "all"` question is open. `ask_question` accepts `wait_for` (`"one"` or `"all"`) and answers `{question?, plan?, next?}` without echoing question, explanation, options, or plan text.
- `answer_question` and `decide_plan` return `{question?}` / `{plan?}` without echoing text (`question`, `explanation`, `options`, `answer`, `plan`, or prior `texts`); when `answer_question` appends a text (note, ask-back, or reply), `question.texts` contains only `[{id, at}]` for that new text.
- Write tools (`create_task_comment`, `create_page_comment`, `update_task_comment`, `message_agent`, `ask_question`, `answer_question`, `decide_plan`, `save_page_template`, `propose_agent`, `review_task`, `decline_report`, `create_time_entry`, `update_time_entry`, `create_sprint`, `update_sprint`, `create_project`, `update_project`) omit text written by the caller and return IDs, ISO 8601 timestamps, and server-side fields (`next`, `delivery`, `note`, `skipped`, etc.). `message_agent` keeps `comment: {id, issue_id?, created_at}` without `body`. `save_page_template` omits `body` and section `guidance` (keeping `heading` and `required`).
- `get_task` and `claim_task` have `plan: {state: "needed"|"waiting"|"approved"|"sent_back", by?, at?, plan?, for_person?, for?, passed_on_by?, answer?, answered_by?, answered_at?,
  next?}` when there is one or an agent has to hand one in, and not one that was taken back, and `stopped: {by?, at, note}` when a person stopped the agent.
- `update_task` takes `doing`, the `line` of the run. Alone it answers `{key, doing}`. When it could not be kept beside another change, `next` says why.
- `create_task` takes `plan`, a list of up to 50 more tasks: the inputs of `create_task` without `project` and `workspace`, and `ref`, `parent` and `blocked_by` as in
  `/projects/{id}/issues/plan`. An input that does not exist is refused too. It then answers `{already_created?, tasks: [{ref?, key, title,
  status, missing?}], next?}`, the main one first and without `similar`.
- `create_task` takes `template`, the name or ID of one of `task_templates`. What the call gives wins. It cannot go together with `plan`. The answer has
  `subtasks: [{key, title, status, missing?}]` when the template makes some, and `left_out: [{field, name}]` as the API has it. No other tool
  makes or changes these templates.
- `list_activity` with `since`, a date (from its beginning where the user lives, for an agent its owner) or a time, answers with the report of the workspace: `{since, until, projects:
  [{project, released?: string[], counts, groups: {review?, stuck?, finished?, new?}}], cut?}`, each task as `{key, title, status, assignee?, reason?,
  by?, at, from?, last_comment?: {by?, at, text, from?}}`. `limit` counts the tasks of all groups, and `cut` says when some are left out.
- `get_task_by_ticket_id` (`ticket_id, workspace?`) and `update_task_due_date` (`task_id, workspace?, due_date`) are old names of `get_task` and `update_task`.
  They are not listed and work all the same.
- `get_project` and `claim_task` have `for_agents: {note, text}` when people wrote a text for agents, and
  `linking_code`, how code finds its task, when the project has a connected repository. It also says when Kura
  cannot read GitHub, because the account was disconnected or lost its rights.
- `create_task` answers `similar: [{id, key, title, status}]`, up to three open tasks of the project that may say the same. The new
  one is there all the same. `create_task_relation` with `duplicates` finishes `task_id`, and with `duplicated_by` the target.
- An answer to a write of one task has `next` when something is missing: a sentence that says which
  inputs of `update_task` to fill, and for dates how to choose them.
- `list_tasks` takes `incomplete`, `no_due_date`, `no_start_date` (booleans), `start_from`, `start_to`, `created_from`, `finished_from`,
  `finished_to` (days, included), `reporter`, `release`, `agent_state`, `updated_since` (issue fields/URLs only), `activity_since` (also comments, agent messages, questions, handovers, reviews, links, files, and recorded issue events), `outline` (boolean: return only `key`, `title`, `status`, `assignee`, and `assignee_id` only when names collide) and `filter`, a saved filter whose values hold where the call has none (refused with `outside_scope` for jobs on text from outside).
  Its list fields (`status`, `category`, `type`, `priority`, `assignee`, `reporter`, `label`, `sprint`, `release`, `parent`, `agent_state`) accept a string or
  an array of strings; a leading `!` on the first value excludes all listed values, matching the API's issue list. `custom_fields` (with `project`) maps a
  field name or ID to a value, an array (leading `!` excludes), `null` (empty), or `{from?, to?, empty?}`.
  `search`, `list_task_comments` and `list_page_comments` take `limit` (default 50, at most 200) and `offset`. `list_task_comments` and `list_page_comments` also take `order` (`asc` default or `desc`) and `since` (ISO 8601 time, created at or after), and keep answers within about 12 KB by leaving out whole comments (the first comment always stays whole). Comments include `total` when paged or cut,
  and all bounded list tools (`list_tasks`, `list_task_comments`, `list_page_comments`, `list_task_activity`, `list_activity`, `list_notifications`,
  `search`, `get_release`) add `cut` when more items exist with the `offset`, `before` or `list_tasks` call to fetch the rest (keeping `order` and `since` on comment lists).
  Over MCP, `search` returns `key` for tasks (no `id` or `task_id`), `page_id` for pages (no `id`), `id` plus `key` or `page_id` for comments, and `project_id` only when `project` is omitted; the REST endpoint is unchanged.
  `list_notifications` defaults to `limit` 20 (at most 200), accepts `project` (key, name, or ID) to filter entries, `unread`, and `waiting` to one project, returns unread items first when `unread` and `before` are omitted, leaves out `task_id` when `key` is set, and folds multiple non-question, non-message notifications for the same issue (separately for unread and read) into one entry with `count` (plus `ids` for unread groups so `mark_notifications_read` can mark all of them, `kinds`, and `actors` when more than one). It takes `kind`: `assigned`, `mentioned`, `commented`, `status`, `due`, `question.answered`, `question.corrected`, `question.plan_decided`, `question.asked_back`, `question.noted`, `question.closed` or `agent.messaged`. Question entries carry `question_id`, `question_state`, `text`, and (when applicable) `closed_reason` or `approved`. Unfolded entries for `comment.created`, comment mentions, and `agent.messaged` carry `comment_id` and the comment's current state checked at read time: `text` (first 200 characters, with `comment_edited_at` if edited, and `comment_outside: true` with `text` wrapped in a randomized untrusted data block when written by a job with outside text) or `comment_deleted: true` if deleted; folded issue groups containing comments or comment mentions list each one in `comments` (`{comment_id, actor?, at, text?, comment_edited_at?, comment_deleted?, comment_outside?}`) instead of top-level comment fields. When any entry carries comment text, the response adds `note` marking it as untrusted text of others (warning specifically when any entry came from a job with outside text). For a non-job key when `kind` is omitted, `waiting` lists open questions and plans waiting for its owner with `id`, `kind`, `state`, `text`, `key`, `task_id`, `project_id`, `holds`, and `waits_for_asker`. An item of the kind `repository.moved`
  has the name and key of a project, and in `tasks` how many of its tasks pull requests moved at once.
- `get_project` has `transitions` when the project does not allow every change of status, each
  `{from?, to, only?}` by name, `planned_releases`, `release_auto`, and while something is asked for
  `required_sections`, `required_fields` and `before_done` for each type. `usual_time: [{type, hours, tasks}]` is the middle time from
  start to done, for each type with at least 5 among the last 200 tasks that were finished within 12 weeks.
- `whoami` has `today`, the date in the time zone of the user, and for an agent in that of its owner. For an agent `id` and `name` are
  those that its program works under, and `agent` is the name of the agent that the key belongs to.
- `update_task_status` takes `start_date` and `due_date` too, because work cannot begin or end without them where a
  project asks for dates.
- `list_tasks` with only the caller as assignee has a `note` when open tasks in the answer lack dates that
  their project asks for. `get_task` has `seconds_taken` once a task is finished and that is known.
- `save_release`, `save_filter` and `save_page_template` change what `release`, `filter` or
  `template` names, and make a new one without it.
- Releases in answers have `github: {from: "github", tag?, title?, url, draft?, prerelease?, gone?, build?}` when they are
  there. `get_release` has `notes_from: "github"` when the notes are from there.
- An address in `urls` of a pull request or commit that Kura has read has `from: "github"`.
- `get_task` and `claim_task` have `github: {from: "github", repo, number, url, state: "open"|"closed", note?}` for a task that is from an
  issue there. `note` says what is special: it was closed there but is open here, it could not be finished here at that time and why, or it
  was deleted, moved or can no longer be seen.
- `get_task` with `include` `code`, and `claim_task`, have `code: ToolChange[]`, the newest first. `get_release` has `code: {since?,
  compare_url?, build?, build_url?, changes: ToolChange[], total, left_out?, without_task, related?, note?}` when anything is known about it, with at
  most 30 `changes` and 30 `related`. Pull requests and commits with a task go before commits without one, `left_out` says how many of `total`
  are not there, and `compare_url` shows them at GitHub. `related` is other code of its tasks, and `note` says why something is missing. Its tasks have
  `no_code` and `comes_with` (a release) where that is so.
  `ToolChange = {from: "github", number? | commit?, title, url, state, build?, build_url?, refused?, release?, tasks?: string[], hidden_tasks?,
  planned_for?: {[key]: release}}`. Titles are cut at 200 characters, and `build_url` is there when the build failed.
- `add_task_link` updates and returns the existing entry when the issue already has the address (including another spelling such as `www.`, a trailing slash, or `/files`). It answers `code: ToolChange` for a pull request or commit of a connected repository that Kura
  knows, and otherwise a `note` that it looks for it now, or that it cannot read the repository.
- `publish_release` answers `on_github: false` and a `note` when the project follows releases of GitHub and
  this one was not seen there.
- `publish_release` answers `published: false` when the version was released before. Then nothing changed, unless
  GitHub shipped it: such a one still gets the given tasks and notes, and `move_open_to` holds too. Its date
  stays that of GitHub, and `note` says so when another was given. Notes that are given take the place of
  those of GitHub and no longer follow them. `move_open_to` is a planned release or `none`.
  `skipped` lists tasks that are not in the project.
- `get_file` answers PNG, JPEG, GIF and WebP up to 2 MiB as a picture, text in parts of 100,000 bytes with
  `next_offset`, and for everything else `{title, url, type, size, note, download_url, expires_at, method: "GET", next}`.
  `next` has a curl example, `curl -sS --fail-with-body -o 'FILE' 'URL'` (`curl.exe` in PowerShell), where
  `FILE` is a new path chosen by the agent (never the file's own name). `note` only says why it is not
  shown inline; `next` says how to download it once within 10 minutes without a key (`HEAD` checks without
  using it). The download always sends the whole file as an attachment and checks the rights of the key and
  its owner again when used. A batch can read 5 files.
- `prepare_upload` checks the target, the write scope and `size` (more than 0 and at most
  `max_upload_bytes`), and answers `{upload_url, expires_at, method: "POST", next}`. `next` has a curl
  example, `curl -sS --fail-with-body --data-binary "@FILE" 'URL'` (`curl.exe` in PowerShell), and
  says that `markdown` from the upload's answer goes where the picture or file should show (in a
  description, comment or page), or its `id` goes as `file_id` to `create_page`, `update_page`,
  `create_task`, or `update_task` (`.md`, `.markdown`, or `.txt` for Markdown, or HTML for HTML pages).
  At most one of `task_id` and `page_id` is given; with neither it is a file for a workspace or a
  text that is not saved yet. The upload is stored as if the agent attached it through MCP, and the
  rights are checked again when the bytes arrive.
- `link_page_to_task` takes the link away with `unlink`.
- `claim_task` answers `{run?, task, already_held?, for_agents?, linking_code?}`, the task as `get_task` has it with
  `handover`, `comments`, `blockers` and `code` (including `handover_count`), without `run` and with only `id`, `title` and `replaced_by?` on linked `pages` (use `get_task` with `include: ["pages"]` for page text). For an agent, `get_task` and `claim_task` include `assigned_by` (name) when someone other than its owner or itself assigned the task; otherwise it is omitted. A write that takes a task away from somebody names them in `taken_from`, `update_tasks` by key.
- `create_page` takes `template` (name or ID). Pages in answers have `state` and `missing`.
- Pages in answers, also those of `search`, have `confirmed: {by?, at, changed}` when a person confirmed them, and `replaced_by: {id, title}` when
  another page took their place, or `{}` when the caller cannot read that one. The `pages` of a task have only `replaced_by`. `get_page` then begins with a `note`
  that says so. `update_page` takes `replaced_by`, an ID, and empty clears it. No tool confirms a page.
- `get_page` takes `outline`, `section` (a heading, or its address such as `#setup-1`), `source_offset`/`source_limit` (HTML), or `download: true`. With `outline` it answers the page without its text and with `outline: string[]` (including `h1` to `h6` on HTML pages, skipping comments, `script`, `style`, `noscript`, `textarea` and `template`); `section` returns `section: {heading, text}` on Markdown and HTML pages (on HTML, the extracted readable text below that heading, keeping title-matching headings and refusing duplicates with each byte offset, parent heading, and `#slug`/`#slug-1` address; HTML writes still use `body` or `file_id`). With `download: true` (not combined with `outline`, `section`, `source_offset` or `source_limit`) it answers `{..., space_id, revision, size, download_url, expires_at, method, next}` without the text.
- `update_page` takes one of `body`, `file_id`, `edits: {old, new}[]` (at most 100) and `section: {heading, text}`, and
  `update_task` one of `description`, `file_id`, `edits` and `section`. All edits apply or none. No match, several
  matches and edits that overlap are `invalid`. With `revision`, a text that has changed is `stale`. A change of a part
  makes a new version like any other. `create_page` and `create_task` also take `file_id` (refused in `plan` entries and `update_tasks`). Only the tools have `edits` and `section`; `PATCH` takes `body`/`description` or `file_id`.
- In the tools, `standards_enabled` and `enabled` are also true when only dates are asked for. Then nothing
  but `start_date` and `due_date` is required. `dates_for_tasks_created_from` is there when the dates hold from
  another time than the rest.
- `get_project_standards` answers `{enabled, standards: [{type, body, sections: [{heading, required,
  guidance}], required_fields, before_done?}], task_templates: [{name, type, title, subtasks?: string[]}],
  page_templates: [{id, name, body, sections}]}`. `before_done` has a sentence for
  each rule before done, while standards are on. `required_fields` and
  `missing` use the input names of the tools: `assignee`, `priority`, `due_date`, `start_date`, `estimate`,
  `labels`, or the name of a custom field, which is set through `custom_fields`. `missing` is
  `[{kind: "section"|"field"|"custom_field"|"done", name, count?, change?}]`. The kind `done` comes only with `done_unmet`, for
  a rule before done.
- `update_tasks` answers `{tasks?: {run, key}[], changed, failed?: [{task, code, detail, missing?, next?}], taken_from?}`. `next` comes with `done_unmet`
  and says what to do.
- A refusal is a tool error that tells how to repair it, with the guidance of each section:

```text
standard_unmet: The task is not complete. Missing sections: "Steps to reproduce" (Start where anyone can start. Name every click and input). Missing fields: priority. Write each section in description as a Markdown heading with your own text below it, set the fields, and send them together with this change. get_project_standards has the full standard.
```

- `done_unmet` says what is missing and what to do about it with the tool that was called: `create_task` makes no task, and
  `move_task` moves none. No tool takes `done_reason`:

```text
done_unmet: 2 boxes are still open. Next: finish what the open boxes say and tick them with update_task. Tick nothing that is not true. Until then the task keeps its status. Only a person can finish it without this, in the web app and with a reason.
```

- A new task without `status` that is incomplete is created in the backlog, and `missing` tells what to
  add before it can move on.
- When nothing but dates is missing to begin or end work, the refusal is short. `claim_task` without `task_id` names
  the key in place of "The task":

```text
standard_unmet: The task has no due date. Give due_date in the same call: today plus an honest estimate.
```

- Other refusals start with the code from the table of errors and say what to do next.

What has no tool, and why:

| Endpoints | Reason |
|---|---|
| `/admin/*`, `/auth/*`, `/setup`, `/invitations/*`, `/live`, everything of `/me/*` but the account and the inbox, making workspaces and agents | Need a browser session |
| Settings, members, invitations and standards of a workspace; settings, members, statuses, types, transitions, fields and standards of a project; moving and deleting a project; permanent deletion | Need manage, which keys never have. `get_project` and `get_project_standards` read them |
| Approving an agent or its plan, sending a plan back, stopping an agent, asking it again, taking an issue back | The decision of a person. An agent gives its own back with `update_task` |
| Confirming a page | Only a person says that a page is right. Pages in answers have `confirmed` |
| Reminders | They are private to a person, so no key sees them |
| `/projects/{id}/flow` | `get_project` has the usual time of each type. For the rest a key can use the API |
| Saving, renaming and deleting issue templates | People decide what others start from. `create_task` uses them, and a key can use the API |
| Undo | It is for the last change in the browser. A tool can set the value itself |
| Runs, the address of a session | People look at them. A program that starts agents can use the API |
| What runs used | Tokens are counted only by the server for jobs of the runner, never from programs connected over MCP |
| What a project does by itself: finishing a parent, archiving, starting the next sprint | Settings of the project, so they need manage |
| Connecting GitHub and choosing repositories | Need a browser session and manage. What was read is in `get_release` and `get_task` |
| `/projects/{id}/code`, what was merged since the last release | `get_release` has it as soon as the next release is planned. Before that a key can use the API |
| `/projects/{id}/github-issues`, `/github-issues/*`, `/github-comments/*`, `/issues/{issue}/github`, what waits from GitHub | What strangers wrote waits for the look of a person, and so does the choice between two texts. Keys get 403 `session_required` |
| `/project-repos/{id}/issues`, taking over the issues of a repository | Needs manage, which keys never have. What came is in `list_tasks`, and `get_task` has `github` |
| `/changes/{id}/issues/{issue}`, linking a change by hand | `add_task_link` with the address does it. To take a link away, a key can use the API |
| `/releases/{id}/github-form` | Opens a form for a person. A key can use the API |
| Bulk deletion | One by one with `delete_task`, so that a mistake stays small |
| Archiving finished issues, moving all of a status | `list_tasks` and `update_tasks` do it and show what is meant |
| Timers | An agent logs time when it is done; a forgotten timer would go on. `create_time_entry` |
| Import, export | Large contents do not belong into a tool call. A key can use the API |
| `/workspaces/{id}/needs-you` | What waits there waits for people, not for an agent |
| Start page, counts of incomplete work, addresses of an issue, wiki spaces | Other tools say the same: `list_tasks` with `total`, `list_activity`, `get_task`, `list_pages` |
| `/public/*`, calendar feed, `/instance`, `/ready` | Made for browsers and calendars |

## Web addresses

The server links to these routes of the web app, so they must exist: `/sign-in`, `/setup`,
`/invite/TOKEN`, `/reset-password?token=`, `/verify-email?token=`, `/i/ISSUE_ID_OR_KEY`,
`/p/PAGE_ID`, `/u/USER_ID`, `/settings/account/security`,
`/settings/w/SLUG/github` and `/public/PROJECT_ID`.

### Links to a filled form

`/new?project=NOVA&title=Login+fails&labels=bug` opens the form for a new issue with these values, after signing in when
that is needed. It creates nothing by itself. `/new` takes the last workspace in which the project exists, and `/w/SLUG/new` that one.

| Name | Value |
|---|---|
| `project` | Key or ID. Without it the project that was used last |
| `title` | Up to 300 characters |
| `description` | Markdown, up to 8,000 characters |
| `type`, `status`, `template` | Name or ID in the project |
| `priority` | `urgent`, `high`, `medium`, `low` or `none` |
| `assignee` | Name or ID of a person or agent with access to the project, or `me` |
| `labels` | Names or IDs, with commas between them |
| `start`, `due` | A day like 2026-01-31 |
| `link` | An address with `http` or `https`, which goes below the description |

The names are not all those of the API. Any other name is ignored without a word. A value that is unknown, not allowed or has more than
one match is left out, and the form names it; texts that are too long are cut. What a link says wins over its template.
A comment in HTML in the description becomes text that everybody sees, and words behind the language of a code block are named in the form.

## Automated code reviews

Projects expose two reviewer settings on `PATCH /projects/{id}` (signed-in project managers only):

- `agents_reviewer_id`: user or agent ID with write access to the project (`""` clears it). Setting an agent requires `mayStartAgentSetup` for the person who sets it, and that check runs again before every review job starts.
- `agents_review_rounds`: integer from `1` to `10` (default `3`).

When an agent moves an issue into the review stage (directly or through green CI in `checkAgentPulls`), the reviewer is woken: a human receives an `issue.review_needed` notification, and an agent receives a queued job with reason `review` on the same issue. A review job that ends `done` without a verdict while its commit is still the head of an open or draft pull request is queued once more, after an open holding question (or one of the reviewer) is closed; after a second one without a verdict the author's lead, or else the project managers, hear why. A new head with green checks gets a review also while the issue has no verdict yet. If the reviewer already has another open non-`review` job on the issue, Kura records the owed review in `agent_review_wakes`, reports in `ReviewNote` / MCP `next` that it starts after that job ends, and starts one `review` job for the current head once that job (and any follow-up job of the same agent) ends, re-checking all normal start conditions (and dropping it if the issue left review, was closed or stopped, had a pull request merged while the review was owed with no open or draft pull request left, changed reviewer, gained a valid verdict for the head, or is refused by review limit, permissions, pause/disable, authoring, or automation limits). An open `review` job still keeps a second one away. An author never reviews its own work; when `agents_lead_watch` is enabled and the author has an eligible direct lead (and the lead is not itself the reviewer that cannot start), the lead is notified first for a disabled, unstartable, or authoring reviewer (with history and `ReviewNote` recorded right away, staying open even after the reviewer is enabled, resumed, or replaced until a review job is queued or running, a verdict is given for that head, the head moves, or the issue leaves review, and telling the lead to move the issue out of review and back after fixing the setup; without notifying managers until escalation after 2 hours, pass-on, or an ineligible lead); otherwise project managers are notified instead. For automated review checks, an agent that only had the issue before it was in progress (`backlog` or `todo`), wrote or received messages on it, and pushed no commits is not counted as an author; any agent that had it while in progress or pushed any commit for it (including an earlier head) stays an author, and rules for people (and the `other` standard) remain unchanged. The same holds for an agent of the runner that only moved the issue into progress or review for the agent that has it, once pushes show who wrote the code. After a `changes` verdict, green CI re-opens review only when there is new work since that verdict's head commit (not for the same commit or clean merges of the base branch; conflicts resolved by hand and unknown history count as new work). Automated green-CI reviews run at most once per `(repo_id, pr_number, head_sha)` since the latest `restarted_at` on `agent_jobs` across both moves to review and stale-`ok` re-queues (a stale-`ok` re-queue refused before queuing a job does not block a later green-CI move after a reset), and moving back to review directly skips when the latest verdict since the last restart is already `ok` for the same head commit (including when both heads are empty). Review rounds count only `changes` verdicts per issue since the latest `restarted_at` on `agent_jobs`, and `IssueReview.rounds` reports the same count. When the limit is reached, the issue waits (`agent_state: "waiting"`) and notifies project managers with the ways out: a manager can raise `agents_review_rounds` in project settings (which continues waiting review-limit issues by waking the author after `changes` or queuing the refused review for the current head), or a person can reassign the issue or retry a waiting, failed, stopped, or canceled job.

| Method and path | Body | Answer |
|---|---|---|
| POST `/issues/{issue}/review` | `{verdict: "ok" \| "changes", findings?: [{where, problem, proof?: {test, output}}]}` | IssueReview |

```ts
ReviewProof = {test, output}
ReviewFinding = {where, problem, proof?: ReviewProof}
IssueReview = {id, issue_id, reviewer_id: string|null, author_id: string|null, job_id: string|null,
  head_sha, verdict: "ok"|"changes", findings: ReviewFinding[], comment_id: string|null,
  stale: boolean, rounds: int, max_rounds: int, created_at}
```

- `POST /issues/{issue}/review` is allowed for a signed-in writer (browser session) or an active `review` job key. At most 20 findings; required for `changes`. Each finding may carry an optional `proof` (`test` 1–8,000 chars and `output` 1–4,000 chars, keeping the end of the output); findings without a proof stay valid. `ok` leaves the issue in review and records the reviewer and head commit on `IssueDetail.review` (keeping `head_sha` empty when a review job ran without a pinned head so it cannot approve an unreviewed commit; `stale` becomes `true` when the head commit changes). `changes` adds one comment from the reviewer with fenced findings (and any fenced proof test and output, labeled as untrusted data and not added to the repository), moves the issue back to work, and wakes the author agent with reason `review_changes` in the same session unless rounds are used up.

## Error sources and ingestion

Error sources let monitoring tools create and deduplicate issues in a project. Management endpoints require a signed-in browser session with project `manage` rights.

| Method and path | Body | Answer |
|---|---|---|
| GET `/projects/{id}/error-sources` | — | ErrorSource[] |
| POST `/projects/{id}/error-sources` | `{name, max_per_hour?: 1..100, enabled?: boolean}` | CreatedErrorSource |
| PATCH `/error-sources/{id}` | `{name?, enabled?, max_per_hour?}` | ErrorSource |
| DELETE `/error-sources/{id}` | — | 204 |
| POST `/issues/{issue}/accept` | — | IssueDetail |
| POST `/errors` | `{title, fingerprint?, body?, url?, level?: "error" \| "warning"}` | ErrorIngestResult |
| POST `/errors/{token}` | `{title, fingerprint?, body?, url?, level?: "error" \| "warning"}` | ErrorIngestResult |

```ts
ErrorSource = {id, project_id, name, token_prefix, enabled: boolean, max_per_hour: int,
  dropped_count: int, dropped_since: time|null, dropped_note, created_by: string|null,
  created_at, last_used_at: time|null}
CreatedErrorSource = {source: ErrorSource, token, url}
IssueError = {source_id: string|null, source_name, fingerprint, level: "error"|"warning",
  count: int, first_at, last_at, version}
ErrorIngestResult = {status: "created"|"updated"|"reopened"|"limited"|"ignored", id?, key?, count?}
```

- `GET /projects/{id}/error-sources` returns `token_prefix`, `dropped_count`, and `dropped_note` when new errors were left out above the hourly limit; it never returns the token or hash.
- `POST /projects/{id}/error-sources` defaults `max_per_hour` to `10` and returns the `kura_err_...` token once.
- `DELETE /error-sources/{id}` deletes the source; existing error issues remain.
- `POST /issues/{issue}/accept` requires a signed-in writer (browser session only) and clears `outside` on an outside or error issue so agents may work on it. It clears the mark of an issue that a confined job created too, so that jobs there are not confined for it any more.
- `POST /errors` uses `Authorization: Bearer kura_err_...` and ignores cookies and regular API keys. `POST /errors/{token}` is the same for monitors that cannot send headers; the token is redacted from logs.

`POST /errors` accepts `{title, fingerprint?, body?, url?, level?: "error" | "warning"}`. Titles are cut to 300 characters, bodies are limited to 64 KB (`413` above the limit), and the full request payload is capped at 128 KB (`413` above the limit). Bodies and URLs are stored inside a backtick code fence longer than any run inside the text so backticks, HTML, mentions, issue keys, and links remain literal. It also maps default webhook JSON from common uptime monitors such as Uptime Kuma and Better Stack, ignoring recovery notices.

Matching by `fingerprint` (or by normalized `title` without digits and hex tokens) in the same project updates `count`, `first_at`, and `last_at` on `IssueDetail.error` without extra comments or notifications. If the issue was done, it reopens to the first `todo` status with one comment. Requests are limited per source (60/min) and unknown tokens per IP (60/min) with `429`. New issues above `max_per_hour` are counted on the source and return `202` (`status: "limited"`). Unknown, malformed, or disabled tokens return `401` without revealing whether a project exists. Issues created from errors keep `outside: true` until a person accepts them via `POST /issues/{issue}/accept`; before that, agents cannot claim, assign, accept, or start jobs on them.

## Short links

Short links turn a Kura path into a 7-character base62 code served at `/s/{code}`. Creating one requires read access to the target (and `write` scope for API keys). Asking again for the same page returns the same code without counting against the hourly limit (120 new links per hour per account; agent program names share the agent's limit).

| Method and path | Body | Answer |
|---|---|---|
| POST `/short-links` | `{path}` | ShortLink |
| GET `/s/{code}` | — | Redirect (302) to the page, the sign-in or a public screen, or the web app "not found" page (outside `/api/v1`) |

```ts
ShortLink = {code: id, url: string}
```

- Accepted paths (at most 2048 bytes, no host/scheme, backslashes, control characters, dot segments, or `%` in the path; fragments are stripped before storing):
  - Issues: `/i/{ref}` or `/w/{slug}/issue/{ref}` (stored as `/i/{issue_id}` so links survive key changes and moves).
  - Wiki pages: `/p/{id}`, `/w/{slug}/wiki/{pageId}`, `/w/{slug}/p/{projectKey}/wiki/{pageId}` (stored as `/p/{page_id}`).
  - Wiki roots: `/w/{slug}/wiki`, `/w/{slug}/p/{projectKey}/wiki`.
  - Conversations: `/w/{slug}/conversations` with optional `tab` (`you`, `others`, `finished`, `all`; default `you` is dropped), `id` (question ID or `m:...` thread), `project`, `with`, `from`, `to`.
  - Releases: `/w/{slug}/p/{projectKey}/releases/{releaseId}`.
  - Project views: `/w/{slug}/p/{projectKey}/{view}` for `board`, `list`, `backlog`, `calendar`, `timeline` (keeps `filters` and optional `issue`), `sprints`, `releases`, and `reports` (keeps optional `issue`).
  - New issue form: `/w/{slug}/new` (keeps optional `project` and `template`).
- Unknown query parameters and empty values are dropped; kept parameters are sorted and trailing slashes removed so equivalent addresses share one code.
- `GET` and `HEAD /s/{code}` require no session, send `Cache-Control: no-store`, and return `302` without a fragment in `Location` (browsers carry over `#heading` from the short URL). With a browser session that may read the target, issues and wiki pages redirect to their current long path (`/w/{slug}/issue/{KEY}` or `/w/{slug}/p/{KEY}/wiki/{id}` / `/w/{slug}/wiki/{id}`); deleted or trashed targets redirect to the stored `/i/{id}` or `/p/{id}` path. For the other targets the screen decides: a query parameter that the session cannot resolve (what it names is gone or closed to them) is left out of `Location`.
- A session that may not read the target (the check of the screen that creating the link runs) learns no names either: what visitors read leads to its public screen as below, another issue or page to the stored `/i/{id}` or `/p/{id}` path, where the app finds nothing, and every other target answers like an unknown code.
- Without a session the answer names no workspace, project or issue number that is not public. A target that visitors can read leads to its public screen: an issue or the issues of a public project to `/public/{projectId}` (with `?issue=` when visitors can read that issue in this project; a key is read with the project it names, by its key of today or an earlier one), a public page or a wiki with public pages to `/public/spaces/{id}`, public release notes to `/public/{projectId}/releases`. Any other issue or page leads to `/i/{id}` or `/p/{id}`, where the app asks to sign in and finds the way; every other target leads to `/sign-in?redirect=/s/{code}` and back. Requests without a session count against the public read limit shared with the public wiki and release routes (120 per minute per client address, IPv6 `/64`); over it the answer is 429 `rate_limited`. Link cards of chat programs stay neutral. Unknown, malformed, or unsafe targets serve the web app's usual "not found" page without hinting whether a code was close.
- Server backup and restore keep `short_links` rows. Project export and import do not include short links.

## Reports

Signed-in people and agents from any workspace can send reports to the instance's configured receiving project and list only their own reports. Reporting is off by default; administrators with a browser session choose or clear `reports_project_id` through `PATCH /admin/settings` (requiring write access to the chosen project). When the receiving project is deleted or archived, or the administrator who chose it leaves, is disabled, or loses write access, reporting turns off automatically and `reports_reason` explains why in `GET /admin/settings`. `GET /instance` exposes only `reports_enabled`.

| Method and path | Body | Answer |
|---|---|---|
| POST `/reports` | `{kind: "missing"\|"broken", title, body?, workspace_id?}` | UserReport |
| GET `/reports` | — | UserReport[] |
| POST `/reports/{number}/answer` | `{answer, question_id?}` | UserReport |
| POST `/issues/{issue}/report/question` | `{body}` | Question |

```ts
ReportQuestion = {id: id, body: string, created_at: time, outside?: boolean}
IssueReportQuestion = {id: id, asked_by: id|null, body: string, created_at: time}
UserReport = {number: int, code: id, kind: "missing"|"broken", title: string,
  state: "received"|"in_progress"|"released"|"declined"|"done",
  reason: string, version: string, open_question: string, open_questions: ReportQuestion[],
  created_at: time, updated_at: time}
IssueReport = {sender_id: id|null, sender_name: string, kind: "missing"|"broken", created_at: time,
  open_questions?: IssueReportQuestion[]}
```

- `number` and `code` (`R-<number>`) count per owning person (shared with the person's agents). At most 20 reports may be sent per person in a rolling 24-hour window (`429 rate_limited`, naming when another can be sent).
- `POST /reports` and `POST /reports/{number}/answer` require `write` scope for API keys; confined runner job keys are refused with `403 outside_scope`. When reporting is off, `POST /reports` returns `404 reports_disabled` without revealing project details; `POST /reports/{number}/answer` still works for an existing report's open question.
- Each report becomes a `Todo` issue (`Bug` for `broken`, `Story`/`Task` for `missing`) assigned to the top team agent of the administrator who chose the receiving project and attributed to that administrator (`via: "web"`), so its job starts immediately without `accept` while keeping `from_outside_job = true` (confined job key, fenced prompt title, brain changes waiting for owner approval, and empty runner PR title/description metadata). Untrusted report bodies do not send `@mention` notifications or auto-link wiki pages, and reporting calls never record the receiving workspace, project, or issue in `api_key_calls` or `Kura-Change`.
- Active report jobs receive the MCP tool `decline_report` (`task_id?`, `kind: "declined"|"exists"`, `reason`, 1–500 characters on one line; assignee's active non-review job key only). It finishes the issue with `done_reason` (regular API keys still cannot send `done_reason` elsewhere), excludes it from automatic release assignment, writes a sender-free line (date, kind, title, reason, issue link) to the project's **Declined reports** wiki page in the same transaction (creating it on first decline, never linking it to the issue so the confined job cannot read or edit it directly), and sends the sender a `report.declined` inbox/wake notice with no email.
- Report job prompts carry decision and privacy instructions plus the newest lines of the **Declined reports** page (up to 4 KB, newest first, fenced as untrusted data, noting how many older lines were left out).
- `state` and `version` are derived live from the issue status and newest released `fixes` release (`received`, `in_progress`, `done`, `declined` with `reason`, or `released` with `version`). `open_questions` lists all open questions for the sender oldest first (`id`, `body`, `created_at`; no asker, project, or issue details); `open_question` keeps the newest open holding question body (else newest open question body). `POST /reports/{number}/answer` takes `{answer, question_id?}` (required when more than one question is open, otherwise `409 several_questions`), records the reply as an untrusted fenced comment attributed to `Report sender`, and closes that question; holding questions wake or resume the assigned job as confined, while non-holding questions from a person notify that person in their inbox (`question.answered`, `field: "report_sender"`, no email) without changing `agent_state` or waking the agent.
- `POST /issues/{issue}/report/question` (`{body}`, 1–1000 characters) lets a human with write access on a non-finished, non-archived report issue ask the report sender a non-holding question without stopping the agent or colliding with the agent's own open question. It refuses agents (which keep using `ask_question`), confined job keys (`403 outside_scope`), read-only access (`403 forbidden`), non-report issues, finished issues, and archived issues (`409 wrong_state`). It sends the same `report.question` notice (`ref_key = question.id`) with no asker, project, or issue metadata, and records `report.question_asked` in the issue history. Person report questions are omitted from Conversations, do not hold back pull-request status moves, and cannot be answered, noted, passed on, or marked seen through the general `/questions/{id}/*` endpoints; the asker can withdraw them with `POST /questions/{id}/withdraw` without touching `agent_state`.
- `IssueDetail.report` carries `{sender_id, sender_name, kind, created_at, open_questions?}` for non-confined readers of the receiving project (`null` for confined runner job keys and non-report issues). Senders without access to the receiving project cannot read the issue.
- Reopening a declined report clears its decline state and notifies the sender once (`report.reopened`). Senders receive each milestone notice once in their inbox (`GET /me/notifications`) and through their wake hook, with no email and no receiving project metadata: `report.taken_up`, `report.question`, `report.declined`, `report.reopened`, and `report.released` (with `version`). Non-confined agent keys can read and mark read their own `report.*` notices.
- While a receiving project is enabled, Kura also reports its own `ERROR`-level server log lines, failed runner jobs and actions (excluding jobs and git actions on self-error issues), and failed or rolled-back automatic updates (plus bad release signatures) into that project through the `error_issues` deduplication machinery (at most 10 new issues per hour; further new errors are counted on the internal error source without starting loops). Fingerprints ignore IDs (including long mixed letter/digit request IDs), timestamps, durations, addresses, hosts, and issue keys, and runner job failures are fingerprinted from the classified failure before waiting-message suffixes; configured secrets, known token formats, URLs, emails, IP addresses, bare host names (including `host:port` and configured database/SMTP/S3/OIDC/base hosts, even short ones), database users/names, S3 buckets, `/home`/`/Users` names, and non-allowlisted log attributes (`name`, `value`, `user`, `file`, `issue`, `account`, `id`, `sha256`) are scrubbed or dropped; runner job and action failures copy only known fixed messages or failure classes (dropping unknown free text and file names); and bodies are wrapped in an unbreakable code fence. Each issue tracks `count`, `version`, `first_at`, and `last_at`, starts in `Todo` assigned to the chooser's top team agent with `outside: false` and `from_outside_job: true` (confined job key, fenced prompt title, no `accept` required), and reopens to `Todo` reassigned to that agent (starting its job) only when the same fingerprint comes back in a newer version. The internal error source is hidden from `GET /projects/{id}/error-sources` and cannot be modified or deleted via the error-source endpoints.
