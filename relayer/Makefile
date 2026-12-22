# Relayer build. Targets: gen, test, build, vectors.
THRIFT_VERSION := 0.19.0
GEN_PKG := github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/
THRIFT_IMPORT := github.com/apache/thrift/lib/go/thrift
GEN_DIR := internal/credits/gen
THRIFT_GO := go:package_prefix=$(GEN_PKG),thrift_import=$(THRIFT_IMPORT)
GO ?= go

.PHONY: gen test build vectors

gen:
	@v="$$(thrift --version 2>&1)"; \
	if [ "$$v" != "Thrift version $(THRIFT_VERSION)" ]; then \
	  echo "make gen: need thrift $(THRIFT_VERSION), found: $$v" >&2; exit 1; fi
	scripts/fetch-idl.sh
	mkdir -p $(GEN_DIR)
	thrift -r --gen $(THRIFT_GO) -out $(GEN_DIR) .idl/api.thrift
	thrift -r --gen $(THRIFT_GO) -out $(GEN_DIR) .idl/apidiag.thrift

test:
	$(GO) vet ./...
	$(GO) test ./...

build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -o bin/ ./cmd/...

# Regenerates test vectors (filled in by the tasks that own them).
vectors:
	@echo "make vectors: no generators yet"
