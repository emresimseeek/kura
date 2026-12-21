# Contributing

## Before you start

For anything larger than a small fix, open an issue first. Read these
before changing what they cover:

- [ARCHITECTURE.md](ARCHITECTURE.md): how Kura is built
- [docs/api.md](docs/api.md): the contract between server and web app
- [docs/schema.md](docs/schema.md): the data model

## Setup

You need Go (the version in `go.mod`), Node.js 26 and pnpm 12, which
switches to the version in `web/package.json`.

| Command | What it does |
|---|---|
| `make dev` | Server and web app with hot reload, at http://localhost:5173 |
| `make build` | Web app, then `bin/kura` with the app inside |
| `make test` | Go tests with the race detector, then web tests |
| `make contract` | Starts the server and checks every endpoint and MCP tool against the documents |
| `make lint` | `gofmt`, `go vet`, web type check and lint |
| `make web` | Web app only |

Tests run on SQLite. To run them on PostgreSQL as well, point
`KURA_TEST_POSTGRES_URL` at a server where the user may create databases:

```sh
KURA_TEST_POSTGRES_URL='postgres://user:password@localhost:5432/postgres?sslmode=disable' make test
```

## Rules

- `internal/api` and `internal/mcp` decode, call a service and encode. Rules and
  permissions live in `internal/service`.
- Every endpoint has a test for success, invalid input and denied access.
- Store and service tests pass on both databases.
- Migrations only move forward. Never edit a released one.
- Interface texts exist in English and Turkish.
- Test data is made up.
- Pin every dependency to an exact version, without `^` or `~`, and images and
  actions to a digest or commit as well. Take only versions that have been public
  for at least 14 days, unless a younger one is the only fix for a known
  vulnerability.
- Add user-visible changes to [CHANGELOG.md](CHANGELOG.md).

## Commits and pull requests

Write commit subjects as `scope: summary` in lower case, for example
`wiki: keep manual links on save`. Do not put private names, addresses, hosts or
project names in files, tests, screenshots or history.

## Releasing

In `CHANGELOG.md`, rename `[Unreleased]` to `[x.y.z] - YYYY-MM-DD`, add a new
empty `[Unreleased]` section and update the compare links at the bottom. Then
push the tag `vx.y.z`. The version comes only from the tag, and the release
notes are that changelog section.

Contributions are accepted under the [MIT License](LICENSE).
