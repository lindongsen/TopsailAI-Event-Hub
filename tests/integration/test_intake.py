"""Acceptance A1 through A4: intake, idempotency, validation, and batch.

Every count assertion is a delta measured around the submission, because the
database holds rows from earlier units and an absolute table count would fail on
a correct service.

Every source is built as ``f"{run_source}-tag"`` rather than ``ids.source("tag")``.
The cleanup fixture deletes by the ``run_source`` prefix, so a source that does not
start with that prefix would survive the run as an orphan row.
"""

from __future__ import annotations

import pytest

from support import database, ids

pytestmark = pytest.mark.integration


def envelope(source: str, event_id: str, **overrides: object) -> dict:
    """Return a valid CloudEvents envelope, with optional field overrides."""
    body = {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": "risk.delete",
        "subject": "invoice/8842",
        "data": {"actor": "svc-billing", "amount": 1200},
    }
    body.update(overrides)
    return body


def count_for(source: str) -> int:
    """Count stored events for one source."""
    return database.count("events", "source = %s", (source,))


def test_valid_envelope_is_stored(client, run_source: str) -> None:
    """A1: a valid envelope is accepted and returns an event identifier."""
    source = f"{run_source}-a1"
    before = count_for(source)

    response = client.post("/v1/events", envelope(source, ids.unique("evt")))

    assert response.status == 201
    assert response.code == 0
    assert response.data["created"] is True
    assert response.data["event_id"].startswith("evt_")
    assert count_for(source) - before == 1


def test_duplicate_submission_returns_the_same_id_and_adds_no_row(
    client, run_source: str
) -> None:
    """A2: the same (source, id) resolves to one record, not two.

    The row count is the assertion that matters. Two identical responses would
    also be produced by a service that stored a second row and returned the first
    one's identifier, so the response alone proves nothing about storage.
    """
    source = f"{run_source}-a2"
    event_id = ids.unique("evt")

    first = client.post("/v1/events", envelope(source, event_id))
    assert first.status == 201
    assert first.data["created"] is True

    before = count_for(source)
    second = client.post("/v1/events", envelope(source, event_id))

    assert second.status == 200
    assert second.code == 0
    assert second.data["created"] is False
    assert second.data["event_id"] == first.data["event_id"]
    assert count_for(source) - before == 0


@pytest.mark.parametrize("missing", ["id", "source", "specversion", "type"])
def test_each_required_field_is_named_when_missing(
    client, run_source: str, missing: str
) -> None:
    """A3: each of the four required attributes is rejected by name.

    The four are removed one at a time. Removing all four at once would prove only
    that something is required, not that each field is checked.
    """
    source = f"{run_source}-a3"
    body = envelope(source, ids.unique("evt"))
    body.pop(missing)
    before = count_for(source)

    response = client.post("/v1/events", body)

    assert response.status == 400
    assert response.code == 1001
    assert missing in response.message
    assert count_for(source) - before == 0


def test_batch_stores_valid_items_and_reports_the_rejected_one(
    client, run_source: str
) -> None:
    """A4: a batch is not a transaction, so one bad item does not discard the rest."""
    source = f"{run_source}-a4"
    valid_one = envelope(source, ids.unique("evt"))
    invalid = envelope(source, ids.unique("evt"))
    invalid.pop("specversion")
    valid_two = envelope(source, ids.unique("evt"))
    before = count_for(source)

    response = client.post("/v1/events/batch", [valid_one, invalid, valid_two])

    assert response.status == 200
    assert response.code == 0
    assert response.data["success"] == 2
    assert response.data["failed"] == 1

    results = response.data["results"]
    assert [item["index"] for item in results] == [0, 1, 2]
    assert results[0]["created"] is True
    assert results[1]["created"] is False
    assert "specversion" in results[1]["error"]
    assert results[2]["created"] is True
    assert count_for(source) - before == 2
