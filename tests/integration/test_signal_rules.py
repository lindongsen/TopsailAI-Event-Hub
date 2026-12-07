"""Acceptance A5 through A8: signal rules decide whether a signal becomes an event.

A signal rule answers one question only: should this raw observation become an
event. It never attaches labels and never selects a delivery channel, so a test
here must not assert anything about labels or deliveries.

Every count is a delta measured around the submissions, because the database holds
rows from earlier units and an absolute count would fail on a correct service.
"""

from __future__ import annotations

import pytest

from support import database, ids

pytestmark = pytest.mark.integration


def rule_body(name: str, conditions: list[dict], **overrides: object) -> dict:
    """Return a signal rule body with the given conditions."""
    body = {"name": name, "enabled": True, "priority": 10, "conditions": conditions}
    body.update(overrides)
    return body


def event_count(source: str) -> int:
    """Return how many events one source currently holds."""
    return database.count("events", "source = %s", (source,))


def submit_signal(client, source: str, signal_type: str, data: dict | None = None):
    """Submit one raw signal and return the response."""
    body = {"id": ids.unique("sig"), "source": source, "type": signal_type}
    if data is not None:
        body["data"] = data
    return client.post("/v1/signals", body)


def test_signal_rule_lifecycle(client, run_source: str) -> None:
    """A5: a rule can be created, read, updated, and deleted.

    The read must return the complete definition, not only an identifier: a rule
    whose conditions cannot be read back cannot be reviewed by an operator.
    """
    source = f"{run_source}-a5"
    name = f"{run_source}-a5-rule"

    created = client.post(
        "/v1/signal-rules",
        rule_body(
            name,
            [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "log.error"},
            ],
        ),
    )
    assert created.status == 201, created.body
    rule_id = created.data["rule_id"]
    assert rule_id.startswith("rule_")

    fetched = client.get(f"/v1/signal-rules/{rule_id}")
    assert fetched.status == 200
    assert fetched.data["rule_id"] == rule_id
    assert fetched.data["name"] == name
    assert fetched.data["enabled"] is True
    assert fetched.data["priority"] == 10
    assert len(fetched.data["conditions"]) == 2
    assert fetched.data["conditions"][0]["field"] == "source"
    assert fetched.data["conditions"][1]["operator"] == "eq"

    listed = client.get("/v1/signal-rules")
    assert listed.status == 200
    assert rule_id in [rule["rule_id"] for rule in listed.data["list"]]

    updated = client.put(
        f"/v1/signal-rules/{rule_id}",
        rule_body(
            name,
            [{"field": "source", "operator": "eq", "value": source}],
            enabled=False,
            priority=25,
        ),
    )
    assert updated.status == 200, updated.body
    assert updated.data["rule_id"] == rule_id
    assert updated.data["enabled"] is False
    assert updated.data["priority"] == 25
    assert len(updated.data["conditions"]) == 1
    assert updated.data["create_at_ms"] == fetched.data["create_at_ms"]

    deleted = client.delete(f"/v1/signal-rules/{rule_id}")
    assert deleted.status == 200
    assert deleted.data["deleted"] is True

    gone = client.get(f"/v1/signal-rules/{rule_id}")
    assert gone.status == 404
    assert gone.code == 1003


def test_signal_rule_rejects_an_unusable_definition(client, run_source: str) -> None:
    """A5: a rule that would promote every signal is refused.

    An empty condition list is the dangerous case: it matches everything, so a
    single mistake would turn every log line in the system into an event.
    """
    empty = client.post("/v1/signal-rules", rule_body(f"{run_source}-a5-empty", []))
    assert empty.status == 400
    assert empty.code == 1007

    unknown_operator = client.post(
        "/v1/signal-rules",
        rule_body(
            f"{run_source}-a5-op",
            [{"field": "source", "operator": "equals", "value": "x"}],
        ),
    )
    assert unknown_operator.status == 400
    assert unknown_operator.code == 1007

    label_condition = client.post(
        "/v1/signal-rules",
        rule_body(
            f"{run_source}-a5-label",
            [{"field": "label.risk", "operator": "eq", "value": "high"}],
        ),
    )
    assert label_condition.status == 400
    assert label_condition.code == 1007


def test_matching_signal_creates_exactly_one_event(client, run_source: str) -> None:
    """A6: a match creates one event, and a non-match creates none.

    The count is a delta around the two submissions. An absolute count would fail
    on a correct service, because the database already holds rows from earlier
    units.
    """
    source = f"{run_source}-a6"
    client.post(
        "/v1/signal-rules",
        rule_body(
            f"{run_source}-a6-rule",
            [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "log.error"},
            ],
        ),
    )

    before = event_count(source)

    matched = submit_signal(client, source, "log.error")
    assert matched.status == 201, matched.body
    assert matched.data["matched"] is True
    assert matched.data["created"] is True
    assert matched.data["event_id"].startswith("evt_")

    after_match = event_count(source)
    assert after_match - before == 1

    unmatched = submit_signal(client, source, "log.info")
    assert unmatched.status == 200, unmatched.body
    assert unmatched.data["matched"] is False
    assert unmatched.data["created"] is False
    assert "event_id" not in unmatched.data

    after_unmatched = event_count(source)
    assert after_unmatched == after_match


def test_conditions_are_combined_with_and(client, run_source: str) -> None:
    """A7: both conditions must hold, so either one alone creates nothing.

    Three signals are needed, not two. With two, one of the conditions is never
    exercised on its own, so a service that ignored the second condition would
    still pass.
    """
    source = f"{run_source}-a7"
    client.post(
        "/v1/signal-rules",
        rule_body(
            f"{run_source}-a7-rule",
            [
                {"field": "data.level", "operator": "eq", "value": "error"},
                {"field": "data.service", "operator": "eq", "value": "payment"},
            ],
        ),
    )

    before = event_count(source)

    both = submit_signal(
        client, source, "log.line", {"level": "error", "service": "payment"}
    )
    assert both.status == 201, both.body
    assert both.data["matched"] is True
    assert event_count(source) - before == 1

    first_only = submit_signal(
        client, source, "log.line", {"level": "error", "service": "search"}
    )
    assert first_only.status == 200, first_only.body
    assert first_only.data["matched"] is False
    assert event_count(source) - before == 1

    second_only = submit_signal(
        client, source, "log.line", {"level": "info", "service": "payment"}
    )
    assert second_only.status == 200, second_only.body
    assert second_only.data["matched"] is False
    assert event_count(source) - before == 1


def test_disabled_rule_does_not_participate(client, run_source: str) -> None:
    """A8: a disabled rule is skipped, so a matching signal creates no event.

    The rule is disabled through the API rather than through SQL, because the
    behaviour under test is that the service honours the flag. Setting the flag
    behind the service's back would prove nothing about the service.
    """
    source = f"{run_source}-a8"
    created = client.post(
        "/v1/signal-rules",
        rule_body(
            f"{run_source}-a8-rule",
            [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "log.error"},
            ],
        ),
    )
    assert created.status == 201, created.body
    rule_id = created.data["rule_id"]

    enabled = submit_signal(client, source, "log.error")
    assert enabled.status == 201, enabled.body
    assert enabled.data["matched"] is True

    disabled = client.put(
        f"/v1/signal-rules/{rule_id}",
        rule_body(
            created.data["name"],
            [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "log.error"},
            ],
            enabled=False,
        ),
    )
    assert disabled.status == 200, disabled.body
    assert disabled.data["enabled"] is False

    before = event_count(source)

    skipped = submit_signal(client, source, "log.error")
    assert skipped.status == 200, skipped.body
    assert skipped.data["matched"] is False
    assert skipped.data["created"] is False
    assert event_count(source) == before

    still_listed = client.get(f"/v1/signal-rules/{rule_id}")
    assert still_listed.status == 200
    assert still_listed.data["enabled"] is False
