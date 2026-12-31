# Uses the project-local Go toolchain in .tools/go (see README).
GO      := $(CURDIR)/.tools/go/bin/go
export GOPATH := $(CURDIR)/.tools/gopath
export GOCACHE := $(CURDIR)/.tools/gocache
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# DSNs of the test servers live outside the repo.
TEST_ENV ?= $(HOME)/.config/godbmanager/test.env

.PHONY: run build wasm test test-web test-integration vet fmt installation

run: wasm
	$(GO) run ./cmd/godbmanager

build: wasm
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/godbmanager ./cmd/godbmanager

# The package for a release: dist/GODBManager-<version>-linux-amd64.tar.gz.
# A package of the same version is made again from nothing.
PKG := GODBManager-$(VERSION)-linux-amd64
installation: build
	mkdir -p dist
	d=$$(mktemp -d) && mkdir $$d/$(PKG) && \
	cp bin/godbmanager web/icon.svg LICENSE Installation/install.sh Installation/godbmanager-open Installation/README.txt $$d/$(PKG)/ && \
	GO=$(GO) Installation/licenses.sh > $$d/$(PKG)/THIRD-PARTY-LICENSES.txt && \
	tar -C $$d -czf dist/$(PKG).tar.gz --owner=0 --group=0 --numeric-owner --mode='u+rwX,go=rX' $(PKG) && \
	rm -rf "$${d:?}"
	cd dist && sha256sum $(PKG).tar.gz > SHA256SUMS

# The T-SQL lexer for the browser (syntax colors), embedded into the binary.
wasm:
	GOOS=js GOARCH=wasm $(GO) build -trimpath -ldflags '-s -w' -o web/wasm/tsql.wasm ./cmd/tsqlwasm
	gzip -9nf web/wasm/tsql.wasm
	cp "$$($(GO) env GOROOT)/lib/wasm/wasm_exec.js" web/wasm/wasm_exec.js

test:
	$(GO) test ./...

# The parts of the frontend that need no browser; needs Node, for tests only.
test-web:
	node --test web/test/*.test.mjs

test-integration:
	@if [ -f "$(TEST_ENV)" ]; then set -a; . "$(TEST_ENV)"; set +a; fi; \
	$(GO) test -tags integration -count=1 ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...
