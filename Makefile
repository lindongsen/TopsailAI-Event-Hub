# The Python suites need psycopg and pytest-bdd, which are declared in
# tests/requirements.txt. The interpreter defaults to the repository's own
# virtual environment when one exists, so the suites never reach outside this
# checkout for their dependencies. Override it explicitly when needed:
# `make test-bdd PYTHON=/path/to/venv/bin/python`.
PYTHON ?= $(if $(wildcard $(CURDIR)/.venv/bin/python),$(CURDIR)/.venv/bin/python,python3)

.PHONY: build test test-coverage test-integration test-bdd lint run clean

# Build the service binary. CGO is disabled so the artifact is a static binary
# that runs identically in a container and on a developer machine.
build:
	CGO_ENABLED=0 go build -o bin/event_hub ./cmd

test:
	go test ./...

# Coverage is measured across the source tree, not only the test package, so the
# number reflects the service rather than the test harness.
test-coverage:
	go test -coverpkg=./src/... -coverprofile=coverage.out ./tests/unit/...
	go tool cover -func=coverage.out

# The integration and BDD suites talk to a real service and a real PostgreSQL.
# They are separate targets because each has its own pytest.ini: a plain `pytest`
# at the repository root must never collect them.
test-integration:
	cd tests/integration && $(PYTHON) -m pytest -o addopts="" -q --color=no

# The BDD suite proves the three user stories end to end. It reuses the
# integration suite's fixtures, so it needs the same service and database.
test-bdd:
	cd tests/bdd && $(PYTHON) -m pytest -o addopts="" -q --color=no

lint:
	gofmt -w .
	go vet ./...

run:
	go run ./cmd

clean:
	rm -rf bin/ coverage.out
