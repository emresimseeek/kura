## What and why


## Checks

- [ ] `make lint` (`gofmt`, `go vet`, `pnpm -C web check`)
- [ ] `make test` (`go test -race ./...`, `pnpm -C web test`)
- [ ] Tests also run with `KURA_TEST_POSTGRES_URL` if store or service code changed
- [ ] `make build`
- [ ] `CHANGELOG.md` updated if users will notice
- [ ] No private names, addresses, hosts or project names; test data is made up
