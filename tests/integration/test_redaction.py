"""Acceptance C4: sensitive payload fields are masked on read.

The payload is nested on purpose. An implementation that only walks the top level
passes a flat test while leaking every secret one object deeper, so the assertions
below place a secret at depth three and inside an array element.

The stored value is asserted separately. Masking on write would also satisfy a
response-only test, and it would destroy the audit record: the whole point of
keeping the original is that an investigator can still see what was submitted.

Numbers are asserted for exact text. A redaction pass that decodes through float64
turns 12345678901234567890 into a rounded value and 1.50 into 1.5, which silently
rewrites evidence that was never sensitive.
"""

from __future__ import annotations

import json

import pytest

from support import database, ids

pytestmark = pytest.mark.integration

MARKER = "***"

# The built-in list, spelled out here rather than imported from the service. A test
# that reads the list from the implementation cannot notice a name being dropped
# from it.
SENSITIVE_FIELDS = (
    "password",
    "passwd",
    "secret",
    "client_secret",
    "token",
    "access_token",
    "refresh_token",
    "api_key",
    "apikey",
    "authorization",
    "cookie",
    "set-cookie",
    "private_key",
    "credential",
    "credentials",
    "session_key",
)


def envelope(source: str, event_id: str, data: dict) -> dict:
    """Return a valid CloudEvents envelope carrying the given payload."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": "redaction.probe",
        "data": data,
    }


def payload_of(response) -> dict:
    """Return the decoded payload of an event response.

    The service returns ``data`` as a JSON string, so the envelope's payload has to
    be decoded once more before its fields can be inspected.
    """
    raw = response.data["data"]
    return json.loads(raw) if isinstance(raw, str) else raw


def stored_payload(event_id: str) -> str:
    """Return the payload exactly as the database holds it."""
    return database.scalar("SELECT data FROM events WHERE id = %s", (event_id,))


def test_every_builtin_field_is_masked(client, run_source: str) -> None:
    """C4: each name on the built-in list is replaced by the marker."""
    source = f"{run_source}-c4-all"
    data = {name: f"value-of-{name}" for name in SENSITIVE_FIELDS}

    created = client.post("/v1/events", envelope(source, ids.unique("c4"), data))
    assert created.status == 201, created.body

    masked = payload_of(client.get(f"/v1/events/{created.data['event_id']}"))

    for name in SENSITIVE_FIELDS:
        assert masked[name] == MARKER, f"{name} was not masked: {masked[name]!r}"


def test_no_secret_value_survives_in_the_response(client, run_source: str) -> None:
    """C4: the raw secret does not appear anywhere in the response body."""
    source = f"{run_source}-c4-raw"
    secret = "correct-horse-battery-staple"

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("c4raw"), {"password": secret, "note": "kept"}),
    )
    assert created.status == 201, created.body

    response = client.get(f"/v1/events/{created.data['event_id']}")

    assert secret not in json.dumps(response.body), "the secret leaked into the body"
    assert payload_of(response)["note"] == "kept", "a non-sensitive field was altered"


def test_a_secret_three_levels_deep_is_masked(client, run_source: str) -> None:
    """C4: masking reaches any depth, not only the top level."""
    source = f"{run_source}-c4-deep"
    data = {"outer": {"middle": {"inner": {"password": "deep-secret"}}}}

    created = client.post("/v1/events", envelope(source, ids.unique("c4deep"), data))
    assert created.status == 201, created.body

    masked = payload_of(client.get(f"/v1/events/{created.data['event_id']}"))

    assert masked["outer"]["middle"]["inner"]["password"] == MARKER
    assert "deep-secret" not in json.dumps(masked)


def test_a_secret_inside_an_array_element_is_masked(client, run_source: str) -> None:
    """C4: array elements are walked, so a list of objects cannot hide a secret."""
    source = f"{run_source}-c4-array"
    data = {"items": [{"token": "first"}, {"token": "second"}, {"note": "kept"}]}

    created = client.post("/v1/events", envelope(source, ids.unique("c4arr"), data))
    assert created.status == 201, created.body

    masked = payload_of(client.get(f"/v1/events/{created.data['event_id']}"))

    assert masked["items"][0]["token"] == MARKER
    assert masked["items"][1]["token"] == MARKER
    assert masked["items"][2]["note"] == "kept"


def test_field_matching_ignores_case(client, run_source: str) -> None:
    """C4: Password and PASSWORD are the same field as password.

    A case-sensitive comparison would let a producer bypass masking by changing the
    capitalisation of a key, which is not a meaningful difference in JSON.
    """
    source = f"{run_source}-c4-case"
    data = {"Password": "a", "PASSWORD": "b", "PaSsWoRd": "c"}

    created = client.post("/v1/events", envelope(source, ids.unique("c4case"), data))
    assert created.status == 201, created.body

    masked = payload_of(client.get(f"/v1/events/{created.data['event_id']}"))

    for key in ("Password", "PASSWORD", "PaSsWoRd"):
        assert masked[key] == MARKER, f"{key} was not masked"


def test_numbers_keep_their_exact_text(client, run_source: str) -> None:
    """C4: masking does not round a large integer or reformat a decimal.

    The body is sent as raw bytes. Going through ``json.dumps`` would normalise
    ``1.50`` to ``1.5`` before the request left the process, so the assertion would
    test the encoder rather than the service.

    Decoding through float64 loses the low digits of a 20-digit identifier and
    rewrites 1.50 as 1.5. Neither field is sensitive, so neither may change.
    """
    source = f"{run_source}-c4-num"
    event_id = ids.unique("c4num")
    body = (
        '{"id":"%s","source":"%s","specversion":"1.0","type":"redaction.probe",'
        '"data":{"big":12345678901234567890,"ratio":1.50,"password":"x"}}'
        % (event_id, source)
    ).encode("utf-8")

    created = client.post("/v1/events", raw=body)
    assert created.status == 201, created.body

    raw = client.get(f"/v1/events/{created.data['event_id']}").data["data"]

    assert "12345678901234567890" in raw, f"the large integer was rewritten: {raw}"
    assert "1.50" in raw, f"the decimal was reformatted: {raw}"
    assert '"password":"***"' in raw, f"the secret was not masked: {raw}"


def test_the_stored_payload_keeps_the_original_value(client, run_source: str) -> None:
    """C4: redaction is a read-path step, so the stored record is untouched.

    An audit trail that has been rewritten is not an audit trail. This assertion is
    what distinguishes masking on read from masking on write.
    """
    source = f"{run_source}-c4-store"
    secret = "stored-in-the-clear"

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("c4store"), {"password": secret}),
    )
    assert created.status == 201, created.body

    stored = stored_payload(created.data["event_id"])

    assert secret in stored, f"the stored payload was rewritten: {stored}"
    assert MARKER not in stored, "the marker must never reach the database"


def test_the_list_endpoint_masks_as_well(client, run_source: str) -> None:
    """C4: every response that returns event data masks it, not only the detail one.

    A single unmasked endpoint is enough to leak, so the list path is asserted
    separately rather than assumed to share the detail path's behaviour.
    """
    source = f"{run_source}-c4-list"

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("c4list"), {"password": "listed-secret"}),
    )
    assert created.status == 201, created.body

    listing = client.get("/v1/events", query={"source": source})

    assert listing.status == 200, listing.body
    assert listing.data["total"] == 1
    entry = listing.data["list"][0]
    masked = json.loads(entry["data"]) if isinstance(entry["data"], str) else entry["data"]
    assert masked["password"] == MARKER
    assert "listed-secret" not in json.dumps(listing.body)
