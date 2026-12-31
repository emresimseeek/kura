# Contributing

## Before you start

For anything larger than a small fix, open an issue first. Read these
before changing what they cover:

- [ARCHITECTURE.md](ARCHITECTURE.md): how Kura is built
- [docs/api.md](docs/api.md): the contract between server and web app
- [docs/schema.md](docs/schema.md): the data model

## Setup

You need Git, Make, Go (the version in `go.mod`), Node.js 26.15 or newer and
pnpm 12, which switches to the version in `web/package.json`. The race detector
in `make test` also needs a C compiler (on macOS the command line tools, on Linux
usually `gcc`).

`make dev` needs the ports 8080 and 5173.

| Command | What it does |
|---|---|
| `make dev` | Server and web app with hot reload, at http://localhost:5173 |
| `make build` | Web app, then `bin/kura` with the app inside |
| `make test` | Go tests with the race detector, then web tests. `make test-go` and `make test-web` run one of them |
| `make contract` | Starts the server and checks every endpoint and MCP tool against the documents |
| `make lint` | `gofmt`, `go vet`, web type check and lint |
| `make web` | Web app only |
| `make e2e` | Browser tests against the built program |

Before the first `make e2e`, install the browser:
`pnpm -C web install && pnpm -C web exec playwright install chromium`.

Tests run on SQLite. To run them on PostgreSQL as well, point
`KURA_TEST_POSTGRES_URL` at a server where the user may create databases:

```sh
KURA_TEST_POSTGRES_URL='postgres://user:password@localhost:5432/postgres?sslmode=disable' make test
```

The browser tests take an empty PostgreSQL database from `KURA_E2E_DATABASE_URL`.
Tests with the tag `@layout` run on SQLite only, because a layout is the same on
every database.

### Search benchmark

`test/searchbench` fills a SQLite or PostgreSQL database with deterministic
issues, comments and pages and measures `Service.SearchPage`. It is not run by
`go test ./...`.

```sh
go run ./test/searchbench -docs 100000
go run ./test/searchbench -url 'postgres://user:password@localhost:5432/bench?sslmode=disable' -docs 1000000
```

Pass `-dir` and `-keep` on SQLite to save the populated database, and `-reuse`
to measure it again without reloading. Run `go run ./test/searchbench -h` for
all flags.

[AGENTS.md](AGENTS.md) says what Kura is for, which every change is weighed
against, and has the commands for single tests and what a test must keep to.

## Rules

- `internal/api` and `internal/mcp` decode, call a service and encode. Rules and
  permissions live in `internal/service`.
- Every endpoint is checked once in the contract for success, invalid input
  and denied access. See the "Tests" section of [AGENTS.md](AGENTS.md) for when
  to write a test at all.
- Store and service tests pass on both databases.
- Migrations only move forward. Never edit a released one. Every migration
  must leave the previous release working against the new schema, because old
  and new servers share one database during a change-over (CI checks this on
  PostgreSQL in `old-release` with `TestOldRelease`):
  - Add a column, table or index in one version and remove or stop using the
    old one in a later version; do not drop or rename anything the previous
    release still reads or writes.
  - Do not add a required (`NOT NULL`) column without a `DEFAULT`.
  - Build indexes on large tables without blocking writes (for example
    `CREATE INDEX CONCURRENTLY` on PostgreSQL).
  - Change many rows in batches instead of one large `UPDATE`.
  - Current migrator limits (`internal/store/migrate.go`): each migration
    file runs inside a single transaction, so statements PostgreSQL forbids
    inside a transaction block (such as `CREATE INDEX CONCURRENTLY`) cannot
    run in a migration file yet, and there is no separate batched backfill
    step. `serve` and `migrate` ignore unknown newer entries in
    `schema_migrations`, so an older release still starts on a newer schema,
    but `backup` (on PostgreSQL) and `backup --check` refuse databases whose
    latest migration version they do not know.
- Interface texts exist in English and Turkish.
- Test data is made up.
- Pin every dependency to an exact version, without `^` or `~`, and images and
  actions to a digest or commit as well. Take only versions that have been public
  for at least 14 days, unless a younger one is the only fix for a known
  vulnerability.
- Add user-visible changes as a file in `changes/<short-name>.md` instead of
  editing [CHANGELOG.md](CHANGELOG.md) directly (only releases touch
  `CHANGELOG.md`). Start with one of the headings `### When you update` (or
  `**When you update:**`), `### Added`, `### Changed`, `### Fixed`,
  `### Removed`, or `### Security`, followed by the text as a `- ` bullet:

  ```markdown
  ### Fixed

  - Keep manual links on save.
  ```

  `go test ./scripts/changelog` (part of `go test ./...` and CI) refuses
  unknown sections, other heading levels, release link lines, non-`.md` files,
  subdirectories, and empty entries. If an open pull request still has a line in
  `CHANGELOG.md`, move that line into a file in `changes/` and restore
  `CHANGELOG.md` to `main`.

## Commits and pull requests

Commit messages follow
[Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):
`type(scope): description` in lower case, for example
`fix(wiki): keep manual links on save`. A breaking change gets `!` before the
colon and a `BREAKING CHANGE:` footer. Older commits have no type. Leave out the
keys of issues on somebody's board, such as `NOVA-12`: readers here cannot open
them. The number of an issue on GitHub is fine. The same holds for the title and
the text of a pull request. Do not put
private names, addresses, hosts or project names in files, tests, screenshots or
history.

The **Guard** workflow looks at each pull request for this, with a list of names
that is a secret of the repository (`GUARD_NAMES`, one on each line). Its log says
where a name stands and not which. It is also red when a file goes back to a
content that `main` had before: that is what an old copy does, and the merge is
clean all the same. For a real revert somebody sets the label `goes back`.

## Releasing

The last number rises with every release and goes on after 9 (`2.5.9`,
`2.5.10`, `2.5.11`). The middle number rises only when a version brings
something large that people notice as new. Pre-releases contain `-` (for example
`2.5.0-rc.1`), stay unsigned, and are skipped by `kura update`.

1. **Prepare `CHANGELOG.md`.** Run `go run ./scripts/changelog release x.y.z`
   (pass `--date YYYY-MM-DD` to override today's UTC date). It validates and
   combines every file in `changes/` (in order: `When you update`, `Added`,
   `Changed`, `Fixed`, `Removed`, `Security`) together with any lines still
   sitting below `## [Unreleased]`, writes the `## [x.y.z] - YYYY-MM-DD` section
   and the `[x.y.z]: https://github.com/emresimseeek/kura/releases/tag/vx.y.z`
   link at the bottom, and deletes the merged files in `changes/`. Add a
   **When you update:** note whenever someone must act (or to state whether
   `deploy/changeover.sh` works without failed requests and whether there are
   migrations). What repairs a security fault stands under the heading
   `### Security`: servers read that heading and tell their administrators. The
   GitHub release notes are that section, up to the next `## ` heading or link
   line; phrases such as `cannot be taken back`, `breaking migration`,
   `needs approval`, or `do not start an older version` set `needs_approval` in
   `images.json` (as do `-- kura:breaking`, `-- kura:irreversible`, or
   `-- kura:needs-approval` in a new migration file, or a
   `.breaking`/`.irreversible` filename).
2. **Add the entry to `internal/news/news.json`.** Put the new version first
   (entries stay sorted newest first, no duplicates, `version` without a leading
   `v`, `date` as `YYYY-MM-DD`). Give a non-empty `title` and 1 to 12 `lines`
   in both `en` and `tr`, with the same line count in both languages. The
   optional `agents` list holds at most a few short English lines; Kura joins
   them with `; ` (stripping trailing periods) into one line of at most 400
   bytes (`MaxAgentNoticeBytes`), including the `Kura x.y.z: ` prefix and the
   `. Earlier notes: whoami with news: true.` suffix. `FormatAgentNotice`
   silently cuts anything longer (at the last `;` or space within the limit, or
   at the byte limit itself), so `TestEmbeddedNewsValid` still passes while
   agents get a truncated notice; check the formatted byte length by hand.
3. **Update the version in `compose.yaml` and the docs.** Find every place
   that names the previous version (without relying on line numbers):

   ```sh
   git grep -nF '<previous>' -- compose.yaml docs/ deploy/ runner/ README.md
   ```

   Today this covers `compose.yaml` (`${KURA_VERSION:-x.y.z}`),
   `docs/configuration.md` (`KURA_VERSION` default), `docs/install.md` (binary,
   signature check, and `changeover.sh` examples), and `docs/runner.md`
   (`VERSION=`). Leave historical notes alone (such as the `2.4.0` minimum for
   side-by-side change-over). If a migration prevents side-by-side change-over
   from older versions, set the minimum version in
   `internal/store/migrations/min_changeover`.
4. **Check and merge into `main`.** Run `go test ./internal/news ./scripts/changelog`, open a pull
   request for the release preparation, review and merge it, and wait until CI
   is green on that commit in `main`.
5. **Tag `vx.y.z`.** Merge nothing into `main` between the release commit and
   the tag. Either a person pushes `vx.y.z` on that green commit, or the top
   agent in Kura calls `publish_release` with `tag: true` (normal releases only,
   when `agents.release` is `top_agent`; call `save_release` first, since
   `tag: true` cannot be combined with `notes`, `release_date`, `add_tasks`,
   `add_done`, or `move_open_to`). Before accepting the call, Kura checks that
   the release is planned with at least one issue, all of its issues are done,
   none has an open question or plan, no open or draft pull request opened by
   Kura belongs to them, and the current head of the default branch has green
   CI (a later commit that changes only Markdown outside `docs/api.md` and
   `docs/agents.md` skips `.github/workflows/ci.yml` and is refused with
   `ci_missing`). The call takes that head commit, only announces the tag, and
   creates it after `agents.release_minutes` (default `30`; `0` tags
   immediately). Calling `publish_release` with `tag: true` while CI of the
   head commit still runs keeps the request (`waiting_ci`), announces the tag
   with the full `agents.release_minutes` wait once CI is green, or cancels it
   and notifies the caller if CI fails or the branch moves. A new commit on `main` during the waiting time cancels it
   (`new_commit`), as do stopping it, red CI, a reopened issue, renaming the
   release, or turning `agents.release` off. If the commit changes files under
   `.github/workflows`, GitHub refuses tagging through the App and a person
   must push the tag. See the **Releases** part of
   [docs/agents.md](docs/agents.md) for the full list of checks and states.
   Rules on GitHub let only the Kura app and administrators of the repository
   create `v*` tags, and nobody change or delete one.
   Wait until tag `vx.y.z` exists before moving to step 6.
6. **Wait for the release workflow.** Pushing `vx.y.z` runs
   `.github/workflows/release.yml`, which stops when the commit is not on
   `main`, re-runs CI only if CI has not already
   passed for that commit, stops before building if `CHANGELOG.md` (section and
   date), `internal/news/news.json`, or (for non-pre-releases) `compose.yaml`
   fail validation, then builds archives and container images. For normal
   releases it also writes `images.json`, signs `SHA256SUMS` using
   `UPDATE_SIGNING_KEY` from the `release` GitHub environment, and verifies the
   signature; finally it creates the GitHub release (with `--prerelease` for
   tags containing `-`).
7. **Afterwards, pin migrations (in a pull request of its own).** If the
   release added migrations, `.github/workflows/release-dump.yml` (**Release
   dump**) runs automatically when `vx.y.z` is pushed (skipping pre-releases
   and tags with no unpinned migrations). It builds the released server from
   the tag with `scripts/release-dump.sh` on SQLite and PostgreSQL, verifies
   `TestReleasedMigrations` and `TestUpgrade` for that version, and uploads
   artifact `release-dump-x.y.z` (kept for 30 days) holding
   `x.y.z.sqlite.db.gz`, `x.y.z.postgres.jsonl.gz`, `added_migrations.txt`, and
   `release.env` (all data is invented by `test/seed -small`). To rebuild an
   expired artifact or dump an older tag, run **Release dump** manually via
   `workflow_dispatch` with `tag: vx.y.z` (it runs even when
   `added_migrations.txt` is empty).

   Fetch the artifact into a temporary folder outside
   `internal/store/testdata` so `added_migrations.txt` and `release.env` are
   not committed:

   - **In a Kura runner job:** call `ci_artifact` on the `runner` MCP server
     with `tag: "vx.y.z"`, `workflow: ".github/workflows/release-dump.yml"`,
     `name: "release-dump-x.y.z"`, and a relative `dest` (omit `name` first to
     list artifacts). For a `workflow_dispatch` run, whose commit is the
     default branch rather than the tag, pass `run_id` instead of `tag`.
   - **By hand:** download `release-dump-x.y.z` from the workflow run in
     GitHub Actions (or with `gh run download`).

   Move `x.y.z.sqlite.db.gz` and `x.y.z.postgres.jsonl.gz` into
   `internal/store/testdata/`, append `added_migrations.txt` to
   `internal/store/testdata/released_migrations.txt` (if non-empty), add
   `{"x.y.z", "<migration>"}` (using `migration=` from `release.env`) to
   `releases` in `internal/store/released_test.go`, and delete the temporary
   folder. Check the change with:

   ```sh
   go test -count=1 -v -run '^TestReleasedMigrations$' ./internal/store
   go test -count=1 -v -run '^TestUpgrade$/^x\.y\.z$' ./internal/store
   ```

   (`TestUpgrade/x.y.z/postgres` skips without `KURA_TEST_POSTGRES_URL` and is
   checked in CI.) To generate the files locally instead, pin the new
   migrations in `internal/store/testdata/released_migrations.txt`
   (`cd internal/store/migrations && sha256sum <file>.sql >>../testdata/released_migrations.txt`,
   or `shasum -a 256` on macOS) and run
   `KURA_DUMP_POSTGRES_URL=<empty-database> scripts/release-dump.sh vx.y.z x.y.z`
   (the script builds from the tag via `git archive`).

Contributions are accepted under the [MIT License](LICENSE).
