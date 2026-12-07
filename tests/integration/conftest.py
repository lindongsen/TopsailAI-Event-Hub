"""Shared fixtures for the event_hub integration suite.

The suite talks to a real service over HTTP and to a real database, because the
behaviour under test is the collaboration between them. A mocked store would prove
nothing about the transaction boundary that the contract requires. The database is
whichever engine ``EVENT_HUB_TEST_DATABASE_DRIVER`` selects: PostgreSQL by default,
or SQLite for a single-node run.

The service is reused when one is already listening, and started only when none is.
That keeps a developer's running instance usable while still letting a clean
environment run the suite unattended.
"""

from __future__ import annotations

import pytest

from support import database, ids, service
from support.client import Client


@pytest.fixture(scope="session")
def base_url() -> str:
    """Return the base URL of the service under test."""
    return service.base_url()


@pytest.fixture(scope="session")
def running_service(base_url: str):
    """Provide a healthy service, starting one only when none is listening."""
    if service.healthy(base_url):
        yield None
        return
    handle = service.Service(service.binary_path(), base_url, service.log_path())
    handle.start()
    try:
        yield handle
    finally:
        handle.stop()


@pytest.fixture(scope="session")
def database_ready(running_service) -> None:
    """Fail loudly when the database is unreachable.

    A skipped integration suite that silently passes is worse than a failed one,
    because it reports coverage that does not exist.
    """
    if not database.available():
        pytest.fail(f"database unreachable: {database.dsn()}")


@pytest.fixture(scope="session")
def identity() -> str:
    """Return the identity every request carries."""
    return ids.source("it")


@pytest.fixture(scope="session")
def client(base_url: str, running_service, identity: str) -> Client:
    """Return a client bound to the service and the run identity."""
    return Client(base_url, identity)


@pytest.fixture(scope="session")
def run_source() -> str:
    """Return the source prefix this run owns, used for scoped cleanup."""
    return ids.source("it")


@pytest.fixture(scope="session", autouse=True)
def cleanup(run_source: str, database_ready) -> None:
    """Remove every row this run created, and prove the removal.

    Every rule a test creates is named with the run prefix, so the named deletes
    below find it. A rule left behind would be evaluated by later runs and would
    change their outcome, which is why signal rules are cleaned here rather than
    left to the next unit.
    """
    yield
    database.delete_events_by_source_prefix(run_source)
    database.delete_named("label_rules", "name", run_source)
    database.delete_named("signal_rules", "name", run_source)
    database.delete_named("channels", "name", run_source)
    database.delete_named("action_rules", "name", run_source)
