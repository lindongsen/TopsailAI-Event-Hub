"""Acceptance A10 through A12 and A14: labels are attached, resolved, and shared.

A label describes an event; it never decides whether the event exists. So a test
here must assert that the event is present, not only that it carries labels: a
service that rejected the event would also report no labels.

Labels are evaluated once, when the event row is created. A replay of an existing
event does not re-evaluate them, so determinism is checked with two distinct
producer identifiers that carry the same attributes rather than by resubmitting one.
"""

from __future__ import annotations

import pytest

from support import ids

pytestmark = pytest.mark.integration


def envelope(source: str, event_id: str, event_type: str, data: dict) -> dict:
    """Return a valid CloudEvents envelope."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": event_type,
        "data": data,
    }


def create_rule(
    client,
    name: str,
    conditions: list[dict],
    labels: dict,
    priority: int = 10,
) -> str:
    """Create an enabled label rule and return its identifier."""
    response = client.post(
        "/v1/label-rules",
        {
            "name": name,
            "enabled": True,
            "priority": priority,
            "conditions": conditions,
            "labels": labels,
        },
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def label_map(detail) -> dict:
    """Return the labels of an event detail response as a mapping."""
    return {item["key"]: item["value"] for item in detail.data["labels"]}


def test_matching_rule_attaches_its_label(client, run_source: str) -> None:
    """A10: an event whose attributes match a rule carries that rule's labels."""
    source = f"{run_source}-a10"
    create_rule(
        client,
        f"{run_source}-a10-rule",
        [
            {"field": "source", "operator": "eq", "value": source},
            {"field": "data.result", "operator": "eq", "value": "fail"},
        ],
        {"risk": "high"},
    )

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), "auth.login", {"result": "fail"}),
    )
    assert created.status == 201, created.body

    detail = client.get(f"/v1/events/{created.data['event_id']}")
    assert detail.status == 200
    assert label_map(detail) == {"risk": "high"}


def test_higher_priority_wins_and_the_result_repeats(client, run_source: str) -> None:
    """A11: two rules on one key resolve by priority, and the outcome repeats.

    Determinism is a claim about repetition, so one observation cannot support it.
    Two events with the same attributes and different producer identifiers are
    submitted, and both must carry the same label.
    """
    source = f"{run_source}-a11"
    conditions = [{"field": "source", "operator": "eq", "value": source}]

    create_rule(client, f"{run_source}-a11-low", conditions, {"risk": "low"}, priority=5)
    create_rule(
        client, f"{run_source}-a11-high", conditions, {"risk": "high"}, priority=50
    )

    first = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    second = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 2})
    )
    assert first.status == 201, first.body
    assert second.status == 201, second.body

    first_detail = client.get(f"/v1/events/{first.data['event_id']}")
    second_detail = client.get(f"/v1/events/{second.data['event_id']}")

    assert label_map(first_detail) == {"risk": "high"}
    assert label_map(second_detail) == {"risk": "high"}
    assert first_detail.data["labels"] == second_detail.data["labels"]


def test_event_matching_no_rule_is_stored_unlabelled(client, run_source: str) -> None:
    """A12: no matching rule leaves the event unlabelled, and it is still stored.

    The event must exist. A service that rejected the submission would also report
    no labels, so the assertion has to cover both facts.
    """
    source = f"{run_source}-a12"
    create_rule(
        client,
        f"{run_source}-a12-rule",
        [
            {"field": "source", "operator": "eq", "value": source},
            {"field": "type", "operator": "eq", "value": "auth.login"},
        ],
        {"risk": "high"},
    )

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), "order.created", {"n": 1}),
    )
    assert created.status == 201, created.body
    assert created.data["created"] is True

    detail = client.get(f"/v1/events/{created.data['event_id']}")
    assert detail.status == 200
    assert detail.data["event_id"] == created.data["event_id"]
    assert detail.data["labels"] == []


def test_both_intake_paths_produce_the_same_labels(client, run_source: str) -> None:
    """A14: a direct event and a signal-derived event are classified alike.

    The two events have different identifiers, so the comparison is between label
    sets rather than between rows. Comparing rows would compare identifiers instead
    of the property under test.
    """
    source = f"{run_source}-a14"
    event_type = "log.error"

    create_rule(
        client,
        f"{run_source}-a14-rule",
        [
            {"field": "source", "operator": "eq", "value": source},
            {"field": "type", "operator": "eq", "value": event_type},
        ],
        {"risk": "high", "team": "platform"},
    )
    client.post(
        "/v1/signal-rules",
        {
            "name": f"{run_source}-a14-signal",
            "enabled": True,
            "priority": 10,
            "conditions": [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": event_type},
            ],
        },
    )

    direct = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), event_type, {"level": "error"}),
    )
    assert direct.status == 201, direct.body

    promoted = client.post(
        "/v1/signals",
        {
            "id": ids.unique("sig"),
            "source": source,
            "type": event_type,
            "data": {"level": "error"},
        },
    )
    assert promoted.status == 201, promoted.body
    assert promoted.data["matched"] is True

    direct_detail = client.get(f"/v1/events/{direct.data['event_id']}")
    signal_detail = client.get(f"/v1/events/{promoted.data['event_id']}")

    assert direct_detail.data["intake_path"] == "direct"
    assert signal_detail.data["intake_path"] == "signal"
    assert direct_detail.data["event_id"] != signal_detail.data["event_id"]
    assert direct_detail.data["labels"] == signal_detail.data["labels"]
    assert label_map(direct_detail) == {"risk": "high", "team": "platform"}
