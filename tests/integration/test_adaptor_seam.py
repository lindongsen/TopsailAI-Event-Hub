"""Acceptance D-2 and F9: delivery through external adaptor processes.

The seam is the boundary between Event Hub and the adaptor that performs the
action. This test proves the boundary works end-to-end: a channel of each kind
is created, an event is submitted, and the delivery row reaches "delivered"
after the adaptor process has performed the action.

The webhook kind is driven against a real loopback receiver. The local_notify
kind is driven against the log notifier, which writes to a file and returns
success without needing a display server.

Both tests assert that the delivery row reaches "delivered" with the correct
attempt count and no error, proving the adaptor process was spawned, the action
was performed, and the outcome was classified correctly.
"""

from __future__ import annotations

import time

import pytest

from support import ids
from support.receiver import Receiver

pytestmark = pytest.mark.integration

# The worker polls once per second by default, so a status change is visible within
# roughly one poll interval. The timeout is generous because a slow machine must not
# turn a correct service into a failure.
DELIVERY_TIMEOUT_SECONDS = 90.0
POLL_INTERVAL_SECONDS = 0.05


def webhook_channel_body(name: str, url: str) -> dict:
    """Return a valid webhook channel body pointing at a receiver."""
    return {"name": name, "kind": "webhook", "config": {"url": url}, "enabled": True}


def local_notify_channel_body(name: str) -> dict:
    """Return a valid local_notify channel body using the log notifier."""
    return {
        "name": name,
        "kind": "local_notify",
        "config": {"notifier": "log"},
        "enabled": True,
    }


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


def make_channel(client, run_source: str, tag: str, body: dict) -> str:
    """Create a channel and return its identifier."""
    body["name"] = f"{run_source}-{tag}"
    response = client.post("/v1/channels", body)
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


def test_webhook_channel_delivers_through_adaptor_process(client, run_source: str) -> None:
    """D-2: a webhook channel delivers through the external adaptor process.

    The test creates a webhook channel pointing at a real loopback receiver,
    submits an event, and asserts the delivery row reaches "delivered" with the
    correct attempt count. The receiver proves the adaptor process performed the
    HTTP call, and the delivery row proves the outcome was classified correctly.
    """
    source = f"{run_source}-adaptor-webhook"
    with Receiver() as receiver:
        channel_id = make_channel(
            client, run_source, "adaptor-webhook", webhook_channel_body("", receiver.url)
        )
        make_rule(client, run_source, "adaptor-webhook", source, channel_id)

        created = client.post(
            "/v1/events",
            envelope(source, ids.unique("adaptor-webhook"), "risk.delete", {"risk": "high"}),
        )
        assert created.status == 201, created.body
        event_id = created.data["event_id"]

        # The receiver proves the adaptor process performed the HTTP call.
        assert receiver.wait_for(1), "the receiver saw no request"
        body = receiver.bodies()[0]
        assert body["event_id"] == event_id
        assert body["channel_id"] == channel_id
        assert body["attempt"] == 1

        # The delivery row proves the outcome was classified correctly.
        row = wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
        assert row["attempts"] == 1
        assert row["last_error"] == "", "a successful delivery carries no error"
        assert row["channel_id"] == channel_id


def test_local_notify_channel_delivers_through_adaptor_process(client, run_source: str) -> None:
    """F9: a local_notify channel delivers through the external adaptor process.

    The test creates a local_notify channel using the log notifier, submits an
    event, and asserts the delivery row reaches "delivered". The log notifier
    writes to a file and returns success without needing a display server, so
    the test proves the adaptor process was spawned and the action was performed.
    """
    source = f"{run_source}-adaptor-local-notify"
    channel_id = make_channel(
        client, run_source, "adaptor-local-notify", local_notify_channel_body("")
    )
    make_rule(client, run_source, "adaptor-local-notify", source, channel_id)

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("adaptor-local-notify"), "audit.note", {"note": "test"}),
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    # The delivery row proves the adaptor process was spawned and the action was
    # performed. The log notifier returns success, so the delivery reaches
    # "delivered" with the correct attempt count and no error.
    row = wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
    assert row["attempts"] == 1
    assert row["last_error"] == "", "a successful delivery carries no error"
    assert row["channel_id"] == channel_id
