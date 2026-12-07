"""Acceptance A21 and A24: managing action rules and routing by label.

An action rule decides which channel receives an event. It never creates, modifies,
or suppresses an event, so the checks here are about selection: the right rule
matched, and therefore the right channel was chosen. Whether the webhook actually
arrives is a delivery question and belongs to the next unit.
"""

from __future__ import annotations

import pytest

from support import ids

pytestmark = pytest.mark.integration


def channel_body(name: str, url: str) -> dict:
    """Return a valid webhook channel body."""
    return {"name": name, "kind": "webhook", "config": {"url": url}, "enabled": True}


def rule_body(
    name: str,
    conditions: list[dict],
    channel_id: str,
    enabled: bool = True,
    priority: int = 10,
) -> dict:
    """Return a valid action rule body."""
    return {
        "name": name,
        "enabled": enabled,
        "priority": priority,
        "conditions": conditions,
        "channel_id": channel_id,
    }


def make_channel(client, run_source: str, tag: str) -> str:
    """Create a channel and return its identifier."""
    response = client.post(
        "/v1/channels", channel_body(f"{run_source}-{tag}", f"https://hooks.example.com/{tag}")
    )
    assert response.status == 201, response.body
    return response.data["channel_id"]


def make_label_rule(client, run_source: str, tag: str, key: str, value: str) -> str:
    """Create a label rule that attaches one pair to events of this run's source."""
    response = client.post(
        "/v1/label-rules",
        {
            "name": f"{run_source}-{tag}-label",
            "enabled": True,
            "priority": 10,
            "conditions": [
                {"field": "source", "operator": "eq", "value": f"{run_source}-{tag}"},
                {"field": f"data.{key}", "operator": "eq", "value": value},
            ],
            "labels": {key: value},
        },
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def envelope(source: str, event_id: str, event_type: str, data: dict) -> dict:
    """Return a valid CloudEvents envelope."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": event_type,
        "data": data,
    }


def test_action_rule_lifecycle(client, run_source: str) -> None:
    """A21: an action rule is created, read, listed, updated, and deleted."""
    channel_id = make_channel(client, run_source, "a21-rule")
    name = f"{run_source}-a21-rule"

    created = client.post(
        "/v1/action-rules",
        rule_body(
            name,
            [{"field": "label.risk", "operator": "eq", "value": "high"}],
            channel_id,
        ),
    )
    assert created.status == 201, created.body
    rule_id = created.data["rule_id"]
    assert rule_id.startswith("arule_")
    assert created.data["name"] == name
    assert created.data["channel_id"] == channel_id
    assert created.data["enabled"] is True

    detail = client.get(f"/v1/action-rules/{rule_id}")
    assert detail.status == 200
    assert detail.data["rule_id"] == rule_id

    listed = client.get("/v1/action-rules")
    assert listed.status == 200
    assert rule_id in [row["rule_id"] for row in listed.data["list"]]

    updated = client.put(
        f"/v1/action-rules/{rule_id}",
        rule_body(
            f"{name}-renamed",
            [{"field": "label.risk", "operator": "eq", "value": "critical"}],
            channel_id,
            enabled=False,
            priority=20,
        ),
    )
    assert updated.status == 200, updated.body
    assert updated.data["rule_id"] == rule_id
    assert updated.data["name"] == f"{name}-renamed"
    assert updated.data["enabled"] is False
    assert updated.data["priority"] == 20
    assert updated.data["conditions"][0]["value"] == "critical"

    deleted = client.delete(f"/v1/action-rules/{rule_id}")
    assert deleted.status == 200
    assert deleted.data["deleted"] is True

    gone = client.get(f"/v1/action-rules/{rule_id}")
    assert gone.status == 404
    assert gone.code == 1003


def test_action_rule_accepts_a_label_condition(client, run_source: str) -> None:
    """A21: `label.<key>` is allowed here, unlike in a signal or label rule.

    Routing by classification is the reason labels exist, so this rule type is the
    one place the field is meaningful. The other two types reject it, which their own
    units assert.
    """
    channel_id = make_channel(client, run_source, "a21-label")
    created = client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a21-label",
            [
                {"field": "label.risk", "operator": "eq", "value": "high"},
                {"field": "label.team", "operator": "prefix", "value": "bill"},
            ],
            channel_id,
        ),
    )
    assert created.status == 201, created.body
    fields = [condition["field"] for condition in created.data["conditions"]]
    assert fields == ["label.risk", "label.team"]


def test_action_rule_rejects_an_unusable_definition(client, run_source: str) -> None:
    """A21: a rule that could never route is rejected rather than stored."""
    channel_id = make_channel(client, run_source, "a21-bad")
    name = f"{run_source}-a21-bad"

    empty_conditions = client.post(
        "/v1/action-rules", rule_body(name, [], channel_id)
    )
    assert empty_conditions.status == 400
    assert empty_conditions.code == 1007

    unknown_operator = client.post(
        "/v1/action-rules",
        rule_body(name, [{"field": "type", "operator": "equals", "value": "x"}], channel_id),
    )
    assert unknown_operator.status == 400
    assert unknown_operator.code == 1007

    unknown_channel = client.post(
        "/v1/action-rules",
        rule_body(
            name,
            [{"field": "type", "operator": "eq", "value": "x"}],
            "chan_000000000000000000000000",
        ),
    )
    assert unknown_channel.status == 400
    assert unknown_channel.code == 1007

    missing_name = client.post(
        "/v1/action-rules",
        {
            "conditions": [{"field": "type", "operator": "eq", "value": "x"}],
            "channel_id": channel_id,
        },
    )
    assert missing_name.status == 400
    assert missing_name.code == 1001


def test_action_rule_rejects_a_channel_that_was_deleted(
    client, run_source: str
) -> None:
    """A21: a rule pointing at a removed channel is rejected.

    A rule that matched an event and then had nowhere to deliver would be a silently
    lost action, which is the failure this validation exists to prevent.
    """
    channel_id = make_channel(client, run_source, "a21-deleted")
    removed = client.delete(f"/v1/channels/{channel_id}")
    assert removed.status == 200

    rejected = client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a21-deleted",
            [{"field": "type", "operator": "eq", "value": "x"}],
            channel_id,
        ),
    )
    assert rejected.status == 400
    assert rejected.code == 1007


def test_two_rules_route_by_label_value(client, run_source: str) -> None:
    """A24: `risk: high` and `risk: low` each select their own channel.

    The property under test is selection, not delivery. Each event must produce a
    delivery row pointing at the channel its own label chose, and at no other.
    """
    from support import database

    source = f"{run_source}-a24"
    high_channel = make_channel(client, run_source, "a24-high")
    low_channel = make_channel(client, run_source, "a24-low")

    make_label_rule(client, run_source, "a24-high", "risk", "high")
    make_label_rule(client, run_source, "a24-low", "risk", "low")

    high_rule = client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a24-high",
            [{"field": "label.risk", "operator": "eq", "value": "high"}],
            high_channel,
        ),
    )
    low_rule = client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a24-low",
            [{"field": "label.risk", "operator": "eq", "value": "low"}],
            low_channel,
        ),
    )
    assert high_rule.status == 201, high_rule.body
    assert low_rule.status == 201, low_rule.body

    high_event = client.post(
        "/v1/events", envelope(f"{run_source}-a24-high", ids.unique("evt"), "risk.delete", {"risk": "high"})
    )
    low_event = client.post(
        "/v1/events", envelope(f"{run_source}-a24-low", ids.unique("evt"), "risk.delete", {"risk": "low"})
    )
    assert high_event.status == 201, high_event.body
    assert low_event.status == 201, low_event.body

    high_rows = client.get(
        "/v1/deliveries", query={"event_id": high_event.data["event_id"], "limit": 100}
    )
    assert high_rows.status == 200
    assert high_rows.data["total"] == 1
    assert high_rows.data["list"][0]["channel_id"] == high_channel
    assert high_rows.data["list"][0]["action_rule_id"] == high_rule.data["rule_id"]

    low_rows = client.get(
        "/v1/deliveries", query={"event_id": low_event.data["event_id"], "limit": 100}
    )
    assert low_rows.status == 200
    assert low_rows.data["total"] == 1
    assert low_rows.data["list"][0]["channel_id"] == low_channel
    assert low_rows.data["list"][0]["action_rule_id"] == low_rule.data["rule_id"]

    assert database.count(
        "deliveries", "event_id = %s AND channel_id = %s",
        (high_event.data["event_id"], low_channel),
    ) == 0


def test_disabled_action_rule_does_not_route(client, run_source: str) -> None:
    """A21: a disabled rule selects nothing, so no delivery row is written."""
    source = f"{run_source}-a21-off"
    channel_id = make_channel(client, run_source, "a21-off")
    created = client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a21-off",
            [{"field": "source", "operator": "eq", "value": source}],
            channel_id,
            enabled=False,
        ),
    )
    assert created.status == 201, created.body

    event = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert event.status == 201, event.body

    rows = client.get(
        "/v1/deliveries", query={"event_id": event.data["event_id"], "limit": 100}
    )
    assert rows.status == 200
    assert rows.data["total"] == 0


def test_action_rule_does_not_change_the_event(client, run_source: str) -> None:
    """A21: an action rule routes, and never creates, modifies, or suppresses.

    The event must exist exactly once with its original attributes whether or not a
    rule matched it, because an action rule is a routing decision rather than a
    filter on the audit trail.
    """
    source = f"{run_source}-a21-untouched"
    channel_id = make_channel(client, run_source, "a21-untouched")
    client.post(
        "/v1/action-rules",
        rule_body(
            f"{run_source}-a21-untouched",
            [{"field": "source", "operator": "eq", "value": source}],
            channel_id,
        ),
    )

    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 7})
    )
    assert created.status == 201, created.body

    detail = client.get(f"/v1/events/{created.data['event_id']}")
    assert detail.status == 200
    assert detail.data["type"] == "order.created"
    assert detail.data["source"] == source

    listed = client.get("/v1/events", query={"source": source, "limit": 100})
    assert listed.data["total"] == 1


def test_missing_action_rule_reads_as_not_found(client) -> None:
    """A21: an absent identifier reads 404 with 1003."""
    absent = client.get("/v1/action-rules/arule_000000000000000000000000")
    assert absent.status == 404
    assert absent.code == 1003

    deleted = client.delete("/v1/action-rules/arule_000000000000000000000000")
    assert deleted.status == 404
    assert deleted.code == 1003


def test_action_rules_are_listed_in_evaluation_order(client, run_source: str) -> None:
    """A21: the listing is ordered by priority, highest first.

    Evaluation order is part of the contract, so a listing that returned insertion
    order would misrepresent which rule an operator should expect to win.
    """
    channel_id = make_channel(client, run_source, "a21-order")
    for priority in (5, 50, 20):
        created = client.post(
            "/v1/action-rules",
            rule_body(
                f"{run_source}-a21-order-{priority}",
                [{"field": "source", "operator": "eq", "value": f"{run_source}-a21-order-{priority}"}],
                channel_id,
                priority=priority,
            ),
        )
        assert created.status == 201, created.body

    listed = client.get("/v1/action-rules")
    assert listed.status == 200
    mine = [
        row["priority"]
        for row in listed.data["list"]
        if row["name"].startswith(f"{run_source}-a21-order-")
    ]
    assert mine == sorted(mine, reverse=True)
