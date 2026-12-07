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

.PHONY: build test test-coverage test-integration test-integration-sqlite test-bdd test-bdd-sqlite lint run clean

# Build the service binary. CGO is disabled so the artifact is a static binary
# that runs identically in a container and on a developer machine. The SQLite
# driver is pure Go, so disabling CGO does not remove SQLite support.
build:
	CGO_ENABLED=0 go build -o bin/event_hub ./cmd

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

lint:
	gofmt -w .
	go vet ./...

run:
	go run ./cmd

clean:
	rm -rf bin/ coverage.out
