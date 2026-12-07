"""Acceptance A21: managing channels.

A channel holds a destination, and a destination frequently carries a credential in
its userinfo or its query string. The stored value must stay usable for delivery
while every response that returns it shows a mask, so the checks below assert both
that the mask is present and that the secret is absent.
"""

from __future__ import annotations

import pytest

from support import ids

pytestmark = pytest.mark.integration

SECRET_PASSWORD = "supersecret"
SECRET_TOKEN = "abc123"
SECRET_URL = (
    f"https://user:{SECRET_PASSWORD}@hooks.example.com/path?token={SECRET_TOKEN}"
)


def channel_body(name: str, url: str, enabled: bool = True) -> dict:
    """Return a valid webhook channel body."""
    return {"name": name, "kind": "webhook", "config": {"url": url}, "enabled": enabled}


def assert_masked(payload: dict, where: str) -> None:
    """Assert a channel payload masks the destination and leaks no secret.

    Checking only that the mask is present would pass on a response that carried the
    mask in one field and the password in another, so the secret is asserted absent
    as well.
    """
    url = payload["config"]["url"]
    assert "***" in url, f"{where}: the destination must be masked, got {url}"
    assert SECRET_PASSWORD not in url, f"{where}: the password leaked in {url}"
    assert SECRET_TOKEN not in url, f"{where}: the query token leaked in {url}"


def test_channel_lifecycle(client, run_source: str) -> None:
    """A21: a channel is created, read, listed, updated, and deleted."""
    name = f"{run_source}-a21-channel"
    created = client.post("/v1/channels", channel_body(name, SECRET_URL))
    assert created.status == 201, created.body
    channel_id = created.data["channel_id"]
    assert channel_id.startswith("chan_")
    assert created.data["name"] == name
    assert created.data["kind"] == "webhook"
    assert created.data["enabled"] is True

    detail = client.get(f"/v1/channels/{channel_id}")
    assert detail.status == 200
    assert detail.data["channel_id"] == channel_id

    listed = client.get("/v1/channels")
    assert listed.status == 200
    assert channel_id in [row["channel_id"] for row in listed.data["list"]]

    updated = client.put(
        f"/v1/channels/{channel_id}",
        channel_body(f"{name}-renamed", "https://hooks.example.com/v2", enabled=False),
    )
    assert updated.status == 200, updated.body
    assert updated.data["channel_id"] == channel_id
    assert updated.data["name"] == f"{name}-renamed"
    assert updated.data["enabled"] is False
    assert updated.data["config"]["url"] == "https://hooks.example.com/v2"

    deleted = client.delete(f"/v1/channels/{channel_id}")
    assert deleted.status == 200
    assert deleted.data["deleted"] is True

    gone = client.get(f"/v1/channels/{channel_id}")
    assert gone.status == 404
    assert gone.code == 1003


def test_every_response_masks_the_destination(client, run_source: str) -> None:
    """A21: the create, list, and detail responses all mask the destination.

    These are three separate code paths. A secret leaking from any one of them is a
    leak, so each is checked rather than one being taken as evidence for the others.
    """
    name = f"{run_source}-a21-mask"
    created = client.post("/v1/channels", channel_body(name, SECRET_URL))
    assert created.status == 201, created.body
    channel_id = created.data["channel_id"]
    assert_masked(created.data, "create")

    detail = client.get(f"/v1/channels/{channel_id}")
    assert detail.status == 200
    assert_masked(detail.data, "detail")

    listed = client.get("/v1/channels")
    assert listed.status == 200
    row = next(item for item in listed.data["list"] if item["channel_id"] == channel_id)
    assert_masked(row, "list")

    updated = client.put(
        f"/v1/channels/{channel_id}", channel_body(name, SECRET_URL, enabled=False)
    )
    assert updated.status == 200, updated.body
    assert_masked(updated.data, "update")


def test_masking_keeps_the_destination_usable(client, run_source: str) -> None:
    """A21: masking is a read-side transformation, so the stored value is intact.

    The delivery worker reads the stored row, not the response. If masking rewrote
    the stored value, every delivery to a credentialed destination would fail while
    the API still reported a healthy channel.
    """
    from support import database

    name = f"{run_source}-a21-stored"
    created = client.post("/v1/channels", channel_body(name, SECRET_URL))
    assert created.status == 201, created.body
    channel_id = created.data["channel_id"]

    stored = database.scalar(
        "SELECT config FROM channels WHERE id = %s", (channel_id,)
    )
    assert stored is not None
    assert SECRET_PASSWORD in str(stored), "the stored destination must keep the password"
    assert SECRET_TOKEN in str(stored), "the stored destination must keep the query token"


def test_channel_rejects_an_unusable_definition(client, run_source: str) -> None:
    """A21: a channel that could never deliver is rejected rather than stored."""
    name = f"{run_source}-a21-bad"

    missing_url = client.post(
        "/v1/channels", {"name": name, "kind": "webhook", "config": {}}
    )
    assert missing_url.status == 400
    assert missing_url.code == 1007

    bad_scheme = client.post(
        "/v1/channels", channel_body(name, "ftp://hooks.example.com/path")
    )
    assert bad_scheme.status == 400
    assert bad_scheme.code == 1007

    empty_host = client.post("/v1/channels", channel_body(name, "https:///path"))
    assert empty_host.status == 400
    assert empty_host.code == 1007

    unsupported_kind = client.post(
        "/v1/channels",
        {"name": name, "kind": "email", "config": {"url": "https://x.example.com"}},
    )
    assert unsupported_kind.status == 400
    assert unsupported_kind.code == 1001

    missing_name = client.post(
        "/v1/channels", {"kind": "webhook", "config": {"url": "https://x.example.com"}}
    )
    assert missing_name.status == 400
    assert missing_name.code == 1001


def test_disabled_channel_stays_visible(client, run_source: str) -> None:
    """A21: a disabled channel is still listed.

    A channel an operator switched off must stay visible, otherwise its existence is
    forgotten and the next person to look for it concludes it was never created.
    """
    name = f"{run_source}-a21-disabled"
    created = client.post(
        "/v1/channels", channel_body(name, "https://hooks.example.com/off", enabled=False)
    )
    assert created.status == 201, created.body
    channel_id = created.data["channel_id"]

    listed = client.get("/v1/channels")
    row = next(item for item in listed.data["list"] if item["channel_id"] == channel_id)
    assert row["enabled"] is False


def test_channel_identifier_is_unique_per_create(client, run_source: str) -> None:
    """A21: two channels with the same name are two distinct records."""
    name = f"{run_source}-a21-duplicate-name"
    first = client.post("/v1/channels", channel_body(name, "https://hooks.example.com/a"))
    second = client.post("/v1/channels", channel_body(name, "https://hooks.example.com/b"))
    assert first.status == 201, first.body
    assert second.status == 201, second.body
    assert first.data["channel_id"] != second.data["channel_id"]


def test_missing_channel_reads_as_not_found(client) -> None:
    """A21: an absent identifier reads 404 with 1003 rather than an empty object."""
    absent = client.get("/v1/channels/chan_000000000000000000000000")
    assert absent.status == 404
    assert absent.code == 1003

    deleted = client.delete("/v1/channels/chan_000000000000000000000000")
    assert deleted.status == 404
    assert deleted.code == 1003


def test_channel_name_is_required_on_update(client, run_source: str) -> None:
    """A21: an update that drops the name is rejected, not silently accepted."""
    name = f"{run_source}-a21-update-guard"
    created = client.post("/v1/channels", channel_body(name, "https://hooks.example.com/a"))
    assert created.status == 201, created.body
    channel_id = created.data["channel_id"]

    rejected = client.put(
        f"/v1/channels/{channel_id}",
        {"kind": "webhook", "config": {"url": "https://hooks.example.com/a"}},
    )
    assert rejected.status == 400
    assert rejected.code == 1001

    unchanged = client.get(f"/v1/channels/{channel_id}")
    assert unchanged.status == 200
    assert unchanged.data["name"] == name


def test_unique_name_helper_is_scoped_to_the_run(run_source: str) -> None:
    """A21: the run prefix is what makes cleanup able to find these rows."""
    name = ids.unique("a21-probe")
    assert name.startswith("a21-probe-")
    assert run_source.startswith("it-")
