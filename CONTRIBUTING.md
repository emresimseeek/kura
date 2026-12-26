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
- Add user-visible changes to [CHANGELOG.md](CHANGELOG.md).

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

## Releasing

In `CHANGELOG.md`, give the section of the new version its date:
`## [x.y.z] - YYYY-MM-DD`. Update the links at the bottom. Raise the
version in `compose.yaml` and in `docs/configuration.md`. What repairs a security
fault stands under the heading `### Security`: servers read that heading and tell
their administrators. Then push the tag
`vx.y.z`. The release notes are that changelog section. The release stops if the
section has no date or `compose.yaml` names another version.

After a release, pin its migrations and add its data to the upgrade test: see
`TestReleasedMigrations` in `internal/store/released_test.go` and
`scripts/release-dump.sh`.

After the first release, check once that the container package is public.

Contributions are accepted under the [MIT License](LICENSE).
