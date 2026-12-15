BINARY := bin/aidd
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT)

.PHONY: build test vet demo e2e e2e-live install-e2e-hook remove-e2e-hook clean

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/aidd

vet:
	go vet ./...

test:
	go run ./cmd/aidd contract-integration-gate --repo . --go-test-packages './...' --go-cover-packages './internal/...' --min-coverage 85 --json

demo: build
	./$(BINARY) verify

e2e: build
	go test -tags=e2e -v ./cmd/aidd -run TestE2E

PROFILE ?= runtime-hooks

e2e-live:
	go run ./cmd/aidd verify e2e-evidence run --profile $(PROFILE)

install-e2e-hook:
	go run ./cmd/aidd verify e2e-evidence hook-install

remove-e2e-hook:
	go run ./cmd/aidd verify e2e-evidence hook-remove

clean:
	rm -rf bin coverage.out
