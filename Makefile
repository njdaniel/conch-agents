# `make check` is what CI runs. It needs network access for govulncheck.
# `make test` needs none, once Go and any modules are downloaded.
TOOL := go tool -modfile=tools/go.mod
GOFILES = $(shell git ls-files -co --exclude-standard -- '*.go' ':!benchmarks')

.PHONY: check fmt vet imports staticcheck vuln test conch test-conch test-live

check: fmt vet imports staticcheck vuln test

fmt:
	@out=$$(gofmt -l $(GOFILES)) || exit 1; \
	if [ -n "$$out" ]; then echo "run gofmt on:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

imports:
	go run ./internal/importcheck

staticcheck:
	$(TOOL) staticcheck ./...

vuln:
	$(TOOL) govulncheck ./...

test:
	go test -race ./...

# Fixture tests against the pinned Conch.
conch:
	./scripts/fetch-conch.sh

test-conch: conch
	CONCH_SRC=$(CURDIR)/.conch CONCH_SRC_REQUIRED=1 go test -race ./...

# The client and the reference agent against a real, disposable Conch built from
# that checkout.
test-live: conch
	CONCH_SRC=$(CURDIR)/.conch CONCH_LIVE=1 go test -race -count=1 -timeout 5m ./internal/livetest ./examples/reference
