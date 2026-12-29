BINDIR       := $(CURDIR)/bin
INSTALL_PATH ?= /usr/local/bin
DIST_DIRS    := find * -type d -exec
PLATFORMS    := darwin/arm64 darwin/amd64 linux/arm64 linux/amd64
BINNAME      ?= mangathr

# go
PKG         := ./cmd/mangathr
LDFLAGS     := -w -s

SHELL      = /usr/bin/env sh

# git (COMMIT can be passed in where there's no .git, e.g. the Docker build)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null)
GIT_TAG    = $(shell git describe --tags --abbrev=0 --exact-match 2>/dev/null)
ifneq ($(COMMIT),)
	LDFLAGS += -X main.commit=${COMMIT}
endif

ifdef VERSION
	BINARY_VERSION = $(VERSION)
endif
BINARY_VERSION ?= ${GIT_TAG}

# Only set Version if building a tag or VERSION is set
ifneq ($(BINARY_VERSION),)
	LDFLAGS += -X main.version=${BINARY_VERSION}
endif

# Default target
.PHONY: all
all: build


# install dependencies (for docker caching)

deps:
	go mod download
	go mod verify


# build (always runs; the Go build cache makes no-op rebuilds cheap)

.PHONY: build
build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o '$(BINDIR)'/$(BINNAME) $(PKG)

# test

.PHONY: test
test:
	go vet ./...
	go test -race ./...

# install

.PHONY: install
install: build
	@install "$(BINDIR)/$(BINNAME)" "$(INSTALL_PATH)/$(BINNAME)"


# Release

# Build for all platforms
cross-build: $(PLATFORMS)
	@echo "Build complete for all platforms."

# Define the build rule for each platform
$(PLATFORMS):
	@platform=$@; \
	GOARCH=$$(echo $$platform | cut -d'/' -f2) ; \
	GOOS=$$(echo $$platform | cut -d'/' -f1) ; \
	echo "Building for $$GOOS/$$GOARCH"; \
	mkdir -p dist/$$GOOS-$$GOARCH; \
	CGO_ENABLED=0 GOARCH=$$GOARCH GOOS=$$GOOS go build -o dist/$$GOOS-$$GOARCH/ -trimpath -ldflags '$(LDFLAGS)' $(PKG)

.PHONY: dist
dist:
	( \
		cd dist && \
		$(DIST_DIRS) cp ../LICENSE {} \; && \
		$(DIST_DIRS) cp ../README.md {} \; && \
		$(DIST_DIRS) tar -czf mangathr-${VERSION}-{}.tar.gz {} \; && \
		$(DIST_DIRS) zip -r mangathr-${VERSION}-{}.zip {} \; \
	)


# Misc

.PHONY: clean
clean:
	@rm -rf '$(BINDIR)' ./dist
