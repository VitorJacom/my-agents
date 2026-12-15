BINARY := bin/aidd
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT)

.PHONY: build test vet demo e2e e2e-live clean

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

e2e-live: build
	AIDD_E2E_LIVE=1 AIDD_E2E_STRICT=1 go test -tags=e2e -v -timeout 180s ./cmd/aidd -run TestE2E_LiveRuntimeIsolated

clean:
	rm -rf bin coverage.out
