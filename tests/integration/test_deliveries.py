"""Acceptance A22, A23, A25, and B1: webhook delivery and bounded retry.

A delivery is a separate record from the event because it can fail, retry, and
eventually give up while the event stays intact. The checks here prove that
separation from both sides: a delivery that succeeds is recorded as delivered, a
delivery that keeps failing ends as dead, and in every case the event is still
queryable afterwards.

The receiver is a real loopback HTTP server. The behaviour under test is an HTTP
call, so a stub would test the stub, and the retry policy is decided from the
status code the destination actually returned.
"""

from __future__ import annotations

import time

import pytest

from support import database, ids
from support.receiver import Receiver

pytestmark = pytest.mark.integration

# The worker polls once per second by default, so a status change is visible within
# roughly one poll interval. The timeout is generous because a slow machine must not
# turn a correct service into a failure.
DELIVERY_TIMEOUT_SECONDS = 90.0
POLL_INTERVAL_SECONDS = 0.05


def channel_body(name: str, url: str) -> dict:
    """Return a valid webhook channel body pointing at a receiver."""
    return {"name": name, "kind": "webhook", "config": {"url": url}, "enabled": True}


def rule_body(name: str, source: str, channel_id: str) -> dict:
    """Return an action rule that selects one channel for one source."""
    return {
        "name": name,
        "enabled": True,
        "priority": 10,
        "conditions": [{"field": "source", "operator": "eq", "value": source}],
        "channel_id": channel_id,
    }


def envelope(source: str, event_id: str, event_type: str, data: dict) -> dict:
    """Return a valid CloudEvents envelope."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": event_type,
        "data": data,
    }


def make_channel(client, run_source: str, tag: str, url: str) -> str:
    """Create a channel pointing at a receiver and return its identifier."""
    response = client.post("/v1/channels", channel_body(f"{run_source}-{tag}", url))
    assert response.status == 201, response.body
    return response.data["channel_id"]


def make_rule(client, run_source: str, tag: str, source: str, channel_id: str) -> str:
    """Create an action rule and return its identifier."""
    response = client.post(
        "/v1/action-rules", rule_body(f"{run_source}-{tag}", source, channel_id)
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def deliveries_for(client, event_id: str) -> list[dict]:
    """Return every delivery recorded for one event."""
    response = client.get("/v1/deliveries", query={"event_id": event_id})
    assert response.status == 200, response.body
    return response.data["list"]


def wait_for_delivery(client, event_id: str, predicate, timeout: float = DELIVERY_TIMEOUT_SECONDS):
    """Poll the delivery list until one row satisfies the predicate.

    Polling the API rather than the table keeps the assertion on the documented
    surface, so a repository change cannot make the test pass while the endpoint
    reports something else.
    """
    deadline = time.monotonic() + timeout
    last: list[dict] = []
    while time.monotonic() < deadline:
        last = deliveries_for(client, event_id)
        for row in last:
            if predicate(row):
                return row
        time.sleep(POLL_INTERVAL_SECONDS)
    raise AssertionError(f"no delivery satisfied the predicate within {timeout}s: {last}")


def test_matching_rule_produces_a_delivery(client, run_source: str) -> None:
    """A22: an event matching an enabled rule produces a delivery carrying its id."""
    source = f"{run_source}-a22"
    with Receiver() as receiver:
        channel_id = make_channel(client, run_source, "a22", receiver.url)
        make_rule(client, run_source, "a22", source, channel_id)

        created = client.post(
            "/v1/events", envelope(source, ids.unique("a22"), "risk.delete", {"risk": "high"})
        )
        assert created.status == 201, created.body
        event_id = created.data["event_id"]

        assert receiver.wait_for(1), "the receiver saw no request"
        body = receiver.bodies()[0]

        assert body["event_id"] == event_id, "the payload must name the event it notifies about"
        assert body["channel_id"] == channel_id
        assert body["attempt"] == 1
        assert body["source"] == source
        assert body["type"] == "risk.delete"
        assert body["intake_path"] == "direct"

        row = wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
        assert row["attempts"] == 1
        assert row["last_error"] == "", "a successful delivery carries no error"
        assert row["channel_id"] == channel_id


def test_event_without_a_matching_rule_has_no_delivery(client, run_source: str) -> None:
    """A23: an event matching no rule produces no delivery row and stays queryable."""
    source = f"{run_source}-a23"

    created = client.post(
        "/v1/events", envelope(source, ids.unique("a23"), "audit.note", {"note": "nothing"})
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    # A rule exists for a different source, so this event must not be selected. The
    # absence of a row is the assertion: a delivery with no rule behind it would be
    # a notification about nothing.
    assert deliveries_for(client, event_id) == []

    read = client.get(f"/v1/events/{event_id}")
    assert read.status == 200, "an event with no delivery must still be readable"
    assert read.data["event_id"] == event_id


def test_successful_and_failed_deliveries_are_both_queryable(client, run_source: str) -> None:
    """A25: a delivered and a failing delivery are both readable with their status."""
    good_source = f"{run_source}-a25-good"
    bad_source = f"{run_source}-a25-bad"

    with Receiver() as good, Receiver(status=500) as bad:
        good_channel = make_channel(client, run_source, "a25-good", good.url)
        make_rule(client, run_source, "a25-good", good_source, good_channel)

        bad_channel = make_channel(client, run_source, "a25-bad", bad.url)
        make_rule(client, run_source, "a25-bad", bad_source, bad_channel)

        delivered_event = client.post(
            "/v1/events", envelope(good_source, ids.unique("a25g"), "risk.delete", {"n": 1})
        )
        assert delivered_event.status == 201, delivered_event.body
        delivered_id = delivered_event.data["event_id"]

        failing_event = client.post(
            "/v1/events", envelope(bad_source, ids.unique("a25b"), "risk.delete", {"n": 2})
        )
        assert failing_event.status == 201, failing_event.body
        failing_id = failing_event.data["event_id"]

        delivered = wait_for_delivery(
            client, delivered_id, lambda item: item["status"] == "delivered"
        )
        assert delivered["attempts"] == 1
        assert delivered["last_error"] == ""

        # The failing row is observed while it is still retrying, so the assertion
        # covers the pending state rather than only the terminal one.
        failing = wait_for_delivery(
            client,
            failing_id,
            lambda item: item["attempts"] >= 1 and item["last_error"] != "",
        )
        assert failing["status"] in {"pending", "dead"}
        assert "500" in failing["last_error"], failing["last_error"]

        # Both rows are readable through the single-delivery endpoint as well.
        for row in (delivered, failing):
            single = client.get(f"/v1/deliveries/{row['delivery_id']}")
            assert single.status == 200, single.body
            assert single.data["delivery_id"] == row["delivery_id"]


def test_failing_destination_retries_with_growing_intervals(client, run_source: str) -> None:
    """B1: a destination returning 500 is retried at growing intervals, then abandoned."""
    source = f"{run_source}-b1"

    with Receiver(status=500) as receiver:
        channel_id = make_channel(client, run_source, "b1", receiver.url)
        make_rule(client, run_source, "b1", source, channel_id)

        created = client.post(
            "/v1/events", envelope(source, ids.unique("b1"), "risk.delete", {"risk": "high"})
        )
        assert created.status == 201, created.body
        event_id = created.data["event_id"]

        row = wait_for_delivery(client, event_id, lambda item: item["status"] == "dead")

        # Every attempt produced exactly one request, so the attempt count and the
        # receiver's log agree. This holds whatever the configured budget is.
        assert receiver.wait_for(row["attempts"]), (
            f"the receiver saw {len(receiver.bodies())} requests but the row reports "
            f"{row['attempts']} attempts"
        )
        assert len(receiver.bodies()) == row["attempts"]
        assert row["attempts"] >= 2, "a retryable failure must be retried at least once"
        assert "500" in row["last_error"], row["last_error"]

        # The wait grows with the attempt count. The observed gap is the backoff plus
        # one poll interval, so the assertion is a ratio rather than an exact value:
        # an exact assertion would fail on a correct service.
        gaps = receiver.gaps()
        assert len(gaps) == row["attempts"] - 1
        for earlier, later in zip(gaps, gaps[1:]):
            assert later > earlier * 1.2, (
                f"retry spacing must grow, but {later:.2f}s did not exceed {earlier:.2f}s"
            )

        # The event survives the abandoned delivery. A dead row is kept as the
        # evidence that the action was never delivered.
        read = client.get(f"/v1/events/{event_id}")
        assert read.status == 200, "an abandoned delivery must not remove the event"
        assert read.data["event_id"] == event_id

        assert database.count("deliveries", "event_id = %s", (event_id,)) == 1
