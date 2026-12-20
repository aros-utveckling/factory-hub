BINDIR ?= ./bin

# VERSION and GIT_COMMIT are embedded in the binary at build time.
# Local builds: VERSION=dev, GIT_COMMIT=hash[-dirty].
# CI release builds override VERSION via the environment.
_GIT_HASH  := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
_GIT_DIRTY := $(shell git diff --quiet HEAD 2>/dev/null && echo "" || echo "-dirty")
GIT_COMMIT := $(_GIT_HASH)$(_GIT_DIRTY)
VERSION    ?= dev

VERSION_PKG := github.com/aros-utveckling/factory-hub/internal/version
LDFLAGS     := -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(GIT_COMMIT)

GO := go

.PHONY: build run test clean

build:
	@mkdir -p "$(BINDIR)"
	$(GO) build -ldflags "$(LDFLAGS)" -o "$(BINDIR)/factory-hub" ./cmd/factory-hub
	# Static, as it also runs inside boxes as box-init.
	CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o "$(BINDIR)/factory-worker" ./cmd/factory-worker
	CGO_ENABLED=0 $(GO) build -ldflags "-X main.Version=$(VERSION)" -o "$(BINDIR)/factory-swap" ./cmd/factory-swap

# Local development run: data in ./data, plain-HTTP cookies allowed.
run: build
	FACTORY_HUB_INSECURE_COOKIES=1 "$(BINDIR)/factory-hub"

test:
	$(GO) test ./...

clean:
	@rm -rf "$(BINDIR)"
