# idxr build, test, and check targets.
#
# The build needs Go 1.26 or newer. Every build here sets CGO_ENABLED=0, so
# the result is a static binary. Three targets need something extra:
#   e2e    needs tmux and pdftotext
#   live   needs a running Ollama with the chat and embedding models; it also
#          calibrates the relevance floor of the installed embedding models.
#          IDXR_LIVE_REMOTE=1 go test ./internal/search -run TestLiveCalibration
#          does the same for the embedding model of the configured API
#          endpoint, and sends it the calibration corpus and nothing else
#   live-mail needs a Gmail address and app password in IDXR_MAIL_ADDRESS
#          and IDXR_MAIL_PASSWORD; it reads the account and changes nothing
#   live-postgres needs a PostgreSQL server in IDXR_DB_HOST, IDXR_DB_PORT,
#          IDXR_DB_DATABASE, IDXR_DB_USER, IDXR_DB_SSLMODE, and
#          IDXR_DB_PASSWORD, and a user that may create a schema, a role, and
#          an extension: the test makes a schema of its own, reads it through
#          the read-only client as a role that can only read, and drops it
#   spec-* need the openspec command
#   eval   needs nothing; with IDXR_EVAL_LIVE=1 it also needs a running
#          Ollama with the chat and embedding models
#
#   make                 show the targets

SHELL := /bin/sh

GO      ?= go
BINARY  ?= idxr
DIST    ?= dist
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# The version the binary reports, and the flags for a release build.
BUILD_LDFLAGS   := -X main.version=$(VERSION)
RELEASE_LDFLAGS := $(BUILD_LDFLAGS) -s -w

# The evaluation run. The timeout covers the live mode (IDXR_EVAL_LIVE=1),
# where a local model answers every judged and probe question; the
# deterministic run takes under a minute. The per-question limit is five
# minutes, and the two live runs ask twenty questions each, so the worst case
# is a little over three hours.
EVAL_TIMEOUT ?= 240m

# Fuzzing defaults; override on the command line.
PKG      ?= ./internal/chunk
FUZZ     ?= FuzzMarkdownLocators
FUZZTIME ?= 30s

.DEFAULT_GOAL := help
.PHONY: help build release install test test-short test-race e2e live live-mail live-postgres fuzz \
	eval eval-update fmt fmt-check vet spec-validate check version clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the static binary at ./idxr
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(BUILD_LDFLAGS)' -o $(BINARY) ./cmd/idxr

release: ## Build a stripped, versioned binary in dist/
	@mkdir -p $(DIST)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(RELEASE_LDFLAGS)' -o $(DIST)/$(BINARY)-$(VERSION) ./cmd/idxr
	cp LICENSE $(DIST)/LICENSE

install: ## Install the binary with go install
	CGO_ENABLED=0 $(GO) install -trimpath -ldflags '$(BUILD_LDFLAGS)' ./cmd/idxr

test: ## Run every test, including the process tests
	$(GO) test ./...

test-short: ## Run the unit tests only, without building the binary
	$(GO) test -short ./...

test-race: ## Run the internal packages under the race detector
	$(GO) test -race ./internal/...

e2e: ## Run the terminal tests (needs tmux and pdftotext)
	IDXR_E2E=1 $(GO) test ./cmd/idxr

live: ## Run the tests that talk to a running Ollama
	IDXR_LIVE_OLLAMA=1 $(GO) test ./internal/llm ./internal/search

live-mail: ## Sync a real Gmail account read-only (needs IDXR_MAIL_ADDRESS and IDXR_MAIL_PASSWORD)
	IDXR_LIVE_IMAP=1 $(GO) test ./internal/mail -run Live -v

live-postgres: ## Read a real PostgreSQL server through the catalog client (needs the IDXR_DB_ variables)
	IDXR_LIVE_POSTGRES=1 $(GO) test ./internal/pgsource -run Live -count=1 -v

eval: ## Measure retrieval and answers on the judged corpus; writes dist/eval.json
	$(GO) test -tags eval ./internal/eval -count=1 -timeout $(EVAL_TIMEOUT)

eval-update: ## Record the measured metrics as the baseline (IDXR_EVAL_LIVE=1: the live baseline)
	$(GO) test -tags eval ./internal/eval -count=1 -timeout $(EVAL_TIMEOUT) -update

fuzz: ## Fuzz one target: make fuzz PKG=./internal/search FUZZ=FuzzBuildMatchIsAlwaysValid
	$(GO) test $(PKG) -run '^$$' -fuzz $(FUZZ) -fuzztime $(FUZZTIME)

fmt: ## Rewrite the Go files with gofmt
	gofmt -w cmd internal

fmt-check: ## Fail when a Go file is not formatted
	@out="$$(gofmt -l cmd internal)"; if [ -n "$$out" ]; then \
		echo "not gofmt'd:"; echo "$$out"; exit 1; fi

vet: ## Run go vet
	$(GO) vet ./...

spec-validate: ## Validate the specifications and changes strictly
	openspec validate --all --strict
	openspec validate --archived --strict

check: fmt-check vet test spec-validate ## Local gate: format, vet, tests, specs

version: ## Print the version this build will report
	@echo $(VERSION)

clean: ## Remove the build output
	rm -rf $(BINARY) $(BINARY).exe $(DIST)
