VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
ifeq ($(strip $(VERSION)),)
VERSION := dev
endif
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: dev dev-server dev-web web build test test-go test-go-service test-go-others test-web contract e2e lint

# Server on :8080 and web app with hot reload on :5173. Open http://localhost:5173.
dev:
	$(MAKE) -j2 dev-server dev-web

dev-server:
	KURA_BASE_URL=http://localhost:5173 go run ./cmd/kura serve

dev-web: web/node_modules
	pnpm -C web dev

web/node_modules: web/package.json web/pnpm-lock.yaml
	pnpm -C web install --frozen-lockfile
	@touch $@

web: web/node_modules
	pnpm -C web build
	@touch web/dist/.gitkeep

build: web
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/kura ./cmd/kura

test: test-go test-web

# Set KURA_TEST_POSTGRES_URL to also run the tests on PostgreSQL. The race
# detector leaves out the translated C code of SQLite, which it makes very slow.
# internal/service is half of the work and runs alone: beside the others it
# needed more than the 10 minutes that Go gives a package on a slow machine.
GO_TEST := go test -race -gcflags=modernc.org/sqlite/lib=-race=false -shuffle=on
test-go:
	@fail=0; $(MAKE) test-go-service || fail=1; $(MAKE) test-go-others || fail=1; exit $$fail

# CI runs these at the same time, on a machine each. SKIP leaves tests out: with
# '/^sqlite$$' those on SQLite. RUN takes only the tests whose names match.
test-go-service:
	$(GO_TEST) $(if $(RUN),-run '$(RUN)') $(if $(SKIP),-skip '$(SKIP)') ./internal/service

test-go-others:
	$(GO_TEST) $$(go list ./... | grep -v '/internal/service$$')

test-web: web/node_modules
	pnpm -C web test

# Every endpoint and MCP tool against the documents, on servers of its own. Ten
# at a time leave room among the 100 connections that PostgreSQL allows.
contract:
	KURA_CONTRACT=$${KURA_CONTRACT:-sqlite} go test -count=1 -parallel 10 -timeout 5m ./test/contract

# Browser tests against the built program. Needs a browser once:
# pnpm -C web exec playwright install chromium
e2e: build
	pnpm -C web e2e

lint: web/node_modules
	@out="$$(gofmt -l cmd internal test web/*.go 2>/dev/null)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	pnpm -C web check
