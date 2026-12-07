"""Acceptance C1, C2, and C5: the identity boundary.

The identity answers who may read, never what the data means. It is validated at
the edge and then discarded, so no stored column may carry it and no classification
may depend on it.

C5 is asserted against the schema rather than against a response. A service that
stored the identity and merely omitted it from output would pass a response check
while violating the invariant.
"""

from __future__ import annotations

import pytest

from support import database, ids

pytestmark = pytest.mark.integration

# Column names that would indicate a stored identity. The check is a substring
# match so a future column named caller_external_id or owner_user_id is caught
# rather than missed by an exact-name list.
IDENTITY_COLUMN_MARKERS = ("external", "identity", "user_id")


def envelope(source: str, event_id: str) -> dict:
    """Return a valid CloudEvents envelope."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": "risk.delete",
        "data": {"actor": "svc-billing"},
    }


def test_absent_identity_is_rejected(client) -> None:
    """C1: a request with no identity header is refused."""
    response = client.get("/v1/events", external_id="")

    assert response.status == 401
    assert response.code == 1002
    assert "x-external-user-id" in response.message


def test_whitespace_only_identity_is_rejected(client) -> None:
    """C2: a header of three spaces is treated as missing, not normalized.

    Three spaces are sent rather than an empty string, because an empty header is
    dropped by the transport before it reaches the server. Sending an empty value
    would test the client instead of the service.
    """
    response = client.get("/v1/events", external_id="   ")

    assert response.status == 401
    assert response.code == 1002


def test_whitespace_only_identity_is_rejected_on_write(client, run_source: str) -> None:
    """C2: the same rule holds on a write, not only on a read."""
    source = f"{run_source}-c2"
    before = database.count("events", "source = %s", (source,))

    response = client.post(
        "/v1/events", envelope(source, ids.unique("evt")), external_id="   "
    )

    assert response.status == 401
    assert response.code == 1002
    assert database.count("events", "source = %s", (source,)) - before == 0


def test_health_is_exempt_from_identity(client) -> None:
    """D1 boundary: a probe must work without holding an identity."""
    response = client.get("/healthz", external_id="")

    assert response.status == 200
    assert response.code == 0


def test_no_stored_column_carries_the_identity(database_ready) -> None:
    """C5: no table has a column that could hold the caller identity.

    The markers are bound as parameters rather than written into the SQL text. A
    literal ``%external%`` is read by the driver as a placeholder and rejected, so
    the pattern is passed as a value and concatenated by the database.
    """
    patterns = [f"%{marker}%" for marker in IDENTITY_COLUMN_MARKERS]
    rows = database.scalar(
        "SELECT count(*) FROM information_schema.columns "
        "WHERE table_schema = 'public' AND ("
        "column_name ILIKE %s OR column_name ILIKE %s OR column_name ILIKE %s)",
        tuple(patterns),
    )

    assert rows == 0, (
        "a stored identity column would let the identity influence data semantics"
    )


def test_two_identities_produce_one_identical_record(client, run_source: str) -> None:
    """C5: the identity does not change what is stored.

    Two different callers submit the same (source, id). The result must be one row
    whose content is identical, because the identity is not part of the data. The
    identities are distinct from the source prefix so a match cannot be an accident
    of the two strings being equal.
    """
    source = f"{run_source}-c5"
    event_id = ids.unique("evt")
    first_identity = ids.unique("caller-one")
    second_identity = ids.unique("caller-two")
    assert first_identity != second_identity
    assert not source.startswith(first_identity)

    first = client.post(
        "/v1/events", envelope(source, event_id), external_id=first_identity
    )
    assert first.status == 201

    second = client.post(
        "/v1/events", envelope(source, event_id), external_id=second_identity
    )
    assert second.status == 200
    assert second.data["created"] is False
    assert second.data["event_id"] == first.data["event_id"]

    assert database.count("events", "source = %s", (source,)) == 1

    detail = client.get(f"/v1/events/{first.data['event_id']}")
    assert detail.status == 200
    assert detail.data["source"] == source
    assert detail.data["type"] == "risk.delete"
    assert detail.data["intake_path"] == "direct"

    serialized = str(detail.body)
    assert first_identity not in serialized
    assert second_identity not in serialized
