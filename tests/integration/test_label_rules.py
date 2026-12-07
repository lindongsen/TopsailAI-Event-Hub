"""Acceptance A9 and A13: label rules are managed, and their vocabulary is open.

A label rule attaches labels to an event whose attributes match its conditions. It
never decides whether an event exists, so nothing here asserts that an event was
suppressed.

The vocabulary belongs to the operator. A13 is the check that a key the service has
never heard of works without a code change, which is what makes the service usable
for a business it does not know.
"""

from __future__ import annotations

import pytest

from support import ids

pytestmark = pytest.mark.integration


def rule_body(name: str, conditions: list[dict], labels: dict, **overrides: object) -> dict:
    """Return a label rule body with the given conditions and labels."""
    body = {
        "name": name,
        "enabled": True,
        "priority": 10,
        "conditions": conditions,
        "labels": labels,
    }
    body.update(overrides)
    return body


def test_label_rule_lifecycle(client, run_source: str) -> None:
    """A9: a rule can be created, read, listed, updated, and deleted.

    The read must return the labels, not only the conditions: a rule whose labels
    cannot be read back cannot be reviewed by an operator.
    """
    source = f"{run_source}-a9"
    name = f"{run_source}-a9-rule"

    created = client.post(
        "/v1/label-rules",
        rule_body(
            name,
            [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "auth.login"},
            ],
            {"risk": "high"},
        ),
    )
    assert created.status == 201, created.body
    rule_id = created.data["rule_id"]
    assert rule_id.startswith("lrule_")

    fetched = client.get(f"/v1/label-rules/{rule_id}")
    assert fetched.status == 200
    assert fetched.data["rule_id"] == rule_id
    assert fetched.data["name"] == name
    assert fetched.data["enabled"] is True
    assert fetched.data["priority"] == 10
    assert fetched.data["labels"] == {"risk": "high"}
    assert len(fetched.data["conditions"]) == 2

    listed = client.get("/v1/label-rules")
    assert listed.status == 200
    assert rule_id in [rule["rule_id"] for rule in listed.data["list"]]

    updated = client.put(
        f"/v1/label-rules/{rule_id}",
        rule_body(
            name,
            [{"field": "source", "operator": "eq", "value": source}],
            {"risk": "medium", "team": "billing"},
            enabled=False,
            priority=30,
        ),
    )
    assert updated.status == 200, updated.body
    assert updated.data["rule_id"] == rule_id
    assert updated.data["enabled"] is False
    assert updated.data["priority"] == 30
    assert updated.data["labels"] == {"risk": "medium", "team": "billing"}
    assert len(updated.data["conditions"]) == 1
    assert updated.data["create_at_ms"] == fetched.data["create_at_ms"]

    deleted = client.delete(f"/v1/label-rules/{rule_id}")
    assert deleted.status == 200
    assert deleted.data["deleted"] is True

    gone = client.get(f"/v1/label-rules/{rule_id}")
    assert gone.status == 404
    assert gone.code == 1003


def test_label_rule_accepts_a_key_the_service_has_never_seen(
    client, run_source: str
) -> None:
    """A13: a custom key and value work without any service change.

    The service must not carry a fixed vocabulary. A key such as `biz_domain` with
    a value such as `settlement` is the normal case, not an extension.
    """
    source = f"{run_source}-a13"
    name = f"{run_source}-a13-rule"

    created = client.post(
        "/v1/label-rules",
        rule_body(
            name,
            [{"field": "source", "operator": "eq", "value": source}],
            {"biz_domain": "settlement", "cost_center": "cc-4471"},
        ),
    )
    assert created.status == 201, created.body
    rule_id = created.data["rule_id"]

    fetched = client.get(f"/v1/label-rules/{rule_id}")
    assert fetched.status == 200
    assert fetched.data["labels"] == {
        "biz_domain": "settlement",
        "cost_center": "cc-4471",
    }

    event = client.post(
        "/v1/events",
        {
            "id": ids.unique("evt"),
            "source": source,
            "specversion": "1.0",
            "type": "order.settled",
            "data": {"amount": 1200},
        },
    )
    assert event.status == 201, event.body

    detail = client.get(f"/v1/events/{event.data['event_id']}")
    assert detail.status == 200
    assert detail.data["labels"] == [
        {"key": "biz_domain", "value": "settlement"},
        {"key": "cost_center", "value": "cc-4471"},
    ]


def test_label_rule_rejects_an_unusable_definition(client, run_source: str) -> None:
    """A9: a rule that cannot be evaluated is refused, and the code says which.

    An empty label set would attach nothing, and an empty label key would produce a
    label no query can name. A `label.<key>` condition is refused because a label
    rule that read labels would depend on the order in which rules ran.
    """
    source = f"{run_source}-a9-bad"
    conditions = [{"field": "source", "operator": "eq", "value": source}]

    empty_labels = client.post(
        "/v1/label-rules", rule_body(f"{run_source}-a9-empty", conditions, {})
    )
    assert empty_labels.status == 400
    assert empty_labels.code == 1007

    empty_key = client.post(
        "/v1/label-rules", rule_body(f"{run_source}-a9-key", conditions, {"": "x"})
    )
    assert empty_key.status == 400
    assert empty_key.code == 1007

    empty_conditions = client.post(
        "/v1/label-rules", rule_body(f"{run_source}-a9-cond", [], {"risk": "high"})
    )
    assert empty_conditions.status == 400
    assert empty_conditions.code == 1007

    label_condition = client.post(
        "/v1/label-rules",
        rule_body(
            f"{run_source}-a9-label",
            [{"field": "label.risk", "operator": "eq", "value": "high"}],
            {"risk": "high"},
        ),
    )
    assert label_condition.status == 400
    assert label_condition.code == 1007
