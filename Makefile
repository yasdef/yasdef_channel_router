SHELL := /bin/bash
.DEFAULT_GOAL := help
.SHELLFLAGS := -eu -o pipefail -c

MODULE      := github.com/yasdef/yasdef_channel_router
BINARY      := yasdef-channel-router
CMD_PKG     := ./cmd/$(BINARY)
BIN_DIR     := bin
TOOLS_DIR   := $(BIN_DIR)/tools
CACHE_DIR   := .cache
COVERAGE    := coverage.out
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS     := -s -w -X $(MODULE)/internal/version.Version=$(VERSION) -X $(MODULE)/internal/version.Commit=$(COMMIT)

# Quality thresholds. Raise deliberately, never lower silently.
COVERAGE_MIN ?= 80

# Fuzzing: make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame [FUZZTIME=60s]
FUZZTIME ?= 30s

# Pinned tool versions. Bump deliberately.
GOLANGCI_LINT_VERSION := v2.11.4
GOVULNCHECK_VERSION   := v1.8.0

# Always use the pinned copies in bin/tools, never one from PATH: golangci-lint
# must be built with a Go version >= the `go` line in go.mod (1.26), and a
# globally installed copy may be older. go.mod's toolchain line makes
# `go install` below build the tools with go1.26.x.
GOLANGCI_LINT := $(TOOLS_DIR)/golangci-lint
GOVULNCHECK   := $(TOOLS_DIR)/govulncheck

# Keep golangci-lint's cache inside the repo (ignored by git).
export GOLANGCI_LINT_CACHE := $(CURDIR)/$(CACHE_DIR)/golangci-lint

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

# --- Gates -------------------------------------------------------------------

.PHONY: all
all: tidy fmt-check lint test ## The local gate: run before every commit

.PHONY: ci
ci: tidy-check fmt-check vet lint cover-check test-integration vuln build ## The full gate (what CI runs)

# --- Build -------------------------------------------------------------------

.PHONY: build
build: ## Build the binary into bin/
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/$(BINARY) $(CMD_PKG)

.PHONY: run
run: build ## Run the router in the foreground (make run ARGS="--log-format text")
	$(BIN_DIR)/$(BINARY) serve $(ARGS)

# --- Tests -------------------------------------------------------------------

.PHONY: test
test: ## Unit tests: race detector, shuffled order, no cache
	go test -race -shuffle=on -count=1 -timeout 5m ./...

.PHONY: test-short
test-short: ## Fast unit tests only (skips tests guarded by testing.Short)
	go test -short -count=1 -timeout 2m ./...

.PHONY: test-integration
test-integration: ## Integration tests (build tag "integration"): real binary, fake MCP client
	go test -race -count=1 -tags=integration -timeout 10m ./test/integration/...

.PHONY: cover
cover: ## Unit tests with a coverage profile and a per-function report
	go test -race -count=1 -covermode=atomic -coverprofile=$(COVERAGE) ./...
	go tool cover -func=$(COVERAGE) | tail -n 25

.PHONY: cover-check
cover-check: cover ## Fail if total coverage is below COVERAGE_MIN
	@total=$$(go tool cover -func=$(COVERAGE) | awk '/^total:/ {sub("%", "", $$3); print $$3}'); \
	echo "total coverage: $${total}% (minimum $(COVERAGE_MIN)%)"; \
	awk -v t="$$total" -v m="$(COVERAGE_MIN)" 'BEGIN { exit (t + 0 < m + 0) ? 1 : 0 }' \
		|| { echo "coverage gate failed"; exit 1; }

.PHONY: cover-html
cover-html: cover ## Open the HTML coverage report
	go tool cover -html=$(COVERAGE)

.PHONY: fuzz
fuzz: ## Run one fuzz target: make fuzz PKG=./internal/link TARGET=FuzzDecodeFrame
	@test -n "$(PKG)" && test -n "$(TARGET)" || { echo "usage: make fuzz PKG=<pkg> TARGET=<FuzzName> [FUZZTIME=30s]"; exit 2; }
	go test -run='^$$' -fuzz='^$(TARGET)$$' -fuzztime=$(FUZZTIME) $(PKG)

# --- Static analysis ---------------------------------------------------------

.PHONY: fmt
fmt: $(GOLANGCI_LINT) ## Format the code (gofumpt + goimports)
	$(GOLANGCI_LINT) fmt

.PHONY: fmt-check
fmt-check: $(GOLANGCI_LINT) ## Fail if the code is not formatted
	$(GOLANGCI_LINT) fmt --diff

.PHONY: lint
lint: $(GOLANGCI_LINT) ## Run the linters
	$(GOLANGCI_LINT) run ./...

.PHONY: lint-fix
lint-fix: $(GOLANGCI_LINT) ## Run the linters and apply the fixes they can make
	$(GOLANGCI_LINT) run --fix ./...

.PHONY: lint-config
lint-config: $(GOLANGCI_LINT) ## Validate .golangci.yml against the linter's schema
	$(GOLANGCI_LINT) config verify

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: vuln
vuln: $(GOVULNCHECK) ## Check dependencies and stdlib for known vulnerabilities
	$(GOVULNCHECK) ./...

# --- Module and tools --------------------------------------------------------

.PHONY: tidy
tidy: ## Tidy and verify the module graph
	go mod tidy
	go mod verify

.PHONY: tidy-check
tidy-check: ## Fail if go.mod/go.sum are not tidy
	go mod tidy -diff
	go mod verify

.PHONY: tools
tools: $(GOLANGCI_LINT) $(GOVULNCHECK) ## Install pinned dev tools into bin/tools

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/$(TOOLS_DIR) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(CURDIR)/$(TOOLS_DIR) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

.PHONY: clean
clean: ## Remove build output, coverage and caches (keeps nothing outside the repo)
	rm -rf $(BIN_DIR) $(CACHE_DIR) $(COVERAGE) coverage.html
