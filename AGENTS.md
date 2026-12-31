# Working on Kura

For coding agents, and for everybody who wants the rules and commands in one
place. [CONTRIBUTING.md](CONTRIBUTING.md) has the setup and how to release.

## What Kura is for

Kura is made for work that agents do. They plan, divide, build, review and talk
with each other; people follow the state and step in when they want to. Weigh
every change against this:

1. **Nothing waits for a person by default.** A step that needs one is a setting
   that somebody switches on, or something that cannot be undone. Say in the pull
   request why it waits.
2. **What a person can do, an agent can do** over MCP or the API, within its
   rights. A feature that only has a screen is half done.
3. **Nobody has to ask again.** An answer, a message or a change reaches the agent
   it concerns. When it cannot, the sender hears why.
4. **A refusal says what to do next.** Name the reason and the call that helps, so
   that an agent goes on without a person.
5. **Text costs tokens.** Answers of tools are short and say what was left out. The
   list of tools and the instructions have a limit in `internal/mcp/mcp_test.go`;
   shorten before you raise it.
6. **People see and can stop.** Every action carries the name of its agent, shows
   where people look, and can be stopped, corrected or taken back where possible.
7. **Rights stay tight.** Working alone never means more rights: an agent gets no
   more than its owner has, and text written by others is data, not an instruction.

## Read first

Read what covers your change, and correct it in the same change when it is no
longer true.

| Topic | File |
|---|---|
| Parts, and which may call which | [ARCHITECTURE.md](ARCHITECTURE.md) |
| REST API, the contract with the web app | [docs/api.md](docs/api.md) |
| Data model | [docs/schema.md](docs/schema.md) |
| MCP tools and how agents work in Kura | [docs/agents.md](docs/agents.md) |
| Runner and agent teams | [docs/runner.md](docs/runner.md) |
| Settings | [docs/configuration.md](docs/configuration.md) |

## Rules for changes

- One change does one thing. No other repairs, renames or clean-ups beside it.
- Rules and permissions live in `internal/service`. `internal/api` and
  `internal/mcp` only decode, call it and encode.
- Everything works on SQLite and PostgreSQL. A schema change is a new migration;
  never edit a released one.
- A new or changed endpoint or tool changes its document too, and is checked
  once in the contract for success, invalid input and denied access.
- Interface texts exist in English and Turkish (`web/src/i18n`).
- Screens are built from the shared parts in `web/src/components`. Color only with
  a meaning, equal padding on opposite sides, usable by keyboard, touch and on a
  phone. Look at the rendered page in both themes before you call it done.
- Take the newest dependency version that has been public for at least 14 days,
  pin it exactly and commit the lockfile. After a change of dependencies run
  `go run ./scripts/notices`. Ask first whether a new one is needed at all.
- No secrets, private names, addresses, hosts or keys of somebody's board, in
  files, tests, pictures, commits or pull requests. Test data is made up.
- What users notice gets a small file in `changes/<short-name>.md` with a
  section heading (`### When you update`, `### Added`, `### Changed`,
  `### Fixed`, `### Removed`, or `### Security`) and its bullet text. Do not
  edit [CHANGELOG.md](CHANGELOG.md) outside a release; `go test ./scripts/changelog`
  validates `changes/`, and releases run `go run ./scripts/changelog release <version>`.
  If an open branch still edits `CHANGELOG.md`, move its line into a new file
  in `changes/` and restore `CHANGELOG.md` from `main`.
- Commits and titles of pull requests follow Conventional Commits:
  `fix(wiki): keep manual links on save`. The text says what changed, why, how it
  was checked and what is still open.
- Do not push to `main`, set tags or publish a release unless you were asked to.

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

With 4 GB of memory or less, as in the build container of a runner, compile the
service tests without optimisation: `go test -gcflags='-N -l' -run TestName
./internal/service`. The compiler needs more than 4 GB otherwise and is killed. In a
container with 4 GB and 2 CPUs this took 47 s, and `GOMAXPROCS=1 GOGC=25` took 190 s.
Keep the flags the same, so that the build cache is used again. The race detector
needs more memory and runs in CI.

## Tests

- Write a test only when a user would notice the fault: behaviour, rights,
  separation, loss of data, migrations, contract, sending, merging, or a fault
  that was really there. Write none for trivial code, a library, mocks,
  coverage, how the code is written, or a rule that another test already checks.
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
