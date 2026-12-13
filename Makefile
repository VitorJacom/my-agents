BINARY := bin/aidd
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT)

.PHONY: build test vet demo e2e clean

build:
	@mkdir -p bin
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/aidd

vet:
	go vet ./...

test:
	go test -race -cover ./...

demo: build
	./$(BINARY) verify

e2e: build
	go test -tags=e2e -v ./cmd/aidd -run TestE2E

clean:
	rm -rf bin coverage.out
