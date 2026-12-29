## Summary

<!-- Briefly describe what this pull request changes and why. -->

## Related Issues

<!-- e.g., Closes #123 -->

## Verification Checklist

Run the checks described in [`CONTRIBUTING.md`](../CONTRIBUTING.md). The web app is built into the
binary, so install and build it before the Go checks.

- [ ] `pnpm -C web check`
- [ ] `pnpm -C web test`
- [ ] `pnpm -C web build`
- [ ] `gofmt -l $(git ls-files '*.go')` prints nothing
- [ ] `go vet ./...`
- [ ] `go test -race ./...` (SQLite)
- [ ] `KURA_TEST_POSTGRES_URL=postgres://... go test -race ./...` (SQLite and PostgreSQL)

If the change calls for it:

- [ ] `make contract` for changes to the API or MCP tools
- [ ] `make e2e` for changes to the interface
- [ ] A new or changed endpoint matches [`docs/api.md`](../docs/api.md) and has tests for success,
      invalid input and denied access
- [ ] A schema change is a new migration, not an edit to a released one
- [ ] New interface texts exist in English and Turkish
- [ ] A user-visible change has a file in `changes/` (do not edit [`CHANGELOG.md`](../CHANGELOG.md) outside a release)
- [ ] No private names, addresses, hosts or project names; test data is made up

## Notes for Reviewers

<!-- Call out anything touching permissions, migrations, dependencies or licenses, or the API contract. -->
