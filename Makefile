# cinc CLI build automation

BINARY      := cinc
CMD_PKG     := ./apps/cinc
LDFLAGS_PKG := github.com/cinc-project/cinc-cli/apps/cinc/cmd
DIST_DIR    ?= dist
PLATFORMS   := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
NFPM        ?= go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2

# Build metadata — override on the command line if needed.
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_DATE ?= $(shell date -u +%Y-%m-%d)

# Package versions must start with a digit: v1.2.3 becomes 1.2.3, and anything
# that is not a release tag (dev, a bare commit) sorts below every release.
PKG_VERSION = $(if $(filter v0% v1% v2% v3% v4% v5% v6% v7% v8% v9%,$(VERSION)),$(VERSION:v%=%),0.0.0-$(VERSION))

LDFLAGS := -X $(LDFLAGS_PKG).version=$(VERSION) \
           -X $(LDFLAGS_PKG).commit=$(COMMIT) \
           -X $(LDFLAGS_PKG).buildDate=$(BUILD_DATE)

.PHONY: all build dist install test test-integration vet lint fmt tidy clean run docs help

all: build

## build: compile the cinc binary with version metadata
build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) $(CMD_PKG)

## dist: build release archives for Linux and macOS, and .deb and .rpm packages for Linux
dist:
	rm -rf $(DIST_DIR)
	mkdir -p $(DIST_DIR)/completions
	for shell in bash zsh fish; do \
		go run $(CMD_PKG) completion $$shell > "$(DIST_DIR)/completions/cinc.$$shell" || exit 1; \
	done
	set -e; for platform in $(PLATFORMS); do \
		goos=$${platform%/*}; \
		goarch=$${platform#*/}; \
		name="$(BINARY)_$(VERSION)_$${goos}_$${goarch}"; \
		mkdir -p "$(DIST_DIR)/$$name"; \
		CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch go build -trimpath -ldflags "$(LDFLAGS) -s -w" -o "$(DIST_DIR)/$$name/$(BINARY)" $(CMD_PKG); \
		tar -C "$(DIST_DIR)" -czf "$(DIST_DIR)/$$name.tar.gz" "$$name"; \
		if [ "$$goos" = linux ]; then \
			for format in deb rpm; do \
				PKG_VERSION="$(PKG_VERSION)" PKG_ARCH=$$goarch PKG_BINARY="$(DIST_DIR)/$$name/$(BINARY)" PKG_COMPLETIONS="$(DIST_DIR)/completions" \
					$(NFPM) package --config packaging/nfpm.yaml --packager $$format --target "$(DIST_DIR)/$$name.$$format"; \
			done; \
		fi; \
		rm -rf "$(DIST_DIR)/$$name"; \
	done
	rm -rf "$(DIST_DIR)/completions"
	cd "$(DIST_DIR)" && shasum -a 256 *.tar.gz *.deb *.rpm > SHA256SUMS

## install: install cinc into the Go bin directory
# Stripped (-s -w) and trimpathed to match the release `dist` build: a
# ~25% smaller binary that's faster to page in on cold start. Go's
# runtime keeps the pclntab regardless, so panic tracebacks still carry
# function names and line numbers. `make build` stays unstripped for
# day-to-day debugging.
install:
	go install -trimpath -ldflags "$(LDFLAGS) -s -w" $(CMD_PKG)

## test: run the test suite
test:
	go test ./...

## test-integration: run the shared integration suite against an in-process cinc-server-ng
test-integration:
	cd integration && go test -count=1 ./...

## vet: run go vet across all packages
vet:
	go vet ./...

## lint: run golangci-lint (config in .golangci.yml). Subsumes vet and a gofmt
## check, and unlike `gofmt -l apps` it covers every package.
## Install: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
lint:
	golangci-lint run ./...

## fmt: format all Go source
fmt:
	gofmt -w apps cli integration tools

## tidy: tidy go module dependencies
tidy:
	go mod tidy

## clean: remove build artifacts
clean:
	rm -rf $(BINARY) $(DIST_DIR)
	go clean

## run: build and run cinc (pass flags via ARGS="...")
run: build
	./$(BINARY) $(ARGS)

## docs: regenerate the per-command Markdown reference under docs/commands/
docs:
	go run ./tools/gendocs

## help: list available targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
