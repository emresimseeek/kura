# Kura data model

Kura keeps issues and wiki pages in one database. SQLite is the default;
PostgreSQL is used when a connection URL is configured. Both have the same
tables, column types and constraints, created by the same migrations. Only
full-text search differs.

## Conventions

| Topic | Rule |
|---|---|
| Primary keys | `id TEXT`, UUIDv7. Imported rows get new IDs too. |
| Timestamps | `BIGINT`, UTC milliseconds since 1970. |
| Calendar dates | `TEXT` as `YYYY-MM-DD`. They have no time zone; `users.time_zone` says when a day ends for a person, and for the agents a person owns. |
| Booleans, JSON | `BOOLEAN`, and JSON as `TEXT` that Go encodes and validates. |
| Fixed value sets | `TEXT` with a `CHECK`, no database enums. |
| Manual ordering | `rank TEXT`, a fractional index compared byte by byte, so a move updates one row. |
| Rich text | Markdown is the stored form, for issues, comments and pages alike. |
| Concurrent edits | `revision BIGINT`, raised only when the title or text changes; a text change with a stale revision is rejected. |
| Deletion | Issues and pages get `deleted_at` and stay in the trash for 30 days. What goes together (a page and the pages below it, an issue and its subtasks) shares the same value. |
| Secrets | Session tokens, API keys, invitation tokens and upload/download link tokens are stored as hashes only. |
| Foreign keys | Enforced on both databases. The few IDs without one are named below. |

Rows that can belong to an issue or a page have two nullable foreign keys,
`issue_id` and `page_id`, and a `CHECK` that exactly one is set. This keeps
real foreign keys instead of an untyped `target_id`.

## People and access

| Table | Columns |
|---|---|
| `users` | id, kind (`human`, `agent`), owner_id (agents only), program_of (the agent whose key a program uses that works with this account; null for others. No foreign key, because a backup is loaded with one reference of the table to itself), program (the program of an agent, such as `claude code`; null for people and unknown), agent_type (`runner` for an agent that works on a runner, `program` for one that connects with a key; null for people), email (unique), email_verified_at, name, avatar_file_id, locale, time_zone (default `UTC`), week_start (`monday`, `sunday`, `saturday`), project_view (`board`, `list`, `backlog`, `calendar`, `timeline`), theme_mode (`system`, `light`, `dark`; null until chosen), theme_ground, theme_accent, theme_font, theme_code_font, show_github_star (default true), is_admin, disabled_at, agent_paused_at (since when the owner of an agent has stopped all its work), created_at, updated_at |
| `passwords` | user_id (PK), hash (argon2id), updated_at |
| `password_resets` | token_hash (PK), user_id, expires_at |
| `email_verifications` | token_hash (PK), user_id, email, expires_at. `email` differs from the user's while a change is pending |
| `identities` | id, user_id, provider (`google`, `github`), subject, email, created_at; unique (provider, subject) |
| `oidc_identities` | id, user_id (unique), issuer, subject, email, created_at; unique (issuer, subject). Links to the OpenID Connect server; one with another issuer than the present one does not count |
| `two_factor` | user_id (PK), secret (encrypted), confirmed_at, last_used_step |
| `recovery_codes` | id, user_id, code_hash, used_at |
| `sessions` | id, user_id, token_hash (unique), ip, user_agent, last_seen_at, expires_at, created_at |
| `agent_programs` | (agent_id, program) PK, label (what people see for the program), user_id, name_declined (default false; somebody was asked to name the agent after this program and said no), created_at. Which account a program works with, by what it calls itself, cleaned and in lower case. The first program of an agent works with the agent itself |
| `api_keys` | id, user_id, kind (`key`, `browser`; default `key`), name, prefix, key_hash (unique), scopes (`read`, `write`, `delete`), limited, own_names (default true: each program that uses the key of an agent works under its own name; false for browser connections), last_used_at, last_used_ip, last_used_via (`api`, `mcp`), last_used_client, last_action, expires_at, revoked_at, created_at |
| `oauth_codes` | code_hash (PK), user_id (users, cascade), workspace_id (null = all writable workspaces), scopes, client_id, client_name, client_program, redirect_uri, code_challenge, computer, expires_at, used_at, api_key_id (api_keys, set null), created_at. One-use authorization codes (5 minutes); stripped on backup restore and deleted after expiry |
| `oauth_tokens` | token_hash (PK), api_key_id (api_keys, cascade), kind (`access`, `refresh`), client_id, expires_at, replaced_at, successor (sealed), created_at. MCP OAuth access (1 hour) and refresh (90 days sliding) tokens. A replaced refresh token gives out the same successor again for 60 s; any later use ends the connection; stripped on backup restore and deleted after expiry |
| `api_key_projects` | (api_key_id, project_id) PK. Used when the key is `limited`; no rows then means no project |
| `api_key_calls` | id, api_key_id, workspace_id, project_id, issue_id, page_id, via (`api`, `mcp`), action, writes, status (`ok` or the code of an error), ip, client, created_at. Kept for 30 days, and the newest 5000 of a key |
| `release_news_seen` | user_id (PK, users, cascade), version, seen_at. Tracks the newest version whose release notes a person has opened |
| `release_news_told` | (scope_kind (`key`, `agent`), scope_id) PK, version, told_at. Tracks the newest version an MCP connection or runner agent has heard about |
| `workspaces` | id, slug (unique), name, description, logo_file_id (not used yet), standards_enabled (default false), dates_from (since when new issues need dates in every project, null while they do not), created_at, updated_at |
| `workspace_members` | (workspace_id, user_id) PK, role (`owner`, `admin`, `member`, `viewer`), limited (default false), joined_at |
| `invitations` | id, workspace_id, email, role, project_ids (JSON, null = not limited), token_hash, invited_by, expires_at, accepted_at, created_at |
| `project_members` | (project_id, user_id) PK, role (`lead`, `member`, `viewer`) |

`project_members` gives someone a role in one project, before their workspace
role. Without a row, people see projects by their workspace role, but not
`private` ones, and `limited` members see none. docs/api.md, "Access", has the rules.
An agent is a user with its own API keys, so history shows who really acted.

`api_key_calls` and the `last_used_` columns are written in the background, many calls in one short
transaction. The four IDs of what a call was about have no foreign keys: a call can delete the very
thing, and deleting must not search all calls. They can therefore point at nothing. `action` is the
name of a tool or the pattern of a path, never a path itself, and no arguments or texts are kept.

## Projects and workflow

| Table | Columns |
|---|---|
| `projects` | id, workspace_id, key, name, description, icon, visibility (`workspace`, `private`, `public`), next_issue_number, sprints_enabled (default false), agent_approval (default false), release_auto (default false), agent_quiet_minutes (default 60, 0 is off), agent_take_back (default false), agents_run (default false), agents_rights (`local`, `pull_request`, `full`; default `pull_request`), agents_build (default false), agents_browser (default false, set true where `agents_build` is true), agents_coauthor (default false), build_minutes (default 10, 1..60), build_setup (default empty), build_order (JSON array of ordered issue IDs), build_net_list (default false in migration, true for new projects), build_net_hosts (JSON array of custom host names, default `[]`), agents_internet (`off`, `docs`, `read`, `open`; default `docs` for new projects), agents_found (`backlog`, `todo`; default `backlog`), agents_new_issues (default 10, 0..50), agents_merge (`person`, `auto`, `top_agent`; default `person`), agents_merge_reviewed (default `false` in migration for existing projects, `true` for new projects), agents_follow (`never`, `needed`, `always`; existing `never`, new `needed`), agents_stack (default false), agents_ci_attempts (default 3, 0..20), agents_at_once (default 5, 1..50), agents_answer (`people`, `above`; default `people` in DB, `above` on create), agents_side (default false), agents_plans (`people`, `above`; default `people`), agents_month_tokens (default 100000000), agent_text, parent_done (`off`, `tell`, `finish`; what happens when the last open child of an issue is finished), archive_after_days (default 0, never), sprints_auto (default false), sprints_auto_by (who turned it on; the days are those of their time zone), standards (`inherit`, `on`, `off`), standards_from (null until they are turned on), dates (`inherit`, `on` when the project asks for dates by itself, `off` when it is left out of the workspace's `dates_from`), dates_since (since when that is so, null for always), rank, archived_at, created_at, updated_at; unique (workspace_id, key) |
| `agent_mcp_servers` | id, owner_id (users, cascade), name, url, key_sealed (encrypted with purpose `mcp-server:<id>`, empty when unset), enabled (default true), builtin (nullable; `context7` for override rows), created_at, updated_at; unique (owner_id, name). At most 10 per person including implicit built-in Context7 |
| `project_keys` | (workspace_id, key) PK, project_id. Former keys, so old links keep working |
| `issue_types` | id, project_id, name, icon, level (`epic`, `standard`, `subtask`), plan_first_at (since when agents need an approved plan for issues of the type; null when they need none), rank |
| `issue_standards` | id, workspace_id and type_name and type_key, or type_id (unique), body, required_sections, required_fields (JSON lists), done_rules (a JSON list of `checked`, `boxes`, `code`, `other`), asks_from (null for all issues), created_at, updated_at; unique (workspace_id, type_key) |
| `statuses` | id, project_id, name, slug, category (`backlog`, `todo`, `in_progress`, `done`), color, icon, waits_for_person (default false), rank; unique (project_id, slug) |
| `issue_templates` | id, project_id, name, name_key (the name as names are compared), title, description, fields (JSON: type, priority, assignee, labels, estimate and custom fields), children (JSON: the issues below, each with the same and the place in this list of the one above it), is_default (at most one in a project, and none with children), rank, created_by, created_at, updated_at; unique (project_id, name_key). What the JSON points at has no foreign keys and can be gone. An assignee is only an ID there, and has a name when a file named somebody who is not here |
| `status_transitions` | id, project_id, from_status_id (null = any), to_status_id, min_role |

New projects start with the types Epic, Story, Task, Bug and Subtask, and the
statuses Backlog, Todo, In Progress, In Review and Done. A project without
`status_transitions` rows allows every move.

A row of `issue_standards` belongs either to a workspace, where it is found by the name of the
type, or to one type of a project, where it goes before the workspace's. `type_key` is `type_name`
as the search normalizes it. The headings and guidance of a standard are read from `body`; only
the required headings are stored. `required_fields` has `assignee_id`, `priority`, `due_date`, `start_date`,
`estimate`, `label_ids` and custom fields: `field:ID` for a type, `field:NAME` for a workspace. An ID
whose field is gone is ignored. docs/api.md, "Standards", has the rules.

A standard with `asks_from` holds for issues with `created_at` at or after it. `standards_from` of the
project is when standards were turned on the last time, by its own switch or that of its workspace;
the later of the two counts, because issues made while standards were off are not new. In the same way
the later of the workspace's `dates_from` and the project's `dates_since` counts, which is when the project
came back in or from another workspace. With `dates` `on`, `dates_since` counts alone. Neither depends on `standards`.

## Issues and planning

| Table | Columns |
|---|---|
| `issues` | id, project_id, number, type_id, parent_id, status_id, sprint_id, title, description, priority (`none`, `low`, `medium`, `high`, `urgent`), assignee_id, reporter_id, imported_name, estimate, start_date, due_date, recurrence, recurrence_day (31 while a monthly rule for the 31st is in a shorter month, otherwise null), agent_state (`needs_approval`, `queued`, `working`, `not_started`, `quiet`, `waiting`, `stopped`), agent_state_at, agent_seen_at, claimed_at, claimed_key_id (no foreign key, as in `events`), checklist_total, checklist_done, standard_missing, outside (a copy of an issue that somebody without write rights wrote at GitHub), plan_hash (of issues made in one call: on the main one what the call was, so that it makes them only once, and on the others its ID and their place), rank, revision, resolved_at, archived_at, deleted_at, created_at, updated_at; unique (project_id, number) |
| `issue_keys` | (project_id, number) PK, issue_id, type_id (null). Keeps old keys working after an issue moves to another project. `type_id` is what it was there, when an API key moved it: the rules before done of that type go on for keys |
| `issue_links` | id, source_id, target_id, kind (`blocks`, `relates`, `duplicates`), resolved_at (null; that of the source when it was finished as a duplicate with this link), created_by, created_at; unique (source_id, target_id, kind) |
| `issue_urls` | id, issue_id, kind (`link`, `pull_request`), url, title, state (`open`, `draft`, `merged`, `closed`; null for links), change_id (null), created_by, by_key, created_at; unique (issue_id, change_id) |
| `handovers` | id, issue_id, author_id, imported_name, done, not_done, location (branch, pull request, files), watch_out, created_at, outside_job (written by a confined job). Every note stays; the newest counts |
| `questions` | id, issue_id (nullable), project_id (nullable; set exactly when `issue_id` is null), kind (`question`, `plan`), asked_by, imported_name, body, explanation, options (JSON list of ready answers), state (`open`, `answered`, `withdrawn`, `closed`), answer (only when answered; stays null under `wait_for = 'all'` until the last eligible receiver answers; empty for a plan approved without a word), approved (of an answered plan: approved or sent back, otherwise null), answered_by, answered_name (as imported_name, for who answered), comment_id (the answer in the thread), wait_for (`one` or `all`, default `one`), holds (boolean, default true; at most one open holding question or plan per issue), waits_for_asker (boolean, default false), seen_at, seen_by, closed_reason (`issue_finished`, `issue_taken`, `agent_stopped`, `agent_removed`, `imported`; nullable), asked_talk (nullable FK `project_talks.id`), created_at, closed_at (null while open), outside_job (boolean, default false: a job on text from outside wrote the words) |
| `agent_runs` | id, issue_id, agent_id, api_key_id (no foreign key, as in `events`), program (what it calls itself), started_at, last_seen_at, ended_at, result (`done`, `review`, `given_back`, `taken_back`, `stopped`, `replaced`; null while it goes on), line (what the agent said last about what it does), line_at, url (its session). Each time that an agent worked on an issue. At most one open run for each issue |
| `sprints` | id, project_id, name, goal, state (`planned`, `active`, `closed`), start_date, end_date, started_at, closed_at, rank, created_at |
| `releases` | id, project_id, name, notes, notes_from (`own`, `draft`, `github`; default `own`), state (`planned`, `released`, `archived`), release_date, released_at, rank, created_at |
| `issue_releases` | (issue_id, release_id, kind) PK, kind (`affects`, `fixes`; only `fixes` is used), automatic (default false). True when a finished issue joined by itself; reopening then takes it out again |
| `time_entries` | id, issue_id, user_id, imported_name, note, started_at, ended_at, seconds, created_at |
| `custom_fields` | id, project_id, name, type (`text`, `number`, `date`, `checkbox`, `select`, `multi_select`, `user`, `url`), options, hidden_options (JSON, default `[]`), default_value, required, rank |
| `custom_field_values` | (issue_id, field_id) PK, value (JSON) |
| `saved_filters` | id, workspace_id, project_id (nullable), owner_id, name, query, is_shared, created_at, updated_at |
| `pinned_filters` | (user_id, filter_id) PK, rank, created_at. The saved filters in the sidebar of a person, at most 8 in each workspace |
| `automation_rules` | id, project_id, name, enabled, trigger_on, trigger_spec, condition_spec, actions_spec (JSON), after_rules, max_per_hour, runs_as (user whose rights it uses), key_id (the API key of the change, no foreign key), created_by, off_reason, failures, next_run_at, next_run_date, recurrence_day, scan_from (first due date not looked at yet), last_run_at, revision, created_at, updated_at |
| `automation_runs` | id, rule_id, project_id, issue_id (null), cause (JSON), depth, state (`queued`, `done`, `skipped`, `failed`), attempts, run_at, reason, steps (JSON), created_at, finished_at |
| `automation_starts` | run_id, issue_id (PK together), rule_id, depth, counted (for the most starts of a day), started_at. Where a run started an agent |
| `automation_events` | event_id (PK, `events.id`), rule_id, rule_name. Which entries of the history a rule made; without foreign key to the rule, so that its name outlives it |

- Without sprints, the backlog is every issue whose status category is `backlog`.
  With sprints on, it is every open issue that is not in the active sprint.
- `checklist_total` and `checklist_done` are counted when a description is saved,
  because lists do not load descriptions.
- `standard_missing` is the JSON list `[{kind, name}]` of docs/api.md, or null when nothing is
  missing or nothing is asked for, so that a partial index finds incomplete issues. It is for
  showing and filtering; checks compute it again.
- `agent_state` stays `working` or `quiet` while the status waits for a person. Answers show none then.
- `agent_state_at` is when the state began, and `agent_seen_at` when the agent last did something with the
  issue. Null there means unknown and never counts as quiet. `claimed_at` and `claimed_key_id` say since
  when an agent holds the issue and with which key; the key can be gone.
- `imported_name`, here and in handover notes, questions, time entries, page revisions and comments, is the name of the person in
  an imported file, when the import did not find them or was not allowed to credit them.
- Type, status and sprint use composite foreign keys with `project_id`, so an
  issue cannot point at another project's status.
- Parent rules (a subtask needs a parent, an epic cannot have one, no cycles)
  are checked in the application inside the same transaction.
- A change queues the runs of the rules that wait for it in its own transaction. A run does
  all its actions and notes its end in one transaction too, so nothing is lost or done twice when
  the server stops.
- One active sprint per project, one open question and one open run per issue, enforced by partial unique indexes.

## Wiki

| Table | Columns |
|---|---|
| `spaces` | id, workspace_id, project_id (nullable, unique), name, vouched (default false), created_at, updated_at |
| `pages` | id, space_id, parent_id, title, icon, body, state (`draft`, `published`), template_id (null when it had none or the template was deleted), standard_missing (as in `issues`), created_by, updated_by, rank, revision, archived_at, deleted_at, confirmed_at, confirmed_by, confirmed_revision (null with confirmed_at; lower than revision once the title or text changed), replaced_by (a page, never itself), created_at, updated_at |
| `html_pages` | page_id (PK, FK `pages.id` ON DELETE CASCADE). Marks standalone HTML pages without altering `pages`, so the previous release keeps running during changeover and reads HTML pages as text (`0054_html_pages.sql`) |
| `page_revisions` | (page_id, revision) PK, title, body, author_id, imported_name, note, created_at. Holds every version, the current one included. Of ticked checkboxes that follow each other only the last one stays, so numbers can be missing |
| `page_issues` | (page_id, issue_id) PK, origin (`mention`, `manual`, `created_from`), created_by (nullable user FK, ON DELETE SET NULL), created_at. `manual` and `created_from` go before `mention` |
| `page_links` | (from_page_id, to_page_id) PK. Drives the "linked from" list |
| `page_templates` | id, workspace_id, project_id (null = whole workspace), name, icon, body, required_sections (JSON list of headings), rank, created_by, created_at, updated_at |

`vouched` of a space says that an import credited other people with work in it or in the issues of its
project. Whatever moves from there marks the new space too. See moving a project in [api.md](api.md).

Every project gets a space, and every workspace has exactly one space without a
project, for example for a handbook. Mentions in a page body maintain
`page_issues` and `page_links` when the page is saved. `issues.from_outside_job` records whether a confined job created the issue (or it was copied from one) so issues created from outside jobs stay confined while `issues.outside` keeps its existing meaning. `handovers.outside_job` records that a confined job wrote the note: it is shown as data, and another agent that is handed it in a job prompt is confined. `agent_jobs.outside_issue` records whether a job started on an issue from outside (or received an outside input before handoff) so its job-key confinement stays in effect for the whole job. `runners.in_container` records whether a runner runs in a container (`true`), on a person's own computer (`false`), or is unreported (`NULL` from older runners). `agent_jobs.move_to_runner_id` and `agent_jobs.move_to_program` hold the destination while an online runner hands over and pushes before moving.

Foreign keys remove child pages with their parent. Pages are therefore trashed
and restored as described in docs/api.md, so that removing a page from the trash
never takes a page along that nobody deleted.

A new workspace starts with Spec, Decision, Runbook and Meeting notes templates.
A page copies the template's body, so later template edits do not change its text. Its
required sections are always the current ones of `template_id`.

## Shared by issues and pages

| Table | Columns |
|---|---|
| `comments` | id, issue_id / page_id, parent_id, author_id, imported_name, body, resolved_at, edited_at, created_at |
| `files` | id, workspace_id, issue_id / page_id / template_id / standard_id (at most one), uploaded_by, name, mime_type, size, sha256 (also its place in the data folder or bucket), created_at |
| `file_tickets` | token_hash (PK), kind (`upload`, `download`), key_id (api_keys, cascade), expires_at, claimed_at, actor_workspace_id, actor_program, signer_user_id, signer_name, file_id, workspace_id, project_id, issue_id, page_id, template_id, standard_id, file_name, file_size. One-use links from `prepare_upload` and `get_file` (10 minutes, 20 open per key and kind); claimed with one conditional `UPDATE`, stripped on backup restore and deleted after expiry. |
| `labels` | id, workspace_id, name, color; unique (workspace_id, name) |
| `issue_labels` | (issue_id, label_id) PK |
| `page_labels` | (page_id, label_id) PK |
| `watchers` | id, user_id, issue_id / page_id, created_at |
| `events` | id, workspace_id, project_id, issue_id / page_id, actor_id, api_key_id (no foreign key, so it outlives the key), via (`web`, `api`, `mcp`, `import`, `system`), kind, field, old_value, new_value, action_id (the same for all that one request of a signed-in person changed and can take back, otherwise null), created_at |
| `notifications` | id, user_id, event_id, topic (news of the same topic replaces an unread entry; null = never), comment_id (no foreign key, so deleted comments keep their ID for inbox entries), mail_waits (not mailed yet), read_at, created_at |
| `notification_mails` | (user_id, subject_id) PK, mail_at. When someone was last mailed about an issue, a page or a project as a whole, or will be next |
| `notification_settings` | user_id (PK), email, kinds, due_reminder_minutes |
| `notification_rules` | (user_id, workspace_id) PK, enabled, email, project_ids (JSON, null = all) |
| `reminders` | id (a new one when it is told, because the inbox is ordered by it), user_id, issue_id / page_id, note, remind_at, told_at (null while it is to come; at most one such for each person and issue or page), read_at, created_at. It is no event, and only the person ever reads it |
| `visits` | (user_id, workspace_id) PK, active_at, away_from. When a person last did something in the web app, and when they had done so before they were away. Only their own report uses it |

A file without any of these four is an avatar when `workspace_id` is null too.
Otherwise it waits for the text it was uploaded for, and is removed after 24 hours.

`events` is append-only and ordered. It feeds the activity list, notifications,
burndown and velocity, so reports need no separate counters. A partial
index holds the changes of `waits_for_person` by project, because the look for silent
agents asks for the last ones again for every issue. Migration `0070` adds
`issues_project_updated (project_id, updated_at, id)` and the partial covering
index `events_project_issue_created (project_id, created_at, issue_id) WHERE issue_id IS NOT NULL`
for `activity_since` catch-up queries.

## Repositories

What Kura reads from GitHub. `external_id` is the number that GitHub gives a thing. It stays when the
thing is renamed.

| Table | Columns |
|---|---|
| `git_accounts` | id, workspace_id, kind (`app`, `token`), external_id, name, app_id, app_client_id, app_slug, bot_user_id (user ID of `<slug>[bot]`, cached after the first lookup), installation_id (null until the app is installed), secret (encrypted: the key of the app, or the token), message_secret (encrypted, null when no messages are accepted), messages (whether GitHub was told to send them), state (`pending`, `ok`, `expired`, `no_access`, `paused`), state_at, expires_at, warned_at, last_message_at, created_by, created_at |
| `git_repos` | id, workspace_id, account_id (null once the account is disconnected), external_id, name, private, default_branch, branch (null follows the default one), head, build_state (`running`, `passed`, `failed`), build_url, state (`ok`, `no_access`), etags (JSON), pulls_until, read_at, listed_at, next_read_at, asked_at, locked_until, failures, failing_since, last_error, last_message_at, created_at; unique (workspace_id, external_id) |
| `git_repo_names` | (workspace_id, name) PK, repo_id. Former names, in lower case, so that old addresses still find it |
| `project_repos` | id, project_id, repo_id, enabled, known_until, enabled_at, follows_releases, release_source (`releases`, `tags`), opened_status_id, merged_status_id, past (`off`, `waiting`, `running`, `done`), past_done, past_total, follows_issues, issues_from, issues_choice (JSON), issues_past (as past), issues_done, issues_total, issues_until, comments_until, issues_listed_at, created_by, created_at; unique (project_id, repo_id) |
| `project_repo_addresses` | id, project_id (FK `projects.id` ON DELETE CASCADE), address (normalized host/path or owner/name, no credentials), created_by (FK `users.id` ON DELETE SET NULL), created_at; unique (project_id, address). Matches folders for wake hooks without a GitHub connection |
| `git_releases` | id, project_repo_id, release_id (null when it was deleted in Kura), external_id (null for a tag without a release), tag, sha, title, notes, url, draft, prerelease, published_at, published_day, changed_at, gone_at, build_state, build_url, since_tag, code (`waiting`, `listed`, `cut`, `unrelated`, `none`), created_at; unique (project_repo_id, external_id) |
| `git_changes` | id, repo_id, number (of a pull request) or sha (of a commit that came without one), title, url, author, bot, outside, branch, base, head, state (`open`, `draft`, `merged`, `closed`), build_state, build_url, merged_at, changed_at, created_at; unique (repo_id, number) and (repo_id, sha) |
| `git_change_issues` | (change_id, issue_id) PK, found_in (`title`, `branch`, `text`, `address`, `hand`), moves, moved (`opened`, `merged`), due (`opened`, `merged`: the movement that is still to come), refused, removed, created_by, by_key (only an API key brought the two together, which is no proof before done), created_at |
| `release_changes` | (release_id, change_id) PK. Written once, when the release comes out |
| `unreleased_changes` | (project_repo_id, change_id) PK. What is on the branch and in no final release yet, by connection, because one can follow releases and another one tags |
| `git_people` | (repo_id, external_id) PK, login, writes (whether they may write to the repository), checked_at |
| `git_issues` | id, project_repo_id, external_id, number, url, place (`coming`, `waiting`, `taken`, `declined`, `duplicate`), issue_id, duplicate_of, follows, title, body, revision, accepted_revision, title_from, text_from (`github`, `own`), author, author_external_id, bot, outside, labels (JSON), milestone, type_name, assignees (JSON), parent_number, parent_used, state (`open`, `closed`), state_reason, closed_at, state_used, refused, gone (`deleted`, `moved`, `hidden`), gone_at, look, comments_read_at, comments_more, decided_by, decided_at, changed_at, created_at; unique (project_repo_id, external_id) and issue_id |
| `git_comments` | id, git_issue_id, external_id, url, place (`waiting`, `taken`, `declined`), comment_id, waiting_body, digest, revision, author, author_external_id, bot, outside, decided_by, decided_at, changed_at, created_at; unique (git_issue_id, external_id) |

- Nothing that was read is deleted when a repository is disconnected: `enabled` becomes false. Other projects can go on
  reading it, so `known_until` has the last `changed_at` of a pull request until then, and what changed later is not
  shown in the project. A project
  has at most one repository that is on and follows releases, enforced by a partial unique index.
- `opened_status_id` and `merged_status_id` have no foreign keys. One that points at nothing says that the
  status was deleted, and then a pull request moves nothing.
- A row of `git_releases` without a release is one that was deleted here, or that came out before the connection
  when the past was not wanted, or a draft that was deleted before Kura heard of it. The row keeps it from coming
  back, and so does one of `git_change_issues` with `removed`.
- `published_day` is the date of the release: the day of `published_at` in the time zone of `project_repos.created_by`, of
  the owner when that is an agent, and in UTC when there is nobody. It is decided once and changes only with `published_at`,
  so no date moves when that person changes the time zone. Null for a draft, and for a row of 1.4 until the server
  has filled it in after the update, which also corrects a `release_date` that was the day in UTC.
- `notes_from` says who wrote the notes of a release: a person, Kura from the finished issues, or GitHub.
  Only the last two follow GitHub.
- `issue_urls.change_id` is the pull request or commit behind an address. The row of a pull request has the title
  and state of GitHub, and its ID begins with the time when it was opened, so that the last one is the newest.
- `created_at` of `git_changes` is when the pull request was opened or the commit was made.
- A release that was made for one at GitHub has the same `created_at` as its row in `git_releases`. That tells
  it from one that somebody planned here.
- `etags` also has the question that they answer: the connections, the branch and, for each connection, what its
  code was counted from. `code` there is how the list since the last release ended, as in `git_releases`.
- A repository gives its issues to one project, enforced by a partial unique index. `issues_from` is since when it follows them;
  one opened before comes only when `issues_choice` has it. `issues_until` and `comments_until` say up to which change
  everything was read, and `issues_listed_at` when the complete list was, which finds what is gone.
- What strangers wrote on a public repository is only in `git_issues` and `git_comments` until a person accepts it. A row in
  `issues` or `comments` exists from then on, so nothing else has to leave these texts out.
- A row of `git_issues` is `taken` without an `issue_id` when the issue was deleted for good here. It keeps it from coming
  back. `title` and `body` are what GitHub has now, whoever wrote it.
- `accepted_revision` is the title and text that the issue here has, or that a person decided about. A higher `revision` waits for a
  look when the author is `outside`, and is only offered otherwise.
- `coming` is an issue that a take-over still has to bring, so one that was broken off goes on. With `outside` it is one for which
  there was no room among those that wait, and has no text.
- `waiting_body` is a new comment, or a later text of one that was taken. It is null when nothing waits. `digest` is a hash of the
  text at GitHub, by which a change is noticed.
- `look` asks for an issue alone in the next round: it may be gone, or it was away here. `comments_read_at` is null while all of its
  comments are still to be read, also as long as an issue is declined or in another project. `comments_more` says that more wait at
  GitHub than there is room for.
- `labels` and `state_used` are what was carried over last, so only what changed since is. An issue whose closing would be refused
  keeps the old `state_used` for half a minute, and is tried again then.
- Texts of pull requests and commits are searched for keys of issues and never stored.
- Access tokens of an app live for an hour, only in memory.

## System

| Table | Columns |
|---|---|
| `settings` | key (PK), value. Keys: `name`, `registration`, `google`, `github`, `workspace_creation`, `require_email_verification`, `oidc`, `oidc_join`, `auth_google_config`, `auth_google_secret` (encrypted), `auth_github_config`, `auth_github_secret` (encrypted), `auth_oidc_config`, `auth_oidc_secret` (encrypted), `version_check`, `version_seen` (JSON, what the last look for a new version found, and which one administrators were told about), `last_backup_at` (written by every backup), `backup_disk` and `backup_s3` (JSON, how the nightly backup to the folder and to the bucket went), `backup_check_disk` and `backup_check_s3` (JSON, what reading it back found), `backup_alarm` (JSON, for each place since when administrators know that something is wrong there), `reminded_until` (how far due reminders have been sent), `search_words_backfill` (cursor or `done` for populating `search_words` from existing `search_documents`) |
| `calendar_feeds` | id, user_id (unique), token_hash (unique), project_id (null = all), created_at |
| `jobs` | id, kind, payload, run_at, attempts, locked_until, last_error, created_at. A job that used up its attempts counts as failed and is kept for 30 days |
| `webhooks` | id, workspace_id, project_id (nullable), agent_id (nullable), name, url, secret (encrypted), event_kinds, enabled, created_by, created_at |
| `webhook_deliveries` | id, webhook_id, event_id (null for a test), payload, state (`pending`, `delivered`, `failed`), attempts, next_attempt_at, status_code, last_error, created_at, delivered_at |
| `system_notices` | id, user_id, kind, details (JSON), read_at, created_at. What administrators hear about the installation, and people who manage a workspace about its GitHub accounts. It is no event |
| `audit_log` | id, actor_id, actor_name, action, target_type, target_id, target_name, details, ip, created_at. The names stay when the account or target is deleted |
| `schema_migrations` | version (PK), applied_at |

## Search

One index covers issues, pages and comments. `search_documents` has one row per
text: unique `(kind, id)`, `workspace_id`, `project_id`, `issue_id`, `page_id`,
`title`, `body`, and `sort_at` (Unix ms of the last title or body change,
added in migration `0045` with a backfill from issue/page `updated_at` and
comment `edited_at`/`created_at`, and a live current-time default so older
instances keep inserting rows during a rolling upgrade).

- SQLite: an explicit `seq INTEGER PRIMARY KEY` (so `VACUUM` cannot renumber
  rowids), an FTS5 table `search_fts` (`content_rowid = 'seq'`), and triggers
  with `search_documents_update` narrowed to `AFTER UPDATE OF title, body` so
  metadata updates never rewrite FTS5. There is no date index on SQLite;
  bounded newest-first walks order by `search_fts.rowid DESC`, and `IndexDoc`
  deletes and re-inserts a row when its title or body changes so it receives
  a new highest `seq`.
- PostgreSQL: a generated `tsvector` column `tsv` (`simple` configuration) on
  `search_documents` with a GIN index (`search_documents_tsv`), a second one on
  the titles alone without comments (`search_documents_title`, migration `0049`,
  because the first cannot tell a title from a body), plus
  `search_documents_workspace_sort (workspace_id, sort_at DESC)` and
  `search_documents_project_sort (project_id, sort_at DESC)` so bounded
  newest-first walks stop early for both wide and single-project searches.

Dumps exclude SQLite's `seq` and write `search_documents` ordered by
`(sort_at, kind, id)` so both databases keep identical dump schemas and
loading into SQLite assigns `seq` in last-text-change order.

Text is normalized in Go before indexing and before querying, including the
Turkish dotted and dotless i, so both databases return the same matches.
The sentence shown with a hit is cut in Go from the original text, which the index does not have.

`search_words` (migration `0046_search_words`) stores each distinct normalized word
seen in `search_documents` once: `seq` (`INTEGER PRIMARY KEY AUTOINCREMENT` on SQLite,
`BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY` on PostgreSQL) and `word`
(`TEXT NOT NULL UNIQUE`). Only words of 4 to 40 characters containing no digits
(`unicode.IsDigit`) are kept; shorter words, words with digits, and longer strings are
skipped. Words are only added (never counted or removed, so the list only grows).
`IndexDoc` collects new words per transaction and `DB.Tx` flushes them after all
`BeforeCommit` hooks and right before commit (serialized on PostgreSQL with
advisory lock `727374` so `seq` commits in order), and the leader in
`internal/jobs` (`runLeader`) backfills existing `search_documents` rows in
resumable batches tracked by `settings.search_words_backfill`. Words written by
2.3.0 during a rolling upgrade are not added until those documents are saved
again. The table is included in database dumps and restores (resetting
PostgreSQL's identity sequence on load), and contains words from all workspaces
strictly for internal tolerant search matching.

## Automated reviews and error ingestion

Added in `0018_runners.sql`:

| Table / Columns | Purpose |
|---|---|
| `projects.agents_reviewer_id`, `agents_reviewer_set_by`, `agents_review_rounds` | Configured human or agent reviewer, the manager who set it (re-checked with `mayStartAgentSetup` at each start), and round limit for `changes` verdicts (`1..10`, default `3`). |
| `issue_reviews` | `id`, `issue_id`, `reviewer_id`, `author_id`, `job_id`, `head_sha`, `verdict` (`ok`, `changes`), `findings` (JSON), `comment_id`, `created_at`. |
| `error_sources` | `id`, `project_id`, `name`, `token_hash` (unique SHA-256 of `kura_err_...`), `token_prefix`, `enabled`, `max_per_hour` (`1..100`, default `10`), `dropped_count`, `dropped_since`, `created_by`, `created_at`, `last_used_at`. |
| `error_issues` | `issue_id` (PK), `project_id`, `source_id`, `fingerprint`, `level` (`error`, `warning`), `count`, `first_at`, `last_at`, `version` (default `''`, added in `0069_self_errors.sql`, add-only). Unique `(project_id, fingerprint)`. Internal self-reported errors use a hidden `error_sources` row per receiving project (`token_prefix = ''`, `token_hash = 'self:' \|\| project_id`, `max_per_hour = 10`). |
| `runners.disk_low`, `unpushed_worktrees`, `missing_notified_at` | Disk-low flag, capped JSON list (`{issue_key, reason, bytes, commits?}`, max 50) of unpushed worktrees, and timestamp of the current 15-minute offline notice (cleared on poll). |
| `runner_program_states` | `(runner_id, program)` PK, `signed_out`, `signed_out_at`, `signed_out_notified_at`, `signed_out_hits`, `signed_out_until`, `limit_until`, `limit_hits`, `limit_detail`, `updated_at`. Stops only the affected program queue on that runner until signed in again or `limit_until` passes. A program that calls itself signed in but ends jobs signed out again waits until `signed_out_until`, or until somebody retries a job. |
| `projects.agents_merge` | Pull request merge policy (`person` default, `auto`, `top_agent`). Effective only when `agents_rights = 'full'`. |
| `projects.agents_merge_reviewed` | Boolean (`false` for existing projects from migration, `true` for new projects). Opts new projects into automatic team merge defaults (`agents_merge = 'auto'`, `agents_rights = 'full'`, default `merged_status_id` on repos) and requires a configured reviewer before automated or top-agent merging. |
| `git_accounts.missing_events` | JSON list of GitHub App webhook events not yet subscribed by the installation. |
| `agent_job_inputs.available_at`, `group_key` | Delay timestamp (Unix ms) and coalescing key for batched inputs (`pr_comment`, `issue_changed`, `issue_backlog`, `issue_blocked`). |
| `agent_job_inputs.sent_at` | Nullable timestamp (Unix ms, added in `0103_undelivered_agent_messages.sql`) set when an input is first returned to a runner in a poll or handoff response. Partial index `agent_job_inputs_sent_unread (job_id) WHERE delivered_at IS NULL AND sent_at IS NOT NULL AND kind = 'agent_message'` backs the grace-period sweep in `SweepUndeliveredAgentMessages`. |
| `undelivered_agent_message_notices` | Added in `0103_undelivered_agent_messages.sql` (add-only). Persists owed `agent_message` non-delivery notices created inside the handover transaction (`input_id` PK and FK `agent_job_inputs.id` ON DELETE CASCADE, `issue_id` FK `issues.id` ON DELETE CASCADE, nullable `old_agent_id`/`new_agent_id` FKs `users.id` ON DELETE SET NULL, `sender_id` FK `users.id` ON DELETE CASCADE, `from_issue_id`, `from_issue`, `reason`, `created_at`, `delivered_at`). Partial index `(created_at, input_id) WHERE delivered_at IS NULL` backs `SweepUndeliveredAgentMessages`; old delivered rows are deleted by `CleanUp`. |
| `agent_job_inputs_unsent_unread` | Partial index on `agent_job_inputs (job_id)` for unread `agent_message` inputs that no runner was sent, added in `0104_unread_agent_messages`; with `agent_job_inputs_sent_unread` the sweep of resolved issues starts from the unread inputs. The same migration marks as handled the unread `agent_message` inputs on jobs of resolved issues that ended more than a day before it. |
| `agent_jobs.comment_settled_at` | Nullable timestamp (Unix ms, added in `0106_unread_comments`) set on a job made for a comment that never started, once a finished issue has looked at it for the note about unread comments. Partial indexes `agent_jobs_unread_comments (id)` for such jobs not yet looked at and `agent_job_inputs_unread_comments (job_id)` for unread `comment` and `mentioned` inputs serve the sweep. The migration marks what lay unread on finished issues, and handed-out comment jobs that may have run before their start was recorded, so that nobody is told of history. |
| `agent_pulls` | `(repo_id, pr_number)` PK, `issue_id`, `job_id`, `branch`, `opened_by_kura`, `kura_title_hash`, `kura_body_hash`, `node_id`, `head_sha`, `head_seen_at`, `ready_tried_head`, `merge_claimed_head`, `merge_claimed_at`, `merge_refused_head`, `merge_refused_reason`, `merged_by_rule`, `closed_noticed_at`, `default_red_checks`, `default_red_head`, `default_red_base`, `created_at`. |
| `agent_pull_outside_titles` | `(repo_id, pr_number)` PK (FK `agent_pulls`, ON DELETE CASCADE). Added in `0107_handover_outside.sql`. A row says that a job on text from outside wrote the title of the pull request. A table of its own, because older releases read `agent_pulls` with `SELECT *`. |
| `agent_pull_merges` | `(repo_id, pr_number)` PK and FK (`agent_pulls(repo_id, pr_number)` ON DELETE CASCADE), `merge_method`, `merge_commit_sha`, `merged_head_sha` (default `''`). Stores the merge method, resulting commit SHA, and merged pull request head from Kura-performed merges in a table of its own (`0101_agent_pull_squash_commit.sql`), because the previous release reads `agent_pulls` with `SELECT *`. |
| `agent_pr_events.kind` | `ci`, `conflict`, `review`, `limit`, `pr_comment`, `no_checks`. |
| `agent_merge_wakes` | `(repo_id, pr_number, head_sha)` PK, `issue_id` (FK `issues.id` ON DELETE CASCADE), `job_id` (FK `agent_jobs.id` ON DELETE SET NULL), `attempts` (default `1`), `refused_reason`, `refused_at`, `created_at`, `updated_at`, plus hold/retry columns added in `0091_agent_merge_holds.sql` (`hold_kind`, `hold_reason`, `wait_release_id` FK `releases.id` ON DELETE SET NULL, `wait_release_name`, `held_by` FK `users.id` ON DELETE SET NULL, `held_at`, `follow_action_id` FK `runner_git_actions.id` ON DELETE SET NULL, `auto_tries` default `0`, `wake_due_at`, `wake_kind`, `wake_note`, `stopped_by_person` default `false`, `named_at`), with indexes `(issue_id)`, partial `(wait_release_id)`, and partial `(wake_due_at)`. Tracks top-agent `merge` jobs queued per pull request head, explicit release/reason/follow holds, bounded automatic retries (30m then 2h, max 2), and per-head idle notice marks (`0067_agent_merge_wakes.sql`, `0091_agent_merge_holds.sql`, add-only). |
| `agent_review_wakes` | `issue_id` PK (FK `issues.id` ON DELETE CASCADE), `project_id` (FK `projects.id` ON DELETE CASCADE), `reviewer_id` (FK `users.id` ON DELETE CASCADE), `rule_run_id` (FK `automation_runs.id` ON DELETE SET NULL), `created_at`, `updated_at`, with index `(project_id)`. Records an owed automated review when the reviewer already has another open non-`review` job on the issue, including issues without a pull request, so one `review` job starts for the current head after that job (and any follow-up job) ends (`0092_agent_review_wakes.sql`, add-only). |
| `agent_jobs.own_home`, `agent_sessions.own_home` | Added in `0108_agent_session_own_home.sql` (add-only, `BOOLEAN NOT NULL DEFAULT FALSE`). Whether the job was handed out with a home of its own, and whether the session was saved there; only a job that gets an own home again resumes such a session. |
| `agent_outside_branches` | Added in `0108_agent_session_own_home.sql`: `(repo_id, branch, created_at)`, primary key `(repo_id, branch)`. The branches that a job on text from outside was handed to write, filled from existing jobs by the migration. Every later job on such a branch is a job on text from outside. |
| `agent_sessions.outside` | Added in `0093_agent_session_outside.sql` (add-only, `BOOLEAN NOT NULL DEFAULT TRUE`). Marks sessions that may have seen outside text so a separate later normal job starts a fresh session with full project values instead of resuming them; pre-update rows default to `TRUE`, and outside jobs may still resume them with narrowed values. |
| `runners.build_places`, `runners.build_ready`, `runners.browser_ready`, `runners.restart_due`, `runners.restart_version` | Max parallel builds on the runner (`1..8`, default `1`), whether a separate build worker container is connected, whether its builder image ships `chromium-headless-shell` with `KURA_BROWSERS > 0`, and whether an updated `kura` binary is installed waiting for a restart (with its version). |
| `agent_builds` | `id`, `job_id`, `issue_id`, `project_id`, `runner_id`, `command`, `state` (`waiting`, `running`, `done`, `failed`, `time`, `stopped`), `sort_order`, `queued_at`, `started_at`, `ended_at`, `exit_code`. Never stores build output. Ended builds follow `job_steps_days` retention; open builds become `stopped` when their job ends. |
| `project_env` | `(project_id, name)` PK, `value`, `updated_by`, `updated_at`. Non-secret dummy variables sent only to build workers (max 100 entries, 4 KB each, 64 KB total). |
| `project_leak_allows` | `id`, `project_id`, `pattern`, `created_by`, `created_at`. Unique `(project_id, pattern)`. Repository-relative paths or globs exempt from the runner secret guard (max 100 per project). |
| `issues.repo_none` | Boolean (default false). Explicitly disables repository cloning and commit instructions for non-code issues. |
| `agent_setups.brain_after_web` | Boolean (default false). When true, brain changes from jobs with `agents_internet` set to `docs` or `read` wait for owner approval. |
| `runner_worktree_actions` | `id`, `runner_id`, `issue_key`, `branch`, `commits`, `action` (`discard`, `push`), `state` (`queued`, `sent`, `done`, `failed`), `detail`, `head_sha` (default `''`, added in `0061_runner_push_heads.sql`; exact commit head reported by a finished `push` action), `requested_by` (empty when Kura removes the leftovers of merged work by itself), `created_at`, `updated_at`. Fails after an hour without an answer of the runner. |
| `runner_git_actions` | `id`, `runner_id`, `repo_id`, `project_id`, `issue_id`, `agent_id`, `pr_number`, `kind` (`follow`, `retarget`), `branch`, `target_branch`, `expected_head`, `target_sha`, `old_base_sha`, `reason`, `author_name`, `author_email`, `state` (`queued`, `sent`, `done`, `failed`, `canceled`), `detail`, `not_before`, `created_at`, `updated_at`. One queued row per `(repo_id, pr_number, kind)` so rapid moves coalesce. |
| `runner_git_action_holds` | `action_id` PK (FK `runner_git_actions.id` ON DELETE CASCADE), `held_at`. When a git action was held by or released from a job of the finishing process; its hour begins anew then. A table of its own (`0044_runner_draining.sql`), because Kura 2.3.0 reads `runner_git_actions` with `SELECT *`. |
| `runner_git_action_relays`, `runner_worktree_action_relays` | `action_id` PK (FK to the action, ON DELETE CASCADE). Added in `0109_runner_push_relay.sql` (add-only). Set when this server first sends an action to a runner: its push goes through the server, and no token that writes is given for it. |
| `agent_jobs.runner_wait_at` | Added in `0109_runner_push_relay.sql` (add-only, nullable). When a job first waited for its runner to be updated to 2.7.1, also when `detail` named something else in between; emptied when the job is handed out or gets another runner. The wait counts as a standstill 25 hours later. |
| `agent_jobs.relay_attempt` | Added in `0109_runner_push_relay.sql` (add-only, default `0`). The attempt that this server handed out; while it equals `attempt`, no token that writes is given for the job. |
| `work_paths` | `id`, `project_id`, `repo_id`, `source_kind` (`job`, `pull`), `source_id`, `path`, `updated_at`. Unique `(project_id, source_kind, source_id, path)`. Removed when a PR closes/merges or a job ends without an open PR. |
| `work_path_notices` | `(later_job_id, other_job_id, paths_hash)` PK, `project_id`, `created_at`. Sends each overlapping job pair and path set once. |
| `runners.disk_limit_gb`, `worktree_days`, `build_disk_limit_gb`, `build_copy_hours`, `min_free_gb` | Nullable per-runner disk overrides with range checks (`1..1000`, `1..365`, `1..1000`, `1..8760`, `1..500`); null uses the runner file or default. |
| `runners.clean_request_id`, `clean_requested_at`, `clean_sent_seq` | Last manual disk cleanup request ID, request timestamp, and the poll sequence that received it. |
| `runners.programs_checked_at`, `check_request_id`, `check_requested_at`, `check_sent_seq` | When the runner last ran a full program check (Unix ms, null when unreported by older runners), plus the last manual "Check again" request ID, request timestamp, and poll sequence that received it. |
| `runners.instance_can_finish`, `drain_instance`, `drain_version`, `drain_poll_seq`, `drain_last_seen_at`, `agent_jobs.instance`, `runner_worktree_actions.drain_held_at` | Added in `0044_runner_draining.sql` (add-only for Kura 2.3.0 compatibility). Tracks whether the active runner process supports finishing on replacement, the single finishing process (its instance ID, version, independent poll sequence, and last heartbeat), which runner instance owns each job until that process polls without it (`agent_jobs_runner_instance`), and when an action was held by or released from a finishing job for its fresh 1-hour expiry window. |
| `runners.disk_runner_bytes`, `disk_build_bytes`, `disk_free_bytes`, `disk_total_bytes` | Optional split disk usage and volume free/total bytes reported by newer runners (null when unreported). |
| `team_nodes.purpose`, `team_nodes.duty`, `team_nodes.team_of` | One-line team purpose (up to 200 chars), work mode (`auto` default, `divides`, `works`), and `team_of` (owner user ID, NOT NULL, `ON DELETE CASCADE`). `team_nodes_one_root` is unique on `(project_id, team_of) WHERE parent_id IS NULL`. |
| `projects.agents_at_once`, `agents_answer`, `agents_side`, `agents_plans` | Max concurrent issues per person's team (`1..50`, default `5`), question answer policy (`people` DB default for existing, `above` for new), sideways agent messages (default false), and plan approval policy (`people` default, `above`). |
| `questions.for_person`, `questions.passed_on_by`, `questions.to_user` | Marks a question or plan for people only, records the agent that passed it on, and optionally names the person who has to answer (`REFERENCES users (id) ON DELETE SET NULL`). |
| `comments.agent_message`, `to_agent_id`, `message_waits` | Marks inter-agent messages, recipient agent ID, and whether the sender waits for a reply. |
| `agent_job_inputs.outside`, `agent_job_inputs.meta` | Marks inputs whose sender job saw outside text, plus JSON metadata (`from_issue`, `waits`). |
| `agent_job_inputs.outside_job` | The input comes from a confined job, so the job that starts with it is confined too. |
| `issues.plan_person` | Boolean (default false). Set by people only; requires a person to approve plans for the issue. |
| `agent_setups.works_for_agents`, `agent_jobs.started_by` | JSON array of same-owner agent IDs allowed to direct the agent (default `[]`), and actor ID that started the job. |
| `agent_setups.own_programs` | Boolean (default `TRUE` for new setups; migration 0032 sets existing rows to `FALSE`). When `TRUE`, connected programs (`agent_type = 'program'`) of the same owner may give work to, message, and stop this agent under the same checks as `works_for_agents`. |
| `agent_setups.fallback_program`, `fallback_model`, `fallback_effort`, `fallback_signed_out` | Optional second choice on the same owner's runner (`''` and `false` by default). Same program with a different model is allowed; `fallback_signed_out` applies only to a different program. |
| `agent_setups.repair_model`, `repair_effort` | Added in `0102_agent_repair_choice.sql` (add-only, `''` by default). Optional cheaper model and effort used on the first try of `conflict` and `ci` jobs; empty reuses the normal model or effort. |
| `agent_jobs.model`, `effort`, `fallback_reason`, `fallback_from`, `fallback_context`, `choice_reason`, `repair_cause`, `repair_head_sha` | Actual requested model and effort of the job, fallback cause (`''`, `'limit'`, `'signed_out'`), previous choice label, scrubbed trailing messages of the last session that ended at a limit (max 4 KB, never returned in JSON), repair choice reason (`''`, `'repair'`, `'repair_after_fail'`), preserved repair cause (`''`, `'conflict'`, `'ci'`), and starting PR head SHA (`''` when none) across requeues (last three added in `0102_agent_repair_choice.sql`; `repair_cause` and `repair_head_sha` are never returned in JSON). |
| `agent_proposals.fallback_program`, `fallback_model`, `fallback_effort`, `fallback_signed_out`, `repair_model`, `repair_effort` | Fallback and repair choice fields carried from a proposal into the created `agent_setups` row when accepted (`repair_model` and `repair_effort` added in `0102_agent_repair_choice.sql`, `''` by default). |
| `runner_model_limits` | `(runner_id, program, model)` PK, `limit_until`, `limit_hits`, `limit_detail`, `updated_at`. Tracks model-specific usage limits when an agent uses a same-program fallback model. |
| `agent_limit_notices` | `(owner_id, kind, scope_id)` PK, `kind` (`day_limit`, `month_limit`, `limit`), `notified_for`, `notified_at`. One row for each time a limit was reached and its owner was told, removed when the limit is lifted |
| `events.job_id`, `comments.job_id`, `page_revisions.job_id` | Nullable deferred FK to `agent_jobs (id)` (`ON DELETE SET NULL`) with partial index `WHERE job_id IS NOT NULL`, recording the active job for activity, comments, and wiki revisions (old rows stay null). |
| `agent_jobs.commits_count`, `files_changed`, `lines_added`, `lines_removed`, `unpushed_commits`, `unpushed_files`, `unpushed_files_more` | Nullable non-negative git counts reported by the runner via `/paths` and `/end` for the job summary (`unpushed_commits` is of the last attempt and clears when the work is pushed or discarded), plus `unpushed_files` (JSON array, default `'[]'`) and `unpushed_files_more` (default `0`, added in `0059_job_unpushed_files.sql`) kept until delivered on merge or cleared when pushed/discarded. |
| `agent_jobs.work_ms` | Time the attempts of a job ran, without the waiting between them. |
| `agent_jobs.branch_deleted_at`, `branch_delete_tries`, `branch_delete_next_at` | Added in `0050_branch_cleanup.sql` (add-only for Kura 2.4.0 compatibility). Tracks when a Kura-created GitHub branch was deleted (or confirmed absent), failed deletion attempts (up to 5 before stopping with a log line), and the next retry time. |
| `agent_jobs.pushed_head_sha` | Added in `0061_runner_push_heads.sql` (add-only, default `''`). Commit head that an author job (`talk_id IS NULL` and `reason <> 'review'`) actually pushed, populated solely from `pushed_head_sha` in `POST /runner/jobs/{id}/end` (never from `head_sha`, which fetched heads and review/PR-comment jobs also set). |
| `agent_jobs.ignores_blockers`, `first_started_at` | Added in `0064_lead_blocker_wait.{sqlite,postgres}.sql` (add-only). `ignores_blockers` (`BOOLEAN NOT NULL DEFAULT FALSE`) remembers blocker exemption for `review`, `merge`, `review_changes`, `ci`, `conflict`, and `pr_comment` jobs across interruptions, limits, moves, and retries while `reason` becomes `resume`, `limit`, or `retry` as usual (only `review`, `merge`, and issue-scoped `agent_message`, `message`, `mentioned`, and `answered` jobs keep their reason — except `agent_message` retries when the job received an owing input or became blocked while assigned, which become `retry` so owed work waits on the blocker while any unread `agent_message` input still starts at once — with the latter four leaving `ignores_blockers` `false` so they keep ready stack bases and their blocked-issue prompt warning); cleared when detached from a merged pull request onto a new branch. `first_started_at` (nullable `BIGINT`) records the first start confirmation so requeues preserve the baseline for detecting blockers added during the job. |
| `agent_job_usage` | `(job_id, attempt, model, helper)` PK, `input`, `cache_write`, `cache_read`, `output`, `updated_at`. Cumulative token counts recorded by the server per runner job attempt, model, and helper flag; sole source for usage reports and run usage. |
| `0029_drop_run_usage.sql` | Deletes legacy `run_usage` rows, index `run_usage_session`, and table `run_usage`. |
| `0030_agent_types.sql` | Adds `users.agent_type`: `runner` for agents with a setup or a place in a team, `program` for all others. |
| `talk_waiters` | `id`, `talk_id`, `project_id`, `issue_id`, `asker_agent_id`, `asked_agent_id`, `target_job_id`, `question_input_id`, `comment_id`, `state` (`waiting`, `answered`, `no_answer`), `reason` (`''`, `paused`, `no_runner`, `runner_away`, `job_ended`, `timeout`), `created_at`, `closed_at`, `deadline_at`, `notice_sent_at`. Tracks questions asked from a project talk via `message_agent` so replies return to that talk (at most one `waiting` row per `(talk_id, issue_id, asked_agent_id)`). |
| `talk_questions` | `question_id` PK (FK `questions.id`), `talk_id` (FK `project_talks.id`), `project_id`, `issue_id` (nullable), `created_at`. Links questions and plans waiting for a person to a project chat without copying their text or answer. `project_talks.unread` (boolean, default false) marks chats with an unread linked question or plan. |
| `question_receivers` | Added in `0065_question_receivers.sql` (add-only, alongside `questions.wait_for` defaulting to `'one'`). Stores rows only for questions with two or more distinct receivers (`questions.to_user` keeps the first; single-receiver questions stay in `questions.to_user` alone): `question_id` (FK `questions.id` ON DELETE CASCADE), `user_id` (nullable FK `users.id` ON DELETE SET NULL so answers survive account deletion), `position` (`UNIQUE (question_id, position)`), `seen_at`, `seen_by` (nullable FK `users.id` ON DELETE SET NULL), `answer`, `answered_by` (nullable FK `users.id` ON DELETE SET NULL), `answered_at`, `comment_id` (nullable FK `comments.id` ON DELETE SET NULL). Partial unique index `question_receivers_question_user (question_id, user_id) WHERE user_id IS NOT NULL` and index `question_receivers_user (user_id, question_id) WHERE user_id IS NOT NULL`. |
| `question_texts` | `id`, `question_id` (FK `questions.id` ON DELETE CASCADE), `author_id` (FK `users.id` ON DELETE SET NULL), `imported_name`, `body`, `for_asker` (boolean, default false, added in `0065_question_receivers.sql` to mark multi-receiver ask-backs aimed at the asking agent rather than the receivers), `created_at`. Follow-up texts for asking back and replying on a question. |
| `mailbox_items` | `(user_id, item)` PK, `session`, `held_until`, `woken_at`, `tries`, `last_tried_at`, `tried_sessions`, `opened_at`. Tracks per-owner wake claims, retries (up to 3 tried sessions, 10 minutes apart), and explicit opens (`item` includes follow-up text count so asking back is a new wake item), plus per-connection `wake_lost:<key_id>` markers for the one-time lost wake hook notice. |
| `wake_keys` | `id`, `connection_id` (unique FK `api_keys.id` ON DELETE CASCADE), `prefix`, `key_hash` (unique SHA-256 of `kura_wk_...`), `last_used_at`, `created_at`. Narrow hook key accepted only by `POST /api/v1/wake/poll` and `POST /api/v1/wake/wrote`; ends when its parent connection ends. |
| `wake_sessions` | `(connection_id, session_id)` PK (FK `api_keys.id` ON DELETE CASCADE), `repo` (normalized host/path or hostless path, credentials stripped), `last_active_at`, `last_polled_at` (set on every poll so open sessions survive poll gaps, restarts, and side-by-side servers for 60 seconds), `last_woken_at` (set on wake, cleared when a later call arrives on the connection), `working_since` (set on wake, cleared by the next poll; counts for 2 hours). Persists hook session state for picking one session to wake, waiting for one that works, and pausing a woken one until the connection reaches Kura again. |
| `wake_conversation_sessions` | `owner_id` (FK `users.id` ON DELETE CASCADE), `question_id` (nullable FK `questions.id` ON DELETE CASCADE), `issue_id` (nullable FK `issues.id` ON DELETE CASCADE), `connection_id` (FK `api_keys.id` ON DELETE CASCADE), `session_id`, `updated_at`; exactly one of `question_id` or `issue_id` is set, with partial unique indexes `(owner_id, question_id)` and `(owner_id, issue_id)` plus index `(connection_id)`. Tracks which connection and hook session wrote last on each side of a conversation (`0052_wake_routing.sql`). |
| `wake_issue_holders` | `issue_id` PK (FK `issues.id` ON DELETE CASCADE), `owner_id` (FK `users.id` ON DELETE CASCADE), `connection_id` (FK `api_keys.id` ON DELETE CASCADE), `session_id`, `updated_at`, with index `(connection_id)`. Tracks which hook session last claimed an issue; counts only while `issues.claimed_key_id = connection_id` on an open issue (`0063_wake_issue_holders.sql`, add-only). |
| `agent_conversations` | `(issue_id, agent_a, agent_b)` PK (FK `issues.id` ON DELETE CASCADE), `project_id` (FK `projects.id` ON DELETE CASCADE), `last_comment_id`, `last_from_id`, `last_to_id`, `last_at`, `waits_since`. Summary row per issue and ordered agent pair for cursor-paginated Conversations queries (`0042_conversations.sql` also adds partial indexes on `questions` for open/closed paging, `issues.reporter_id`, `users.owner_id`, and `comments` agent messages). |
| `project_lead_watch`, `lead_waiting_wakes`, `lead_waiting_named`, `lead_stuck_events` | Added in `0053_lead_watch.sql` (add-only for Kura 2.4.1 compatibility; `projects` stays untouched). `project_lead_watch` stores `(project_id PK, enabled, updated_at)` where a missing row means enabled (`TRUE`). `lead_waiting_wakes` has PK `(project_id, leader_agent_id)`, `last_woken_at`, and `job_id` to rate-limit waiting-work wakes to once per 30 minutes. `lead_waiting_named` records `(project_id, leader_agent_id, issue_id)` with `named_at` so each waiting issue is named to the same leader at most once per 24 hours. `lead_stuck_events` tracks `review_limit`, `ci_limit`, `job_failed`, (`0064_lead_blocker_wait.{sqlite,postgres}.sql`) `blocker_wait`, and (`0076_lead_stuck_causes.{sqlite,postgres}.sql`) `merge_refused`, `outside_commit`, and `review_unavailable` occurrences with `UNIQUE (issue_id, cause, cause_key)`, `woken_at`, `job_id`, `passed_on_at`, `escalated_at`, and `resolved_at` (at most 3 non-`blocker_wait` stuck events per issue per 24 hours; `blocker_wait` never holds items from Needs you or escalates to a person, and `merge_refused`, `outside_commit`, and `review_unavailable` never hold items from Needs you or block raising `agents_review_rounds` while still escalating to managers), plus partial indexes `lead_stuck_open`, `lead_stuck_unresolved`, `lead_stuck_issue`, `lead_stuck_issue_at`, `agent_jobs_queued_project`, and `issues_found_open`. |
| `lead_no_next_events` | Added in `0094_lead_no_next_events.sql` and extended in `0095_lead_no_next_notify.sql` (both add-only). Records open agent issues that had no next event for 30 minutes (`id` PK, `project_id`, `issue_id`, `outside`, `missing`, `since_at`, `found_at`, `resolved_at`, status/assignee/last job/PR/verdict snapshot columns, structural `merge_wake_json` / `review_wake_json` without titles, comments, or free-text reasons, plus `step_agent_id`, `step_kind`, `seen_rounds`, `leader_agent_id`, `woken_at`, `job_id`, and `escalated_at`). Partial unique index `(issue_id) WHERE resolved_at IS NULL` keeps at most one open find per issue; indexes cover `(project_id, resolved_at, id)`, `(resolved_at) WHERE resolved_at IS NOT NULL`, `(resolved_at, escalated_at, woken_at, found_at, id) WHERE resolved_at IS NULL`, `(project_id, issue_id) WHERE escalated_at IS NOT NULL AND resolved_at IS NULL`, and `(issue_id, woken_at) WHERE woken_at IS NOT NULL`. Old resolved rows are deleted by `CleanUp`. |
| `lead_team_idle_agents`, `lead_team_idle_state` | Added in `0098_lead_team_idle.sql` (add-only). `lead_team_idle_agents` tracks `((project_id, team_of, agent_id) PK, idle_since)` for continuous idle time of ready working team agents. `lead_team_idle_state` tracks `((project_id, team_of) PK, leader_agent_id, episode_at, woken_at, last_woken_at, last_blocker_id, last_blocker_key, top_blocker_id, top_blocker_key, job_id, input_id, escalated_at, summary, hold_reason, hold_until, hold_by, hold_at, updated_at)` with partial index `lead_team_idle_state_escalated` on `(escalated_at) WHERE escalated_at IS NOT NULL` for 4-hour wake cooldowns, different-blocker re-wakes, 2-hour Needs you escalations, and `team_idle_hold` silences. |
| `project_release_settings`, `release_ready_state`, `release_ready_wakes`, `release_tags`, `release_tag_failures` | Added in `0058_agent_releases.sql` (add-only for Kura 2.4.2 compatibility; `projects` stays untouched). `project_release_settings` stores `(project_id PK, who ('person'|'top_agent', default 'person'), wait_minutes (0..1440, default 30), updated_at)`. `release_ready_state` tracks `(release_id PK, project_id, dirty, is_ready, ready_seq, woken_seq, updated_at)` so sweeps only inspect dirty or pending planned releases. `release_ready_wakes` records `(id PK, release_id, project_id, job_id, woken_at)` for the daily cap of 3 wakes per release. `release_tags` stores `(release_id PK, project_id, repo_id, tag_name, commit_sha, default_branch, state ('announced'|'tagging'|'done'|'stopped'|'cancelled'|'workflow_blocked'|'refused'), requested_by, requested_at, tag_at, claim_id, claimed_at, ended_by, ended_at, end_reason, end_note, tag_object_sha, tagged_at, lead_notice, lead_notice_at, ref_attempted, runs_checked_at, runs_settled, updated_at)` with partial indexes `release_tags_active`, `release_tags_repo`, `release_tags_notice`, and `release_tags_watch`. `release_tag_failures` stores `((release_id, run_id) PK, workflow_id, project_id, repo_id, tag_name, commit_sha, run_url, failed_jobs, woken_at, job_id, needs_you, created_at)` with partial index `release_tag_failures_needs`. |
| `release_tag_waits` | Added in `0060_release_tag_waits.sql` (add-only for Kura 2.4.5 compatibility; `release_tags` stays untouched). Stores `(release_id PK, project_id, repo_id, tag_name, commit_sha, default_branch, requested_by, requested_at, updated_at)` with index `release_tag_waits_project` for tag requests waiting on pending CI before announcing (or cancelling with `lead_notice` in `release_tags`). |
| `release_stalls` | Added in `0096_release_stalls.sql` (add-only). Records planned releases with `agents.release = 'top_agent'` that stand still without a tag (`id` PK, `project_id`, `release_id`, `kind` (`'blocked_open'`\|`'ready_unrequested'`), structural `open_issues_json` with issue keys and blocker keys and project IDs only, `since_at`, `found_at`, `leader_agent_id`, `woken_at`, `job_id`, `ready_wake_id`, `escalated_at`, `resolved_at`). Partial unique index `(release_id) WHERE resolved_at IS NULL` keeps at most one open row per release; indexes cover `(project_id, resolved_at, id)`, `(project_id, release_id) WHERE escalated_at IS NOT NULL AND resolved_at IS NULL`, `(release_id, woken_at) WHERE woken_at IS NOT NULL`, and `(resolved_at) WHERE resolved_at IS NOT NULL`. Old resolved rows are deleted by `CleanUp`. |
| `project_public_release_notes` | Added in `0099_public_release_notes.sql` (add-only; `projects` stays untouched). Stores `(project_id PK, enabled (default false), updated_at)`. Missing row means switched off; not copied by `copy_from` and not carried by project export or import. |
| `space_public_wiki` | Added in `0100_public_wiki.sql` (add-only; `spaces` stays untouched). Stores `(space_id PK, enabled (default false), updated_at)`. Missing row means switched off; not copied by `copy_from` and not carried by wiki or project export or import. |
| `page_public` | Added in `0105_page_public.sql` (add-only; `pages` stays untouched). Stores `(page_id PK references pages ON DELETE CASCADE, with_children, updated_at)`. A row means that visitors can read the page, with `with_children` also the published pages below it. The row is deleted when the page goes to the trash or moves to another wiki; not copied by `copy_from` or duplicating a page and not carried by wiki or project export or import. Kept by server backup and restore. |
| `short_links` | Added in `0062_short_links.sql` (add-only). Stores `code` (PK, 7 base62 characters), `path` (UNIQUE canonical relative Kura path), `created_by` (nullable FK `users.id` ON DELETE SET NULL so links stay if the creator is deleted), and `created_at`. Kept by server backup and restore; not included in project export and import. |
| `reports` | Added in `0066_reports.sql` (add-only), extended in `0068_report_decisions.sql` (add-only). Stores `id` (PK), `sender_id` (nullable FK `users.id` ON DELETE SET NULL), `owner_id` (nullable FK `users.id` ON DELETE SET NULL), `workspace_id` (nullable FK `workspaces.id` ON DELETE SET NULL), `issue_id` (nullable FK `issues.id` ON DELETE SET NULL), `number` (unique per `owner_id` when not null), `kind` (`missing`, `broken`), `title`, `decline_kind` (nullable `declined`/`exists`), `decline_reason` (nullable), `declined_at` (nullable), `declined_by` (nullable FK `users.id` ON DELETE SET NULL), `created_at`, and `updated_at`, with partial indexes `reports_owner_number`, `reports_owner_created`, and `reports_issue`. State, release version, and open question are derived from the issue, its releases, and `questions` rather than stored. Instance settings `reports_project_id`, `reports_set_by`, and per-project `reports_declined_page_<project_id>` live in `settings`. |
| `report_notices` | Added in `0068_report_decisions.sql` (add-only). `(report_id, kind, ref_key)` PK with `id` and `created_at`, FK `report_id -> reports.id` ON DELETE CASCADE. Guarantees once-each delivery of `report.taken_up`, `report.question`, `report.declined`, `report.reopened`, and `report.released` notices written to `system_notices` (no email, no project/issue metadata). |
| `default_branch_red_alerts` | Added in `0074_default_branch_red.sql` (add-only). `(project_id, repo_id, commit_sha)` PK with `branch`, `state` (`pending`/`woken`/`resolved`), `failed_checks` (JSON array), `leader_agent_id`, `job_id`, `input_id`, `woken_at`, `resolved_at`, `created_at`, and `updated_at`, plus partial index `default_branch_red_open`. Tracks red default-branch CI alerts sent to a project's top team agent so each commit wakes at most once per project, waits while the lead is not ready, and withdraws still-undelivered notes when the branch turns green again. |

## Imports

Added in `0097_imports.sql` (add-only). Used by the import from Jira; other external sources can share it.

| Table | Purpose |
|---|---|
| `import_connections` | `id`, `workspace_id`, `kind` (non-empty source kind), `address`, `account`, `token` (encrypted with `Service.seal("import:"+id, token)`, cleared immediately when all imports finish with at least one real import finished on the current `token_version` or on connection deletion, and after 7 days at rest), `token_expires_at`, `token_version`, `created_by`, `created_at`, `updated_at`. Indexes cover `(workspace_id, id)` and expiring tokens. |
| `imports` | `id`, `workspace_id`, `connection_id` (nullable FK `ON DELETE SET NULL`), `project_id` (nullable FK `ON DELETE SET NULL`), `source`, `source_site` (normalized connection address), `source_key`, `source_name`, `target_key`, `mode` (`dry_run`/`import`), `state` (`running`/`waiting`/`stopped`/`failed`/`done`), `mapping`, `place`, `counts`, `note_counts` (total counts per reason, including beyond the 1,000 stored `import_notes` rows), `wait_until`, `locked_until`, `turn_id`, `progress_at`, `stop_reason`, `outside` (default `true`), `started_by`, `started_key_id` (no FK so deleting the API key stops the import), `started_via` (`web`/`api`/`mcp`), `token_version` (connection token version used by the finishing turn), `finished_at`, `last_turn_at`, `created_at`, `updated_at`. Partial index `imports_due` supports fair one-at-a-time round-robin turns. |
| `import_records` | `id`, `project_id` (FK `ON DELETE CASCADE`), `source`, `site` (normalized connection address matching `imports.source_site`), `kind`, `external_id`, `local_id` (nullable while waiting or skipped), `state` (`done`/`waiting`/`skipped`), `data`, `created_at`, `updated_at`. `UNIQUE (project_id, source, site, kind, external_id)` prevents duplicates across resume and repeat runs without mixing sites of the same kind; partial index `import_records_waiting` finds waiting cross-project links by `(source, site, kind, external_id)`. |
| `import_notes` | `id`, `import_id` (FK `ON DELETE CASCADE`), `reason`, `external_id`, `detail`, `data`, `created_at`, indexed by `(import_id, reason, id)`. Stores up to 1,000 rows per reason while `imports.note_counts` keeps the total count of all notes. |
