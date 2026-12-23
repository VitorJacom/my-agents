BINARY := bin/mya
VERSION := $(shell git describe --tags --match 'v[0-9]*.[0-9]*.[0-9]*' --dirty 2>/dev/null || echo v0.1.0)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT)

.PHONY: build install update test vet demo e2e e2e-live install-e2e-hook remove-e2e-hook clean

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/mya

install: build
	./$(BINARY) install $(if $(RUNTIME),--runtime $(RUNTIME),)

update: install

vet:
	go vet ./...

test:
	go run ./cmd/mya contract-integration-gate --repo . --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json

demo: build
	./$(BINARY) verify

e2e: build
	go test -tags=e2e -v ./cmd/mya -run TestE2E

PROFILE ?= runtime-hooks

e2e-live:
	go run ./cmd/mya verify e2e-evidence run --profile $(PROFILE)

install-e2e-hook:
	go run ./cmd/mya verify e2e-evidence hook-install

remove-e2e-hook:
	go run ./cmd/mya verify e2e-evidence hook-remove

clean:
	rm -rf bin coverage.out
