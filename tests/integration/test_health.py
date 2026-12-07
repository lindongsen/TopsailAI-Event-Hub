"""Acceptance D1: the health endpoint answers without an identity.

An operator must be able to probe the service before any identity exists, and a
readiness probe that needs a credential cannot answer the one question it exists
for. The endpoint therefore reports both the service and the database, because a
process that is listening while its database is unreachable is not healthy.
"""

from __future__ import annotations

import pytest

pytestmark = pytest.mark.integration


def test_health_answers_without_an_identity(client) -> None:
    """D1: a bare request reports the service and the database."""
    response = client.get("/healthz", external_id="")

    assert response.status == 200, response.body
    assert response.code == 0
    assert response.data["status"] == "ok"
    assert response.data["database"] == "ok"


def test_health_reports_the_database_separately(client) -> None:
    """D1: the database status is its own field, not folded into the service status."""
    response = client.get("/healthz", external_id="")

    assert response.status == 200
    data = response.data
    assert "status" in data, "the service status must be reported"
    assert "database" in data, "the database status must be reported separately"


def test_health_ignores_a_supplied_identity(client) -> None:
    """D1: supplying an identity neither helps nor breaks the probe."""
    with_identity = client.get("/healthz")
    without_identity = client.get("/healthz", external_id="")

    assert with_identity.status == 200
    assert without_identity.status == 200
    assert with_identity.data["status"] == without_identity.data["status"]
