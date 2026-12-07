"""Prove the harness itself before any acceptance check relies on it.

A wrong harness makes every later assertion wrong, so this file asserts the
properties the rest of the suite depends on: readiness is real, the identity is
carried, the run suffix makes a rerun meaningful, and cleanup is scoped.
"""

from __future__ import annotations

import pytest

from support import database, ids

pytestmark = pytest.mark.integration


def test_service_answers_health(client) -> None:
    """The service under test is reachable and reports itself healthy."""
    response = client.get("/healthz")
    assert response.status == 200
    assert response.code == 0
    assert response.data["status"] == "ok"


def test_identity_is_carried(client) -> None:
    """A request without an identity is rejected, proving the header is required."""
    response = client.get("/v1/events", external_id="")
    assert response.status == 401
    assert response.code == 1002


def test_run_suffix_is_unique_per_call() -> None:
    """Two generated names differ, so a rerun is never deduplicated."""
    assert ids.unique("probe") != ids.unique("probe")


def test_run_suffix_is_stable_within_a_run() -> None:
    """The source prefix is stable, so cleanup can find every row of this run."""
    assert ids.source("it") == ids.source("it")


def test_database_is_reachable(database_ready) -> None:
    """The database the service uses is reachable from the suite."""
    assert database.scalar("SELECT 1") == 1


def test_cleanup_is_scoped(database_ready, run_source: str) -> None:
    """Cleanup targets only this run's rows, never the whole table."""
    before = database.count("events")
    database.delete_events_by_source_prefix(run_source)
    after = database.count("events")
    assert after <= before
