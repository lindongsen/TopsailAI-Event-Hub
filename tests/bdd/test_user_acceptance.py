"""Executable BDD scenarios for the event_hub user-visible behaviour.

The scenarios describe what a producer, an operator, and a consumer observe. They
run against a real service and a real database through the same support layer the
integration suite uses, because the behaviour under test is the collaboration
between the two: a mocked store would prove nothing about the transaction boundary
that makes a stored event always carry its labels.

These scenarios deliberately do not repeat the integration suite's technical
assertions. The integration suite proves that each endpoint honours its contract;
these scenarios prove that the three user stories hold end to end.

Isolation is per scenario, not per run. The suite runs against a live database that
already holds rows from earlier runs, so a scenario that asserted "the list is
empty" or "exactly one row came back" against a run-wide source would read another
scenario's data and fail for a reason that has nothing to do with the behaviour
under test. Every scenario therefore owns one source prefix, every row it creates
carries that prefix, every query it makes is filtered by it, and teardown deletes
exactly those rows.
"""

from __future__ import annotations

import os
import time
import urllib.parse
from collections.abc import Iterator
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
import pytest
from pytest_bdd import given, parsers, scenarios, then, when

from support import database, ids
from support.client import Client
from support.receiver import Receiver

scenarios("features/producer_submission.feature")
scenarios("features/operator_rules.feature")
scenarios("features/consumer_queries.feature")
scenarios("features/adaptor_seam.feature")

@dataclass
class World:
    """Hold the state one scenario owns."""

    client: Client | None = None
    source: str = ""
    event_source: str = ""
    channel_id: str = ""
    action_rule_id: str = ""
    signal_rule_id: str = ""
    label_rule_id: str = ""
    event_id: str = ""
    first: Any = None
    second: Any = None
    response: Any = None
    created_names: list[tuple[str, str]] = field(default_factory=list)
    receiver: Receiver | None = None
    script_path: Path | None = None

    def name(self, prefix: str) -> str:
        """Return a name scoped to this scenario so cleanup can find it."""
        return ids.unique(prefix)

    def scoped_source(self, label: str) -> str:
        """Return a source that carries the story's name and this scenario's prefix.

        The prefix comes first so teardown can delete every row the scenario
        created with one prefix match, and the story's own source name stays
        visible in the stored record.
        """
        return f"{self.source}-{label}"


@pytest.fixture
def world(base_url: str, running_service, database_ready) -> Iterator[World]:
    """Provide one isolated world per scenario, cleaned up afterwards."""
    value = World()
    value.source = ids.unique("bdd")
    value.client = Client(base_url, value.source)
    yield value
    if value.receiver is not None:
        value.receiver.stop()
    if value.script_path is not None and (value.script_path.exists() or value.script_path.is_symlink()):
        value.script_path.unlink()
        print(f"deleted test script {value.script_path}")
    for table, name in value.created_names:
        database.delete_named(table, "name", name)
    database.delete_events_by_source_prefix(value.source)


def receiver_url(world: World) -> str:
    """Start this scenario's receiver and return the URL a channel should use.

    The receiver is the tracked support class the integration suite uses, so the
    suite needs no external process and no fixed port. A fixed port would collide
    with a developer's own receiver and with a parallel run, and the collision
    would surface as an unrelated failure. The port is ephemeral and reported by
    the receiver itself.
    """
    if world.receiver is None:
        world.receiver = Receiver().start()
    return world.receiver.url


def submit_event(
    world: World,
    event_type: str,
    source: str | None = None,
    event_id: str | None = None,
) -> Any:
    """Submit one event and return the parsed response."""
    payload = {
        "specversion": "1.0",
        "id": event_id or ids.unique("evt"),
        "source": source or world.source,
        "type": event_type,
        "data": {"note": "bdd"},
    }
    return world.client.post("/v1/events", payload)


def create_channel(world: World) -> str:
    """Create a webhook channel pointing at the loopback receiver."""
    body = {
        "name": world.name("bdd-channel"),
        "kind": "webhook",
        "config": {"url": receiver_url(world)},
    }
    response = world.client.post("/v1/channels", body)
    assert response.code == 0, response.body
    world.created_names.append(("channels", body["name"]))
    return response.data["channel_id"]


def create_action_rule(
    world: World, conditions: list[dict[str, str]], enabled: bool = True
) -> str:
    """Create an action rule bound to the scenario's channel.

    A scenario that only asserts "no delivery happened" still needs a channel,
    because an action rule without one is rejected before it can be evaluated.
    Creating the channel here keeps that requirement out of the feature text,
    where it would be noise: the story is about the rule, not the channel.
    """
    if not world.channel_id:
        world.channel_id = create_channel(world)
    body = {
        "name": world.name("bdd-action"),
        "channel_id": world.channel_id,
        "enabled": enabled,
        "conditions": conditions,
    }
    response = world.client.post("/v1/action-rules", body)
    assert response.code == 0, response.body
    world.created_names.append(("action_rules", body["name"]))
    return response.data["rule_id"]


def deliveries_for(world: World, event_id: str) -> list[dict[str, Any]]:
    """Return the delivery rows recorded for one event."""
    response = world.client.get(f"/v1/deliveries?event_id={urllib.parse.quote(event_id)}")
    assert response.code == 0, response.body
    return response.data["list"]


def events_for_source(world: World, source: str) -> list[dict[str, Any]]:
    """Return the events stored under one exact source."""
    response = world.client.get(f"/v1/events?source={urllib.parse.quote(source)}")
    assert response.code == 0, response.body
    return response.data["list"]


# --- producer submission -------------------------------------------------


@given("a running event_hub service")
def running_service_ready(world: World) -> None:
    """Assert the service answers before a scenario relies on it."""
    response = world.client.get("/healthz")
    assert response.status == 200, response.body


@when(parsers.parse('I submit an event of type "{event_type}" from source "{source}"'))
def submit_typed_event(world: World, event_type: str, source: str) -> None:
    """Submit one event with an explicit type and source."""
    world.event_source = world.scoped_source(source)
    world.response = submit_event(world, event_type, source=world.event_source)
    if world.response.code == 0:
        world.event_id = world.response.data["event_id"]


@when("I submit the same event twice")
def submit_twice(world: World) -> None:
    """Submit one identical event twice to observe deduplication."""
    event_id = ids.unique("evt")
    world.first = submit_event(world, "order.deleted", event_id=event_id)
    world.second = submit_event(world, "order.deleted", event_id=event_id)
    world.event_id = world.first.data["event_id"]


@when(parsers.parse('I submit an event without "{attribute}"'))
def submit_without_attribute(world: World, attribute: str) -> None:
    """Submit an event with one required attribute removed."""
    payload = {
        "specversion": "1.0",
        "id": ids.unique("evt"),
        "source": world.source,
        "type": "order.deleted",
    }
    payload.pop(attribute)
    world.response = world.client.post("/v1/events", payload)


@then("the submission succeeds")
def submission_succeeds(world: World) -> None:
    """Assert the submission was accepted."""
    assert world.response.code == 0, world.response.body
    assert world.response.status in (200, 201), world.response.status


@then("the response carries an event identifier")
def response_has_identifier(world: World) -> None:
    """Assert the response names the stored record."""
    assert world.event_id.startswith("evt_"), world.event_id


@then("the event can be read back by that identifier")
def event_readable(world: World) -> None:
    """Assert the identifier resolves to the stored record."""
    response = world.client.get(f"/v1/events/{world.event_id}")
    assert response.code == 0, response.body
    assert response.data["event_id"] == world.event_id


@then("the first submission reports the event was created")
def first_created(world: World) -> None:
    """Assert the first submission stored a new record."""
    assert world.first.code == 0, world.first.body
    assert world.first.data["created"] is True, world.first.data


@then("the second submission reports the event already existed")
def second_existed(world: World) -> None:
    """Assert the repeat submission did not store a second record."""
    assert world.second.code == 0, world.second.body
    assert world.second.data["created"] is False, world.second.data


@then("both submissions return the same event identifier")
def same_identifier(world: World) -> None:
    """Assert deduplication returns one stable identifier."""
    assert world.first.data["event_id"] == world.second.data["event_id"]


@then("the submission is refused")
def submission_refused(world: World) -> None:
    """Assert the malformed submission was rejected."""
    assert world.response.status == 400, world.response.status
    assert world.response.code != 0, world.response.body


@then(parsers.parse('the refusal names the missing attribute "{attribute}"'))
def refusal_names_attribute(world: World, attribute: str) -> None:
    """Assert the refusal tells the producer which attribute was missing."""
    assert attribute in world.response.message, world.response.message


# --- operator rules ------------------------------------------------------


@given("a webhook channel that accepts deliveries")
def webhook_channel(world: World) -> None:
    """Create the channel every delivery scenario needs."""
    world.channel_id = create_channel(world)


@given(parsers.parse('an action rule that matches type "{event_type}"'))
def action_rule_for_type(world: World, event_type: str) -> None:
    """Create an enabled action rule matching one event type."""
    world.action_rule_id = create_action_rule(
        world, [{"field": "type", "operator": "eq", "value": event_type}]
    )


@given(parsers.parse('a disabled action rule that matches type "{event_type}"'))
def disabled_action_rule(world: World, event_type: str) -> None:
    """Create a disabled action rule matching one event type."""
    world.action_rule_id = create_action_rule(
        world, [{"field": "type", "operator": "eq", "value": event_type}], enabled=False
    )


@given(parsers.parse('an action rule that matches label "{key}={value}"'))
def action_rule_for_label(world: World, key: str, value: str) -> None:
    """Create an action rule matching one label."""
    world.action_rule_id = create_action_rule(
        world, [{"field": f"label.{key}", "operator": "eq", "value": value}]
    )


@given(parsers.parse('a label rule that assigns "{key}={value}" when type is "{event_type}"'))
def label_rule(world: World, key: str, value: str, event_type: str) -> None:
    """Create a label rule that classifies one event type."""
    body = {
        "name": world.name("bdd-label"),
        "enabled": True,
        "priority": 0,
        "conditions": [{"field": "type", "operator": "eq", "value": event_type}],
        "labels": {key: value},
    }
    response = world.client.post("/v1/label-rules", body)
    assert response.code == 0, response.body
    world.created_names.append(("label_rules", body["name"]))
    world.label_rule_id = response.data["rule_id"]


@given(parsers.parse('a signal rule that matches type "{event_type}"'))
def signal_rule(world: World, event_type: str) -> None:
    """Create a signal rule that promotes one signal type."""
    body = {
        "name": world.name("bdd-signal"),
        "enabled": True,
        "priority": 0,
        "conditions": [{"field": "type", "operator": "eq", "value": event_type}],
    }
    response = world.client.post("/v1/signal-rules", body)
    assert response.code == 0, response.body
    world.created_names.append(("signal_rules", body["name"]))
    world.signal_rule_id = response.data["rule_id"]


@given(parsers.parse('an event of type "{event_type}" from source "{source}"'))
def existing_event(world: World, event_type: str, source: str) -> None:
    """Store one event so a query scenario has data."""
    world.event_source = world.scoped_source(source)
    response = submit_event(world, event_type, source=world.event_source)
    assert response.code == 0, response.body


@when(parsers.parse('I submit an event of type "{event_type}"'))
def submit_event_only(world: World, event_type: str) -> None:
    """Submit one event of the given type."""
    world.response = submit_event(world, event_type)
    assert world.response.code == 0, world.response.body
    world.event_id = world.response.data["event_id"]


@when(parsers.parse('I submit a signal of type "{event_type}"'))
def submit_signal(world: World, event_type: str) -> None:
    """Submit one signal of the given type."""
    payload = {
        "specversion": "1.0",
        "id": ids.unique("sig"),
        "source": world.source,
        "type": event_type,
        "data": {"note": "bdd"},
    }
    world.response = world.client.post("/v1/signals", payload)
    assert world.response.code == 0, world.response.body


@then("a delivery is recorded for that event")
def delivery_recorded(world: World) -> None:
    """Assert the intake path planned a delivery."""
    rows = deliveries_for(world, world.event_id)
    assert len(rows) == 1, rows


@then("the delivery reports the action rule that selected it")
def delivery_names_rule(world: World) -> None:
    """Assert the delivery names the rule, so an operator can explain it."""
    rows = deliveries_for(world, world.event_id)
    assert rows[0]["action_rule_id"] == world.action_rule_id, rows[0]


@then("the delivery reaches the delivered state")
def delivery_delivered(world: World) -> None:
    """Assert the notification actually arrived at the receiver.

    The status column alone is not evidence: it records what the sender decided,
    not what the destination received. The receiver is owned by this scenario, so
    the step can assert the request arrived and that its body names the event.

    For local_notify channels, there is no receiver to assert on, so the step
    only checks that the delivery reached the delivered state.
    """
    deadline = time.time() + 20
    while time.time() < deadline:
        rows = deliveries_for(world, world.event_id)
        if rows and rows[0]["status"] == "delivered":
            break
        time.sleep(0.5)
    else:
        rows = deliveries_for(world, world.event_id)
        pytest.fail(f"delivery did not reach delivered: {rows}")

    # Only assert on the receiver if one was created (webhook channels).
    if world.receiver is not None:
        assert world.receiver.wait_for(1, timeout=5.0), "the receiver saw no request"
        body = world.receiver.bodies()[0]
        assert body["event_id"] == world.event_id, body


@then("no delivery is recorded for that event")
def no_delivery(world: World) -> None:
    """Assert no rule selected this event."""
    rows = deliveries_for(world, world.event_id)
    assert rows == [], rows


@then(parsers.parse('the stored event carries the label "{key}={value}"'))
def event_has_label(world: World, key: str, value: str) -> None:
    """Assert the label rule classified the stored record."""
    response = world.client.get(f"/v1/events/{world.event_id}")
    assert response.code == 0, response.body
    labels = {(item["key"], item["value"]) for item in response.data["labels"]}
    assert (key, value) in labels, labels


@then(parsers.parse('an event is stored with intake path "{path}"'))
def event_intake_path(world: World, path: str) -> None:
    """Assert the signal was promoted into a stored event."""
    signal_id = world.response.data["signal_id"]
    rows = events_for_source(world, world.source)
    matching = [row for row in rows if row["intake_path"] == path]
    assert matching, f"no event with intake path {path} for signal {signal_id}"


@then("the stored event names the signal rule that promoted it")
def event_names_signal_rule(world: World) -> None:
    """Assert the promoted event records which rule promoted it."""
    rows = events_for_source(world, world.source)
    promoted = [row for row in rows if row["intake_path"] == "signal"]
    assert promoted, rows
    assert promoted[0]["signal_rule_id"] == world.signal_rule_id, promoted[0]


@then("no event is stored for that signal")
def no_event_stored(world: World) -> None:
    """Assert an unmatched signal produced no event."""
    rows = events_for_source(world, world.source)
    assert rows == [], rows


# --- adaptor seam ---------------------------------------------------------


@given("a local_notify channel using the log notifier")
def local_notify_channel(world: World) -> None:
    """Create a local_notify channel using the log notifier."""
    body = {
        "name": world.name("bdd-local-notify"),
        "kind": "local_notify",
        "config": {"notifier": "log"},
    }
    response = world.client.post("/v1/channels", body)
    assert response.code == 0, response.body
    world.created_names.append(("channels", body["name"]))
    world.channel_id = response.data["channel_id"]


def script_directory() -> Path:
    """Return the directory the running adaptor reads scripts from."""
    raw = os.environ.get("EVENT_HUB_SCRIPT_DIR", "").strip()
    return Path(raw or "/tmp/event_hub_scripts")


@given("a script channel running a deployment-owned script")
def script_channel(world: World) -> None:
    """Create a script channel whose script this scenario owns and removes."""
    directory = script_directory()
    directory.mkdir(parents=True, exist_ok=True)
    os.chmod(directory, 0o755)

    path = directory / f"{world.name('bdd-script')}.sh"
    path.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    os.chmod(path, 0o755)
    world.script_path = path

    body = {
        "name": world.name("bdd-script-channel"),
        "kind": "script",
        "config": {"script": path.name},
    }
    response = world.client.post("/v1/channels", body)
    assert response.code == 0, response.body
    world.created_names.append(("channels", body["name"]))
    world.channel_id = response.data["channel_id"]


@when('I create a script channel naming the absolute path "/bin/sh"')
def create_script_channel_absolute(world: World) -> None:
    """Create a script channel naming an absolute path, expecting rejection."""
    body = {
        "name": world.name("bdd-script-absolute"),
        "kind": "script",
        "config": {"script": "/bin/sh"},
    }
    world.response = world.client.post("/v1/channels", body)


@when(parsers.parse('I create a channel of kind "{kind}"'))
def create_channel_of_kind(world: World, kind: str) -> None:
    """Create a channel of the given kind, expecting rejection."""
    body = {
        "name": world.name("bdd-unknown-kind"),
        "kind": kind,
        "config": {},
    }
    world.response = world.client.post("/v1/channels", body)


@when("I create a webhook channel with an invalid URL")
def create_webhook_with_invalid_url(world: World) -> None:
    """Create a webhook channel with an invalid URL, expecting rejection."""
    body = {
        "name": world.name("bdd-invalid-url"),
        "kind": "webhook",
        "config": {"url": "not-a-valid-url"},
    }
    world.response = world.client.post("/v1/channels", body)


@then("the API rejects the channel with a clear error")
def channel_rejected(world: World) -> None:
    """Assert the channel creation was rejected with a clear error."""
    assert world.response.status == 400, world.response.status
    assert world.response.code != 0, world.response.body
    assert world.response.message, "the error message must not be empty"


@then("the delivery reports one attempt")
def delivery_reports_one_attempt(world: World) -> None:
    """Assert the delivery row reports exactly one attempt."""
    rows = deliveries_for(world, world.event_id)
    assert rows, rows
    assert rows[0]["attempts"] == 1, rows[0]
# --- consumer queries ----------------------------------------------------


@when(parsers.parse('I query events with label "{key}={value}"'))
def query_by_label(world: World, key: str, value: str) -> None:
    """Query events by one label pair, restricted to this scenario's source."""
    label = urllib.parse.quote(f"{key}={value}")
    source = urllib.parse.quote(world.event_source)
    world.response = world.client.get(f"/v1/events?label={label}&source={source}")


@when(parsers.parse('I query events with type "{event_type}"'))
def query_by_type(world: World, event_type: str) -> None:
    """Query events by type, restricted to this scenario's source."""
    event_type = urllib.parse.quote(event_type)
    source = urllib.parse.quote(world.event_source)
    world.response = world.client.get(f"/v1/events?type={event_type}&source={source}")


@when("I query events with a label filter that is not key equals value")
def query_malformed_label(world: World) -> None:
    """Query events with a label filter missing the separator."""
    world.response = world.client.get("/v1/events?label=riskhigh")


@when("I read that event back")
def read_event(world: World) -> None:
    """Read the most recently stored event of this scenario."""
    rows = events_for_source(world, world.event_source)
    assert rows, world.event_source
    world.event_id = rows[0]["event_id"]
    world.response = world.client.get(f"/v1/events/{world.event_id}")


@then("only the labelled event is returned")
def only_labelled(world: World) -> None:
    """Assert the label filter excluded the unlabelled record."""
    assert world.response.code == 0, world.response.body
    rows = world.response.data["list"]
    assert len(rows) == 1, rows
    assert rows[0]["type"] == "order.deleted", rows[0]


@then("only the matching event is returned")
def only_matching(world: World) -> None:
    """Assert the type filter excluded the other record."""
    assert world.response.code == 0, world.response.body
    rows = world.response.data["list"]
    assert len(rows) == 1, rows
    assert rows[0]["type"] == "order.deleted", rows[0]


@then("the query is refused")
def query_refused(world: World) -> None:
    """Assert the malformed filter was rejected."""
    assert world.response.status == 400, world.response.status
    assert world.response.code != 0, world.response.body


@then("the refusal explains the expected label format")
def refusal_explains_format(world: World) -> None:
    """Assert the refusal tells the consumer the expected shape."""
    assert "<key>=<value>" in world.response.message, world.response.message


@then("the response names the source and the intake path")
def response_names_origin(world: World) -> None:
    """Assert origin fields survive storage and are returned."""
    assert world.response.code == 0, world.response.body
    assert world.response.data["source"] == world.event_source, world.response.data
    assert world.response.data["intake_path"] == "direct", world.response.data


@then("the response carries no identity field")
def response_has_no_identity(world: World) -> None:
    """Assert identity is never stored, so it can never be returned."""
    forbidden = {"external_id", "user_id", "identity", "owner_id"}
    assert forbidden.isdisjoint(world.response.data.keys()), world.response.data.keys()
