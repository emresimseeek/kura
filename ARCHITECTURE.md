# Architecture

A ten-minute tour of Kura for new contributors. The details live in
[docs/api.md](docs/api.md) (the contract between server and web app) and
[docs/schema.md](docs/schema.md) (the data model).

---

## The Shape

Kura is one binary: a Go server with the React app embedded in it, on SQLite or
PostgreSQL, with files on disk or in an S3-compatible bucket.

```text
browser ──┐
agents ───┼─► HTTP ─► api / mcp ─► service ──► store ─► SQLite or PostgreSQL
CLI ──────┘             ▲              │
                        └── live bus ◄─┴─► jobs (reminders, trash, recurrence)
                                       └─► files on disk or in a bucket
```

---

## Packages and Dependency Rules

| Package | Responsibility |
|---|---|
| `cmd/kura` | Commands: `serve`, `migrate`, `user`, `files`, `backup`, `restore`, `health`, `mcp` |
| `internal/api` | REST handlers: decode, authenticate, call a service, encode |
| `internal/mcp` | MCP tools, over the same service methods |
| `internal/service` | Rules, permissions, queries, transactions, events |
| `internal/store` | Connection, dialect differences, migrations, search index |
| `internal/store/storetest` | Runs a test against every supported database |
| `internal/live` | In-process hub for live updates |
| `internal/jobs` | Scheduled work |
| `internal/config` | Settings from the environment |
| `internal/files` | Content-addressed file storage, on disk or in an S3-compatible bucket, and the bucket for backups |
| `internal/github` | Talks to GitHub: signing in as an app or with a token, REST and GraphQL, signatures of messages, passing on a push |
| `internal/github/githubtest` | A GitHub for tests, with releases, pull requests, limits and faults |
| `internal/webhook` | Signs and delivers webhooks, refusing internal addresses |
| `internal/mailer` | Plain-text mail over SMTP |
| `internal/refs` | Finds issue, person and page references, links, comments, headings and their sections in Markdown |
| `internal/recurrence` | Next date of rules such as `2w` or `1m` |
| `internal/ics` | Calendar feeds |
| `web/` | The React app |

Dependencies point one way:

- `api` and `mcp` call `service`. They hold no rules and no SQL.
- `service` uses `store`, `live`, `config` and the small packages. It knows
  nothing about handlers or requests.
- `store` does not decide who may do what, and does not import `service`.
- `live`, `config`, `files`, `github`, `webhook`, `mailer`, `refs`, `recurrence`
  and `ics` import no other Kura package.

---

## The Path of a Request

1. `api` authenticates the caller: the `kura_session` cookie for browsers,
   `Authorization: Bearer kura_...` for API keys, or `Authorization: Bearer kura_at_...`
   for MCP OAuth access tokens (accepted only at `/mcp`). Cookie requests that change
   state also have their `Origin` checked.
   Browser-based MCP sign-in lives in `internal/api/oauth.go` and
   `internal/service/oauth_server.go` (stateless sealed `client_id`, PKCE S256,
   one-use authorization codes, rotating refresh tokens with a 60 s grace window).
2. The result is a `service.Actor`: who is asking, through what (`web`, `api`,
   `mcp`, `import` or `system`), and for API keys, which scopes and projects.
3. The handler decodes the input and calls one service method with the actor.
4. The method checks access, validates, and reads or writes through
   `store.Q`. Writes that belong together run in one `DB.Tx`.
5. Work that must only happen after a successful commit is registered with
   `Q.AfterCommit`.
6. The handler encodes the answer. A `service.Error` carries the status and the
   code (`invalid`, `not_found`, `stale`, ...); any other error is a 500 that
   says nothing about its cause.

Writes on issues and pages may carry `revision`. A stale one is answered with
409, so one person never silently overwrites another.

A push of a runner takes a path of its own. GitHub cannot limit a token to a
branch, so no token that writes leaves the server: git on the runner pushes to
`api` (`runner_push.go`, git smart HTTP, the runner token as the password),
`service` checks that nothing but the branch of that work is changed, and
`github` streams it on.

---

## Permissions

All access checks live in `internal/service` (`access.go`), so people, API keys
and agents follow the same rules.

- A caller has one of four levels on a project: none, read, write or manage.
  It follows from the workspace role (`owner`, `admin`, `member`, `viewer`),
  the project role (`lead`, `member`, `viewer`) and the project's visibility.
- What the caller cannot see is **404, not 403**. 403 means "you can see it,
  but may not do this".
- An API key needs the matching scope (`read`, `write`, `delete`), may be
  limited to chosen projects, and cannot manage projects or workspaces.
  Account and administration actions need a signed-in person.
- An agent is a user of kind `agent`. It cannot sign in to the web app and
  works only through its keys.
- Programs that share the key of an agent work under names of their own
  (`programs.go`), accounts whose `program_of` is that agent. The key decides
  and the program only signs: rights come from the agent, and every rule that
  holds an agent back or counts what it does takes all its names as one
  (`oneAgent`, `sameAgent`). Compare agents with these, not by `UserID`.

Every endpoint has a test for denied access, not only for success and invalid
input.

---

## Standards

A standard lists the sections and fields that an issue of one type needs, and a
page template the sections of a page. The rules are in
`internal/service/standards.go`, and every write goes through them inside its
transaction, whether it comes from the app, the API, MCP, a bulk change, a move
or a job. A refusal is the error `standard_unmet` with what is missing.

What an issue or page lacks is also stored in `standard_missing`, for lists and
filters only; the rules never read it. Where standards are off, which is the
default, nothing is refused and the column stays empty.

In the web app a refused change passes `api/completion.ts`, which asks for what
is missing in one dialog and sends the change again.

---

## Events and What Follows From Them

A change to an issue or page is recorded as a row in `events`: who did it, via
which interface, the kind, the field, and the old and new value. The table is
append-only and ordered, and it is the single source for:

- the history of an issue or page,
- notifications for watchers and mentioned people,
- burndown and velocity, which therefore need no counters of their own.

Webhooks use the same event ID, so a receiver can drop repeats. Their deliveries
are written at the end of the transaction, when everything a request did to an
issue or page is known and can be told at once. The body of a request holds IDs,
keys and names of fields, never text that people wrote; an agent reads that
through MCP.

---

## Live Updates

After the transaction commits, the service publishes a small message to the
`live.Hub`: the kind, the IDs and the actor, never the content. The hub sends it
only to connected users who may see that project or workspace. `GET /live` is
the WebSocket.

The client refetches what it shows. A slow subscriber is disconnected rather
than allowed to block, and after reconnecting the client refetches everything,
so a missed message never leaves a stale screen.

---

## Search

One index covers issues, pages and comments. The rows are in
`search_documents`; SQLite adds an FTS5 table kept current by triggers, and
PostgreSQL a generated `tsvector` column with a GIN index.

`store.Normalize` folds case and accents, including the Turkish dotted and
dotless i, both when indexing and when querying, so the two databases split text
into the same words. `searchPage` probes up to 5,001 matches without rights
checks to pick between ranking all matches (up to 5,000) and walking the newest
200 readable matches plus up to 200 title matches (`TitleSearchClause`). It
checks rights on the joined rows, folds comments into their issue or page (or
keeps one comment per issue or page with `kind=comment`), orders key hits first,
then title matches, open before finished, newer first, and replaced pages last,
and caps the reported total at `1000` / `1000+`.

When exact search finds fewer than 10 results in total, `searchPage` appends
tolerant matches strictly below them without repeating exact hits: known strict
prefixes of at least 4 letters (longest first), edit distance 1 (4–7 letters)
and 2 (8+ letters, restricted Damerau-Levenshtein), and finally OR instead of
AND ranked by matched word count. The candidate vocabulary lives in
`search_words` (normalized words of 4–40 letters with no digits), kept in an
immutable length-bucketed in-memory snapshot in `internal/store` synced by
`seq` so multiple processes pick up new words and rolled-back transactions
never leak words into memory. New words are flushed by `DB.Tx` after all
`BeforeCommit` hooks and right before commit (using PostgreSQL advisory lock
`727374` so `seq` commits in order without waiting on row locks), and existing
rows are backfilled in the background by the leader in `internal/jobs`
(`runLeader` -> `BackfillSearchWords`).
Candidate words run in one flat OR-per-word query per tier with caller rights
(title ranking uses `TitleRankExpr` with FTS5 subqueries on SQLite and
`to_tsquery` weight `:A` on PostgreSQL) and are never returned, logged, or
capped ahead of rights checks, so words from unreadable projects cannot leak or
push out readable matches.

The sentence shown with a hit is cut in Go (`internal/service/found.go`): it reads the original
texts of the hits, at most 50, and finds the words in them with `store.EachWord`, which follows the
rules of `Normalize`. Matches are parts of a text and never markup.

---

## Storage on Two Databases

- One set of tables, created by the same migrations in
  `internal/store/migrations`. A file named `*.sqlite.sql` or `*.postgres.sql`
  applies to that database only.
- SQL is handwritten with `?` placeholders; `store.Q` rebinds them.
- IDs are UUIDv7 strings, timestamps are UTC milliseconds, calendar dates are
  `YYYY-MM-DD` text, fixed value sets are `TEXT` with a `CHECK`.
- Where two writers could race, `Q.Lock` locks the row on PostgreSQL; SQLite
  runs one writing transaction at a time. So that nobody waits in a circle,
  every transaction takes its locks in this order and leaves out what it does
  not need:
  1. The workspace: shared (`Q.Share`) by whoever changes something inside it,
     locked by changes that reach over several projects, such as members,
     standards and settings. Several go by ID.
  2. The project, several by ID: `lockWork`, or `lockProject` for its settings.
     Releases, sprints, the order of issues and the numbers of new ones need it,
     and so does an issue that changes its status, or more than one issue.
     `lockOrder` and `issueToChange` take it before the issue.
  3. Issues, several by ID, then releases. In the wiki the space, then the page.
     The row of an issue in `git_issues` comes after the issue (`gitIssueToChange`).
     After issues, `runners` comes before `git_repos` (`askGitRepo`; for
     example, `ReviewIssue` wakes the author before asking for the repository),
     and `git_changes` (several by ID) comes before `agent_pulls`, `agent_pulls`
     before `agent_merge_wakes`, and `git_changes` before `work_paths` and
     `git_repos` (`forgetHead`).
  4. Accounts of people.
- Manual ordering uses a `rank` string (a fractional index), so a move updates
  one row.
- Migrations only move forward, and SQLite is backed up before they run.
  Because old and new servers share one database during a change-over, every
  migration must keep the previous release working (checked in CI on PostgreSQL
  by `old-release` running `TestOldRelease` in `test/contract/compat_test.go`):
  add in one version and remove in a later one; never add a `NOT NULL` column
  without a `DEFAULT`; build indexes on large tables without blocking writes;
  and update many rows in batches. Today `internal/store/migrate.go` runs each
  migration file in a single transaction, so `CREATE INDEX CONCURRENTLY` and
  other non-transactional PostgreSQL statements cannot run in a migration file
  yet, and there is no separate batched backfill runner. `serve` and `migrate`
  ignore newer unknown entries in `schema_migrations`, while PostgreSQL
  `backup` and `backup --check` refuse unknown versions (`store.Known`).
- Uploaded files are stored by SHA-256, in the data folder or in a bucket, and
  served only after a permission check.

Write store and service tests with `storetest.Each`. They run on SQLite, and
also on PostgreSQL when `KURA_TEST_POSTGRES_URL` is set.

---

## Jobs

Reminders, emptying the trash after 30 days, recurring issues and webhook
retries run inside the server process; there is no separate worker. Queued work
is kept in the `jobs` and `webhook_deliveries` tables with its attempts and next
run time, so it survives a restart. Calls made with API keys are recorded in
memory first and written every few seconds by the `record` loop, so that no
call waits for its record.

Kura runs as one instance per database, or two briefly side by side during a
change-over on PostgreSQL only. On PostgreSQL, `record` runs in every process,
while `deliver`, `upkeep`, `guard` and `read` run only in the process that holds
the session advisory lock `727373` (separate from the migration lock `727372` in
`internal/store/migrate.go`) on a dedicated connection outside the 10-connection
pool (`internal/store/jobs_lock.go`). This requires session-mode connections
(not transaction pooling). When stopping, the background loops finish first and
only then is the lock released (`pg_advisory_unlock` via `pg_notify` to wake
`WaitForNotification` on the same connection), so a new process can take over
immediately. If the lock connection breaks, the holder stops its background work
before trying to take the lock again. A mail, webhook or repository read queued
by the process without the lock only wakes that process's local channel, so the
holder picks it up on its regular 10-second tick. SQLite runs all loops without
a lock as before.

Repositories have a loop of their own, so that a slow GitHub holds up nothing else. Each
is read every 5 minutes, and at once after a message or a click. A round compares what
GitHub has with what is stored and never trusts a message, so lost, repeated and late ones
do no harm; only drafts of releases, which GitHub does not show to readers, are taken from
the message itself. Calls are made outside of transactions, and a round that fails saves
no cursor, so the next one asks for the same again.

What a pull request does to issues is noted in the transaction that stores it and done
afterwards, each issue in one of its own. So a rule that refuses one holds up no other, and
a server that was off ends where one that saw every step does.

---

## Places in Memory

During a PostgreSQL change-over, two server processes share the database briefly
(never in steady state). `GET /api/v1/ready` reports 503 until startup work
(including migrations) finishes and as soon as stopping begins, while
`GET /api/v1/instance` remains the health check. Each in-memory store behaves as
follows:

| Place | Where | While two processes run |
|---|---|---|
| Live hub (`subs`, `recent`, `before`) | `internal/live/live.go` | Holds. Events are local, so a browser misses writes from the other process briefly; on shutdown the old process closes WebSockets with `1001 Going Away`, and clients reconnect and refetch everything. |
| Runner hub (`waiters`, `gens`, `latestSeq`) | `internal/service/runners.go` | Holds. Work queued on the other process does not wake a waiting poll immediately, but polls wait at most 25 s and end empty at once on shutdown so runners re-poll the new process. |
| Wake hub (`bySession`, `byOwner`, `byConn`) | `internal/service/wake.go` | Holds. Open sessions (`wake_sessions.last_polled_at`, 60 s window), conversation writers (`wake_conversation_sessions`), issue holders (`wake_issue_holders`), and retry state (`mailbox_items`) live in PostgreSQL, and claiming is serialized on the `users` row lock so selection order, 60 s poll-gap patience, and retries stay consistent across both processes; polls wait at most 25 s and end empty on shutdown. Briefly, instant disconnect and unflushed pause lifts only see waiters on the same process. |
| Mailbox hub (`waiters`) | `internal/service/mailbox.go` | Holds. A write on the other process does not wake a sleeping poll locally, but `PollWake` re-checks the database within 25 s and ends empty on shutdown. |
| Waiting questions (`waitingQuestions`) | `internal/service/waiting_questions.go` | Holds. Each process caches per key for 1 minute and keeps local `told`/`inFlight` sets; `mailbox_items` (`held_until` 10 m) prevents duplicate notices across processes, and writes on the other process delay notices by at most 1 minute. |
| Limiters (`limits`, `daily`, `errorLimits`) | `internal/service/limit.go` | Holds for a brief overlap. Sliding windows (15 m, 24 h, 1 m) are counted per process, so a client split across both can reach up to 2× a limit during a change-over. |
| Upload and download tickets (`file_tickets`) | `internal/service/uploads.go` | Holds. One-use link hashes (10 m TTL, 20 open per key and kind) live in the database and are claimed with one conditional `UPDATE`, so links keep working across restarts and both processes; only per-address wrong-link limits stay in memory (see Limiters). |
| OpenID Connect state (`oidcState`) | `internal/service/oidc.go` | Holds. Each process fetches discovery and JWKS independently using the same `KURA_OIDC_*` settings. Browser sign-ins under way (`oauthState` in `internal/service/oauth.go`, `gitAppState` in `internal/service/gitaccounts.go`) and MCP OAuth `client_id` (`internal/service/oauth_server.go`) use cookies/IDs sealed with the shared `KURA_SECRET_KEY`, and MCP `oauth_codes`/`oauth_tokens` are in the database, so a sign-in started on one process completes on the other when both share `KURA_SECRET_KEY`. |
| Call log (`callLog`, `signLog`) | `internal/service/calls.go`, `internal/service/claim.go` | Holds. The `record` loop runs in every process and `lastCalls` flushes on shutdown; `api_key_calls` uses `ON CONFLICT DO NOTHING`, keys are updated in sorted ID order, and `agent_seen_at` only moves forward. (`api_keys.last_used_at` is not monotonic, so an older batch can briefly lag by ~2 s.) |
| GitHub clients (`gitClients`) | `internal/service/git.go` | Holds. Clients cache hour-long tokens and backoff locally and rebuild from `git_accounts` with the shared `KURA_SECRET_KEY`; only the lock holder polls repositories. |
| Wake channels (`Wake`, `WakeCalls`, `WakeGit`) | `internal/service/service.go` | Holds. `WakeCalls` is consumed locally by each process's `record` loop; `Wake` and `WakeGit` only nudge the local process while the lock holder picks up queued work and repository reads every 10 s. |
| Concurrency gates (`hashing`, `importing`, `turns`) | `internal/service/service.go`, `internal/api/git.go` | Holds. Each process limits its own password hashes (2), imports (1) and GitHub webhook deliveries (4), protecting per-process memory during overlap. |
| Lifecycle state (`stop`/`stopped`, `ready`, `lives`) | `internal/service/service.go`, `internal/api/server.go` | Holds; intentionally per-process so each server tracks its own readiness, shutdown signal and open WebSockets. |
| File placing locks (`placing`) and temporary files | `internal/files/files.go`, `internal/files/sweep.go` | Holds. `Sweep` only removes blobs older than 24 h. A server on PostgreSQL that starts leaves temporary files of the last hour alone, because the running one may still be receiving an upload; `Sweep` removes them later. |

---

## Web App

React, TypeScript and Vite, built to static files in `web/dist` and embedded
into the binary.

| Path in `web/src` | Contents |
|---|---|
| `api/` | HTTP client, API types, query keys and the live connection |
| `features/` | Screens by area: `auth`, `shell`, `issues`, `planning`, `wiki`, `settings`, and `standards` for what is missing |
| `components/ui/` | shadcn/ui components, part of this repository |
| `components/editor/` | The Tiptap editor |
| `i18n/` | English and Turkish texts; a missing key fails the type check |
| `lib/`, `test/` | Small helpers and test setup |

Routing is TanStack Router and server data is TanStack Query. Query keys are
defined in `api/keys.ts`. While the live connection is up, cached data counts as
fresh: `api/live.ts` puts a changed issue into every list that holds it and marks
the rest as stale. `first-data.ts` says what each screen shows first. The router
loads it with the code of the screen, on hover or with the click, and `ahead.ts`
loads the other screens of a project while nothing else happens.

`api/stored.ts` keeps the cache in IndexedDB for 24 hours, so that a reload shows
the last state. It belongs to one person and one version of the app, and
`isStored` lists what may be in it. `api/session.ts` tells the other tabs when a
session ends, which empties it.

After an update an open tab still runs the old app. Every build has a name, made from its files and written into
`index.html`. The server says its own on each live connection and in `GET /instance`, and
`api/app-build.ts` compares it with that of the page: when they differ, one line at the end of the window offers to
reload. Code that is loaded later goes through `lazyPart` (`lib/lazy-part.ts`), which finds out whether
a file is gone and then shows the same line in its place. The page never reloads by itself.

`make dev` runs the server on port 8080 and the app with hot
reload on http://localhost:5173.

---

## Adding an Endpoint

1. Describe it in [docs/api.md](docs/api.md): method, path, body and answer.
2. If it needs new data, add a migration and update
   [docs/schema.md](docs/schema.md).
3. Add the method to `internal/service`. Take the `Actor`, check access first,
   validate, write in a transaction, record the event and publish after commit.
4. Add the handler in `internal/api`: decode, call, encode. Nothing else.
5. If agents need it, add an MCP tool in `internal/mcp` that calls the same
   method.
6. Test success, invalid input and denied access; service and store tests run on
   both databases.
7. In the web app, add the type and query key in `web/src/api`, make sure
   `live.ts` refetches it, and add texts in both languages.

---

## Licenses

Dependencies must be permissively licensed. `go run ./scripts/notices` rewrites
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and fails when one is not.
Notices for copied source code are kept in `scripts/notices/extra.md`. Kura
itself is [MIT](LICENSE) licensed.
