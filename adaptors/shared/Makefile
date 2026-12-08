# The shared action protocol is a library, not a program.
#
# It is a module of its own so every adaptor project can depend on it without
# depending on the Event Hub module. An adaptor may live in its own repository,
# so it must be able to build with nothing but the Go toolchain and this one
# package.
#
# This Makefile exists so the library can be checked on its own, the same way an
# adaptor project checks itself.

.PHONY: all build test lint fmt vet clean help

all: build ## Compile the protocol package (default)

build: ## Compile the protocol package
	go build ./...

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

clean: ## Remove build cache artifacts
	go clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'
