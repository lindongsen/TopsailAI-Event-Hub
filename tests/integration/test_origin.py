"""Acceptance A28 through A30: origin fields and their use as query dimensions.

An event carries where it came from, not who may read it. The origin fields are
``source``, ``type``, ``intake_path``, and ``signal_rule_id``; the last two are what
make a risk operation and an error log from the same source distinguishable.

The signal path is exercised through a real rule, because a promoted event only
exists when an enabled rule matches. Creating the event directly and relabelling it
would prove nothing about the intake path.
"""

from __future__ import annotations

import pytest

from support import ids

pytestmark = pytest.mark.integration


def envelope(source: str, event_id: str, **overrides: object) -> dict:
    """Return a valid CloudEvents envelope, with optional field overrides."""
    body = {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": "risk.delete",
        "data": {"actor": "svc-billing"},
    }
    body.update(overrides)
    return body


def create_signal_rule(client, run_source: str, source: str, signal_type: str) -> str:
    """Create an enabled rule that promotes signals of one source and type."""
    response = client.post(
        "/v1/signal-rules",
        {
            "name": f"{run_source}-origin-rule",
            "enabled": True,
            "priority": 10,
            "conditions": [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": signal_type},
            ],
        },
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def test_direct_event_records_direct_origin(client, run_source: str) -> None:
    """A28: a directly submitted event records intake_path direct and no rule."""
    source = f"{run_source}-a28-direct"

    created = client.post("/v1/events", envelope(source, ids.unique("evt")))
    assert created.status == 201

    detail = client.get(f"/v1/events/{created.data['event_id']}")

    assert detail.status == 200
    assert detail.data["intake_path"] == "direct"
    assert detail.data["signal_rule_id"] == ""
    assert detail.data["source"] == source
    assert detail.data["type"] == "risk.delete"


def test_signal_event_records_signal_origin_and_rule(client, run_source: str) -> None:
    """A28: a promoted signal records intake_path signal and the matched rule."""
    source = f"{run_source}-a28-signal"
    rule_id = create_signal_rule(client, run_source, source, "log.error")

    submitted = client.post(
        "/v1/signals",
        {
            "id": ids.unique("sig"),
            "source": source,
            "type": "log.error",
            "data": {"level": "error"},
        },
    )
    assert submitted.status == 201, submitted.body
    assert submitted.data["matched"] is True
    assert submitted.data["rule_id"] == rule_id

    detail = client.get(f"/v1/events/{submitted.data['event_id']}")

    assert detail.status == 200
    assert detail.data["intake_path"] == "signal"
    assert detail.data["signal_rule_id"] == rule_id
    assert detail.data["source"] == source
    assert detail.data["type"] == "log.error"


def test_origin_fields_filter_the_listing(client, run_source: str) -> None:
    """A29: source and intake_path each narrow the listing to their own records."""
    source = f"{run_source}-a29"
    create_signal_rule(client, run_source, source, "log.error")

    direct = client.post("/v1/events", envelope(source, ids.unique("evt")))
    assert direct.status == 201
    promoted = client.post(
        "/v1/signals",
        {"id": ids.unique("sig"), "source": source, "type": "log.error"},
    )
    assert promoted.status == 201

    by_source = client.get("/v1/events", query={"source": source, "limit": 100})
    assert by_source.status == 200
    assert by_source.data["total"] == 2

    direct_only = client.get(
        "/v1/events", query={"source": source, "intake_path": "direct", "limit": 100}
    )
    assert direct_only.status == 200
    assert direct_only.data["total"] == 1
    assert direct_only.data["list"][0]["event_id"] == direct.data["event_id"]

    signal_only = client.get(
        "/v1/events", query={"source": source, "intake_path": "signal", "limit": 100}
    )
    assert signal_only.status == 200
    assert signal_only.data["total"] == 1
    assert signal_only.data["list"][0]["event_id"] == promoted.data["event_id"]


def test_same_source_through_both_paths_stays_distinguishable(
    client, run_source: str
) -> None:
    """A30: one source can carry a risk operation and an error log at once.

    The producer identifier is deliberately identical on both paths. The event
    identifier derivation includes the intake path, so the two records must not
    collapse into one; if they did, an operator could not tell a deletion from a
    failed login on the same system.
    """
    source = f"{run_source}-a30"
    producer_id = ids.unique("shared")
    create_signal_rule(client, run_source, source, "log.error")

    direct = client.post(
        "/v1/events", envelope(source, producer_id, type="risk.delete")
    )
    assert direct.status == 201

    promoted = client.post(
        "/v1/signals", {"id": producer_id, "source": source, "type": "log.error"}
    )
    assert promoted.status == 201
    assert promoted.data["matched"] is True

    assert direct.data["event_id"] != promoted.data["event_id"]

    direct_detail = client.get(f"/v1/events/{direct.data['event_id']}")
    signal_detail = client.get(f"/v1/events/{promoted.data['event_id']}")

    assert direct_detail.data["intake_path"] == "direct"
    assert signal_detail.data["intake_path"] == "signal"
    assert direct_detail.data["type"] == "risk.delete"
    assert signal_detail.data["type"] == "log.error"

    listing = client.get("/v1/events", query={"source": source, "limit": 100})
    assert listing.data["total"] == 2
