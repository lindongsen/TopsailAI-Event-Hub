# The Python suites need pytest and pytest-bdd, which are declared in
# tests/requirements.txt. psycopg is needed only for a PostgreSQL run; a SQLite run
# uses the standard library. The interpreter defaults to the repository's own
# virtual environment when one exists, so the suites never reach outside this
# checkout for their dependencies. Override it explicitly when needed:
# `make test-bdd PYTHON=/path/to/venv/bin/python`.
PYTHON ?= $(if $(wildcard $(CURDIR)/.venv/bin/python),$(CURDIR)/.venv/bin/python,python3)

# The engine the test suites inspect. It defaults to the service default, so a
# plain `make test-integration` keeps testing PostgreSQL. Override it to run the
# same suites against the embedded engine:
#   make test-integration-sqlite
TEST_DATABASE_DRIVER ?= postgres

# A SQLite run needs a file the service and the suites can both open. It lives
# under .tmp so a test artifact never lands in the source tree.
SQLITE_TEST_DSN ?= $(CURDIR)/.tmp/test-sqlite/event_hub.db

# ---------------------------------------------------------------------------
# Version
# ---------------------------------------------------------------------------
# VERSION holds the bare product version, 0.x.y, and is the single source of
# truth. Nothing else stores a version: the binary receives it through a linker
# flag at build time, so the constant exists only in the built artifact and
# cannot drift from the file a human edits.
#
# The derivation itself lives in scripts/version.sh, not in this Makefile. The
# release guard and the tests call the same script, so there is one
# implementation of "what is the version" rather than three that agree today.
#
# Every value below is locked with `override`. Without it a caller could run
# `make build BASE_VERSION=9.9.9` and produce a binary that reports a version no
# release ever had. A guard that compares a caller-supplied value against itself
# proves nothing; these values are derived here and cannot be overridden from the
# command line.
override BASE_VERSION := $(shell $(CURDIR)/scripts/version.sh base 2>/dev/null)
override DEV_VERSION := $(shell $(CURDIR)/scripts/version.sh dev 2>/dev/null)

# The commit facts are read here a second time, independently of the script, so
# the guard below compares two derivations rather than one value against itself.
override COMMIT_TIME := $(shell TZ=UTC git show -s --format=%cd --date=format-local:%Y%m%d%H%M%S HEAD 2>/dev/null)
override COMMIT_SHORT := $(shell git rev-parse --short HEAD 2>/dev/null)
override EXPECTED_VERSION := $(BASE_VERSION)-0.dev$(COMMIT_TIME).$(COMMIT_SHORT)

# The version the binary reports. It is the base product version, never the
# development stamp: the stamp is packaging metadata, and a binary that claimed
# it would report a version that no release declares. For this project the
# development and release builds are byte-identical, and the annotated tag is
# what distinguishes them.
override BINARY_VERSION := $(BASE_VERSION)

# There is no VERSION_SCHEME and no REVISION here, and that is deliberate. Both
# exist to number a Debian package: the scheme selects between a development and
# a release package version, and the revision counts packagings of one upstream
# version. Event Hub ships a container image and a static binary, with no deb,
# no installer and no service unit, so a revision would be a validated and
# printed value that nothing consumes. They arrive with the first real package.

.PHONY: build build-adaptors test test-coverage test-integration test-integration-sqlite test-bdd test-bdd-sqlite lint run clean version check-version check-release release

# Build the service binary and the action adaptors it drives. CGO is disabled so
# the artifacts are static binaries that run identically in a container and on a
# developer machine. The SQLite driver is pure Go, so disabling CGO does not
# remove SQLite support.
#
# The adaptors are built with the service because the service resolves a channel
# kind to a binary named after that kind in its own directory. A build that
# produced only the service would start cleanly and then reject every channel.
#
# The version reaches the binary through a linker flag, so `src/routes.Version`
# keeps its "dev" default in source and the built artifact reports the value from
# VERSION. A build that skipped the flag would report "dev", which is why the
# contract test asserts the injected value rather than the source default.
build: build-adaptors
	CGO_ENABLED=0 go build -ldflags "-X event_hub/src/routes.Version=$(BINARY_VERSION)" -o bin/event_hub ./cmd

# Print the version this checkout would build, and the development stamp derived
# from the commit. The stamp is printed rather than injected: it is packaging
# metadata, and this project has no package to carry it. Printing it keeps the
# derivation verifiable and lets a future packager adopt it unchanged.
version:
	@echo "base:    $(BASE_VERSION)"
	@echo "dev:     $(DEV_VERSION)"
	@echo "binary:  $(BINARY_VERSION)"
	@echo "commit:  $(COMMIT_SHORT)"
	@echo "built:   $(COMMIT_TIME)"

# Verify the derivation against an independent one. The script derives the
# development version; this target derives it again from the commit facts read
# directly by make. Comparing two derivations catches a script that has drifted,
# which comparing a value against itself never would.
check-version:
	@if [ -z "$(BASE_VERSION)" ]; then \
		echo "VERSION is missing or invalid; run $(CURDIR)/scripts/version.sh check" >&2; \
		exit 1; \
	fi
	@if [ "$(DEV_VERSION)" != "$(EXPECTED_VERSION)" ]; then \
		echo "version derivation disagrees:" >&2; \
		echo "  script: $(DEV_VERSION)" >&2; \
		echo "  make:   $(EXPECTED_VERSION)" >&2; \
		exit 1; \
	fi
	@echo "version derivation agrees: $(DEV_VERSION)"

# Run the release preconditions without releasing anything. This is the second
# rehearsal: it reports the same verdict `make release` would, and it creates no
# tag and pushes nothing.
check-release:
	@$(CURDIR)/scripts/check-release.sh

# Release this version: create the annotated tag v<VERSION> and push it.
#
# This is the only release entry point. There is no RELEASE=1 flag on `build`,
# because a flag set on one target and forgotten on another produces a release
# artifact beside a development one.
#
# The tag and the push each sit on their own recipe line with no `$(MAKE)`
# anywhere on it. A recipe line containing `$(MAKE)` really executes under
# `make -n`, so a line that both recursed and tagged would create a tag during a
# rehearsal. Measured on this host with GNU Make 4.2.1: `$(MAKE) -C sub build`
# alone inherits -n and only prints, while `$(MAKE) -C sub build && echo x > f`
# runs the whole line and created the file.
#
# The build runs before the tag so a tag never points at a commit whose artifact
# was not produced. The guard runs first so a refusal happens before any work.
release:
	@$(CURDIR)/scripts/check-release.sh
	@echo "releasing $(BASE_VERSION) as tag v$(BASE_VERSION)"
	@$(MAKE) build
	@echo "tagging v$(BASE_VERSION)"
	git tag -a "v$(BASE_VERSION)" -m "release $(BASE_VERSION)"
	@echo "pushing tag v$(BASE_VERSION)"
	git push origin "v$(BASE_VERSION)"
	@echo "verifying the pushed tag"
	@test -n "$$(git ls-remote --tags origin "refs/tags/v$(BASE_VERSION)^{}")" || { \
		echo "tag v$(BASE_VERSION) is not on origin after the push" >&2; \
		exit 1; \
	}
	@echo "released v$(BASE_VERSION)"

# Build one binary per action adaptor.
#
# Each adaptor is an independent project with its own Makefile, so it can be
# lifted into its own repository and released on its own schedule. The root
# module does not contain them, which is why each one is built from its own
# directory rather than by a package pattern from here.
#
# ADAPTOR_KINDS lists the kinds to build and defaults to the kinds Event Hub
# ships. A deployment that maintains an adaptor elsewhere builds it in its own
# pipeline and names it in the manifest instead.
ADAPTOR_KINDS ?= webhook local_notify script email

build-adaptors:
	@for kind in $(ADAPTOR_KINDS); do \
		echo "building action adaptor $$kind"; \
		$(MAKE) -C adaptors/$$kind build BIN_DIR=../../bin || exit 1; \
	done

test:
	go test ./...

# Coverage is measured across the source tree, not only the test package, so the
# number reflects the service rather than the test harness.
test-coverage:
	go test -coverpkg=./src/... -coverprofile=coverage.out ./tests/unit/...
	go tool cover -func=coverage.out

# The integration and BDD suites talk to a real service and a real database.
# They are separate targets because each has its own pytest.ini: a plain `pytest`
# at the repository root must never collect them.
test-integration:
	cd tests/integration && EVENT_HUB_TEST_DATABASE_DRIVER=$(TEST_DATABASE_DRIVER) $(PYTHON) -m pytest -o addopts="" -q --color=no

# The same suite against the embedded engine. The database file is recreated so a
# previous run's rows cannot make a later run pass on stale data.
#
# Both the service and the harness are pointed at the same file: the harness reads
# EVENT_HUB_TEST_DATABASE_DSN, while the service it launches reads
# EVENT_HUB_DATABASE_DSN. Setting only the driver would leave the DSN at its
# PostgreSQL default and the service would refuse to start.
SQLITE_ENV = \
	EVENT_HUB_DATABASE_DRIVER=sqlite \
	EVENT_HUB_DATABASE_DSN=$(SQLITE_TEST_DSN) \
	EVENT_HUB_TEST_DATABASE_DRIVER=sqlite \
	EVENT_HUB_TEST_DATABASE_DSN=$(SQLITE_TEST_DSN)

test-integration-sqlite:
	rm -f $(SQLITE_TEST_DSN) $(SQLITE_TEST_DSN)-wal $(SQLITE_TEST_DSN)-shm
	mkdir -p $(dir $(SQLITE_TEST_DSN))
	cd tests/integration && $(SQLITE_ENV) $(PYTHON) -m pytest -o addopts="" -q --color=no

# The BDD suite proves the three user stories end to end. It reuses the
# integration suite's fixtures, so it needs the same service and database.
test-bdd:
	cd tests/bdd && EVENT_HUB_TEST_DATABASE_DRIVER=$(TEST_DATABASE_DRIVER) $(PYTHON) -m pytest -o addopts="" -q --color=no

# The same stories against the embedded engine, with the same file handling as
# test-integration-sqlite.
test-bdd-sqlite:
	rm -f $(SQLITE_TEST_DSN) $(SQLITE_TEST_DSN)-wal $(SQLITE_TEST_DSN)-shm
	mkdir -p $(dir $(SQLITE_TEST_DSN))
	cd tests/bdd && $(SQLITE_ENV) $(PYTHON) -m pytest -o addopts="" -q --color=no

# Format and vet every module in the repository.
#
# The format step names the project directories instead of the repository root.
# `gofmt -w .` walks every directory it can reach, including the ones that hold
# nothing this project owns. A downloaded Go toolchain under .tmp is exactly
# such a directory: it carries its own testdata fixtures, and formatting them
# rewrites files that belong to no part of this repository. Naming the
# directories keeps the step to the code it is meant to check.
#
# The adaptors are separate projects with their own Makefiles, so a vet pattern
# from the root does not reach them. Each one is vetted from its own directory,
# which is also how a maintainer who has lifted an adaptor into its own
# repository would run it.
lint:
	gofmt -w src cmd tests adaptors
	go vet ./...
	@for kind in $(ADAPTOR_KINDS); do \
		echo "vetting action adaptor $$kind"; \
		$(MAKE) -C adaptors/$$kind lint || exit 1; \
	done

run:
	go run ./cmd

clean:
	rm -rf bin/ coverage.out
