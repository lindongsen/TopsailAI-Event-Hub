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

.PHONY: build build-adaptors test test-coverage test-integration test-integration-sqlite test-bdd test-bdd-sqlite lint run clean

# Build the service binary and the action adaptors it drives. CGO is disabled so
# the artifacts are static binaries that run identically in a container and on a
# developer machine. The SQLite driver is pure Go, so disabling CGO does not
# remove SQLite support.
#
# The adaptors are built with the service because the service resolves a channel
# kind to a binary named after that kind in its own directory. A build that
# produced only the service would start cleanly and then reject every channel.
build: build-adaptors
	CGO_ENABLED=0 go build -o bin/event_hub ./cmd

# Build one binary per action adaptor.
#
# Each adaptor is an independent Go module under adaptors/, so it can be lifted
# into its own repository and released on its own schedule. The root module does
# not contain them, which is why each one is built from its own directory rather
# than by a package pattern from here.
#
# ADAPTOR_KINDS lists the kinds to build and defaults to the kinds Event Hub
# ships. A deployment that maintains an adaptor elsewhere builds it in its own
# pipeline and names it in the manifest instead.
ADAPTOR_KINDS ?= webhook local_notify

build-adaptors:
	@for kind in $(ADAPTOR_KINDS); do \
		echo "building action adaptor $$kind"; \
		(cd adaptors/$$kind && CGO_ENABLED=0 go build -o ../../bin/event-hub-adaptor-$$kind ./cmd/...) || exit 1; \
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
# The adaptors are separate Go modules, so a vet pattern from the root does not
# reach them. Each one is vetted from its own directory, which is also how a
# maintainer who has lifted an adaptor into its own repository would run it.
lint:
	gofmt -w src cmd tests adaptors
	go vet ./...
	@for kind in $(ADAPTOR_KINDS); do \
		echo "vetting action adaptor $$kind"; \
		(cd adaptors/$$kind && go vet ./...) || exit 1; \
	done

run:
	go run ./cmd

clean:
	rm -rf bin/ coverage.out
