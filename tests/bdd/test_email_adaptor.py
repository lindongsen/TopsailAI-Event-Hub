"""Executable BDD scenarios for the email adaptor.

The mailbox account is deployment configuration, so the service under test must be
started with it. The shared service the other scenarios talk to is started without
a mailbox account, and an email channel could not be created against it. This
module therefore owns its own service, its own database file, and its own loopback
SMTP server, and the scenarios prove the operator-visible behaviour end to end:
a matched event reaches the mailbox, and a channel that tries to name the account
is refused at creation.
"""

from __future__ import annotations

import os
import socket
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

import pytest
from pytest_bdd import given, parsers, scenarios, then, when

from support import ids, service
from support.client import Client
from support.smtp_server import SmtpServer

scenarios("features/email_adaptor.feature")

DELIVERY_TIMEOUT_SECONDS = 90.0
POLL_INTERVAL_SECONDS = 0.05

# A value that is obviously not a credential: it exists only to prove the adaptor
# scrubs the password out of every diagnostic it reports.
TEST_PASSWORD = "test-only-not-a-real-password"


def _tmp_root() -> Path:
    """Return the workspace temporary folder, created when absent."""
    root = Path(__file__).resolve().parents[2] / ".tmp"
    root.mkdir(parents=True, exist_ok=True)
    return root


def free_port() -> int:
    """Return a port nothing is listening on, for the service under test."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
        probe.bind(("127.0.0.1", 0))
        return int(probe.getsockname()[1])


@dataclass
class Mailbox:
    """Hold the loopback SMTP server and the service configured to use it."""

    server: SmtpServer
    client: Client


@pytest.fixture(scope="module")
def mailbox() -> Iterator[Mailbox]:
    """Start a loopback SMTP server and a service configured to use it.

    The service owns its own SQLite file so its worker cannot claim a delivery
    another scenario created, and the file is removed when the module finishes.
    """
    server = SmtpServer().start()
    port = free_port()
    database = _tmp_root() / f"bdd-email-{ids.run_suffix()}.db"
    log_path = _tmp_root() / "bdd-email-service.log"

    env = os.environ.copy()
    env.update(
        {
            "EVENT_HUB_PORT": str(port),
            "EVENT_HUB_HOST": "127.0.0.1",
            "EVENT_HUB_DATABASE_DRIVER": "sqlite",
            "EVENT_HUB_DATABASE_DSN": str(database),
            "EVENT_HUB_DELIVERY_POLL_INTERVAL_MS": "100",
            "EVENT_HUB_EMAIL_SMTP_HOST": "127.0.0.1",
            "EVENT_HUB_EMAIL_SMTP_PORT": str(server.port),
            "EVENT_HUB_EMAIL_USERNAME": "event-hub@example.com",
            "EVENT_HUB_EMAIL_PASSWORD": TEST_PASSWORD,
            "EVENT_HUB_EMAIL_FROM": "event-hub@example.com",
            "EVENT_HUB_EMAIL_TLS": "none",
        }
    )

    url = f"http://127.0.0.1:{port}"
    handle = service.Service(service.binary_path(), url, log_path, env=env)
    handle.start()
    try:
        yield Mailbox(server, Client(url, ids.source("bdd-email")))
    finally:
        handle.stop()
        server.stop()
        for suffix in ("", "-wal", "-shm"):
            path = Path(str(database) + suffix)
            if path.exists():
                path.unlink()
                print(f"deleted test database {path}")


@dataclass
class World:
    """Hold the state one scenario owns."""

    client: Client
    source: str
    channel_id: str = ""
    event_id: str = ""
    response: Any = None
    created_names: list[tuple[str, str]] = field(default_factory=list)

    def name(self, prefix: str) -> str:
        """Return a name scoped to this scenario so cleanup can find it."""
        return ids.unique(prefix)


@pytest.fixture
def world(mailbox: Mailbox) -> World:
    """Provide one isolated world per scenario.

    The module owns its own database file and removes it at teardown, so a
    scenario needs no per-row cleanup: nothing it creates outlives the module.
    """
    return World(mailbox.client, ids.source("bdd-email"))


@given("a running event_hub service with a mailbox account configured")
def service_with_mailbox(world: World) -> None:
    """Assert the service answers before a scenario relies on it."""
    response = world.client.get("/healthz")
    assert response.status == 200, response.body


@given("an email channel naming a recipient and a subject")
def email_channel(world: World) -> None:
    """Create an email channel naming only recipients, a subject, and a body."""
    body = {
        "name": world.name("bdd-email-channel"),
        "kind": "email",
        "config": {
            "to": "oncall@example.com",
            "subject": "event_hub: high risk event",
            "body": "the risk event arrived",
        },
    }
    response = world.client.post("/v1/channels", body)
    assert response.code == 0, response.body
    world.created_names.append(("channels", body["name"]))
    world.channel_id = response.data["channel_id"]


@given(parsers.parse('an action rule that matches type "{event_type}"'))
def action_rule_for_type(world: World, event_type: str) -> None:
    """Create an enabled action rule matching one event type."""
    body = {
        "name": world.name("bdd-email-action"),
        "channel_id": world.channel_id,
        "enabled": True,
        "conditions": [{"field": "type", "operator": "eq", "value": event_type}],
    }
    response = world.client.post("/v1/action-rules", body)
    assert response.code == 0, response.body
    world.created_names.append(("action_rules", body["name"]))


@when(parsers.parse('I submit an event of type "{event_type}"'))
def submit_event(world: World, event_type: str) -> None:
    """Submit one event of the given type."""
    payload = {
        "specversion": "1.0",
        "id": ids.unique("evt"),
        "source": world.source,
        "type": event_type,
        "data": {"note": "bdd"},
    }
    response = world.client.post("/v1/events", payload)
    assert response.code == 0, response.body
    world.event_id = response.data["event_id"]


@when("I create an email channel whose config names an SMTP host")
def create_email_channel_naming_account(world: World) -> None:
    """Create an email channel naming the mailbox account, expecting rejection."""
    body = {
        "name": world.name("bdd-email-account"),
        "kind": "email",
        "config": {"to": "oncall@example.com", "smtp_host": "smtp.example.com"},
    }
    world.response = world.client.post("/v1/channels", body)


@then("the message arrives at the mailbox")
def message_arrives(world: World, mailbox: Mailbox) -> None:
    """Assert the loopback SMTP server accepted the message."""
    assert mailbox.server.wait_for(1), "the SMTP server accepted no message"
    message = mailbox.server.messages[0]
    assert message.mail_from == "event-hub@example.com"
    assert message.recipients == ["oncall@example.com"]
    assert "Subject: event_hub: high risk event" in message.data
    assert "the risk event arrived" in message.data


@then("the delivery reaches the delivered state with a successful result")
def delivery_delivered(world: World) -> None:
    """Assert the delivery reached delivered with a successful result."""
    deadline = time.time() + DELIVERY_TIMEOUT_SECONDS
    rows: list[dict[str, Any]] = []
    while time.time() < deadline:
        response = world.client.get(
            "/v1/deliveries", query={"event_id": world.event_id}
        )
        assert response.code == 0, response.body
        rows = response.data["list"]
        if rows and rows[0]["status"] == "delivered":
            break
        time.sleep(POLL_INTERVAL_SECONDS)
    else:
        pytest.fail(f"delivery did not reach delivered: {rows}")

    assert rows[0]["result_status"] == "success", rows[0]
    assert "250" in rows[0]["result"], rows[0]


@then("the API rejects the channel with a clear error")
def channel_rejected(world: World) -> None:
    """Assert the channel creation was rejected with a clear error."""
    assert world.response.status == 400, world.response.status
    assert world.response.code != 0, world.response.body
    assert world.response.message, "the error message must not be empty"
