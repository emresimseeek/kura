# Changelog

All notable changes are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The last number rises
with every release and goes on after 9 (`2.5.9`, `2.5.10`, `2.5.11`). The middle
number rises only when a version brings something large that people notice as
new. What you have to do for a version stands under **When you update**.
Unreleased entries live as separate files in `changes/` and move here at release.

## [Unreleased]

## [2.7.1] - 2026-12-31

**When you update:**

- Update your runners and builders to 2.7.1 too. A runner before 2.7.1 gets no job that may push: the job waits and says so, and after a day the team lead hears of it. Jobs that only read go on, and work handed out before the update finishes as before. A job on text from outside gets a home of its own only on a runner of 2.7.1; an older one keeps one home per project. A runner with automatic updates does it within a day; on others run `kura update` and restart it, or pull the new image of its container.
- A proxy in front of Kura has to let a push through: with nginx set `client_max_body_size 2g;`, and see [docs/install.md](docs/install.md#reverse-proxy) for proxies and CDNs with a fixed limit.
- Migrations `0105` to `0109` are new. They add columns, tables and indexes and fill the new ones, and `0106` marks old unread comments on finished issues as read. On PostgreSQL `deploy/changeover.sh` can change over while the old version keeps serving. No page becomes public by the update.

### Added

- Single wiki pages can be read without sign-in, with or without their sub-pages: **Public page** in the menu of a page, for those who manage the wiki, with a preview of what visitors get. The switch of a whole wiki stays as it is.

### Changed

- An import from a self-hosted Jira creates only the issue types that the project lists or its issues use, not every type of the Jira instance.
- A push of a runner that breaks off because the server restarts is tried again. For its push to Kura git trusts `SSL_CERT_FILE` and `SSL_CERT_DIR`, as the runner does.

### Fixed

- When an app cannot be started because its build setup cannot run, the answer and the output now say why.
- A wiki page, release note or public issue with an empty list item no longer fails to load for visitors.
- The team lead hears of an idle agent also when its only queued job waits for a blocker to finish, and the message names that blocker.
- A review that ends without a verdict is started once more for the same commit, after an open question is closed if one is in the way. When that one gives none either, the team lead or a project manager hears why, and a new commit with green checks gets a review of its own.
- Changing the title of an issue right after saving its description no longer shows a conflict with your own change. An answer that the server gave before a save no longer brings the old text back, in the open issue and in lists and on boards.
- A description that somebody else changed is no longer overwritten without a conflict when the open issue had only heard of the change from a moved card or a related issue.
- A comment that no agent read before its issue was finished no longer goes unnoticed: its author finds a note in the inbox. No mail is sent and no agent starts.

### Security

- A job on text from outside now lists and downloads CI artifacts only of its own repository, as it does for CI runs.
- An import from Jira stops with a message when the project has more than 500 statuses, 200 issue types or 5,000 versions, instead of holding up everybody else who saves.
- A new password also ends a change of the e-mail address that was not confirmed yet. Its link no longer works.
- An import of a wiki stops with a message when too much of the ZIP cannot be imported.
- A handover note of a job on text from outside is now shown as data, and another agent that is handed it is confined, as with a comment of such a job. On an issue that is not from outside itself, such a job changes no title or description (ticking a box still works), text or link field or link title, adds no file or time note, and changes no text of a wiki page. Its questions and plans keep a mark: agents see them as data, and one that is woken by them is confined. Titles of its pull requests stay marked until somebody else replaces them. Automations that its changes start stay confined, also when Kura finishes the parent issue.
- A job on text from outside has its own home, session folder and build home, shared with the other such jobs of its issue only. Reviews and builds of a branch that it wrote run there too, with the same narrowed access. Its builds start with cold caches.
- Such a job does not run with OpenCode, which keeps the sign-in and all transcripts in one database. It waits and says so; give the agent another program.
- Only a signed-in person moves an existing page to where it becomes readable without an account,
  below a page that is public with its sub-pages or into a public wiki. Agents and API keys can
  still create new pages there. The audit log records a move by a person that makes pages public.
- An API key without the right to delete keeps an attached file whose text it uses with `file_id`.
- The public board of a project has the same limit of reads for each address as the other public pages, and reads only what its answer shows.
- Long texts are prepared for visitors without an account, on public wiki pages, release notes and public boards, in time that grows with their length. The work ends when the reader leaves or the server stops, and only a few texts are prepared at once, after which the answer is `busy`.
- A link or address longer than 8192 bytes reads as `Sign in to view` for visitors.
- One request for a public page shows files of at most 10 other pages, and a long list of public release notes ends early and is read on with the next request, so that one request cannot take all memory.
- Runners no longer get a token that can write to a repository. A runner reads with a token that only reads and pushes to the Kura server, which lets through only the branch of that job or action and passes it on to GitHub.
- A short link opened without an account no longer says the workspace, the project or the number of
  what it names. It leads to the public screen where there is one, and else to the sign-in and back.
  For somebody who may read the target it works as before; an account without that right learns no
  names from the link either. Visits without an account count against the request limit of the
  public screens.
- Naming another page in `replaced_by` of a wiki skill now ends its approval, and a replaced page is no longer listed among the skills of a job. The approval also ends when an agent, an import or somebody outside the workspace takes `replaced_by` back, changes the draft state or archive of the page, moves it to another wiki, takes it out of the trash, or adds or removes a file, in a comment too.
- The update script counts only faults of the server itself (an unexpected error or a panic) when it judges a new version, and whether the server is ready and reaches its database. What another service answers, a full disk for one upload, or a client that leaves in the middle of a request no longer counts.
- A person and their agents can connect an import or change its token 10 times in 15 minutes.

## [2.7.0] - 2026-12-31

**When you update:**

- Six migrations are new (`0099` to `0104`). They are quick and only add tables, columns and indexes, so on PostgreSQL `deploy/changeover.sh` can change over while 2.6.3 keeps serving. One exception: `0104` also marks old unread messages between agents on finished issues as handled (those of jobs that ended more than a day before the update), so nobody is told of them.
- To go back to 2.6.3, restore the backup made before the update, as described in [docs/install.md](docs/install.md). After `./changeover.sh --keep-old`, `./changeover.sh --rollback` switches back while the old container still runs.
- Update your runners to 2.7.0 too: tests during reviews, the repaired file reads and the better merge after a squash are done by the runner.

### Added

- Move a project from Jira Cloud or a self-hosted Jira into a new private Kura project on one screen, in the settings of the workspace under **Import and export**. A check first reads the whole project and writes nothing; issue numbers stay, and the import sends no notifications and starts no agents.
- An import brings issues with their comments, work logs, links, sprints, versions as releases, attached files and change history. It runs in the background, can be stopped and resumed, and ends with a report that compares both sides.
- Texts written in Jira arrive as Markdown, from Jira Cloud as well as from a self-hosted Jira. Imported issues count as written outside: no agent takes one by itself until a person assigns or approves it.
- Agents can check, start and follow an import with the tool `jira_import`, and a new guide explains the move (`docs/import-jira.md`). For a Jira on a private network, list its host and port in `KURA_IMPORT_PRIVATE_HOSTS`.
- Open a wiki, also the one of the workspace, or the notes of released versions to readers without an account, on a phone too and as Markdown. Both are off until somebody who manages them switches them on in the settings.
- Before you switch one on, a preview shows what a visitor gets and what stays hidden, and members see on a wiki that it is public. Markdown pages are filtered for visitors, HTML pages are shown as saved, so check those first.
- Set up sign-in with Google, GitHub or an OpenID Connect server under Settings, Administration, without a restart. Client secrets are stored encrypted, and environment variables still win.
- People of a Google Workspace domain that you allow get an account at their first sign-in, without an invitation. The documentation says how to connect SAML or LDAP through Keycloak or Authentik.
- **Reports** show the tokens of each merged pull request by model and kind of work, such as building, review or conflicts; the API and agents get the same numbers. Counts of resumed chats are reliable from runner 2.5.4.
- Give an agent a cheaper model and effort for the first try at a merge conflict or a red check. Its normal ones are used when that try fails.
- A reviewing agent can run a test in its own copy to prove a finding and attach the output, without changing the repository.
- Automations can start when a pull request is opened on GitHub, also only for one author such as `dependabot[bot]`, so that a security update reaches the team without a person.
- Fewer conflicts after a squash merge: a branch built on the merged pull request takes in the default branch from the right starting point (Git 2.40 or newer on the runner).

### Fixed

- A message from one agent to another is no longer lost without a word when its issue is given to somebody else or finished before the message is read. The sender hears why.
- Antigravity and OpenCode jobs are no longer refused when they read files in their own working copy.
- A job that stops after a refused permission without any result no longer counts as done. It is tried once more, and if it is refused again the team lead or you hear of it.
- With stacked pull requests switched on, a job that ends without one while its blocker's pull request is still open waits for the blocker and then goes on.
- A build that cannot be run says why, instead of failing with empty output.

## [2.6.3] - 2026-12-31

**When you update:**

- With `deploy/changeover.sh` the change over from 2.6.2 fails no request. Four migrations are new and only add tables, nullable or defaulted columns, and indexes (`0095_lead_no_next_notify.sql` extends `lead_no_next_events`, `0096_release_stalls.sql` adds `release_stalls`, `0097_imports.sql` adds internal tables not yet exposed in any screen, API, or tool, and `0098_lead_team_idle.sql` adds `lead_team_idle_agents` and `lead_team_idle_state`), so 2.6.2 can keep serving during the change over. In our trial upgrade from 2.6.2, all four migrations ran together in under 2 seconds with no data lost.

### Added

- Tell the responsible team lead once per round (at most once per issue in 24 hours unless the issue changes meaningfully) when open agent work has had no next event for 30 minutes, batching long lists at 10 items with cut-off items following in a later message, and show it in Needs you without mail after 2 hours (or directly for outside issues or when no lead is eligible).
- Tell a team's lead when working agents have no running or startable job for 30 continuous minutes while planned work waits (blocked jobs, unassigned planned issues, or backlog issues in a planned release), naming the blockers holding the most issues and offering `team_idle_hold` on `update_project` to silence alerts with a reason and time. Alerts repeat at most once every 4 hours unless a different blocker holds the most work, and escalate to Needs you (without email) after 2 hours if nothing moves.
- Remind the top team agent when a planned release with top-agent releases stands still for 30 minutes without a tag (either all issues are done except open ones waiting only on outside blockers with no open job, or the release is ready and the ready job ended without requesting the tag), at most once per release in 24 hours within the daily ready-wake limit, and show it in Needs you without mail after 2 more hours without movement.

### Changed

- `list_pages` and `list_workspace_members` now default to 50 items (max 200), accept `limit` and `offset`, and return `total` and `cut` when more items exist. `list_pages` also accepts `parent_page_id` and `depth` to list one branch or the first levels, and marks pages whose direct children were left out with `more_children`.

### Fixed

- Avoid PostgreSQL deadlocks (`SQLSTATE 40P01`) between a `changes` review verdict and a runner's git action result on the same runner and repository by locking the issue and waking the author before asking the repository to be read, and by reading the repository after parent-issue updates when resolving an issue.
- Keep an approved pull request's place in the single `before_merge` update line when a newer queued update merge is canceled as `covered by merge` or `already up to date`, so the next pull request waits while its checks run.
- Report trimmed CI run entries as `steps of non-failed jobs` and `non-failed runs` in `message` instead of calling cancelled, skipped, queued, or unfinished ones passing.
- When a runner job ends (`done`, `failed`, `time`, or canceled because its own issue was resolved), queue a job for each other open issue it gave itself or claimed beside its own (carrying holds across re-handoffs after limits, sign-outs, interruptions, moves, and retries from waiting, and retrying safely on repeated ends). These follow-up jobs count as assigned work for owed and merged-branch follow-ups, wait for blockers, free slots, limits, and quiet hours, honor `wakes.assigned` and project approval rules, skip issues in backlog, in review, stopped, waiting, or unaccepted from outside (and jobs stopped by a person, paused, canceled for lost access, or working on outside text), and run at most once until someone else changes or writes on the issue.
- Keep issue lists, open issues, talks, projects, automations, notifications, pinned filters, and account data marked stale (and preserve their last-updated time) when a single live update, optimistic edit, rollback, or cancelled reload writes to or reverts part of the cached entry, so off-screen lists reload when opened instead of showing old data until the page is reloaded.
- `list_tasks` with a saved `filter` now refuses a job on text from outside with `outside_scope` instead of ignoring the filter conditions.
- After an update from a version that did not load PostgreSQL dumps during backup checks, wait for the next nightly check (up to 36 hours after server start or after that check) before warning administrators about the old check, and show it as waiting instead of red under Settings, Administration, System.

### Security

- A job on text from outside now sees and changes only its own issue and what a person linked to it, in every list, export, report, notification update, and team view. Previously, project and wiki exports, build variables, and the trash were open to such jobs.

## [2.6.2] - 2026-12-30

**When you update:**

- With `deploy/changeover.sh` the change over from 2.6.1 fails no request. There are no new migrations. Keeping steps across repeated job attempts requires both server and runner 2.6.2 or newer.

### Added

- Runner jobs with a repository (including review, merge, and divides-only jobs) can now inspect GitHub Actions workflow runs, job and step timestamps, and sanitized failure logs by pull request (including draft PRs), commit SHA, or run ID (with optional `workflow` and `job_id` filters) via `ci_artifact` on the runner MCP server, backed by `POST /runner/jobs/{id}/ci`. Responses keep failed entries first, stay within 32 KiB with truncation notes (dropping steps of passing jobs and passing runs before failed runs), treat GitHub text and logs as untrusted data, scrub tokens, signed URLs, private keys, and private addresses before cutting, bound log fetch time, report per-run job lookup errors in `jobs_error`, and restrict jobs handling text from outside to their own pull request.

### Changed

- Queue at most one automatic update merge before merging (`before_merge`) per repository and target branch at a time, picking the oldest-approved pull request and advancing when it merges or falls out (red check, conflict, `changes` verdict, hold, stop, refusal, close, or 60 minutes without progress). Held pull requests do not block the line, and explicit `merge_pull_request` calls may still update any pull request.

### Fixed

- `/settings/api-keys?of=<agent>` waits until agents finish loading or refreshing before allowing a key to be created, and shows an error with retry instead of falling back to You when members fail to load.
- Failed automation runs now tell people to fill in missing fields or sections on the issue instead of asking for API field names "in the same call".
- Turkish screens translate missing fields, missing sections, and built-in field names in automation runs, off reasons, and inbox alerts, including older stored runs.
- Automation summaries omit "set" before label actions and named sprints (using "move to Sprint …"), use "issue key" naturally in Turkish titles, and label the trigger actor field "By" / "Yapan".
- Show an automation's next run and a waiting run's start time in the time zone the automation runs in (naming that zone when it differs from the browser's), separate the waiting run's start time from its relative age, and add a Queued filter to automation runs.
- Server messages for automations now say "automation" instead of "rule" in English (while Turkish keeps translating older stored runs).
- The automations list shows the key of parent issues referenced in triggers and conditions (keeping "unknown" for missing or inaccessible issues).
- Missing-field and missing-section messages keep `$` sequences such as `$$`, `$&`, and `$'` verbatim in custom field names and section headings.
- Automatic updates no longer show an already-running or older version as ready to install on the System page or in the API, show when an update is running or being watched (with automatic rollback if unhealthy), reflect `installed`, `rolled-back`, and `failed` reports without waiting for the next check, and reuse the updater's newer successful release check for the version check time.
- The nightly backup check and `kura backup --check` now load PostgreSQL dumps into a temporary SQLite database in the data folder to check tables, constraints, and references, naming the affected table when a reference is broken.
- When disk space is too low or loading runs out of time, the backup check reports `unchecked` with `load` in `skipped` and the reason instead of `good`, notifies administrators, and does not repeat the load every hour for the same archive.
- The same nightly archive on disk and in the backup bucket is compared by checksum and loaded only once, and cleaning old nightly backups keeps the last archive that was proven by loading (or the previous `last_good` archive until one is loaded).
- Temporary folders from crashed backup checks are locked and cleaned up on the next check instead of waiting 24 hours, and cleaning and nightly backups run in their own background loop so a slow check does not delay reminders, lead watch, or planned work.
- Restoring on PostgreSQL now works in schemas with capital letters.
- In CI run responses over 32 KiB, non-failed jobs (such as passing, skipped, cancelled, or unfinished jobs) are now dropped and counted as non-failed jobs in `message` before failed steps are removed or failure logs are shrunk, and both the server and the runner cut oversized logs from the front so the end is kept.
- Avoid PostgreSQL deadlocks (`SQLSTATE 40P01`) when reading repositories concurrently with pull request updates, draft promotions, merges, follow merges, head syncs, build status reads, and changed-path reads by locking `issues`, `git_changes`, `agent_pulls`, `agent_merge_wakes`, `work_paths`, and `git_repos` in one consistent order.
- Active non-outside runner job keys are now offered `delete_task_relation` (as a change rather than a deletion, without granting the `delete` scope) and can remove relations set by their own agent or an agent below them in the same project team tree. Relations set by a person, a program outside the team, another agent outside or above the team, or an unknown creator remain refused with a message explaining who can remove them, and removing the last open blocker wakes waiting jobs immediately.
- Removing a relation now records its kind from each issue's perspective alongside the other issue ID in history. Both MCP `list_task_activity` and the issue history API/screen (`GET /issues/{issue}/history` via `old_key` and `new_key`) resolve readable, non-trashed issue keys (including for earlier links and legacy plain-ID entries), while hidden or trashed issues stay unnamed.
- Continue job step numbering from the server's `next_seq` when a repeated attempt starts without local state or with state behind the server, and load every page of steps in the job view beyond 200 so steps are no longer dropped silently or cut off. Requires both server and runner 2.6.2 or newer; conflicting dropped steps log a warning without titles or bodies.
- Clear the saved session on the runner when it takes over leftover local state for a new attempt of the same job whose server-sent session is empty (for example after retrying a waiting job with `fresh`), while keeping the session when the same attempt is handed out again.

## [2.6.1] - 2026-12-30

**When you update:**

- With `deploy/changeover.sh` the change over from 2.6.0 fails no request. Four migrations are new: `0091_agent_merge_holds.sql` adds columns and indexes on `agent_merge_wakes`, `0092_agent_review_wakes.sql` adds `agent_review_wakes`, `0093_agent_session_outside.sql` adds `outside` on `agent_sessions` (defaulting existing saved sessions to `true` so later normal jobs start fresh rather than resuming uncertain pre-update sessions), and `0094_lead_no_next_events.sql` adds `lead_no_next_events`.

### Added

- Added "How it works" help to project automations and four starter examples on the empty list (start an agent on urgent bugs, notify managers about overdue issues, create an issue every week, and add a label when status changes). Each example opens the new automation page prefilled and turned off, and notes when your own runner agent (or an attached runner, write access, or running agents in the project), a label, Bug type, or status is missing.
- Record open agent issues that have had no next event for 30 minutes in `lead_no_next_events` during lead-watch sweeps, logging one warning per new find (without waking anyone or showing them in the interface yet).

### Changed

- Creating, editing, and viewing a project automation now opens its own page under the automations settings address, with a live preview, trial, and runs beside the form on wide screens and tabs on narrow screens. Empty conditions, advanced settings, and individual actions fold cleanly and open automatically on errors. Leaving with unsaved changes asks first, and conflicting edits keep your draft with options to keep it, compare with the latest saved version, or discard it and reload.
- In automation rules, trigger `From` and `To` fields now use field-specific pickers (options, people, issues, dates, numbers, and an explicit `Empty` choice instead of typing `none`), `Title`, `Description`, and `Links` explain that any change triggers the rule, and `Link issue` shows the issue title with a clear button.
- Multi-select custom fields now label trigger `From`/`To` as `Removed`/`Added` and match added or removed options (and custom fields decode JSON-escaped values such as `&`, `<`, `>`, and quotes so saved triggers actually fire).
- Number trigger inputs keep pending typed values dirty, commit valid values on blur, `Save`, and `Try`, and reject non-decimal or ambiguous thousands-separator numbers (such as `1,000` or `1.500`) inline instead of converting them.
- Extra stored conditions now display human-readable field names and resolved values (including custom fields, sprints, releases, people, and parent issues), show search text (`q`) verbatim, and offer Undo after removal.
- Label pickers in `Set fields` now show `No change` (and `None` in `Create issue`) with matching removable label badges; condition match operators clearly distinguish `Is` and `Is not` for both sight and screen readers.
- Automation actions now label every control with its position, use a user picker for `Set fields` assignee (with `No change` and `Unassigned`), filter disabled users from lists, mark agents without a runner, show a limit notice at 10 actions, hide disabled reorder/remove buttons on a single action, and move focus to newly added or reordered actions.
- Scheduled automations now use 24-hour hour and minute selectors grouped under `Time` with the actor's time zone name when known (linked for screen readers on both the group and selects), and the repeat picker shows automation wording without `Stop repeating`.
- In the project automations list, each row now keeps only the switch (labeled with the automation name for screen readers) and a menu for Runs, Edit, and Delete, giving descriptions full width on phones and keeping Delete separated from Edit.
- Switching on a disabled automation that acts for someone else (or for nobody) now asks for confirmation first and says it will act for you.
- Automation runs now show which event (and changed field) triggered each run and who or what caused it, can be filtered by failed, skipped, or done, show an amber warning when work went to an agent with no runner, explain chain depth on hover, and link failed runs directly to the automation's page.
- Clicking an automation notification in the inbox now opens that automation directly.
- Activity summaries now mark comments written by an automation with its name and icon.
- Jobs handling text from outside now receive narrowed project access at hand-over without changing project settings: internet access is capped at `docs` (`off` stays `off`), `build_env` variables are omitted, and builds, apps, and the browser use only the default `build_net_list` with no custom hosts. The prompt notes this so a build failing for a missing variable or blocked address is not treated as a code fault. Follow-up, message, and non-fresh retry jobs keep outside-job limits; outside inputs arriving while a job runs with full values wait for the follow-up job; and runners before 2.2 wait on outside build jobs even when `build_net_list` is switched off.
- A separate later job on a normal issue starts a fresh session with the project's full values instead of resuming a session that handled text from outside or was saved before this update. Outside jobs and follow-ups continuing an outside job still resume their session with narrowed values, and normal sessions continue to resume as before.
- Raise the PostgreSQL prepared-statement cache from 64 to 512 statements per connection to avoid evicting and re-preparing repeated queries.
- When an approved pull request is behind the default branch (and `agents_follow` is not `never`), Kura now queues an update merge before waking the top team agent, and wakes the lead once the updated head has green checks. Held pull requests are skipped without checking GitHub; up-to-date, follow, auto, refused, exhausted, or stopped holds, projects with `agents_follow` set to `never`, failed or empty comparisons, and unqueueable updates wake the lead directly. Update holds cleared on the same commit recover instead of stalling: missing or canceled updates wake the lead once, unchanged results (such as conflicts) schedule the usual retry delay, and clearing removes unwoken holds so reopened or re-enabled pull requests can proceed.

### Fixed

- The automation form now validates fields inline in the chosen language for both Try and Save without silently clamping values, requires at least one notification recipient, and adds a hint and limits for days until due.
- Triggers without an issue hide conditions on published releases and offer only compatible actions, recipients, sub-issue options, and placeholders.
- Switching an action's kind and back keeps what was typed, removed actions can be undone, editing after a trial marks the last trial outdated with a button to run it again, and the page warns before saving when an edit or enabling switches who the automation acts for (never on a rename alone).
- Clarify MCP automation guidance and refusals: align `field:ID` and `field:NAME` wording between `list_automations` and validation errors, resolve custom field names in automation condition keys (`field.`, `field_from.`, `field_to.`, `field_empty.`) and refuse duplicate targets, include `link` kinds, common condition keys, and `revision?` in `how`, refuse `link` actions without `issue_id` as `invalid`, point missing-part and stale-revision refusals from `save_automation` to `list_automations`, and keep original capitalization in suggested status, custom-field, and person names.
- Use consistent English and Turkish wording across automations, show readable summaries with custom field names and condition labels instead of IDs or raw keys, and display translated refusals once without duplicating English details.
- When a job fails or hits its time limit on an unmerged branch while its issue has a holding blocker, Kura now queues a waiting `resume` job (moving undelivered inputs that wait on blockers to it and suppressing job-failed, stuck, and child-failed notices), while keeping the ended job marked `failed` with its original text. Stopped or canceled jobs, and failures with undelivered inputs that ignore blockers (such as messages, mentions, answers, reviews, CI, or conflicts), keep their existing behavior.
- Add the "Keep the steps of agent jobs (days)" setting (`job_steps_days`, 1 to 3650) under **Settings → Administration → Settings**, sending it only when changed and asking for confirmation before lowering it because older job steps and finished builds are deleted permanently.
- Approved pull requests held back by the top team agent now come up again automatically: `merge_pull_request` accepts `wait_for_release` (a planned release of the same project) and `hold_reason` to record a hold instead of merging, queues a new merge job when that release ships, is archived, or is deleted (without counting toward the retry limit and waiting until checks are green), retries unreasoned ended merge jobs, reason-only holds, and failed or canceled update merges at most twice per head (after 30 minutes and 2 more hours, skipping retries when a person stopped the job or a holding question is open), shows the hold on the issue, notifies an idle team's top agent once per head, and starts one review after green CI when a new commit arrives while an issue is already in review after a `changes` verdict.
- Avoid opening a pull request or failing a job when no changes were made and the branch has no commits ahead of its base (including when stacked on an open blocker pull request), and include GitHub `errors[]` reasons in refusal messages with tokens and URLs redacted.
- Moving an issue to review while the reviewer agent already has another open job on the issue (such as a message or merge job) now notes the owed review and automatically starts one review job for the current head after that job (and any follow-up job of the same agent) ends, however it ends.
- Omit "Done without changes to code" on read-only team lead jobs that finish without commits or a pull request.
- A backup can be restored when a page is replaced by a newer page, or when a question was asked from a chat. Before, `kura restore` stopped with a foreign key error. Archives that exist already can be restored with this version.
- Ask for runner Kura 2.6.0 or newer (instead of 2.5.10, which was never released) when holding a review job for a pull request on a branch Kura did not create.
- Pass the `docs` internet level through the runner to the program adapter so projects set to `docs` receive documentation MCP servers and web search instead of falling back to `off`.
- Classify runner program, context-window, exit, and `server answered` failure reasons in self-error reports using fixed texts (plus HTTP status and allowlisted error code, or numeric RPC code only), making the reason visible without passing on free text.
- Classify runner git follow action failure details (`server answered`, proxy answers, `git` step failures and timeouts, `git not found`, missing default branch, invalid commit ID, invalid or failed server requests, response read errors, and file system errors) using fixed texts without passing on branch names, paths, addresses, or git output, making future failure reasons visible in self-error reports.
- Stop reporting normal git-action races (issue no longer open, pull request closed or from a fork, or pull request moved since the action was queued) as self-error issues while still marking those git actions `failed` with their stored detail.
- Merge wake and stuck-work sweeps now page through all matching rows (200 per page) and stop when the context ends, so 200 or more unchanged holds or stuck events no longer keep later retries and resolutions from running.

## [2.6.0] - 2026-12-29

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.9 fails no request. One migration is new: `0090_automations.sql` only adds the `automation_rules`, `automation_runs`, `automation_starts`, and `automation_events` tables and their indexes.

### Added

- **Automations.** A project can now have rules that handle repeating work on their own: when a task is created, changed, commented on, finished, reopened, or overdue, when a pull request is merged or its checks fail, when a release is published, or on a schedule, Kura can set fields, comment, create or link tasks, notify people, or start an agent (at most 10 agent starts a day per rule, with chains of rules and agents ending after 3 steps). Agents can read, try, write, and turn on rules over MCP (`list_automations`, `save_automation`), and people do the same under **Automations** in project settings. Each rule acts with the rights of whoever changed or turned it on last (it cannot delete, merge, release, or change settings), can be tried against the last 7 days first, names itself in issue history, and turns itself off after 5 failures in a row, too many runs in an hour, or lost access. Jobs working with outside text can neither read nor write rules.

### Changed

- Review prompts now ask reviewers on a first round (or after a newer `ok` verdict) to read the whole change, name every finding at once including other paths into each fault, and note what was not checked. When the newest verdict asks for changes, later rounds instead point to `list_task_comments` and that verdict's commit (without copying finding text into the prompt), ask to check only the repairs and what they changed, and treat unrelated issues as blocking only when they lose data, open access that should be closed, or miss a "done when" requirement (or read the whole diff with the same blocking rule when no commit is recorded or present).
- SQLite connections now keep up to 256 prepared statements cached so repeated queries do not have to be parsed again.

### Fixed

- The team lead's waiting list now includes queued jobs behind a busy agent and unassigned backlog issues created by a job once their blockers' pull requests are merged into their repositories' default branches.
- Review jobs for an open or draft non-fork pull request in the same repository (including branches Kura did not create) now fetch and check out that pull request's exact commit as a read-only detached copy without granting push access or changing branch ownership. When the branch is not Kura's own, the job waits for a runner on Kura 2.6.0 or newer; if that commit cannot be fetched, the review fails without starting the reviewer or recording a verdict (reporting why on the issue); and a review that ran without a head commit keeps its verdict without one so it cannot approve an unreviewed pull request. Pull requests from forks stay excluded.
- Reading or changing a section of a Markdown page with very many equal or distinct headings now runs in linear time instead of slowing down quadratically.

## [2.5.9] - 2026-12-29

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.8 fails no request. Two migrations are new: `0075_git_changes_branch.sql` adds an index on `git_changes`, and `0076_lead_stuck_causes.{sqlite,postgres}.sql` widens the allowed cause values in `lead_stuck_events` to include `merge_refused`, `outside_commit`, and `review_unavailable` (rebuilding the table on SQLite).

### Added

- Runner jobs working on a writable repository can now list and download GitHub Actions artifacts into their working copy (without giving the shell network access) via `ci_artifact` on the runner's local `runner` MCP server, backed by `POST /runner/jobs/{id}/artifacts` and `POST /runner/jobs/{id}/artifacts/download` using the GitHub App's existing `actions: read` permission (plus `contents: read` for tags). Only repositories followed by the job's own project and `push` or `workflow_dispatch` runs whose repository and head repository match that repository are accepted. Unfinished runs, expired artifacts, and missing artifacts return clear errors; redirects never carry tokens or leave Kura; GitHub's `sha256` checksum is verified when present; and unpacking refuses path escapes, `.git`, symbolic links, special files, duplicate paths, existing files unless `overwrite: true` is passed, archives over 64 MiB, unpacked totals over 256 MiB, and more than 1,000 files.
- Jobs started from reports, self-errors, or other outside sources can now use `message_agent` on their own non-`outside` issue to reach their owner's active connected program that manages the project, without reaching other issues, pages, projects, people, other owners' programs, or non-managing programs that did not write to them first. Jobs working with outside text also keep replying to connected programs that wrote to them on an issue. The message starts no runner job, obeys the 20/hour and 60/day limits, and is marked as coming from a job with outside text (`outside` on comments and conversations, `comment_outside` on notifications, and framed as untrusted data over MCP). Their job prompts mention this option in one sentence.

### Fixed

- An issue's `blocked` state (in lists, on the board, in `blocked` and `ready` filters, and over MCP) now follows the same rule as runner jobs: a blocker stops holding once all of its linked pull requests (excluding removed or mention-only links) are merged into their repositories' default branches, while blockers without a pull request or with only closed ones continue to block until done.
- Refused automated merges (permanent and temporary), commits from outside on a pull request, and automated reviews that cannot start (when the reviewer is disabled, unable to start, or authored the work) now notify the agent's team lead first when `agents_lead_watch` is enabled, naming the pull request, head commit, reason, and next steps once per cause and head. Refused calls made by the lead itself are skipped; project managers are notified immediately when the lead is the reviewer that cannot start or when the issue is already assigned to a person or another agent; and an unanswered event escalates if the issue is reassigned while the cause is still open. Issue history stays unchanged, a review-cannot-start notice stays open until a review job starts, a verdict is recorded for that head, the head moves, or the issue leaves review (telling the lead to move the issue out of review and back after fixing the setup), unrelated reasons are never hidden from **Needs you**, raising `agents_review_rounds` is never blocked, and notices fall back to project managers when there is no eligible lead, after a pass-on, or after 2 hours (migration `0076_lead_stuck_causes.{sqlite,postgres}.sql`).
- Messages, mentions, and answers to agents (`agent_message`, `message`, `mentioned`, and `answered`, including when delivered to an open job waiting on a blocker) no longer wait for open blockers of the issue. The prompt names the holding blockers and tells the agent not to start the blocked work itself (keeping its reason and warning across interruptions, limits, moves, and retries; retrying an `agent_message` job that took on pending work or became blocked while assigned becomes `retry` so the pending work waits on the blocker while any unread message still starts at once). Any job carrying an unread `agent_message` keeps the `message_agent` reply instruction regardless of reason, ready stacked blocker bases are kept as before, and pending work still queues a waiting `resume` after answers, person messages, assignee mentions, open `assigned`/`resume`/`agent_message` jobs that received such an input (even after delivery), and late follow-up messages (carried over as `resume` only while a blocker holds), while backlog, busy-issue, and concurrency limits still hold. `message_agent` now explains in `note` when a message waits (switched-off or paused agent, `agents_run` off, missing or unavailable runner, runner paused or away, quiet hours, backlog, busy issue, project/agent/runner limits, token or program limits, outdated runner, waiting job naming `runner_deleted`, `runner_gone`, `permissions`, `leak`, or `repo`, or delayed start) and what helps, while hiding private runner details and limit counts from other owners. Message limit refusals (20 per hour and 60 per day) now say when the next message is allowed and that another issue for the same work can be used.
- Opening a new PostgreSQL connection now retries short DNS lookup and connection failures for up to one second before failing. If the database is still unreachable, the API returns 503 `database_unavailable` with a `Retry-After` header (and MCP tools return the same code and message), logs the error on the server, and does not open an automated error issue. Wrong passwords, unknown databases, TLS failures, lost queries, and errors from other hosts are unchanged.
- Calling `merge_pull_request` for a commit whose merge was refused before now re-checks everything from the start instead of answering `"already in progress or was refused"`, merging on the same commit once the cause is gone (and clearing the stored refusal) or returning the current reason. Simultaneous merge calls on the same commit still run only once (reporting `"already in progress"`), automatic merges and merge wakes stay suppressed for a refused commit without a lead call, and project managers receive no duplicate `issue.merge_refused` notice for the same commit and reason.
- Requesting changes on a linked pull request from a branch Kura did not create no longer attaches that branch to the author's follow-up job, so the runner no longer rejects the job or treats the outside branch as owned by Kura.
- Runner working copies are now cloned independently (keeping only their own branch history plus the default and stacked base branches, without hard links or shared object folders), cutting copy size roughly fourfold on active repositories. Runner disk usage now counts actual disk space used (counting hard-linked files once) on Unix, continues past unreadable entries while logging warnings, logs removed worktrees/sessions and kept unpushed counts and sizes when over `disk_limit_gb`, shows the total kept copy count and size beneath the runner's **Work of the agents** bar, and lets daily Git cleanup (`git gc --prune=2.weeks.ago`) pack bare repositories even while jobs stay active on them (yielding whenever a fetch or Git command holds the repository).
- Squash merges made by Kura now use the pull request title with its number as the commit title and the cleaned pull request description as the commit message (removing checklists, images, links into the board, and trailer lines, cutting cleanly at whole characters within 4,000 characters, and sending an empty message when nothing remains instead of omitting it). A program's documented `Co-authored-by` line is appended once only when `agents_coauthor` is turned on for the project; `merge` and `rebase` keep their default commit messages.
- **What's new** now shows release entries on untagged builds made from source (instead of an empty page), while keeping unseen-news dots and agent update notices off. At `1024×700`, entry headings, dates, and dividers now line up with both edges of the page.

## [2.5.8] - 2026-12-29

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.7 fails no request. Migrations `0070_activity_since_indexes.sql`, `0071_notification_comment.sql`, and `0074_default_branch_red.sql` only add a table, a nullable column, and indexes (`0072` and `0073` are unused).

### Added

- People with write access to the receiving project can now write to the sender of a report directly from the report line on the issue without stopping the agent or replacing the agent's own open question. The sender receives the same `report.question` notice and replies in **Report to Kura** (or via `report_to_kura` / `POST /reports/{number}/answer` with `question_id` when multiple questions are open) without seeing who asked, the receiving project, or the issue key, and the asker receives the answer in their inbox with no email while the reply appears on the issue marked as untrusted outside text.
- `GET /workspaces/{id}/issues` and `list_tasks` now accept `activity_since` to find issues updated or with recorded activity (comments, agent messages, questions, handovers, reviews, links, files, and issue events) at or after a given time, while `updated_since` keeps matching only `issues.updated_at`.
- `get_page` with `section` now works on HTML wiki pages as well as Markdown pages, returning the extracted readable text below a heading from `outline` (or its `#slug` / `#slug-1` address). Duplicate headings are refused with each byte offset, parent heading, and address; writing a section of an HTML page still requires `body` or `file_id`.
- `GET /me/notifications` (`project_id`) and MCP `list_notifications` (`project` by key, name, or ID) can now filter the inbox, `unread` count, and MCP `waiting` list to one project. Entries for comments, comment mentions, and agent messages now include `comment_id` and the comment's current state checked at read time (first 200 characters with `comment_edited_at` if edited, or `comment_deleted: true` if deleted), with a `note` over MCP marking comment text as data written by others. Over MCP, `agent.messaged` entries stay unfolded, and folded issue groups list every comment and comment mention in `comments` with its own `comment_id`, `actor`, `at`, `text`, `comment_edited_at`, and `comment_deleted` instead of attaching comment fields to the group row.

### Changed

- MCP write tools no longer echo back text that the caller just sent (comment bodies, agent messages, question/explanation/options/answer/plan texts, template bodies and guidance, proposal instructions and reasons, review findings, decline reasons, time entry notes, sprint goals, and project descriptions); they return IDs, ISO 8601 timestamps, and server-side state instead. `claim_task` now returns only the ID, title, and replacement info for linked wiki pages; pass `include: ["pages"]` to `get_task` to read page text.

### Fixed

- Approved pull requests behind the default branch now update and merge automatically even when the lead's own read-only `review` or `merge` job calls `merge_pull_request`. Read-only jobs no longer take over runner git actions or `default_moved`/`conflict` sync notices (the runner executes the follow merge alongside them while transferring the issue lock if the job finishes first, and the server skips read-only jobs when looking for an active writer), `deferred` git actions are re-queued up to 3 times per runner and commit pair when active jobs end without advancing the head (or after the debounce window when no job is active, so older runners recover too), and `merge_pull_request` now reports that an update merge was queued only when it actually was (otherwise returning the reason or error).
- Small optimistic changes (such as switches, watch buttons, pins, and read marks) now use `fetch` `keepalive` so reloading, leaving, or closing the tab right after a click no longer aborts the request and loses the change. Larger writes and uploads stay normal requests, and refusals still roll back with a message as before.
- Project managers now receive an inbox notification (without email) when Kura records `issue.merge_refused` for a refused automatic merge (`field: "merge"`) or a refused status move after merging (`field: "move"`). Both appear as distinct entries under `assigned` with English and Turkish labels.
- Adding an address or pull request that an issue already has (including another spelling such as `www.`, a trailing slash, default port, or `/files`) now updates and returns that existing entry instead of creating a duplicate across MCP, REST, the web form, connected repositories, and import/export. Existing duplicate rows are joined in the background on startup without losing their title, furthest pull request state, or who added them (preferring a person over an API key).
- A canceled GitHub Actions check suite no longer holds back a pull request review, merge, or release tag when a newer run of the same workflow (matching `workflow_id`, `event`, and `head_branch` on the same commit) passed. Uncovered canceled runs, runs followed by a newer failed, running, or canceled run (including a re-run of an older run), other workflows, and non-Actions suites continue to hold back checks as before, and GitHub workflow runs are requested (using the app's existing `actions:read` permission) only when a canceled Actions suite is present.
- A failed job on a sub-issue now reaches the agent's team lead once when the parent issue's agent cannot be notified (for example when the parent waits for approval or is assigned to a person). Refused push messages include the reason and what to do, are shown to the agent in its next job, count only workflow files changed by the branch's own commits, and trigger one merge of the default branch and retry when the refusal cites workflow files that the branch did not change.
- Automated merging and `merge_pull_request` no longer refuse a pull request as containing outside commits when it carries commits the runner created in an earlier job of the same issue (whose push was refused or deferred) or commits pushed by the runner for another pull request of the same repository that has since been merged into the default branch. While that other pull request is still open or not yet in the default branch, the merge is refused naming it (without locking out the head once it merges); commits from outside or closed-without-merging pull requests stay refused.
- Only reviews that ask for changes now count toward a project's `agents_review_rounds` limit (and toward `review.rounds` on an issue), so an `ok` verdict made stale by a newer commit no longer uses up a round. Green CI still queues at most one automated review per pull request head since the last job restart (a stale-`ok` re-queue refused at the limit does not block green CI after a reset, and direct moves back to review skip repeating after an `ok` verdict even without a pull request head), raising `agents_review_rounds` immediately continues waiting review-limit issues, and the review-limit message now names the ways out (raising review rounds in project settings, reassigning the issue, or retrying a waiting, failed, stopped, or canceled job), translated in Turkish on **Needs you**.
- When checks on the newest commit of a connected repository's default branch finish with a failure—also when no pull request is open—Kura now wakes the project's top team agent once per project and commit with the commit, failing checks and links (marked as untrusted data), and any matching open issue keys, asking it to check whether the commit broke it or a test depends on timing and to hand the repair to a coder. Canceled checks do not count, unreadable checks are treated as unknown, nothing is sent while checks are still running or while a newer commit is being checked, alerts stay pending until the lead is ready, and turning green again closes open alerts and withdraws still-undelivered notes without stopping a running job.

## [2.5.7] - 2026-12-29

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.6 fails no request. Migrations 0066 to 0069 only add tables and columns.
- Take `deploy/autoupdate.sh` and, with blue-green (or if present), `deploy/changeover.sh` of this release from the repository or from the files of the release and replace the copies on your server with them once, so future signed releases can update them automatically.
- When you run runners with `runner/compose.yaml`: take the new options of the `*-build-net` networks into your copy, then `docker compose up -d` while no job runs. They need Docker Engine 28 or newer.

### Added

- After a healthy update, `deploy/autoupdate.sh` updates itself and `deploy/changeover.sh` from the signed release and keeps the previous copies as `.old`. Files you changed by hand, `compose.yaml`, and `.env` are left alone. If a script cannot be checked or replaced, it prints a warning and the update still succeeds.
- Administrators can now choose a project that receives reports about Kura; the feature is off by default. Once enabled, signed-in people and their agents (`report_to_kura`) can report what is missing or broken and follow only their own reports without seeing the receiving project. If that project is archived or deleted, or the person who chose it leaves or loses access, reporting turns off automatically and administrators see why.
- The web app adds **Report to Kura** beside **What's new** while reporting is enabled, keeps unsent report text when the dialog closes, lists each person's own reports with their state, reason, version, and open question (and lets the sender answer an open question there), shows the sender and time on the receiving issue, and lets administrators choose or clear the receiving project under Administration (and turn reporting back on when the chooser left or lost access).
- While a receiving project for reports is configured, Kura also files its own `ERROR`-level server logs, failed runner jobs and actions, and failed or rolled-back automatic updates there (at most 10 new issues per hour, deduplicated with counts, versions, and first/last times, reopened only in a newer version, scrubbed of secrets, addresses, and user data, and starting in `Todo` assigned to the lead as confined work).
- The assignee's job on a report can now decline it (or mark it as already existing) with a reason via `decline_report`, recording a sender-free line on the project's **Declined reports** wiki page and passing the newest declined lines into report job prompts. Report senders now receive once-each inbox and wake notices (with no email) when a report is taken up, gets a question, is declined with the reason, is reopened, or is released with a version, and can reply to open questions via `POST /reports/{number}/answer` or `report_to_kura`.

### Fixed

- When a project is set to `top_agent` merging with `full` rights, `merge_pull_request` no longer blocks on the calling job itself, a reviewing team lead is prompted to merge after approving (posting any refusal word for word), and an approved pull request that meets all merge conditions automatically wakes the top agent of the author's team with a read-only merge job (at most once per head, plus one more after a refusal clears).
- A server kept for the browser or an open browser no longer holds back all builds when the builder disk is above its limit; that project's caches stay protected until the server or browser ends, and builds go on (its caches are cleaned once they end). While the builder holds a build back to clean its disk or remove an old build copy, `build_wait`, `build_queue`, and `build_output` now say why instead of showing only running.
- Builds on a runner host can no longer reach services of that server through the address of their own network. Before, only the internet was closed to them.
- An agent that takes an issue itself while it works in the project goes on at once, without starting a second run. Before, Kura asked a person for approval and ended its work.
- An issue, team entry, planned work item, or release deleted mid-operation is now recognized as gone everywhere instead of failing with `"not found"`, so sweeps and notifications skip it and continue with the remaining items (for example, closing stuck lead-watch events and canceling release tag waits or announcements whose release no longer exists).

## [2.5.6] - 2026-12-28

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.5 fails no request. There is no migration.

### Fixed

- **Needs you** now keeps a question visible with the kept text when it ends while a note in **Add a message** is unsent, just as it does for an unsent answer. A note that was sent does not keep the question in the list.
- A runner poll canceled while starting a query inside a PostgreSQL transaction no longer fails with 500 and `"driver: bad connection"` in the server log; transactions now report the ended context (499 when canceled), and poll transactions no longer drop query errors.
- A runner poll no longer turns a database error or a canceled context while loading the runner into `401 bad_key` (which stops the runner and interrupts its running jobs). It now returns the error as it is (499 when canceled, 500 with a line in the server log on a database fault), and a runner deleted mid-poll ends the waiting poll cleanly instead of answering `401 bad_key`.
- A runner deleted during a job hand-off now ends that poll cleanly instead of failing with 404 `"not found"`. Lead watch and agent limit checks also skip a runner deleted mid-check instead of stopping with `"not found"`, so the remaining agents in the sweep are still checked.

## [2.5.5] - 2026-12-28

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.4 fails no request. There is no migration.
- When `deploy/autoupdate.sh` updates your server, copy the new one there. It removes the images of old versions, which the old one leaves on the disk.

### Added

- `ask_question` and REST question endpoints now accept `wait_for`: `"one"` (default) or `"all"` (same as `"one"` for a single receiver; refused for plans). With `"all"`, each receiver (or their agent) answers once (second answer refused pointing to `note`; others refused naming who is missing and pointing to a comment), the question stays open with `questions.answer`/`answered_by` empty until the last eligible receiver answers, each answer clears only that receiver's Needs you, waiting notice, and wake while waking the asker once (and keeping a holding issue waiting until the last answer, waking a runner asker once per answer), a person can correct their own agent's answer while open or after settlement without overwriting other rows, disabled/deleted/read-only receivers stop being waited for when an answer arrives, and withdrawing or closing keeps received answers in `receivers`. `ask_question` and `get_task` add a short `next` note while a `wait_for: "all"` question is open.
- Issues, **Conversations**, **Needs you**, and project chat now show every receiver of a multi-receiver question as a list with per-receiver state (waiting, seen by whom and when, delivery notice, answered by whom and when, and answers as they arrive), let each receiver mark seen, answer, ask back, add a message after answering, and correct their own agent's answer even while others are missing, point unasked viewers on `wait_for: "all"` questions to the issue comments without an answer field, and summarize multiple receiver names with `"+N"` in the conversation list. Single-receiver questions look unchanged.

### Fixed

- The runner also takes back no merged work with a copy that a runner before 2.5.4 made. Such a copy does not say which commit its files are from, and the repair of 2.5.4 passed over it. Now the runner finds the commit of the branch that fits the files best and goes on from there.
- A large HTML wiki page opens about twice as fast. Its plain text for printing was read out of the whole page at every opening, before the frame was loaded. Now only a print does that.
- `deploy/autoupdate.sh` now removes unused older images of the updated Kura, runner, and default builder repositories after a healthy update (keeping the two newest versions, images used by any container, and custom `KURA_BUILDER_IMAGE` repositories, warning on removal failures) and checks free space for Docker images before backing up (`--min-free-gb`, default 3), cleaning first and refusing with the free and needed space if still short.

## [2.5.4] - 2026-12-28

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.3 fails no request. Two migrations only add: `0064_lead_blocker_wait` two columns and one more allowed cause, `0065_question_receivers` two columns with defaults and a table.
- Run the command for the wake hook once more under **Connect a program**, so that sessions started by other programs begin at once.

### Added

- `ask_question` now accepts a list of up to 10 people and connected agents in `to` (REST: `to_user_ids` beside `to_user_id`, both together refused), storing multiple receivers in `question_receivers` and adding `questions.wait_for` and `question_texts.for_asker` (`0065_question_receivers.sql`, add-only; single-receiver questions keep living in `questions.to_user` and look unchanged). The first answer ends the question for all, clearing it from Needs you, waiting notices, and wakes of the others while staying readable in Conversations; each receiver tracks its own `seen_at`, `seen_by`, and `delivery` in `receivers` (and Conversations adds `to_ids`). Asking back does not set `waits_for_asker` or wake the other receivers, passing on a multi-receiver question is refused, withdrawing ends it for all, and plans keep one receiver.

### Changed

- Marking inbox items read or unread (with unread counts), pinning or unpinning filters and brain rules, watching issues or wiki pages, and flipping settings switches that save immediately now update at once before the server answers, keep rapid clicks in order without older answers or reloads flipping them back, and roll back with an error message when the server refuses. Toggling MCP servers and error sources now reports failures instead of staying silent.
- The menu under your name at the bottom left also changes the language, below the theme.
- The share button now shows its pending spinner after 150 ms and blocks double clicks until the link is copied or fails, and copying short links (from share buttons, menus, Markdown issue copies, and wiki headings) runs the top activity bar while waiting without delaying the clipboard gesture. Removing a label from a wiki page now also shows a pending mark on its remove button and disables sibling label removals while saving so rapid clicks do not drop a removal.
- MCP `search` hits now name each thing once: tasks carry `key` (no `id` or `task_id`), pages carry `page_id` (no `id`), comments carry their own `id` with `key` or `page_id`, and `project_id` is omitted when `project` is set. The REST search response is unchanged.

### Fixed

- **The runner no longer takes back merged work.** When a branch moved at GitHub (a merge of the default branch, or of the pull request below) and a review came before the author went on, the runner committed the old files of the author's copy on top, which silently undid everything that had come in. A review no longer moves the branch, and a copy now knows which commit its files are from. Look at open pull requests of agents for files that have nothing to do with their issue: `git diff --stat main...branch`.
- Links inside an HTML wiki page open again. A link to Kura opens there, a link to another site asks first and opens in a new tab, and jumps within the page stay in the frame. Until now the target was loaded into the frame, where the browser refused it.
- The first sign-in with a new browser no longer ends in "Something went wrong" when the language of the account is another one than that of the browser. A screen that closes no longer takes back a question to the server that the next page waits for as well.
- With the wake hook, a Claude Code session that another program starts (`--input-format stream-json`) no longer waits for the hook before its first turn. The setup command now writes `async` beside `asyncRewake`. Run it once more under **Connect a program**, or add `"async": true` to the two `wake.sh wait` entries in `~/.claude/settings.json`.
- Jobs waiting on a blocker no longer wait once all of the blocker's pull requests (including human pull requests in `git_change_issues` that move the issue and are not removed) are merged into the default branch with none open or draft, even while the blocker issue stays open (blockers with no pull request or only closed pull requests still hold). Queued jobs for `review`, `review_changes`, `ci`, `conflict`, and `pr_comment` (and queued jobs with an unread input of those kinds) never wait for blockers and never adopt a blocker branch as their base, while the hand-over `resume` job still waits and starts automatically at the merge. Waiting jobs refresh on pull request open, state/base change, merge, link, and unlink (including stacked merges). When `agents_lead_watch` is enabled and team agents are free while a queued job waits only on a holding blocker for 5 minutes, the lead receives one `lead_stuck` notice (`blocker_wait`, migration `0064_lead_blocker_wait.{sqlite,postgres}.sql`) per blocker and issue naming the blocker key and what helps, without escalating to Needs you.
- Resumed Claude Code (`2.1.358`) and Codex (`0.180.0`) jobs now count only the tokens used by that process instead of re-counting the whole session on every resumed job or retry after `limit`. Claude Code counts `result.usage` plus streamed subagent (`helper: true`) messages on the first turn of a resumed process and uses `modelUsage` only as an in-memory baseline for later turns in the same process (subagent output can be a little low in that first turn), keeping subagents under `helper: true` across live snapshots and turn results so they are counted once. Codex tracks `thread/tokenUsage/updated` per `threadId`, counts `tokenUsage.last` (falling back to `total` only when `last` is missing) on the first update of the resumed main thread after `turn/start` and of every child thread, and ignores child `turn/started` notifications for main-turn tracking. OpenCode (`v2.6.7`) and Antigravity (`1.6.4`) already read per-prompt `result.usage` with `session/load` replays suppressed (OpenCode excludes child sessions; live resumed `agy acp` behavior could not be verified while signed out). Old job numbers stay as recorded, and a limit that is already full ends with its day or month or when somebody raises it.
- Directed wake items (questions, plans, answers, notifications, messages, and mentions) never wake a session working in the repository of another project when the item's project has at least one connected repository or repository address under **Project settings → Code** (not even after 2 minutes or on a retry). The last writer of the conversation, the holder of the issue, and sessions without a repository still wake as before, and projects without any repository keep their previous behavior. `delivery` in `ask_question`, `get_task`, **Conversations**, and `message_agent` follows the same rule (reporting `asleep` when the only open session is in another repository), while the members page stays unchanged. Nobody has to run the setup command again.

## [2.5.3] - 2026-12-28

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.2 fails no request. Two migrations (`0062_short_links.sql`, `0063_wake_issue_holders.sql`) add a table each, so the schema only grows.
- Run the command for the wake hook once more under **Connect a program**, so that a question about an issue first wakes the session that claimed it. Hooks installed earlier keep working without it.

### Added

- `list_task_comments` and `list_page_comments` (and REST `GET /issues/{issue}/comments` and `GET /pages/{id}/comments`) accept `order` (`asc` default, `desc`) and `since` (ISO 8601 time on MCP, Unix ms timestamp on REST) to read newest comments first or only those created at or after a time.
- `list_tasks` accepts `outline: true` to return a short form with only `key`, `title`, `status`, and `assignee` (keeping `assignee_id` only where names collide).
- Short links (`POST /api/v1/short-links`, `GET`/`HEAD /s/{code}`, and MCP `short_link`) turn allowed Kura paths (issues, wiki pages, conversations, releases, project views with filters, and new-issue template links) into reusable 7-character codes stored in `short_links` (`0062_short_links.sql`, add-only). Issues and wiki pages redirect to their current long address so links survive moves and key changes and preserve chat link cards; fragments are left to the browser. Server backup and restore keep short links; project export and import do not include them.
- Connected agents (without a runner job, not confined) can now start a message with `message_agent` (and `POST /issues/{issue}/agent-messages`) to any active connected agent in the same workspace that can read the issue's project, going through the inbox and wake hook with no runner job or mail and reporting session reach in `note` and `delivery` (using the same rule as questions; unreadable or disabled receivers are `not_found`). `ask_question` (and `POST /issues/{issue}/questions`, `POST /projects/{id}/questions`) now accepts a connected agent in `to` / `to_user_id`, directing the question to its owner so the owner or any of their agents can answer; runner agents stay refused naming `message_agent`, and passing on stays for people only.
- Board, list and backlog toolbars show avatars for everyone with issues there beside the search and filter button (with extra people under "+N" and a sideways-scrolling row on phones); one click toggles filtering by that assignee, and agent avatars now show their owner's initial on the corner badge across cards, lists and pickers.
- The top bar of issues, wiki pages, conversations, releases, boards, and lists now includes a one-click share button that copies the short link (boards and lists keep current filters and omit `?issue=`). On narrow screens beside a running timer, the wiki page share button hides to keep the title readable, and the wiki page `…` menu includes **Copy link** for both editors and viewers (including from the page tree). Existing "Copy link" actions for issues, Markdown issue copies, conversations, wiki headings (keeping `#heading`), and new-issue templates also copy short links, falling back to the long address if the short link cannot be created.

### Changed

- `list_task_comments` and `list_page_comments` over MCP now stay within about 12 KB by leaving out whole comments (the first comment in an answer always comes whole) and reporting `total` and `cut` with the next `offset` (and reminding to keep `order` and `since`). This also applies to calls without the new fields.
- `list_notifications` over MCP now defaults to 20 entries (down from 50), lists unread notifications first when called without `unread` or `before`, omits `task_id` when `key` is present, and folds multiple non-question changes of the same issue (within unread or read) into one entry with `count` (plus `ids` on unread groups, `kinds`, and `actors`).
- Buttons keep their size when waiting, replace their icon (or center over hidden text) with a spinner after about 150 ms, and block double clicks at once. A thin bar at the top edge of the content runs during foreground writes and slow screen changes until the updated result is visible, excluding background marks such as seen or read. With reduced motion, spinners and the bar use calm still forms and announce busy state to screen readers.

### Fixed

- File uploads and downloads over one-use links (`POST /uploads/{token}` and `GET /downloads/{token}`, usually run with `curl`) no longer overwrite a connection's `last_used_client` (or set it on an unused connection), while still updating `last_used_at` and appearing with `curl` in the key's call list. Connections without a wake hook keep showing their real program as `no_hook` in the members list and in question delivery notices right after a transfer; scripts calling the REST API directly with `curl` keep `curl`.
- Saved filters now accept the `list_tasks` name keys (`project`, `status`, `type`, `assignee`, `reporter`, `label`, `sprint`, `release`, `parent`) and resolve names to IDs on write (keeping `me`, `none`, `active`, leading `!` and comma lists), normalize and validate fixed values (`category`, `priority`, `agent_state`, `ready`, `archived`, `deleted`, `blocked`, `due_date`, `start_date`, `standard`, `sort`, `order`), dates (`due_from`, `due_to`, `start_from`, `start_to`, `created_from`, `created_to`, `finished_from`, `finished_to`) and `updated_since` (stored as milliseconds), refuse unknown keys (including `limit` and `offset`) and invalid values with the valid ones, and still open and rename filters saved earlier with old or wrong values.
- Notification queries refuse an unknown `kind` with the sorted list of valid kinds, and conversation queries refuse an unknown `tab` saying that `all` is only for admins of the workspace.
- An agent that stays active elsewhere in the same workspace (any non-usage call through one of its keys) is no longer reported as quiet on its other issues after the project's quiet minutes. Untouched issues still turn quiet after four times that period without a notice (and are taken back after eight times when automatic take-back is enabled), and are included if the agent later falls silent everywhere.
- When an agent falls silent everywhere in a workspace, each responsible person gets one inbox entry per agent and project with the number of quiet issues instead of one notification per issue. Additional issues in the same silence update that entry even if it was already read; existing unread entries stay as they are.
- `GET /me/notifications` and `list_notifications` now count unread `release.tag_*` notices in `unread` and `unread_by_workspace`, matching the listed entries and access rules.
- The runner no longer records fetched or fast-forwarded remote heads as pushed commits (`LastPushedOID` / `EndRequest.head_sha`), no longer opens a pull request on a fetched-only commit (while still opening a deferred pull request for Kura's own pushed commit on a follow-up job without commits via the worktree record or `RunnerJobRepo.pushed_head_shas`, including after a paused/resumed job or finished worktree push action), leaves empty-done detail to the server when the remote branch already exists, `expect_new_branch` also counts `agent_jobs.pushed_head_sha` and finished worktree pushes as recorded work, and branch cleanup checks membership across `agent_job_pushes`, `agent_jobs.pushed_head_sha`, and finished `runner_worktree_actions` push actions (never `agent_jobs.head_sha`) so a fetched commit from someone else is never deleted while branches updated by a follow merge or worktree push during a pause still clean up.
- Questions, plans, and messages on an issue now prefer the hook session that claimed the issue (last writer still comes first on a question, and the holder comes first on issue messages and mentions). When an open question or plan on a held issue was opened by another session and is still unanswered 10 minutes later, the holder session is woken once when it is available without restarting retries or waking other sessions, unless the newest words are from the holder session itself. Run the hook setup command again so `claim_task` is reported via `POST /api/v1/wake/wrote` with `claim: true`; older hooks keep working without it.

## [2.5.2] - 2026-12-28

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.1 fails no request. One migration (`0061_runner_push_heads.sql`) adds two columns with defaults, so the schema only grows.

### Added

- `GET /workspaces/{id}/members` and `list_workspace_members` now show each connected agent's programs, when each was last used, and how a message reaches it (`listening`, `asleep`, or `no_hook`), and each runner agent's program, model, and state (`free`, `working`, or `paused`, omitted when disabled or without an enabled runner setup) without naming the issue. The workspace Agents page shows connected agents with owner, program, last active time, and reach word on both wide and phone screens, refreshing every 30 seconds while visible.
- When a Claude Code, Codex, or OpenCode connection has no wake key while an older valid connection—or a browser sign-in on the same computer replaced when signing in again—of the same agent and program (ignoring version) has one, **Connect a program** warns its owner across all matching agents (distinguishing equal names, selecting the affected connection first, and pointing to **Create wake key** and the setup command), and the connection hears a one-time notice over MCP after waiting questions and before release news.
- Open, unseen questions and plans in `ask_question`, `get_task`, the REST API, and **Conversations** now explain why no session can be woken (`no_hook`, `asleep`, or `no_connection`), the most recently active program that can reach the project, when it was last used, and the next step while keeping `state` as `no_session` or `unopened`. Programs without a wake hook (such as Antigravity) never get advice to set one up, and connections that cannot reach the project are never named.

### Fixed

- An agent's pull request whose branch was cleanly updated from the base branch outside Kura (for example with GitHub's "Update branch" button) now continues CI checks and review while keeping existing approval rules and without allowing automatic merge of unpushed commits. Other outside commits are recorded once on the issue history with the short commit SHA and next step instead of leaving the issue silent.

## [2.5.1] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.5.0 fails no request. There is no migration.

### Changed

- The inbox marks all as read, deletes the read ones and deletes all with a button each in the header instead of a menu. On a phone the two that delete stay in the menu.
- Agents can omit ready answers (`options`) when asking a named person (`to` / `to_user_id`), on a task or on a project alone. Such a question shows no empty choices and opens directly with the answer field. Without a named person, two to four ready answers stay required, and one option or more than four stays refused.

## [2.5.0] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.9 fails no request. There is no migration.

### Added

- Agents can upload long Markdown texts (`.md`, `.markdown` or `.txt`, up to 500,000 bytes UTF-8 without NUL; a leading BOM is dropped) with `prepare_upload` and pass the file ID as `file_id` to `create_page`, `update_page`, `create_task` and `update_task` (and the matching REST `POST`/`PATCH` endpoints) instead of repeating the text in a tool call. The file is consumed when saved and kept if the save fails.
- `get_page` and `get_task` accept `download: true` over MCP to return a one-use 10-minute download link (`GET /api/v1/downloads/{token}`, always served as an attachment with a safe file name) instead of sending the page text, HTML source or task description into the context.
- `get_page` with `outline: true` now returns `h1` to `h6` headings for HTML pages (skipping comments, `script`, `style`, `noscript`, `textarea` and `template`); `section` continues to refuse and points to `source_offset`.
- A start that takes longer than 0.4 seconds shows the logo instead of an empty window.

### Fixed

- The links to a wiki in the sidebar, the command palette and `G` `W` open that wiki while a page of another wiki is open. Until now Kura stayed on
  the open page.

## [2.4.9] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.8 fails no request. There is no migration.

### Changed

- What an agent left on a runner after its pull request was merged no longer waits for you. When the issue is done, Kura removes the copy by itself
  after the days that the runner keeps finished work (3 when nothing is set). The page of the runner shows when, and you can still push or remove it
  before. Leftovers of merged work send no notice.

### Fixed

- The preview of a link in chats names its address (`og:url`), which some programs ask for before they draw the card.
- Work that was not pushed can be removed from the page of a runner also when a runner up to 2.2.1 left it. Its number of commits was missing,
  so every removal failed. The runner counts again when it starts and when it cleans up.

## [2.4.8] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.7 fails no request. There is no migration.

### Fixed

- A question, answer or mention waits for the session of its project while that one works. Until now Kura took a woken session for closed after
  10 minutes and woke a session in the folder of another project. When no session of the project is open, another one is still woken after 2 minutes.
- Whoever asked hears after 10 minutes that a session was told and nobody opened the question, also when it was the only one.

## [2.4.7] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.6 fails no request. There is no migration.

### Fixed

- A branch with an open pull request stays on its base when another issue blocks it later. Until now the runner could merge the unmerged branch of
  that issue into it instead of the main branch, and the conflict stayed.
- The lead can still review an issue that it only moved to In Review for the agent that has it. Until now it counted as an author, no review started,
  and moving the issue back did not help. When no review starts, the answer to the change of the status says why.
- "Work not pushed" no longer lists commits whose changes reached the main branch in another way, for example with a squash merge that somebody else
  finished.

## [2.4.6] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.5 fails no request. One migration (`0060_release_tag_waits.sql`) adds a table, so the schema only grows.
- Most repairs are in the runner and the build worker. Update them with the server; no new file is needed beside `compose.yaml`.

### Changed

- Calling `publish_release` with `tag: true` while CI still runs on the head commit now keeps the request (`waiting_ci`) instead of refusing with `ci_pending`. Once CI turns green, Kura announces the tag automatically with the full waiting time; if CI fails, times out after 24 hours, the branch moves, or an issue reopens, Kura cancels the request and notifies the lead. People see the waiting state on the release page and can stop it.

### Fixed

- `stop_agent_job` (and `POST /issues/{issue}/agent/stop`) now stops an open job on an issue even when the issue is finished or assigned to someone else, keeping a finished issue finished and its assignee unchanged. When several open jobs may be stopped by the caller, it refuses with `ambiguous` naming only those jobs, and `stop_agent_job` accepts an optional `job_id` to pick one.
- A job whose branch is deleted by a merge between listing and fetching no longer fails as `remote unreachable`: the runner lists the remote once more and fetches only the default branch. Read-only jobs whose branch disappeared before fetch end as `stopped` without starting the program; write jobs probe once and skip starting when the pull request is already merged. `failed`/`time` ends on an already-merged branch are recorded as `stopped` without waking the agent above, and unread messages, comments, mentions, answers, or assignments left on a `stopped`, `failed`, or `time` job for an already-merged branch continue in a follow-up job on the next branch (unless a person stopped the job). Unstarted queued or waiting pull-request jobs (`ci`, `conflict`, `pr_comment`, `review`, `review_changes`) tied to a merged pull request are canceled with `"The pull request was merged"` (clearing an idle `queued`/`waiting` issue state), while jobs carrying unread messages, comments, mentions, answers, or assignments stay open detached from the merged pull request and retried or interrupted author jobs stay open.
- Disconnecting a repository from a project now cancels any announced release tag with `not_connected` and notifies the lead instead of creating the tag.
- Removing a repository's GitHub account now cancels any announced release tag immediately with `not_connected` and notifies the lead instead of leaving it announced until `tag_at`.
- A job of Claude Code ends when the program read several messages at once. It reports them as one text, and the runner went on waiting for them up to
  the time limit of the job.
- The secret guard no longer fails with a diff file-count mismatch when a commit replaces a directory with a regular file alongside other added or modified files; it still scans the new and changed files and refuses unexpected diff counts.
- The build worker now reaps exited child processes reparented to it while builds are still running, instead of waiting until a build ends and risking hitting the container PID limit during long test runs.
- Merge conflicts without markers (such as modify/delete, binary, mode, file/directory, or rename conflicts) are no longer committed as resolved immediately when left unchanged: the runner asks once more by name, then accepts the answer and lists any files kept as they were.
- A job no longer sits idle until its time limit when a branch-moved or conflict notice arrives as a turn ends or during a sync, when nothing is left to wake it between turns, or when a sent message is never reported as read: the runner runs the pending sync, asks about an open conflict without markers, or ends the job with its final commit and push (leaving unread messages for the next job).
- Saving a running job's state no longer races with acknowledging delivered inputs while the state file is being written.
- When the secret guard or another commit error stops a turn while a branch sync is waiting and no conflict is open, the runner now handles it like a final turn (sending one repair turn for a secret, or ending with the error) and keeps the sync pending until the turn commits.

## [2.4.5] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.4 fails no request. One migration (`0059_job_unpushed_files.sql`) adds two columns with defaults and an index to `agent_jobs`, so the schema only grows.
- Take the new `runner/seccomp-bwrap.json` (beside `compose.yaml` on the host; it does not come with the image) and recreate the runner container so Antigravity's shell commands work. Until then, the runner keeps going and warns in the log, in `kura runner status`, and at the start of Antigravity jobs.

### Added

- `kura-builder` adds pinned `file` (`1:5.46-5`) and `ripgrep` (`14.1.1-1+b4`).

### Changed

- `run_build` and `start_app` keep `mise` shims first on `PATH` and set `MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS`, so tools pinned in `go.mod`, `package.json` (`packageManager`/`devEngines`), and other idiomatic version files work by plain name in the pinned folder and below it without `mise x`. Untrusted configs run nothing; run `mise use -g <tool>@<version>` in `build_setup` to make a subfolder pin available at the root.
- `MISE_NOT_FOUND_AUTO_INSTALL=0` stops missing versions from being installed automatically. If `build_setup` sets `mise use -g go@<new>` while `go.mod` pins an older uninstalled version, the shim now stops with `Tool not installed for shim` instead of using the global version; add `mise install` to `build_setup` (or use `mise x go@<new> -- ...`).
- `MISE_NOT_FOUND_SYSTEM_FALLBACK=0` stops a shim from silently falling back to a system binary such as `/usr/bin/python3`. Once `mise` has installed a version of `python`, a missing pin stops with `Tool not installed for shim` and an unpinned folder stops with `No version is set for shim`; run `mise install` or `mise use -g python@<version>` in `build_setup`.
- When `/tmp` is mounted `noexec` and a build or app command fails executing a file from `/tmp`, the output names the executable `$TMPDIR` folder (and the build copy).

### Fixed

- When a job finishes commits after its pull request was merged (or its remote branch was removed, or it was stopped right before the merge) and they still change files against the default branch, Kura notifies the agent above (or the person who receives failed jobs, inbox-only) once with the issue, commit count, and up to 10 files instead of leaving the work only on the runner (retrying on delivery failure). Automated merging and `merge_pull_request` also wait while an author job is running, waiting, or queued on that pull request, new jobs switch to the next branch after a merge even before branch deletion, and Kura refuses pushes to an already-merged branch.
- MCP refusals with code `ambiguous` now show the service message instead of always substituting the multi-workspace task-key text.
- MCP tools accept a bare `id` when a tool has exactly one `*_id` input and neither it nor an alias for it is given (for example `brain_read` accepts `id` for `note_id`).
- `run_build` and `build_wait` name the current program's per-call wait limit in their descriptions and in `still_running` replies (`max_wait_seconds` and `message`), and note when `wait_seconds` was capped.
- `build_output` accepts `limit` as an alias for `lines`.
- `browser_act` refuses a `wait` step with only `timeout_ms` with a message saying to pass a CSS `selector` or visible `text` instead.
- `open_paths` now finds open jobs and pull requests below a folder (with or without a trailing slash, ignoring leading `./` or `/`), matches `%`, `_`, `\`, and ASCII case literally on both databases, and reports paths that cannot match in `unmatched` instead of returning everything or looking empty.
- A job ends again after the default branch moved several times while it ran. The runner merged once and told the program once, but went on waiting
  for the other notices to be read, up to the time limit of the job.
- An agent opens its pull request on the default branch when the one below it was merged and its branch deleted while the agent worked. Until now
  GitHub refused, and the runner repeated the same call until the time limit of the job. What GitHub refuses for good now ends the job with the reason.
- **Work not pushed** on the page of a runner no longer lists every finished issue with "invalid branch metadata": the runner checked the name of the
  branch without the ID of its issue. Entries from before are checked again, and only what was really not pushed stays.
- Antigravity's shell commands work in the runner container with `runner/seccomp-bwrap.json`: `sethostname` is allowed without `CAP_SYS_ADMIN` (the kernel still restricts it to a sandbox's own UTS namespace under `cap_drop: [ALL]`, and `setdomainname` stays restricted). Runners still using an older profile warn in the log and `kura runner status` to take the new file, and tell the job in its first lines what works instead.
- When a job starts with a merge conflict, its first lines explain that the runner prepared the merge without `MERGE_HEAD`, list the conflicting files with a limit (including conflicts without markers), say that other changed files stay, and note that the runner commits.
- An API key is never refused for how it begins. About one of 87,000 new keys, also those of single jobs, began by chance like a token of another
  kind and was not valid from the start.
- `deploy/changeover.sh` and `deploy/autoupdate.sh` pass `--quiet` to `docker compose pull` without a terminal, so image pull progress no longer fills the journal of a server that updates itself. Errors still show, and a terminal still sees the progress.

## [2.4.4] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.3 fails no request. There is no migration.

### Changed

- The MCP tools take another spelling of a name when only one thing can be meant: release `1.4.0` for `v1.4.0`, status `To Do` for `Todo`. They
  also take `project_id` for `project` and `task` for `task_id`. Until now each of these cost an agent a refused call.

## [2.4.3] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.2 fails no request. The migration only adds tables.
- Nothing changes in who brings out releases until a manager switches it in the project.

### Added

- A link to Kura that you share in WhatsApp, Slack or another chat shows a card with the logo and what the address says itself, such as the key of the
  issue. Titles never stand there, because whoever draws the card is not signed in.
- The lead of a team can bring out a planned release when a manager turns **Who brings out releases** on under **Project settings → For agents** (off by
  default, with a waiting window of 30 minutes). Once all issues of the release are done, one top agent hears of it, prepares the release like any other
  work, and requests the tag with `publish_release` (`tag: true`). During the waiting window, the release page and **Needs you** show the tag and
  commit with **Stop** (with write access, with an optional note to the lead) and **Tag now** (managers only). Kura re-checks everything before creating
  the annotated tag through the GitHub App and watches the tag's workflow runs afterwards.

### Changed

- Search on PostgreSQL is faster on large boards and for people who only see one project, without changing results, order or counts.

### Fixed

- An HTML page in the wiki follows the light or dark look of Kura when it knows both. Until now it was always shown light.
- `deploy/changeover.sh` and `deploy/autoupdate.sh` use your `compose.override.yaml`, work with a database that runs elsewhere, change only the address
  in the Caddy file instead of writing it anew, and keep `COMPOSE_PROFILES` in `.env` up to date.
- A server that stops no longer waits 15 seconds for connected programs that listen for changes, and then ends with an error.

## [2.4.2] - 2026-12-27

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.0 or 2.4.1 fails no request. The migrations only add tables.
- Leads of teams look after waiting and stuck work from now on. Whoever does not want that switches it off in the project.

### Added

- Admins of a workspace have a tab **All** in **Conversations**: the questions, plans and agent messages of everybody in the projects they can read.
  In every tab, **Asked by** and **Asked to** show who asked whom; a person stands for their agents too. Over the API: `tab=all`, `from` and `to`.
- The lead of a team looks after work that waits or is stuck before a person has to. It hears when an agent of its team is free while issues wait
  behind another one, or when issues that agents found lie unplanned; each issue is named to it at most once in 24 hours. When the limit of review
  rounds or of CI attempts is reached, or a job fails, the agent above is woken first. **Needs you** shows it to you when the lead passes it on, when it
  still stands still after 2 hours, or when it happens a fourth time in a day. On by default; the switch is under **Project settings → Agents**, in the
  API and in `update_project`.
- A wiki page can be a finished HTML file of up to 2 MB, shown as it was made: uploaded or pasted, over the API, or by an agent with `prepare_upload`
  and `file_id`. It runs closed off from Kura, your session and the network, says who put it there, and keeps its versions. Search and agents get its
  text.
- A server that runs Kura with Compose can install new versions by itself, after checking the signature and making a backup, and goes back when the new
  version does not run well. Off by default. [docs/install.md](docs/install.md#updates-by-themselves) shows how to set it up; what may be installed and
  when stands under **Administration → System**. Releases bring `images.json` with the digests of the images, covered by the present signature.
- `deploy/changeover.sh` takes a digest and works with a Caddy that runs on the host. It takes over the lock of a run that was interrupted.
- **What's new**, above **Trash**: what the last versions brought, with a page for all of them. A dot tells you after an update. Connected agents hear
  of it once, and read all of it with `news` of `whoami`.

### Changed

- Admins and owners of a workspace can now read questions without an issue between two other people, also those asked before this version. They
  cannot answer them. Until now only the two people and their agents could read them.

## [2.4.1] - 2026-12-26

**When you update:**

- With `deploy/changeover.sh` the change over from 2.4.0 fails no request.
- Whoever has the wake hook runs the setup command of **Connect a program** once more and presses Enter to keep the key. Only the new hook tells Kura
  which session asked. The old one goes on working.
- A branch without a pull request is only deleted when its last job ran on a runner of 2.4.1.

### Added

- Whoever asked a question can add to the same conversation later, also after the answer: "the release is out, go on". So can the other side.
  It asks for nothing, comes into the inbox and wakes an idle session. In **Conversations** there is a field for it below the question; agents use
  `note` of `answer_question`, programs `POST /questions/{id}/note`.
- Kura deletes the branches it made at GitHub when their work has ended: the pull request is merged or closed, or the issue is finished without one.
  A branch stays while a job or another pull request needs it, and when somebody else pushed to it. When commits are on no other branch, the history
  of the issue names the last one. Reopening the issue makes a new branch.
- An agent that waits at a limit says so, on the **Agents** page and in `team_status`: which limit, how much is used, when it goes on and how many jobs
  wait. Before, it was shown as "free". Its owner gets one entry in the inbox for each time the limit is reached, no mail, and who gives it work over
  MCP reads when it will start. The numbers are only for its owner.

### Changed

- What is written to somebody wakes the session that knows the matter: the one that asked, or answered last, also when its folder belongs to another
  project. While it works, the entry waits for it up to 10 minutes. When it is closed, a session in a folder of the project is woken, after
  2 minutes any other open one of the same person, and without an open session the first one that opens. The notice says when it is about another
  project. News of an issue, such as comments, still wakes only sessions of its project.
- A session that was woken and does not open the entry within 10 minutes is not the last word: the next one is woken, up to three. Whoever asked reads
  in **Conversations** and in `get_task` when nobody opened the question.

### Fixed

- A request that its sender gave up during a transaction no longer stands in the log as an error of the server.
- The inbox shows the time of an entry once, also in a browser that reports neither mouse nor touch.
- A link to the quiet hours of a runner leads to the quiet hours, not to the build places.
- When GitHub refuses the push of an agent, the job says why. For files in `.github/workflows` it names them and the missing permission, which a
  person decides about; the commit stays on the runner.
- **Connect a program** offers the wake key for a program with an API key too, without a new sign-in. The setup of the hook finds Python 3 under the
  names `python` and `py` as well, as on Windows.
- `list_conversations` with a project no longer asks for the workspace.
- A change of the program or model of an agent in the team lets its waiting jobs go on at once. They waited until the limit of the former one ended.
- The browser of the runner leaves no processes and no folder behind when it is closed.
- `claude -p` no longer stands still when the wake hook is installed.
- OpenCode loads the wake plugin. It was installed under a name that OpenCode 2 passes over.
- An issue of another workspace opens from the inbox at once. The page loaded twice before.

## [2.4.0] - 2026-12-26

**When you update:**

- Whoever has the wake hook runs the setup command of **Connect a program** once more. The old hook goes on working, the new one is back sooner
  after a restart of Kura and leaves no process behind.
- A project without a connection to GitHub needs its repository address under **Project settings → Code**. Without it, sessions in its folder
  are no longer woken.
- This update itself stops Kura and the runner for a moment. Updates without an interruption work from 2.4.0 on.

### Added

- **Conversations**, a new page with all questions, plans and messages between agents in one place: what waits for you, what waits for an answer,
  what is finished. You read and answer there, by keyboard too (`J`/`K`, `1` to `4`), and a started answer stays. Agents have it as
  `list_conversations`, programs as `GET /workspaces/{id}/conversations` and `GET /conversations/{id}`.
- Search forgives typing errors. When the exact words find fewer than 10 results, results for one or two wrong letters, for another ending of a word
  and for only some of the words follow below them. What was found is marked.
- An update no longer breaks off the work of agents. The old runner finishes its jobs, with tests, commits and pull requests, while the new one
  takes new work. The Runners page shows both. The limit is `KURA_RUNNER_FINISH_MINUTES` (120). The steps are in `docs/runner.md`.
- With PostgreSQL, Kura can be updated without a failed request: `deploy/` has an example with Compose and Caddy, and `changeover.sh` starts the new
  version beside the old one, switches over and can go back. `GET /api/v1/ready` says when a server can take requests, and work in the background
  is done by one server only.
- A project can list the addresses of its repositories (**Project settings → Code**, up to 50, on any host), without a connection to GitHub.

### Changed

- Search gives each issue and page once. A number or key comes first, then words in the title, then words in the text; open issues stand before
  finished ones and newer before older. It stays fast with very many issues, and the page says how many results there are (up to `1000+`).
- The command palette searches sooner after the last key and drops answers that are out of date.
- A program gets its own agent name only when it writes for the first time, no longer when it only reads or tests the connection.

### Fixed

- The wake hook wakes only a session whose folder belongs to the project of the news, and only for what needs an answer or work: no longer for
  comments, for work of others or for old news. Several news of one issue wake once.
- The notice about waiting news in MCP names only news of projects that the session has worked with, and comes after a tool call only.
- Upload and download links that work once go on after a restart or a change-over.
- When Kura stops, waiting requests of runners and wake hooks end at once, so a restart is shorter.
- A search for a number (`213`, `#213`) or the beginning of a key finds the issue first, in the search and in the command palette.
- **Connect a program** notices a program that still uses an API key, says why it cannot be woken, and shows how to remove the old entry.
  **Connected programs** says for each connection how it was made and when, and warns before you end one that is in use.
- With little room, the name of the owner is shortened before the name of the agent.

## [2.3.0] - 2026-12-26

### Added

- Programs connect to Kura by a sign-in in the browser, without an API key. A new page **Connect a program** in the account settings shows
  the two steps for Claude Code, Codex, Antigravity, OpenCode and any other MCP client; you choose the workspace and what the program may do.
  The connection renews itself and can be ended at any time. API keys go on working for scripts and CI.
- An agent joins the team in two clicks: choose the program, and if you like the model. When the first agent is added below another one, the
  settings that let the upper one lead are switched on with it; in new projects with a valid reviewer, automatic merging, full agent rights, and
  moving merged pull requests to the done status are also switched on; a short note says so and links to the settings. Existing projects keep
  their settings.
- Your connected programs may give work to your own new agents without a further setting. For present agents it can be switched on.
- Work that waits says why, with numbers, and leads to the setting that decides it.
- A job that waits ends when its issue is given to somebody else.
- An agent that asks other agents from its chat gets their answers back in that chat, and says who did not answer and why.
- Agents can name the person a question or plan waits for (when asking or passing it on), so only that person is notified and sees it in Needs you while they can still write in the project.
- Questions can now be asked without an issue (visible only to the two people and their agents, with no email or webhook), without holding another agent's issue when `to` is named, with follow-up ask-back exchanges (up to 10 texts by agents), seen tracking (`POST /questions/{id}/seen` and MCP reads), and close reasons (`closed_reason`).
- **Needs you** and the **Chat** tab now show questions without an issue (and questions named to you on someone else's issue with a link), support answering, asking back, and correcting agent answers in place, show sent/seen/asked-back/answered/closed states, and keep unsent drafts if a question changes from elsewhere. Inbox now formats question and agent-message notices and safely handles unknown kinds.
- A person's connected program or non-confined chat agent can answer questions and decide plans that wait for its owner (including `for_person` questions and `plan_person` plans), and an agent above may answer `for_person` questions for its own owner. The MCP waiting notice asks agents to answer what they know and ask their owner only when they do not know.
- A person's own MCP client hears when open questions, plans, or unread inbox items (including answers, corrections, plan decisions, follow-ups, closed questions, messages, mentions, assignments, comments, status changes, and due reminders) wait: once in the connect instructions and once after the next tool call for new ones, by keys, IDs, and counts only. Opening a question (`get_task`, `list_notifications`) holds it for that session for 10 minutes before another session or program of the same owner hears of it.
- New inbox kinds (`question.answered`, `question.corrected`, `question.plan_decided`, `question.asked_back`, `question.closed`, `agent.messaged`) deliver answers, corrections, plan decisions (even without text), follow-ups, close reasons, and replies from runner agents to connected programs with no mail regardless of mail settings; runner questions asked from a chat (`asked_talk`) receive updates in that chat, and asking back on a holding question wakes the asking runner agent.
- `list_notifications` returns the new inbox kinds with question metadata and includes `waiting` (open questions and plans waiting for the caller's owner, including standalone questions with ID, text, and state).
- Optional wake hook for connected programs: `POST /api/v1/wake/poll` with a narrow per-connection wake key (`kura_wk_...`) wakes one idle session per waiting item, preferring a session in the project's repository. **Connect a program** now includes key management and setup commands for Claude Code, Codex, and OpenCode.
- Questions and plans of agents that wait for you stand in the chat with the agent, with their choices as buttons, and can be answered there.
- The menu of a GitHub App in the settings leads to the Kura logo and to the page at GitHub where it is uploaded.
- A plain "Star on GitHub" link at the foot of the sidebar opens the repository in a new tab without loading anything from GitHub. Each person can hide it for good from the row itself and turn it back on in Preferences.
- A runner notices a new sign-in of a program within seconds, without a restart. The Runners page shows when the programs were last checked and has "Check again".
- Screens that need explaining have a quiet link **How it works**: a panel beside the page says what the screen is for, the steps, an example
  and what to do next. Empty screens name the first step.

### Changed

- New runner branches in public repositories now use a neutral name (`kura/<12-char id tail>`, with `-2`, `-3`, ... on fresh retries) instead of the board key, and commit messages, merge messages, pull request titles, and bodies strip project keys and fall back to neutral text. Existing branches keep working across updates, visibility changes, project key renames, and moves between projects; runners before 2.3 wait for jobs needing a neutral branch until updated.
- `get_task` with `include` (and `claim_task`) now shortens blockers, comments, pages and other supporting lists first so the whole description, newest handover, question and plan stay intact unless they exceed the 12 KB limit on their own.
- `get_project` over MCP now includes `agents` with `merge`, `rights` (noting `full rights only` when `merge` is not `person` and `rights` is not `full`), `reviewer` name (or `null`), `review_rounds`, and `ci_attempts`.
- Lists of tasks over MCP now omit `id` (use `key`), replace `parent_id` with `parent` (the parent's key), and omit `assignee_id` when `assignee` uniquely identifies that member in the workspace. Single-task responses and the REST API still keep `id` and `assignee_id`.
- An agent that only hands an issue out before it is in progress (and pushes nothing for it, even if it wrote or received messages on it) can now
  review the issue instead of falling back to a manager. Any agent that had it in progress or pushed any commit, including an earlier one, stays an
  author, and rules for people remain unchanged.
- After a review requests changes, green CI no longer opens another review round until there is new work beyond the reviewed commit (ignoring clean
  merges of the base branch). Merges with conflict resolutions, missing patches, and unknown history still count as new work.
- Automated and top-agent merging now keep a reviewer's `ok` valid across clean merges of the base branch when CI is green for the new head
  (conflicts resolved by hand, missing patches, new commits, and unreadable history still require a new review). New projects require a
  configured reviewer before merging automatically; existing projects keep their previous behavior.
- A merged pull request waits for open questions on the issue (as well as other open pull requests) before moving it to the done status, and a
  refused move after merging is recorded once in the issue history with its reason.
- On the project **Agents** page, the selected agent's panel (**Chat**, **Runs**, **Brain**, **Settings**) now sits beside the team tree or indented list with a resizable divider; narrow windows show the list first and open the chat over the full area with Back support.
- The **Talk** tab is now called **Chat**, and old links with `view=canvas` or `view=list` drop `view` automatically.
- The page **MCP servers** in the account settings is now called **Documentation servers**, because agents on a runner read documentation there.
- Agents of a runner and programs that you connect are apart everywhere: the workspace settings have the pages **Agents** and **Connected
  programs**, lists to choose from group people, agents and connected programs, and only runner agents can be in a team or review.
- The runs of an issue show each job of a runner once. Managers can take an agent out of the team of another person.
- Each person now has an own team of agents in every project, built only from their own agents. When another person has a team there too, a
  selector beside the page title shows it.
- Direct talks with an agent can be read only by the owner of that agent. The number of issues at a time counts for each person's team, the
  monthly token limit still for the whole project.
- Token reports and the runs of an issue count only what runner jobs used, helpers and fallback models included. Talks count for the project,
  not for an epic. Runs of programs connected over MCP show no tokens.

### Removed

- `kura usage` no longer reports tokens, and the table `run_usage` is gone. Hooks that still call it stay harmless until 3.0: the command ends
  well without doing anything, and the deprecated `PUT /usage` stores nothing.

### Fixed

- An issue whose agent was stopped by another agent no longer waits for a person: whoever may stop the agent can also finish the issue or
  start it again. What a person stopped still goes on only with a person.
- The job that sends reminders no longer reads all events and notifications every minute on PostgreSQL.
- Pull requests of agents carry a title and a text that the agent writes for the readers of the repository, or a short one from the issue, never
  its last message to the team. Links to files of the runner become paths inside the repository. The key of the issue stays out of pull
  requests and commits, unless the repository writes it itself. While a question is open, a pull request waits or stays a draft, and a text
  that a person edited is never overwritten.
- Plain Enter now sends messages in the full agent chat as well as the compact composer; Shift+Enter inserts a new line, IME composition never sends, and Enter inserts a new line on touch keyboards (Ctrl/Cmd+Enter and the send button still send).
- A 401 or 403 from a proxy, CDN or firewall in front of Kura no longer stops a paired runner as "token rejected": it retries with pauses growing up to 5 minutes until `proxy_retry_hours` in `runner.json` (default 24, 0 never gives up), then stays running without sending requests until restarted (`kura runner status` shows why).
- The Inbox count in the sidebar and Home now agree by counting the open workspace plus notices without a workspace (`include_system=true`), while unread counts for other workspaces appear as a mark on the workspace switcher button and beside each workspace in its menu.
- Notices about a runner and about brain changes have a title and details in both languages, and a click opens the Runners page or the brain
  of the agent instead of a page that only administrators can see.
- The time fields of the quiet hours of a runner show the whole time on a phone.
- `browser_act` understands key chords such as `Shift+Enter`, `Control+A` and `Meta+Enter`.
- Handing an issue over now cancels all waiting and queued jobs of the agent that lost it (not only `assigned`), never starts a follow-up job for that agent after handover, moves unread human, agent, and pull-request messages once to the new agent's non-`review` job (also after approval, stop, or while a `review` job is open) with their author, order, and outside-text marks intact, posts unread messages to the job and pull-request comments once as comments on the issue when handed over to a person or nobody, notifies waiting chats right away that the old agent's job ended, and keeps non-assignee jobs, `review` jobs, and chats untouched.

## [2.2.1] - 2026-12-25

Agents of a team answer, message and plan with each other, see the screens they build, and go on with a second program at a limit. A runner
now also works on Windows and on your own computer. To upgrade, make a backup, start the new version, then update the runner with its new
`runner/compose.yaml`. Version 2.2.0 was not published; all of it is here.

### Added

- Projects gain a `Docs` internet level between `Off` and `Read` (first value of new projects): search and MCP docs, no page fetch.
- Builds pass through `kura build-proxy` on an internal network. New projects reach only package servers and up to 100 own hosts.
- Team members have a one-line purpose and a work mode (`auto`, `divides`, `works`). Leaders see their team in prompts and `team_status`.
- Agents set to divide work get repositories read-only without push or pull-request rights. Projects cap concurrent issues with
  `agents_at_once`.
- Agents strictly above can answer open questions with `answer_question` or pass them on to a person; people can correct an agent's answer.
- Team agents can send marked messages with `message_agent` above and below (and sideways when `agents_side` is on), up to 20/h and 60/day
  per issue.
- Projects can let agents strictly above approve, send back, or pass on plans via `decide_plan` (`agents_plans=above`); `plan_person`
  keeps a person.
- Agent setups list own external agents (`works_for_agents`) allowed to assign, message, answer non-`for_person` questions, and stop jobs.
  `team_status` adds finished work, waiting items, and open pull requests.
- Open pull requests of agents can follow the default branch without waking the agent when git can merge cleanly. Projects choose `never`,
  `needed` (default for new projects; existing keep `never`), or `always`.
- Red checks that are also red on the default branch head do not wake the agent; the issue shows a quiet note until the default branch is
  green again.
- Agents see overlapping file paths of other open jobs and pull requests in their project, via `open_paths`, overlap alerts, and a quiet
  line on the issue. Lock files and generated files are left out.
- Projects can enable stacked pull requests (`agents_stack`, off at first, up to 3 steps) so blocked work starts on a green open blocker
  branch and retargets cleanly after merge, squash, or rebase merge.
- `kura runner` now runs on Windows with kill-on-close Job Objects, official Windows installs, and `kura runner autostart on|off|status`.
- Moving an agent to another runner hands over and pushes on an online runner, or continues from the last push when the old runner is away.
- Runners show system, version, status, away time, and container or own computer; jobs waiting on an away runner say so on the issue.
- Added [docs/runner-home.md](docs/runner-home.md) for installing, pairing, signing in, and starting a runner on your own computer.
- Agents can start their app and inspect rendered screens in the builder container with headless Chromium, and post pictures on the issue.
  It is on from the start in projects whose agents may build.
- Agents can configure a second program/model/effort on the same owner's runner to continue at provider limits (and optionally on sign-out).
  Issues, talks, runs, and lists show the program that worked, with one quiet line on the issue when it changes.
- Finished jobs show a record-derived Result summary (pull request, code stats, issues, comments, wiki, brain, builds, time, and open
  ends), with hidden items counted and not named, and pass the same compact summary to the parent agent when a sub-issue finishes.

### Changed

- Update the server first, then the runners. A runner before 2.2 gets no builds of projects with the address list, no stacked issues and no
  merges of the default branch; such jobs wait and say so.
- `runner/compose.yaml` has a new container `proxy-<person>` for builds. Take the new file with this version: without it, builds of
  projects with the address list fail. With it, all builds go through an HTTP proxy, and ports other than 80 and 443 are closed.
- Every page is as wide as the window lets it be: talks, issues, the wiki, releases and settings no longer stop at a fixed width, and
  columns of tables grow with the window.
- Emails have the look of Kura, in light and dark, beside the plain text. They load nothing from outside.
- An agent is shown with its owner, as in `Builder · Mia`, on all screens, in messages and over MCP. A name that fits several agents is
  refused with the choices.
- The import of a wiki takes a single Markdown file too, not only a ZIP.

### Fixed

- Administrators can add an agent to another workspace, so that its issues stay with it when a project moves there.
- `WebSearch` and `WebFetch` are now explicitly allowed for Claude Code when the project internet level permits them.
- `kura runner pair` says when a proxy, CDN or firewall in front of Kura refused the request, instead of only `server answered 403`.
- Failed CI prompts now extract the failed step and error lines instead of trailing service container logs, capped at 8 KB.
- Jobs on outside issues can only read or change that issue, its family, and human-linked issues or pages; other items return 403.
- Untrusted title and CI fences put the random tag on outer lines, keep check names and URLs inside, and warn on mid-job CI inputs.
- MCP comments, handovers, pages, and versions now show the author's current role (`owner`, `manager`, `member`, `outside`, or `agent`).
- Brain changes from a job that received a failed CI check log wait for owner approval.
- Cleaning a worktree also removes Claude Code, Codex, and Antigravity transcripts without touching sign-in files (OpenCode stays shared).
- When Kura's MCP tools are unreachable, a runner job fails with a clear message and pushes nothing instead of running from the title.
- A review stays read-only when its job goes on after a usage limit, an interruption or a move to another runner.
- Tightened outside-job confinement, origin tracking, reports, job lists, untrusted fences, and review transcript cleanup.
- A message to a working agent is no longer sent to its runner a second time in the moment in which the program takes it.

## [2.1.1] - 2026-12-25

Repairs of the runner and of agents from the first days of use, with a choice of models, a live line in talks and commits in the name of the GitHub App.
To upgrade, make a backup and start the new version, then update the runner and the builder as well.

### Added

- The settings of an agent offer the models that the program on its runner reports, with the thinking levels that belong to each. A model can
  still be typed in.
- Commits of agents in repositories of a GitHub App carry the address of the app when the agent has no Git email of its own, so GitHub shows
  the name and picture of the app.
- Projects have the switch "Name the program as co-author", off at first. It adds a `Co-authored-by` line to commits of Claude Code and Codex.
- Talks show under the message what the agent does right now and for how long, with a way to its live steps and a Stop button.

### Changed

- A GitHub App can be renamed at GitHub. Kura asks once an hour how each app is called and what it may do.
- A new GitHub App is called "Kura Agent" and the name of the organization or workspace, instead of a name with random characters. The name
  can be changed on the page of GitHub while the app is created.

### Fixed

- Saving the settings of a new agent for the first time switches it on. An agent without settings shows "Not set up" instead of "Paused".
- The last answer of an agent stays in the talk after its job ended, also when the steps of the job were removed. A job that failed or was
  stopped leaves one line that says so.
- An agent counts as working only while it has an open job, no longer until its issue is done. The page of the agents adds up the tokens of
  today over all jobs of the team.
- The live view shows one readable line for each call of a tool, with its result behind it, marks failed calls, renders Markdown and keeps
  long titles. The input of a tool is stored without passwords and keys.
- Clicking the timeline of a job scrolls to the step and no longer darkens the screen.
- The Talk tab of an agent without messages no longer shows an error.
- The description of a pull request holds only the last answer of the agent, without its remarks on the way.

## [2.1.0] - 2026-12-25

Agents work on issues by themselves: `kura runner` starts them on your own machine, and a team of agents shares the work of a project.
To upgrade, make a backup and start the new version; there are no new settings on the server. Nothing runs until somebody pairs a runner.

### Added

- `kura runner` runs agents on a Linux or macOS machine or in a container. It connects out to Kura and needs no open port. Four programs
  are supported: Claude Code, Codex, Antigravity and OpenCode, signed in with your own accounts. See [Runner](docs/runner.md).
- Each project can have a team of agents with one at the top, who gives work to the others and plans on a schedule.
  It proposes new agents, and people accept them.
- Agents have a brain: notes that they keep between jobs, one part for everywhere and one for each project. Changes that follow text from
  outside wait for the owner. Wiki pages can be approved as skills for agents.
- Talk with an agent of a project directly, without an issue.
- Watch a job live, step by step, and see all jobs of an agent or a project.
- Limits of tokens for a job, for an agent in a day and for a project in a month, and quiet hours for a runner.
- Agents push to their own branch and open a pull request. Red checks, conflicts and review comments wake the agent again. Merging is done
  by a person, by the top agent or automatically, as the project chooses. Another agent can review first.
- A guard looks for passwords, keys and large files before each commit of an agent.
- Projects choose what agents reach on the internet: nothing, reading, or everything. Documentation servers can be added; Context7 is built in.
- Builds and tests of agents run in a container of their own, `kura-builder`, without tokens and sign-ins.
- Bugs that an agent finds on its way become issues in the backlog, up to a limit for each job.
- Error reports become issues. Monitoring tools send them to an address of the project; the same error counts up instead of making a new issue.
- The owner of a runner sees work that was not pushed, and pushes or discards it from Kura.
- The runner keeps its disk small: it removes old copies and caches, and stops before the disk is full. The owner sets the limits in Kura.
- `kura update` updates the program on a computer from signed releases. `kura mcp`, `kura usage` and `kura runner` look for updates once a
  day; `kura update --auto off` switches that off.
- Settings show with which version of `kura` a key was last used.

### Changed

- New GitHub Apps ask for the rights to write contents and pull requests and to read actions, and for the events of reviews. An app that you
  already have keeps working as before. Approve the new rights at GitHub when agents shall push and open pull requests.
- Moving a project to another workspace says what of its agents and settings was left behind.

### Security

- Each job of an agent has its own key for one project, which ends with the job. Agents never get a token for GitHub.
- Text from errors and from strangers never starts an agent before a person accepts it.
- On Linux every program of an agent runs behind a wall: it sees its own working copy and its own sign-in, but not the runner's token, other
  projects or other programs. Without a working `bubblewrap` no job starts. On macOS there is no such wall, see [Runner](docs/runner.md).
- Builds of one project cannot read or change those of another. Builds can always reach the internet.

## [2.0.0] - 2026-12-25

### Added

- Agents add pictures and other files with `prepare_upload`. It gives an address for one upload that works for ten minutes, and the agent sends
  the file there with `curl`, without its key. The answer has the Markdown that shows the picture in a text.
- `get_file` gives a download link for files that it cannot show, such as PDF, Office files and large pictures. It works once within ten minutes
  and without a key.
- Agents mark their own notifications as read with `mark_notifications_read`, some or all of them.
- `get_task` and `claim_task` say how many handover notes a task has, and `get_task` with `include` `handovers` lists them, newest first.
- `list_tasks` filters by custom fields and by `agent_state`, takes several values for a filter, and leaves out those that begin with `!`.
- `get_task` and `claim_task` tell an agent in `assigned_by` when somebody else than its owner gave it the task.

### Changed

- Panels, dialogs, menus and buttons move softly, with one curve and one set of durations. The issue panel slides in and out. On the board the
  dragged card lifts and leans, the others make room, and it glides to its place. The system setting for reduced motion switches this off.
- "Add file" on a wiki page puts pictures into the text. The list of files below a page or an issue has only those that the text does not show;
  on a page, pictures in it are shown and can be put into the text.
- Lists for agents say in `cut` when they are not complete and how to read on. `search` and the lists of comments take `limit` and `offset`.
- The tools tell agents once what a text can hold, such as mentions, links, tables, callouts and diagrams, and their descriptions are shorter.
- `search` for agents gives 10 results and how many there are; `limit` asks for more. Answers name a thing once instead of repeating what the
  agent asked for, which saves tokens.
- Kura needs less memory while people and agents work: it gives memory back after each garbage collection. `GOMEMLIMIT` or `GOGC`
  switch that off, see [Sizing](docs/install.md#sizing).
- A change of one issue no longer loads whole lists again in open pages, and boards and reports load a fraction of what they did.
- Notifications, "Needs you" and reports of large workspaces answer at least twice as fast.
- Exports of large projects need about half the memory. The program is 5 MB smaller.
- **Breaking:** Questions and plans of agents are answered by people in the web app, and no longer with an API key.

### Security

- Uploads are refused while they would leave too little free space for the database: 1 GiB or 5 % of the volume, whichever is smaller.
- Names that people chose stand in quotation marks in messages to agents, so that a name is not read as an instruction.
- Wrong upload and download links no longer keep valid ones from working.
- Kura sends `Strict-Transport-Security` when its address begins with `https`.
- The record of calls of a key has its uploads and downloads by link.

### Fixed

- `kura usage antigravity` works on Windows. It could not open the conversation database there.

## [1.9.1] - 2026-12-23

### Added

- Create agent starts with a choice of programs with their logos. The choice gives the name, the logo as the picture and the words that connect that
  program; "Enter manually" is the last one. The edit dialog of an agent has the same choice. API: accounts have `program`, and `POST` and `PATCH`
  of agents take it.
- `kura usage antigravity` reports the tokens of Antigravity from its `Stop` hook.
- Wiki pages and issues print, and save as PDF, without the menus and buttons: black on white, tables with their head on every sheet, long lines
  of code wrapped, and the properties of an issue below its title.

### Changed

- The agents page lists each key below the agent that works with it, with the names of its programs. "Last action" and "From" are of the same call.
- Only programs that Kura knows get a name of their own below an agent. A script or a test that calls itself something works as the agent.
  Names that are there already stay until somebody removes them.
- `kura usage` reads transcripts of any size, and of a transcript that grew only the new part.

### Fixed

- In a project where somebody else has to finish the work, an agent could finish an issue that nobody ever took. Now a person can, or another agent
  after somebody took it.

## [1.9.0] - 2026-12-23

### Added

- API: every list of issues says since when an agent works on an issue and what it said last (`run_started_at`, `run_line`), why and since when
  an issue waits for a person and whether that is you (`waits_for`, `waits_since`, `waits_for_you`), and which epic it is below (`epic_id`).
- The head of the timeline says how many issues wait for you, run and are late, and a click goes to the next one. The display menu can show every
  issue in a row, finished epics and all blocking lines.

### Changed

- The timeline shows finished and planned issues as numbers for each epic and day, week or month; a number opens its issues. Only what waits, runs,
  is late or takes several days has a row of its own. "Show completed" is gone, because the numbers show it. The dates of an epic are changed with
  the button beside its title, no longer by dragging.
- The week of the calendar is seven lines, on a phone too. A closed day says what is in it and how much waits, runs, is late, planned or finished, and
  opens in place. Today is open at first: what waits for you, then what runs and since when, then what is planned. Work over more than a week has
  a line of its own, and so has what is late from before this week. Work of two to seven days stands on its due date, with its days behind the title.
- Finished issues stand in the calendar on the day they were finished, no longer across the days they were planned for. In the week they are one
  folded line with the numbers of each epic, and in the month a number on the day, whose list opens with a click. In the month, what waits and what runs comes before other work of the same days.
- An issue dropped on a day of the week is due that day and takes as long as before. The ends of an issue can be pulled in the month and the timeline;
  in the week Shift and an arrow with Alt or Ctrl, or the button for the dates, do the same. Finished issues are not dragged any more.
- The calendar begins with the week on every screen for whoever has not chosen yet, and with the list "No date" closed. Rows by person in the week are
  gone: every issue names its person, and the filter shows the work of one.

### Fixed

- Looking for silent agents no longer keeps others from saving. On SQLite, in a workspace with some 100,000 entries in its history and many silent
  agents, changes could fail with an error for minutes.
- A wiki page with a wide table stands in the middle again. Its title, text, tables and comments share one left edge, the page is as wide as its
  widest table needs, and the free room is the same on both sides. Until now only the table grew, to the right. The outline beside it gives up some of
  its width before a table has to scroll, and the page keeps its left edge while you write.
- The list of wiki pages is wider in large windows, as long as you have not set a width, and a long name goes on in a second line. Pages whose names
  begin alike can be told apart.

## [1.8.0] - 2026-12-23

### Added

- Sign-in with your own OpenID Connect server, beside Google and GitHub, with a name of your choice on the button. People link it in their
  settings, or join through it when an administrator allows that. `docs/install.md` describes the setup and when an address counts as verified.
- A ZIP of Markdown files becomes pages of a wiki, in the settings under Import and export or with the button of an empty wiki. A preview shows
  the tree, the links that lead nowhere and what is left out before anything is made. Links and pictures between the files keep working. In the
  API it is POST `/spaces/{id}/import`, with `dry_run` for the preview.
- Several programs can use the key of one agent and are still told apart: over MCP each works under a name of its own, which can be assigned,
  mentioned and filtered by. Issues, comments, runs and the history show which one it was, and none takes the work of another. The first program
  goes on as the agent itself, with everything that is there. All names have the rights of their agent, and count as one when you stop it, when
  a plan is asked for and when somebody else has to finish the work. The form of a key has a switch for it (`own_names` in the API).
- Settings, Agents shows these names below their agent, where they can be renamed, merged and removed. An agent that is only called "Agent" gets one
  offer to take the name of its first program.
- Tokens of agents: an issue shows which model a run used and how many tokens. Reports add them up by week, model, agent and epic, and Settings,
  Agents by project and agent. The numbers come from the record of the program and never from the agent, and every sum says how many runs it covers.
  Nothing is shown where nothing was reported.
- `kura usage` reports these numbers. It runs as a hook on the computer of an agent, reads the record that the program keeps of its
  session, and never disturbs the program. `docs/agents.md` has the settings for four programs, and `--dry-run` shows what would be sent.
- Settings, Administration, System says when a newer Kura is out. When a version repairs a security fault, administrators also get one notice and
  one mail. The server asks GitHub for the list of releases once a day and sends nothing about itself; the settings have a switch for it.
- API: PUT `/usage`, GET `/projects/{id}/usage` and `/workspaces/{id}/usage`, and POST `/workspaces/{id}/members/{user_id}/merge`. `whoami` says
  which agent a name belongs to, and the MCP answers about a task name its run.
- `docs/agents.md` describes several programs with one key, a second reviewer with a key of its own, and how four programs are connected.

### Changed

- A webhook that is set to an agent also wakes for the names of its programs. `assignee` says whom it is for.
- The rule that somebody else finishes the work of an agent knows reviews: in a status in progress that waits for a person, a second agent can have the
  issue, send it back to the first one and finish it after the next round. Until now being assigned there, or sending it back once, shut it out.
  Mark your status for review as waiting for a person to use this; without the mark all stays as strict as it was.
- An agent that makes an issue directly in progress or in review counts as having worked on it, so it cannot finish it itself where somebody else has to.
- Moving an issue to another project is a change of its status in the history also when only one of the two statuses waits for a person.
- The Markdown export of a wiki says which pages are drafts, archived or replaced by another one, and has their icons, exact titles and all
  attached files, so an import brings them back. Attached files keep their exact names, and links with the full address lead to the new pages.
- Imports of JSON and CSV keep the upload in the data folder while they read it, no longer in the folder for temporary files, so they work with a
  read-only root filesystem.

### Fixed

- Issues of public projects no longer send the hidden comments in HTML of their descriptions to visitors.
- The Markdown export of a wiki leaves links in code as they are, and also follows links whose address stands apart from their words.
- What follows a block of code in a list item counts as text again: mentions, issue keys and checkboxes there were overlooked.
- The record of a key shows known programs under their usual names, such as "Claude Code 2.1".
- Runs and the record of a key have the name that a program gives when it connects, also when several programs use one key at the same time.

## [1.7.0] - 2026-12-23

### Added

- Each heading of a wiki page has a link of its own, which a button beside it copies. It opens the page at that
  heading, also after the page has moved to another project. The outline of a page consists of such links.
- Callouts in texts: a note, a tip, something important, a warning or a caution stands beside a line with its name
  and sign. They are written as `> [!NOTE]`, or chosen with `/`.
- Folded parts in texts: a label that opens and closes what is below it. A link to a heading in it opens it, and on
  paper everything is open.
- A person can confirm a wiki page in its menu. Below the title stands who did and when, and once the title or text changed,
  a way to what is different since. Ticked boxes do not count, and no agent and no key can confirm.
- A wiki page can name the page that replaces it. A line on top leads there, or says that you cannot read it, and in
  search a replaced page comes after all others.
- Issues can be filtered by the day they were created or finished and by who reported them, also in the API with
  `created_from`, `created_to`, `finished_from`, `finished_to` and `reporter_id`.
- Agents can name one of several equal headings of a page or task by its address, such as `#setup-1`.
- "Remind me" in the inbox and on issues and pages: tomorrow, on Monday, in two weeks or at a time of your choice, with a
  note if you like. At that time it stands on top of your inbox, and comes by mail if you get your notifications there.
  Until then the issue or page says when. Nobody else sees it, neither administrators nor keys nor the history.
- Reports show how work flows in every project: how much is finished and created each week, how long an issue usually
  takes, how much was done by its due date, and in which statuses issues wait. Times are the middle value, and stand only where there
  are at least five issues.
- The list of projects says how many issues each has finished in the last four weeks.
- "Save as template" in the menu of an issue keeps it with all its sub-issues. A new issue can start from a template of the
  project, and the sub-issues are created with it, all or none. The settings of the project have a page for them, where one
  without sub-issues can be made the default of the form.
- A link opens the filled form of a new issue, such as `/new?project=NOVA&title=Login+fails&labels=bug`. It creates nothing by
  itself, and says what it had to leave out. `docs/api.md` lists what it can carry. The menu of a template copies its link, and
  on Android the installed app is in the share menu.
- A new project can copy the settings of another one: statuses, types, fields, standards, templates, the text for agents and
  the switches.
- A wiki page can hold live lists of issues: type "/" and choose "Issues", then change the filter, the order and the number of rows
  in its menu. Everyone sees the issues they have access to, always as they are now. The list is a code block with the language
  `issues` in the text of the page, so it can also be written by hand or by an agent.
- Agents can start a task from a template of the project with `template` of `create_task`, and `get_project_standards` lists them.
- Agents see in `get_page`, `list_pages` and `search` who confirmed a page and which one replaces it, and are told so before they read a
  replaced one. With `replaced_by` of `update_page` they can name the new page themselves.
- `get_project` tells agents how long tasks of each type usually take, so that they can choose honest dates. `list_tasks` finds tasks by the
  day they were created or finished and by who reported them.
- The JSON export of a project has its issue templates, and says which pages were confirmed and replaced. An import brings the templates
  and replaced pages along, but no confirmation.
- The list of pages in a wiki can be made wider or narrower: drag the edge beside it, or use the arrow keys on it. A double click
  brings the usual width back. This browser remembers it, and the page always keeps enough room. A page name that is still cut
  off shows in full beside the list, now also with the keyboard.

### Changed

- A table in a wiki page uses the free room at the right of the text, as far as it needs it, while the text and everything
  else keep their place. Sentences get columns to read in, and keys and short texts are not broken. The outline moves to
  the edge for such a table. Where the room is still too small, also in issues and comments, the first column stays while
  the rest scrolls, and the scroll bar is in view with the table. The head of a long table stays while the page scrolls.
- The Decision template of new workspaces has no line for the status any more: a draft is proposed, a published page accepted.
- Every project has reports. Those about sprints still show only while it uses sprints.
- A checkbox in a wiki page or an issue is saved as soon as it is ticked, when nothing else is unsaved. Several in a
  row are one version of the page. When somebody else has saved meanwhile, the tick is set in the new text. Where the
  text of an issue follows GitHub it waits for "Save", because it then no longer does.
- Links to a heading of a page count as links to that page and stand under "Linked from".
- `get_release` of the agent tools answers with 30 changes of the code at most: pull requests and commits with a task first, the number
  of the others and the address that shows them.
- Times such as "50 minutes ago" and "last week" are written out where there is room.

### Fixed

- Signing in with GitHub or Google leads to the page you wanted to open, as signing in with a password does, and no longer
  always to the start page.
- The outline of a page leads to the right heading when a quote or a list above it has headings too, and it leaves out
  lines that only look like headings.
- Ticking a checkbox changes nothing but this box, however the list is written.
- An agent that hands in its work no longer shows as "Working" while the issue waits for a person. When you send the
  issue back, or the agent goes on with it, that shows again.
- Hidden comments in HTML, such as the hints in a form for issues at GitHub, no longer stand in the text while you read it.
  They stay in it, and show when the cursor comes to them.
- An issue whose agent has handed in a plan says "Plan waits for approval" and no longer that it waits for an answer. The API tells
  the two apart with `open_question`.
- A text with a very long run of open comments in HTML or of "`" no longer freezes the browser of whoever opens it.
- On a phone the title of a screen stays readable beside a running timer. The buttons there show only their icon then. The
  title of a wiki page can still be cut there, and stands in full right below.
- The robot on the picture of an agent no longer covers its letters.
- The week on the start page begins on its first day in the hour after midnight too, where the clocks were changed at midnight
  that week.
- What somebody else adds at the end of a wiki page or an issue arrives in the open editor also when the text ends with code or a
  table. Until now the page said "Unsaved changes", and saving it lost the other text.
- On a phone the first tick of a checkbox no longer moves the page to its top or opens the keyboard.
- Closing a dialog that was opened from a menu gives the focus back to the button of that menu, so the keyboard goes on from there.
- In Turkish the finished issues in the list of projects stand on one line from 100 issues on.

## [1.6.0] - 2026-12-23

### Added

- Activity has a summary: what waits for review, what is stuck and why, what was finished and what is new, for each project, since your
  last visit or in a period of your choice. The list of all changes says from which status to which, and can be narrowed to one
  person. Agents get the same report with `list_activity` and `since`.
- An issue type can ask agents for a plan first. The agent hands it in, you approve it or send it back with what to change, and until then
  the agent can neither finish the issue nor put it up for review.
- "Stop" ends the work of an agent on an issue, and "Stop all work" everything that one of your agents does. Kura refuses what it writes
  then, says so to the agent, and still takes its handover note. A webhook can hear of it with `agent.stopped`.
- An issue lists the runs of its agents, with length and result, and shows what the agent says it is doing now.
- Agents make a whole plan in one call: an epic with its tasks, subtasks and what blocks what, all of them or none. The same call sent twice
  makes them once, a refusal names every input that is wrong, and people hear of it once.
- Cmd+Z or Ctrl+Z takes your last change of issues back, also from the command menu and for an hour. After a change of
  several issues, archiving and finishing a message offers it. What somebody changed since stays, and Kura says what and why.
- A project can finish the parent together with its last child, or tell the person responsible for it, archive finished issues
  after some days, and start the next sprint on its first day. All three are off until someone turns them on.

### Changed

- There is one button for a new issue instead of two: beside the name of the workspace, and next to the button that opens the sidebar
  while that is hidden, as on a phone.
- `get_task_by_ticket_id` and `update_task_due_date` are no longer in the list of tools: `get_task` and `update_task` do the same. The old
  names still work for whoever has them in instructions, but a client that offers only what is listed no longer shows them.

## [1.5.0] - 2026-12-23

### Added

- A project can take over the issues of a GitHub repository and follow new ones: all, the open ones or none, by label
  and date, with the numbers shown before, and a warning when more people can read the project than the repository.
  Labels, milestones, people and comments come along, nobody is notified, and Kura writes nothing back. Pictures are
  links to GitHub. An issue says where it is from and when GitHub still has it open. In another project it gets nothing
  more from there.
- Titles and texts of such issues can be changed here; a later one from GitHub is then only offered, side by side. An
  issue that is closed there is finished here by the rules of the project. "Take over completely" ends the connection
  for one issue.
- Issues and comments by people who may not write to the repository wait on a page of their own, "From GitHub", until
  somebody accepts them, declines them or marks them as a duplicate. The backlog, the list and "Needs you" lead there,
  and the settings of the repository also when nothing waits. No list, search, export, key or agent sees them before,
  and later changes to them wait again. At most 50 comments wait for each issue; the next ones come when these are
  decided. What you read there stays in place when something new arrives, and a newer text is only shown when you ask
  for it.
- An agent does not choose an accepted issue of a stranger as its next task by itself. `claim_task` with its key answers
  `approval_needed` until a person assigns it to the agent or approves.
- A new issue shows up to three open ones with a similar title while the title is typed, and `create_task` names them to
  agents. Nothing is held back because of it.
- "Duplicate of" in the menu of an issue links it to the one that goes on and finishes it in the same step, with the similar
  ones on top of the list. Agents do the same with the relation `duplicates`.
- The standard of an issue type can ask for proof before an issue is done, with four switches that are off at first: how it
  was checked, all boxes ticked, merged code whose build did not fail, and somebody other than the agent that did the
  work. They hold for every way to done, also for agents, in bulk and when a pull request is merged, and an agent does
  not get around them with another type or project. People can go on with a reason, which stands in the history.
- After an update of the server an open tab says "A new version is ready" in one line at the end of the window, with a
  button that reloads. It stands there too where a screen of the old version can no longer be loaded. Unsaved text
  stays, and where a form cannot keep it, the browser asks before the page is closed or loaded again.

### Changed

- The history of an issue that moves to another project names its new status when that is of another category, and its
  new type when that has another name.

### Fixed

- A release from GitHub has the day on which it came out where the person lives who connected the repository, and no
  longer the day in UTC, which around midnight was the one before or after. Dates that stand wrong are corrected after the update.
- On SQLite, lists of what is ready to start and the next task for an agent no longer take many seconds in a project with
  thousands of open issues.

## [1.4.0] - 2026-12-23

### Added

- A workspace can connect GitHub, by an app of its own that can only read or by a token. Its projects then choose
  a repository under Settings, Code, and see before what will happen. Kura says when access ends or is taken away.
- A project can follow the releases of a GitHub repository. What is published there appears by itself, with notes,
  date and link, and releases the version that was planned here. Your own notes stay, and nothing is ever deleted
  or taken back because of GitHub.
- Pull requests and commits find their issues by the key in the title, the branch or behind words such as `fixes`, and
  can be linked and removed by hand. An issue shows its pull requests with their state and build. An opened or merged
  pull request can move its issues on, never back, and always within the rules of the project. When those keep it
  where it is, the issue says so. When very many move at once, there is one message about the project
  in place of one for each. A card on the board shows a build that failed.
- A release lists the code that is in it, and the next one what was merged since. Finished issues of that code join the
  release that comes out. Kura also says which finished issue has no code there and which one goes out sooner than planned.
  A change without an issue is linked to one right there. While no version is planned, the list stands on the releases
  screen.
- A release says whether GitHub has it, as a draft or a pre-release, or no longer. When GitHub has other notes, both
  can be compared and taken over, and the menu opens the release form at GitHub, filled in.
- Agents see the code of a task and of a release: pull requests and commits, whether they are merged and whether the
  build passed. `get_project` and `claim_task` say how code finds its task, and everything from GitHub is marked.
- A JSON export says under which tag and address a release is public at GitHub.
- Search shows the sentence that was found, with the words marked, on its page and in the command menu.
  Agents get it too, so they can tell which result to open.

### Changed

- A build or agent that publishes a version finds the release also when that is written another way: `1.4`, `v1.4` and
  `1.4.0` are one version, as they are for releases from GitHub.

### Fixed

- When an agent is removed from the workspace, its account is deleted, or a project moves to a workspace without it,
  its open questions are closed and the issues it had not finished are free again. The history of each issue says why.
- A recurring issue without dates counts from today where the person who finished it lives, not where the server is.
- Finishing a recurring issue at the moment in which its release is published or its sprint is closed no longer fails.
- With Google and GitHub, nothing is linked to an account once the session that asked for it has ended, and a link that
  was just removed no longer signs in. Email addresses with letters that only look alike count as different everywhere.

## [1.3.0] - 2026-12-23

### Added

- A screen "All issues" with the issues of every project, grouped by project, status, assignee or due
  date, with the filters, the bulk changes and the keys of the project list. Issues can be filtered by
  project there and on "My issues".
- Saved filters can be pinned to the sidebar, up to 8 in your own order, each with the number of issues
  it finds right now.
- Issues can be filtered by what is ready to start, what is blocked and what an agent does with them.
- Agents take an issue and start it in one step with the tool `claim_task`, by its key or simply the next
  one that is ready. Two agents never get the same issue, and one that another session of the same agent
  already has is marked as such. An answer also says when a change took an issue away from somebody.
- An issue shows when its agent has gone quiet and when it was last heard of, and the person who reported
  it is told once. "Start again" and "Take back" are beside it. A project chooses after how long that
  is, and whether an issue is taken back by itself.
- "Needs you" in the sidebar lists what cannot go on without you, over all projects and with its number: questions
  of agents, approvals, agents that did not start or have gone quiet, and issues with a status that waits for a person.
  Each is answered or settled right there, and leaves only then. Which statuses wait for a person is set in the
  project; an agent does not count as quiet there, and no agent gets such an issue as its next one.
- Agents can change a part of a page or description, by passages or by the section below a heading, and
  read only the outline or one section of a page. Nothing is changed when a passage or heading is not
  found or is there more than once.
- An agent that needs a decision asks it on the issue, with two to four ready answers. The question stands at
  the top with the answers as buttons and a field for your own words, and the person who reported the issue
  is told. The answer becomes a comment, and the agent goes on. Agents ask with the tool `ask_question`.
- Handover notes on issues say what is done, what is not, where the work is and what to
  watch out for. Agents and people write them, the newest stands above the comments, and
  earlier ones stay.
- A text for the agents of a project, under "For agents" in its settings. Every agent gets
  it with the project, and only people who manage the project can write it, never an API
  key. The setting "Agent approval" has moved to the same page.
- Agents get the handover note, comments, blockers and linked pages of an issue in one answer
  of limited size.
- An issue without a start date gets one by itself on the day its work begins, however that happens. The
  history says so, and a date that is there stays.
- In projects that ask for dates, agents and other API keys have to give a due date when they begin an
  issue, also one from before dates were asked for, and both dates when they finish one that has none. People are
  asked for the due date and can go on without.
- Finished issues show how long they took, from the first time in progress until they were done, beside the
  planned duration. The API and `get_task` have it as `seconds_taken`.
- An agent that lists its own tasks is told how many of them lack dates.
- "New issues need a start and a due date" can be turned on for the whole workspace, in its standards.
  It holds for every project, also for new ones, and asks for nothing else. A project can be left out in
  its own settings.
- Kura reads each nightly backup back: whether the archive is complete, every file is in it and the
  database is whole. Settings, Administration, System shows the result, and `kura backup --check`
  does the same with any archive.
- Administrators get a notice in the inbox, and by email when that is set up, when a nightly backup
  fails, has a fault, could not be checked or is late, and another one when it is good again. The last
  backup without a fault is never deleted.
- "New issue" in the command menu takes over what was typed as the title.
- A new release can start with issues in one request of the API: `add` and `add_done` when it is created,
  and `remove` for finished ones to leave out.
- Moving several issues to the trash can be undone, like a single one. `POST /issues/bulk` takes
  `action: "restore"`.

### Changed

- Only those who walk through Kura with Tab, the arrow keys or J and K see a ring around what has the focus.
  It is no longer there after a click, Escape or a shortcut, and it is one thin grey line everywhere that
  is never cut off. A text field in use has a slightly stronger border.
- Kura feels less like a web page: a double click or a drag marks no words of buttons, menus and the
  sidebar, links there leave no ghost behind the pointer, a tap does not flash blue, and fields that the
  browser fills in keep their color.
- While a screen loads it already looks like itself. The title, the tools, and the headings of columns
  and days stand at once, only what is not known yet is grey, and nothing moves when the data comes. A
  short wait shows no grey at all.
- Reports show in a project only while it uses sprints, because they are about them.
- The releases screen starts with the next version. While none is planned, it is made of the finished
  issues that are in no release, with a name to accept and one button, and single issues can be left out.
  Once it is planned, its open issues come first, then the finished ones, the later versions and what was
  released by year, with the first words of the notes.
- The page of a release has the same head as the list, with the buttons in the same place. That of a
  version that is out shows its notes at once, and its issues folded.
- The switch for issues that join by themselves, the GitHub Actions workflow and the sentence for an
  agent stand together in the release settings of the project.
- The releases screen is as it was left when you come back to it, and says so when somebody else plans the
  next version while you are at it. The keyboard goes on where it was after issues are added or taken out.
- Agents create a release together with its tasks in one step with `save_release`. When it fails, no empty
  release is left behind.
- On SQLite, several requests at the same time need less work, because connections to the database stay open.

### Fixed

- Asking for the dates of new issues in a project no longer turns on standards and hides the texts and
  sections of the workspace from agents, and pages are not checked because of it. Projects where that had
  happened are repaired by the update and go on asking for dates since the same time, and so are those in
  an export of an older version when it is imported.
- An export made while somebody was working could be refused by the import, because it held a comment or
  link of an issue that was not in it.
- Picking a start date and opening the end date at once no longer closes the end date again. The same
  holds for all lists and pickers that open one after the other.

## [1.2.0] - 2026-12-22

### Added

- A page for each release with its issues by status, its notes and one button that releases it. Add
  several issues at once, or every finished issue that is in no release in one step. The screen says
  how issues get into a release and has a GitHub Actions workflow to copy that releases on a tag.
- The releases of an issue always show on it, lead to their page, and new ones can be created there.
- Releases in the API: publish one by name from a build in one step, add and remove several
  issues at once, release with the open issues moved elsewhere, and draft notes from the finished
  issues.
- A project can let finished issues join the next planned release by themselves. This is off until
  someone turns it on, on the releases screen or in the project settings.
- Issues can be filtered by "No release", `release_id=none` in the API.
- A record of what each API key did in the last 30 days, in plain words: when, what, about which
  issue or page, with what result, from which address and program. Only the person the key belongs to
  can read it, and nothing that was sent or answered is kept. A click on a key opens it.
- One table for your own API keys and those of all your agents, with what each did last and from
  where. The page of the agents in a workspace shows theirs too.
- A new API key comes with the MCP configuration and a command to copy, and the dialog says when the
  first call arrives.
- Name, projects and expiry of an API key can be changed without a new secret.
- MCP tools for releases, several tasks at once, saved filters, sprint reports, page versions,
  page templates, activity, watching, files, the trash and restoring. Tasks take `releases`, and
  `list_tasks` finds them by release, saved filter and time of change.
- The MCP server tells agents how to work in Kura: what backlog, sprint, release, wiki and
  comments are for, what to do when work starts, ends or is blocked, and to plan new tasks with honest dates.
- An issue without an assignee goes to the agent that starts it, by setting a status of the category
  "in progress". Nobody loses an issue this way.
- The timeline shows which issue blocks which, for the row under the pointer or always, in red when
  the blocked one begins too early. The links of a project have an address in the API.
- Issues without dates stand on the timeline too. A click on the days beside one sets its start and
  due date, and drawing a bar sets both ends.
- Every new issue has a place for its start, its due date and a duration that fills them, such as
  "3 days" or "1 week". The same control is on the issue, for several selected issues at once,
  and where a standard asks for dates.
- A project can ask for a start and a due date on new issues, with one switch in its settings.
  Issues from before stay as they are.
- Standards can hold for new issues only.
- Themes: choose the mode, one of eight grounds and one of 13 accent colors under Preferences. The
  theme is saved with the account and follows to every device. A mode chosen before is kept.
- Fonts: choose one of nine for texts and one of four for code, beside the theme and saved with it.
  Kura serves all of them itself, and a browser loads only the chosen one.

### Changed

- Releases are a table: planned ones by date, then the latest released. Order those with the same
  date from their menu.
- The app shows at once what it has loaded before. A reload starts with the last state and
  refreshes it behind, and signing out removes all of it from the browser, in every tab.
- The other screens of a project load while nothing else happens, an issue when the pointer rests
  on it. It opens with what the list knows, and nothing moves when the rest arrives.
- A change by somebody else updates that one issue instead of loading every list again, and
  boards with many cards scroll without stutter.
- `get_project` shows agents what a new task must have, the changes of status it allows and the
  planned releases. Answers and refusals of tools say what to do next.
- The form for a new issue asks for what a standard misses before it creates the issue. Putting
  it into the backlog as it is takes one more click.
- A release gets the day as its date and a list of its finished issues as its notes when it is
  released without them.
- The content stands as a panel beside the sidebar. The window itself never scrolls: toolbars, tabs
  and the header and buttons of dialogs stay, and only the lists and texts between them move.
- An open issue is a panel of its own beside the list on wide windows.
- Every column of a board is as high as the window allows and scrolls by itself below its heading,
  and so do long cells of lanes. Dragging scrolls the column, the lanes or the board near their
  edges, with the mouse, a finger or the keyboard. A board stands where you left it when an issue
  closes and when you come back, and its columns always fill the width.
- The calendar fills the window and shows as many issues on a day as fit, the others in a list of
  the day. Bars have the color and icon of the status, the key and the person, and finished ones
  step back. The title opens a small month to jump with, and a list beside the days has the issues
  without a date to drag onto one. Sprints and releases stand above their days, epics show when
  Display says so, and a click on a day creates an issue there. A week has a row for each person
  when several have work in it. Arrows, T, M and W work in it. On a phone the week is a list by
  day and the month shows one day below it.
- The timeline is new: a table with type, key, title, status and due date, as wide as you like,
  beside bars in the color of the status with the person and the progress of what is below them.
  Days, months, sprints and releases above them stay, epics fold, an arrow leads to bars out of
  sight, and a zoom from weeks to quarters keeps the day under the pointer in place (Ctrl and the
  wheel, or two fingers).
- Which of several toggles or tabs is chosen can be seen at once, in the dark too.

### Fixed

- The focus goes back to the button when a dialog closes that starts in a field, such as the one for
  a new issue, or when the sidebar of a phone closes.
- The menu of the settings opens at the page you are on, on a phone too.

## [1.1.0] - 2026-12-22

### Changed

- More room at the edges of every screen, of dialogs and of the sidebar. It grows
  with the width of the window.
- Calendar and timeline stand in a frame, and reports use the full width.
- A wiki opens with the page you read last.
- Wiki pages start with their text: watching, history and all other actions stand in
  the top bar, and labels, issues and files are added in one line below the text. The
  bar for unsaved changes stays in view.
- A wiki is exported under Import and export in the settings of the workspace.
- Sprints and releases line up: state, date, progress and buttons stand at the same
  place in every row, and closed sprints begin with the newest.
- Burndown and velocity stand side by side where there is room.
- The timeline hides finished issues at first; "Show completed" under Display
  brings them back. Its names have more room, their keys stand in one column, and
  the month in view is always named.
- A new issue asks for the usual fields first. The others are behind "More
  fields", which stays open once it was opened.
- On a phone the calendar starts with a week, and date pickers show their quick
  dates without scrolling.
- The keys for dates in the calendar and the timeline are in the list on `?`
  instead of above the bars. Ctrl, Shift and an arrow key moves the start date
  in the timeline too.
- Public projects look like the board, list and issue panel of the app.
- Settings use one line per entry with the same icons for edit and delete, and the
  groups of their menu can be folded.
- A new API key asks for all projects or only chosen ones, and the list says which.
- The keys of agents can be reached from your own API keys, the members of a
  workspace and the administration.
- Home starts with this week. The inbox has one menu for its actions and, on
  phones, one for each notification.
- Titles in search, the command palette and the trash start on one line, and search
  results show the status of an issue.
- Pages that are not found look the same everywhere and lead back to the start.

### Fixed

- A key pressed right after picking a card up with the keyboard was lost.
- Filters lay on top of each other on narrow screens.
- The command palette says when it finds nothing.
- Sign-in, new passwords and the other account forms send what their fields show,
  also when a password manager filled them unnoticed.
- Long names of projects, sprints and people no longer push other things out of
  the sidebar, the reports and the issue page, and long issue keys are shown in full.
- After an update, a page that was still open showed an error when an issue was
  opened there. From now on it loads itself again; pages still open from 1.0.0
  have to be reloaded by hand once.

## [1.0.0] - 2026-12-22

### Added

- Projects with board, list, backlog, calendar and timeline views, epics,
  sprints, releases, custom fields, time tracking and saved filters.
- Issues with comments, attached files, links to other issues and to the web,
  watching, history, an archive and a trash that keeps things for 30 days.
- Changing many issues at once, copying an issue, and moving one to another
  project, where its old key keeps working.
- Light and dark theme and a command palette.
- Choice of what cards and rows show, sorting on the board, subtasks nested in
  the list, filters remembered per project, and changes to a whole column.
- Project and workspace wikis with nested pages, drafts, templates, comments,
  attached files, revisions that can be compared and restored, and links between
  pages and issues.
- Standards, optional and off by default: required sections and fields that an
  issue has before it leaves the backlog or goes to an agent, and a page before
  it is published, with a count of what is incomplete.
- A start page for each workspace with what is next, what is due this week and
  the latest activity.
- One menu of actions for issues, by right click, long press or key, and
  keyboard shortcuts for issues, screens and the inbox, listed on `?`.
- Markdown editor with underline, tables, task lists, mentions, images that can
  be resized, code with colors and Mermaid diagrams.
- Search over issues, pages and comments.
- Email and password sign-in, email verification, optional Google and GitHub
  sign-in and optional two-factor sign-in.
- Workspace roles, invitations and limits to chosen projects.
- Limits on sign-in attempts, codes, invitations and mails.
- Public read-only projects.
- Notifications in the app and by email, live updates and a calendar feed.
- Burndown and velocity reports, status transition rules and recurring issues.
- Administration: users, workspaces, settings, audit log and system state.
- REST API, MCP server over HTTP and, with `kura mcp`, over stdio, scoped API
  keys, and signed webhooks for issues, comments, mentions, pages, sprints and
  releases.
- Agent users with an owner, keys and a name in the history of their own. An
  assignment, a mention or a comment can start their work through a webhook, and
  a project can ask for the owner's approval first.
- Export to CSV, JSON and Markdown, and import from CSV and JSON.
- Backup, restore and nightly backups; command line account recovery.
- Nightly backups to any S3-compatible bucket, besides or instead of a folder;
  `kura backup --to s3`, `kura backup --list` and `kura restore --from s3`.
- English and Turkish interface.
- Files in the data folder or in any S3-compatible bucket, and
  `kura files copy` to move them.
- SQLite or PostgreSQL, one binary and a container image.

[2.7.1]: https://github.com/emresimseeek/kura/releases/tag/v2.7.1
[2.7.0]: https://github.com/emresimseeek/kura/releases/tag/v2.7.0
[2.6.3]: https://github.com/emresimseeek/kura/releases/tag/v2.6.3
[2.6.2]: https://github.com/emresimseeek/kura/releases/tag/v2.6.2
[2.6.1]: https://github.com/emresimseeek/kura/releases/tag/v2.6.1
[2.6.0]: https://github.com/emresimseeek/kura/releases/tag/v2.6.0
[2.5.9]: https://github.com/emresimseeek/kura/releases/tag/v2.5.9
[2.5.8]: https://github.com/emresimseeek/kura/releases/tag/v2.5.8
[2.5.7]: https://github.com/emresimseeek/kura/releases/tag/v2.5.7
[2.5.6]: https://github.com/emresimseeek/kura/releases/tag/v2.5.6
[2.5.5]: https://github.com/emresimseeek/kura/releases/tag/v2.5.5
[2.5.4]: https://github.com/emresimseeek/kura/releases/tag/v2.5.4
[2.5.3]: https://github.com/emresimseeek/kura/releases/tag/v2.5.3
[2.5.2]: https://github.com/emresimseeek/kura/releases/tag/v2.5.2
[2.5.1]: https://github.com/emresimseeek/kura/releases/tag/v2.5.1
[2.5.0]: https://github.com/emresimseeek/kura/releases/tag/v2.5.0
[2.4.9]: https://github.com/emresimseeek/kura/releases/tag/v2.4.9
[2.4.8]: https://github.com/emresimseeek/kura/releases/tag/v2.4.8
[2.4.7]: https://github.com/emresimseeek/kura/releases/tag/v2.4.7
[2.4.6]: https://github.com/emresimseeek/kura/releases/tag/v2.4.6
[2.4.5]: https://github.com/emresimseeek/kura/releases/tag/v2.4.5
[2.4.4]: https://github.com/emresimseeek/kura/releases/tag/v2.4.4
[2.4.3]: https://github.com/emresimseeek/kura/releases/tag/v2.4.3
[2.4.2]: https://github.com/emresimseeek/kura/releases/tag/v2.4.2
[2.4.1]: https://github.com/emresimseeek/kura/releases/tag/v2.4.1
[2.4.0]: https://github.com/emresimseeek/kura/releases/tag/v2.4.0
[2.3.0]: https://github.com/emresimseeek/kura/releases/tag/v2.3.0
[2.2.1]: https://github.com/emresimseeek/kura/releases/tag/v2.2.1
[2.1.1]: https://github.com/emresimseeek/kura/releases/tag/v2.1.1
[2.1.0]: https://github.com/emresimseeek/kura/releases/tag/v2.1.0
[2.0.0]: https://github.com/emresimseeek/kura/releases/tag/v2.0.0
[1.9.1]: https://github.com/emresimseeek/kura/releases/tag/v1.9.1
[1.9.0]: https://github.com/emresimseeek/kura/releases/tag/v1.9.0
[1.8.0]: https://github.com/emresimseeek/kura/releases/tag/v1.8.0
[1.7.0]: https://github.com/emresimseeek/kura/releases/tag/v1.7.0
[1.6.0]: https://github.com/emresimseeek/kura/releases/tag/v1.6.0
[1.5.0]: https://github.com/emresimseeek/kura/releases/tag/v1.5.0
[1.4.0]: https://github.com/emresimseeek/kura/releases/tag/v1.4.0
[1.3.0]: https://github.com/emresimseeek/kura/releases/tag/v1.3.0
[1.2.0]: https://github.com/emresimseeek/kura/releases/tag/v1.2.0
[1.1.0]: https://github.com/emresimseeek/kura/releases/tag/v1.1.0
[1.0.0]: https://github.com/emresimseeek/kura/releases/tag/v1.0.0
