"""Acceptance A47: the `email` action kind sends through the deployment's mailbox.

The kind follows the adaptor seam exactly. The deployment sets the mailbox account
(``EVENT_HUB_EMAIL_*``) and a channel names only recipients, a subject, and a
body; Event Hub starts the adaptor process, which opens one SMTP session and
sends one message. These tests prove the whole chain: label rule -> label ->
action rule -> email channel -> message arrived -> delivery outcome classified.

The mailbox account is deployment configuration, so the service under test must
be started with it. This module therefore owns its own service, its own database
file, and its own loopback SMTP server, rather than borrowing the shared service
the rest of the suite talks to: the shared service is started without a mailbox
account, and a channel of this kind could not be created against it.

The SMTP server is a real one written on ``socket``, because Python 3.13 removed
the ``smtpd`` module and because the adaptor classifies a delivery from the reply
code the server actually sends.
"""

from __future__ import annotations

import os
import socket
import time
from pathlib import Path

import pytest

from support import ids, service
from support.client import Client
from support.smtp_server import SmtpServer

pytestmark = pytest.mark.integration

DELIVERY_TIMEOUT_SECONDS = 90.0
POLL_INTERVAL_SECONDS = 0.05

# A value that is obviously not a credential: it exists only to prove the adaptor
# scrubs the password out of every diagnostic it reports.
TEST_PASSWORD = "test-only-not-a-real-password"

ACCEPTED_REPLY = "250 2.0.0 message accepted"
PERMANENT_REPLY = "550 5.1.1 mailbox unavailable"
TEMPORARY_REPLY = "451 4.3.0 try again later"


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


@pytest.fixture(scope="module")
def mailbox():
    """Start a loopback SMTP server and a service configured to use it.

    The service owns its own SQLite file so its worker cannot claim a delivery
    another test created, and the file is removed when the module finishes.
    """
    server = SmtpServer().start()
    port = free_port()
    database = _tmp_root() / f"email-{ids.run_suffix()}.db"
    log_path = _tmp_root() / "email-service.log"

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
        yield server, Client(url, ids.source("email"))
    finally:
        handle.stop()
        server.stop()
        for suffix in ("", "-wal", "-shm"):
            path = Path(str(database) + suffix)
            if path.exists():
                path.unlink()
                print(f"deleted test database {path}")


@pytest.fixture
def smtp(mailbox):
    """Return the SMTP server with its reply restored after the test."""
    server, _ = mailbox
    server.data_reply = ACCEPTED_REPLY
    yield server
    server.data_reply = ACCEPTED_REPLY


def email_channel_body(name: str, **config: str) -> dict:
    """Return an email channel body with the given configuration keys."""
    return {"name": name, "kind": "email", "config": config, "enabled": True}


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
    """Create an action rule that selects one channel for one source."""
    response = client.post(
        "/v1/action-rules",
        {
            "name": f"{run_source}-{tag}",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "source", "operator": "eq", "value": source}],
            "channel_id": channel_id,
        },
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def deliveries_for(client, event_id: str) -> list[dict]:
    """Return every delivery recorded for one event."""
    response = client.get("/v1/deliveries", query={"event_id": event_id})
    assert response.status == 200, response.body
    return response.data["list"]


def wait_for_delivery(client, event_id: str, predicate, timeout: float = DELIVERY_TIMEOUT_SECONDS):
    """Poll the delivery list until one row satisfies the predicate."""
    deadline = time.monotonic() + timeout
    last: list[dict] = []
    while time.monotonic() < deadline:
        last = deliveries_for(client, event_id)
        for row in last:
            if predicate(row):
                return row
        time.sleep(POLL_INTERVAL_SECONDS)
    raise AssertionError(f"no delivery satisfied the predicate within {timeout}s: {last}")


def submit(client, run_source: str, tag: str, event_type: str = "risk.delete") -> str:
    """Submit one event and return its identifier."""
    source = f"{run_source}-{tag}"
    created = client.post(
        "/v1/events", envelope(source, ids.unique(tag), event_type, {"risk": "high"})
    )
    assert created.status == 201, created.body
    return created.data["event_id"]


def test_email_channel_rejects_a_missing_recipient(mailbox) -> None:
    """A channel with no `config.to` is rejected at creation."""
    _, client = mailbox
    response = client.post("/v1/channels", email_channel_body(ids.unique("email-no-to")))
    assert response.status == 400, response.body
    assert response.code == 1007, response.body
    assert "config.to" in response.message, response.message


def test_email_channel_rejects_an_account_naming_key(mailbox) -> None:
    """A channel may not name the mailbox account, so a credential cannot be stored."""
    _, client = mailbox
    for key, value in (
        ("smtp_host", "smtp.example.com"),
        ("username", "someone@example.com"),
        ("password", TEST_PASSWORD),
    ):
        body = email_channel_body(
            ids.unique("email-account"), to="oncall@example.com", **{key: value}
        )
        response = client.post("/v1/channels", body)
        assert response.status == 400, (key, response.body)
        assert response.code == 1007, (key, response.body)
        assert key in response.message, (key, response.message)


def test_email_channel_rejects_a_line_break_in_a_header(mailbox) -> None:
    """A line break in `to` or `subject` is rejected, because it becomes a header."""
    _, client = mailbox
    cases = {
        "to": {"to": "oncall@example.com\nBcc: attacker@example.com"},
        "subject": {"to": "oncall@example.com", "subject": "hi\r\nBcc: attacker@example.com"},
    }
    for key, config in cases.items():
        response = client.post("/v1/channels", email_channel_body(ids.unique("email-break"), **config))
        assert response.status == 400, (key, response.body)
        assert response.code == 1007, (key, response.body)


def test_email_channel_delivers_the_message(mailbox, smtp) -> None:
    """A matched event reaches the mailbox with the channel's recipients and text."""
    _, client = mailbox
    run_source = ids.source("email")
    channel_id = make_channel(
        client,
        run_source,
        "email-deliver",
        email_channel_body(
            "",
            to="oncall@example.com,lead@example.com",
            cc="audit@example.com",
            subject="event_hub: high risk event",
            body="the risk event arrived",
        ),
    )
    make_rule(client, run_source, "email-deliver-rule", f"{run_source}-email-deliver", channel_id)
    event_id = submit(client, run_source, "email-deliver")

    row = wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
    assert row["attempts"] == 1
    assert row["last_error"] == ""
    assert row["result_status"] == "success"
    assert ACCEPTED_REPLY in row["result"], row["result"]

    assert smtp.wait_for(1), "the SMTP server accepted no message"
    message = smtp.messages[0]
    assert message.mail_from == "event-hub@example.com"
    assert message.recipients == [
        "oncall@example.com",
        "lead@example.com",
        "audit@example.com",
    ]
    assert "Subject: event_hub: high risk event" in message.data
    assert "the risk event arrived" in message.data
    assert message.authenticated == "event-hub@example.com"


def test_email_permanent_refusal_marks_the_delivery_dead(mailbox, smtp) -> None:
    """A 5xx reply is permanent: the delivery is dead and the reply is recorded."""
    _, client = mailbox
    smtp.data_reply = PERMANENT_REPLY
    run_source = ids.source("email")
    channel_id = make_channel(
        client,
        run_source,
        "email-dead",
        email_channel_body("", to="oncall@example.com"),
    )
    make_rule(client, run_source, "email-dead-rule", f"{run_source}-email-dead", channel_id)
    event_id = submit(client, run_source, "email-dead")

    row = wait_for_delivery(client, event_id, lambda item: item["status"] == "dead")
    assert row["attempts"] == 1
    assert row["result_status"] == "failure"
    assert PERMANENT_REPLY in row["last_error"], row["last_error"]
    assert PERMANENT_REPLY in row["result"], row["result"]
    assert TEST_PASSWORD not in row["last_error"]
    assert TEST_PASSWORD not in row["result"]


def test_email_temporary_refusal_is_retried(mailbox, smtp) -> None:
    """A 4xx reply is retryable: the delivery stays pending and records the reply."""
    _, client = mailbox
    smtp.data_reply = TEMPORARY_REPLY
    run_source = ids.source("email")
    channel_id = make_channel(
        client,
        run_source,
        "email-retry",
        email_channel_body("", to="oncall@example.com"),
    )
    make_rule(client, run_source, "email-retry-rule", f"{run_source}-email-retry", channel_id)
    event_id = submit(client, run_source, "email-retry")

    row = wait_for_delivery(
        client,
        event_id,
        lambda item: item["status"] == "pending" and item["result_status"] == "failure",
    )
    assert row["attempts"] >= 1
    assert TEMPORARY_REPLY in row["last_error"], row["last_error"]
    assert TEST_PASSWORD not in row["last_error"]
