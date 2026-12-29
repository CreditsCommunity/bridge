# Relayer build. Targets: gen, test, build, dist, abi, vectors.
THRIFT_VERSION := 0.19.0
GEN_PKG := github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/
THRIFT_IMPORT := github.com/apache/thrift/lib/go/thrift
GEN_DIR := internal/credits/gen
EXEC_GEN_DIR := internal/archive/gen
THRIFT_GO := go:package_prefix=$(GEN_PKG),thrift_import=$(THRIFT_IMPORT)
GO ?= go
FORGE ?= forge
# the vault project; its libraries must be installed (contracts/evm/README.md, "Install dependencies")
EVM_DIR ?= ../contracts/evm
VAULT_ABI := internal/evm/vaultabi/vault.json

.PHONY: gen test build tui dist abi vectors fixtures

gen:
	@v="$$(thrift --version 2>&1)"; \
	if [ "$$v" != "Thrift version $(THRIFT_VERSION)" ]; then \
	  echo "make gen: need thrift $(THRIFT_VERSION), found: $$v" >&2; exit 1; fi
	scripts/fetch-idl.sh
	mkdir -p $(GEN_DIR)
	thrift -r --gen $(THRIFT_GO) -out $(GEN_DIR) .idl/api.thrift
	thrift -r --gen $(THRIFT_GO) -out $(GEN_DIR) .idl/apidiag.thrift
	mkdir -p $(EXEC_GEN_DIR)
	# the replayer's executor services; not -r: they import the general and api packages generated above
	thrift --gen $(THRIFT_GO) -out $(EXEC_GEN_DIR) .idl/executor.thrift
	thrift --gen $(THRIFT_GO) -out $(EXEC_GEN_DIR) .idl/apiexec.thrift
	# their command-line clients import the services from under GEN_PKG, where these are not
	rm -r $(EXEC_GEN_DIR)/*/*-remote

# cmd/relayer-tui is a module of its own (its libraries stay out of the relayer), so ./... does not reach it.
TUI_DIR := cmd/relayer-tui

test:
	$(GO) vet ./...
	$(GO) test -timeout 20m ./...
	cd $(TUI_DIR) && $(GO) vet ./... && $(GO) test -timeout 10m ./...

# The released build (plan Decision 19): the same sources and TAG give the same bytes, whose sha256 is the version
# the relayer sends (`relayer version`).
TAG ?= dev
VERSION_PKG := github.com/CreditsCommunity/bridge/relayer/internal/version

build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags "-s -w -X $(VERSION_PKG).Tag=$(TAG)" -o bin/ ./cmd/...

# The operator's terminal interface into bin/ (README, "Terminal interface"). It is not part of the relayer's build.
tui:
	mkdir -p bin
	cd $(TUI_DIR) && CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags "-s -w" -o ../../bin/relayer-tui .

# The release archive of the node's Linux package: the relayer, its terminal interface, the example configuration,
# the systemd unit and the guides. The same sources, toolchain and VERSION give the same bytes
# (scripts/test-dist.sh).
DIST_NAME = credits-relayer-$(VERSION)
DIST_ENV := CGO_ENABLED=0 GOOS=linux GOARCH=amd64
DIST_FLAGS := -trimpath -buildvcs=false

dist:
	@test -n "$(VERSION)" || { echo "make dist: VERSION=x is needed" >&2; exit 1; }
	rm -rf dist/$(DIST_NAME)
	mkdir -p dist/$(DIST_NAME)
	$(DIST_ENV) $(GO) build $(DIST_FLAGS) -ldflags "-s -w -X $(VERSION_PKG).Tag=$(VERSION)" -o dist/$(DIST_NAME)/relayer ./cmd/relayer
	cd $(TUI_DIR) && $(DIST_ENV) $(GO) build $(DIST_FLAGS) -ldflags "-s -w" -o ../../dist/$(DIST_NAME)/relayer-tui .
	cp config.example.toml packaging/credits-relayer.service packaging/relayer-guide.md packaging/relayer-guide.it.md dist/$(DIST_NAME)/
	chmod 0644 dist/$(DIST_NAME)/*
	chmod 0755 dist/$(DIST_NAME) dist/$(DIST_NAME)/relayer dist/$(DIST_NAME)/relayer-tui
	tar --sort=name --format=gnu --owner=0 --group=0 --numeric-owner --mtime=@0 -C dist -cf dist/$(DIST_NAME).tar $(DIST_NAME)
	gzip -n -9 < dist/$(DIST_NAME).tar > dist/$(DIST_NAME)-linux-amd64.tar.gz
	rm -r dist/$(DIST_NAME).tar dist/$(DIST_NAME)

# Regenerates the vault ABI the relayer embeds; CI fails on any difference.
abi:
	$(FORGE) build --root $(EVM_DIR)
	jq .abi $(EVM_DIR)/out/UsdcVault.sol/UsdcVault.json > $(VAULT_ABI).tmp
	mv $(VAULT_ABI).tmp $(VAULT_ABI)

# Regenerates test vectors (filled in by the tasks that own them).
vectors:
	@echo "make vectors: no generators yet"

# Regenerates the contract fixtures (internal/contracts/testdata) from the built contracts; needs a node checkout,
# a contract-executor.jar and JDK 11 (the relayer.yml job `fixtures` runs it: the files are committed from there).
fixtures:
	python3 scripts/gen_fixtures.py --node $(NODE) --jar $(JAR) --jdk $(JDK)
