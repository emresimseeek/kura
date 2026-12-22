# Working on Kura

For coding agents, and for everybody who wants the commands in one place.
[CONTRIBUTING.md](CONTRIBUTING.md) has the setup and the rules for changes. Read
what covers your change first, and correct it in the same change when it is no
longer true: [ARCHITECTURE.md](ARCHITECTURE.md), [docs/api.md](docs/api.md),
[docs/schema.md](docs/schema.md), [docs/agents.md](docs/agents.md) (MCP) and
[docs/configuration.md](docs/configuration.md).

## Commands

While you write, build and check. Tests come when the change is complete: first
those of the parts you changed, then the full round once, and after a repair only
what failed.

| What | Command | Usual time |
|---|---|---|
| Build | `make build` | not measured |
| Check | `make lint`, `go build ./...` | not measured |
| One Go test | `go test -run TestName ./internal/service` | under 10 s (target) |
| One web test | `pnpm -C web test src/lib/lib.test.ts` | under 10 s (target) |
| One browser test | `make build`, then `pnpm -C web e2e wiki.spec.ts -g "name"` | not measured |
| Fast tests | `go test ./...` without PostgreSQL, `make test-web` | under 1 min (target); web 24 s |
| Go, race detector, both databases | `make test-go` | 160 s on a busy laptop |
| Contract, one database | `make contract` | 20 s on SQLite, 1 min on PostgreSQL, on a busy laptop |
| Browser on SQLite | `make e2e` | 2 to 4 min (estimated) |
| Full round | `make lint test contract e2e` | under 10 min (target) |

Times are from a laptop with nothing else to do, unless the table says so. `KURA_TEST_POSTGRES_URL` adds
PostgreSQL to the Go tests; the contract also needs `KURA_CONTRACT=postgres`.

## Tests

- Test a rule where it lives, at the cheapest level that can catch the mistake:
  without a database, then `internal/service` on both databases, then the
  contract, and in the browser only what needs one.
- Never depend on timing: no sleep as a wait, no raised limit, no retry. Control
  the clock and the order (`testing/synctest`, the clock of the service), and in
  the browser wait for a state that the page shows. A test that fails now and
  then hides a race: find it.
- Run a new test that waits for something many times. One failure is a failure:
  `go test -race -shuffle=on -count=20 -run TestName ./internal/jobs` or
  `pnpm -C web e2e wiki.spec.ts -g "name" --repeat-each=10`.
- Tests share the program and the server, so each makes its own data. In the
  contract each test has a server to itself while it runs (`getWorld`), and the
  next one gets it as it was left. Begin a new test there with `t.Parallel()`.
- Nothing leaves the machine. `servicetest.LocalHTTP` fails a test that tries,
  and `internal/github/githubtest` stands in for GitHub. Webhooks and mail have
  connections of their own, which nothing guards: send them to 127.0.0.1.
- The server of the tests is in St. John's, that of `internal/jobs` in Berlin.
  "Today" is a question for the time zone of a person, never for the server.
- Released migrations are pinned in `internal/store/testdata`. `TestUpgrade`
  brings the data of old versions to the present one.
