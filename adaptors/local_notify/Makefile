# The local notification action adaptor is an independent project.
#
# It builds, tests, and lints with nothing but the Go toolchain, so it can be
# lifted into its own repository and released on its own schedule with Event Hub
# absent. Event Hub drives the resulting binary over the action protocol: it
# starts the process once per action, writes one JSON request to its stdin, and
# reads one JSON response from its stdout.
#
# The binary name is part of that contract. Event Hub resolves a channel kind to
# a binary named after the kind, so renaming BIN here breaks the wiring unless
# the deployment manifest is updated to match.

# The binary this project produces. Fixed by the kind-to-binary rule.
BIN := event-hub-adaptor-local_notify

# Where the binary lands. A standalone build puts it in this project's own bin/.
# The Event Hub build overrides this to place it beside the service, which is
# where the service looks for it:
#
#   make -C adaptors/local_notify build BIN_DIR=../../bin
BIN_DIR ?= bin

# Static binaries run identically in a container and on a developer machine.
# Set here rather than inherited so a standalone build is reproducible.
CGO_ENABLED := 0
export CGO_ENABLED

.PHONY: all build test lint fmt vet clean help

all: build ## Build the adaptor binary (default)

build: ## Build the adaptor binary into BIN_DIR/
	@mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/$(BIN) ./cmd/...

test: ## Run the unit tests
	go test ./...

lint: fmt-check vet ## Check formatting and vet without rewriting

fmt-check: ## Fail when any source is not gofmt-clean
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

fmt: ## Rewrite sources in place with gofmt
	gofmt -w .

vet: ## Run go vet
	go vet ./...

# Remove the binary this project built. Only the binary is removed, never the
# directory, so an overridden BIN_DIR cannot cause a recursive delete.
clean: ## Remove the built binary
	rm -f $(BIN_DIR)/$(BIN)

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'
