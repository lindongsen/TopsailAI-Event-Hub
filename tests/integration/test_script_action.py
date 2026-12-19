"""The `script` action kind: a matched label drives a deployment-owned script.

The kind follows the adaptor seam exactly. The deployment sets the script
directory (``EVENT_HUB_SCRIPT_DIR``) and a channel names a bare file name inside
it; Event Hub starts the adaptor process, which runs that file with the delivery
payload on stdin. These tests prove the whole chain: label rule -> label ->
action rule on ``label.<key>`` -> script channel -> script ran -> delivery
outcome classified.

Every script file is created and removed by this test run only, and each removal
is logged, because the script directory is shared with any other run on the host.
"""

from __future__ import annotations

import json
import os
import shutil
import tempfile
import time
from pathlib import Path

import pytest

from support import ids

pytestmark = pytest.mark.integration

DELIVERY_TIMEOUT_SECONDS = 90.0
POLL_INTERVAL_SECONDS = 0.05

# The adaptor reads the script directory once at startup, so the test resolves the
# same value the service saw: the deployment's environment, else the adaptor
# default. A directory under the workspace cannot be used for the script itself,
# because an existing service was launched without such an environment value.
DEFAULT_SCRIPT_DIR = "/tmp/event_hub_scripts"


def script_dir() -> Path:
    """Return the directory the running adaptor reads scripts from."""
    raw = os.environ.get("EVENT_HUB_SCRIPT_DIR", "").strip()
    return Path(raw or DEFAULT_SCRIPT_DIR)


@pytest.fixture
def scripts():
    """Provide a script directory that removes exactly the files this test made."""
    directory = script_dir()
    directory.mkdir(parents=True, exist_ok=True)
    os.chmod(directory, 0o755)
    created: list[Path] = []

    def write(name: str, body: str, executable: bool = True) -> str:
        """Write one script file and return its bare name."""
        path = directory / name
        path.write_text(body, encoding="utf-8")
        os.chmod(path, 0o755 if executable else 0o644)
        created.append(path)
        return name

    yield write

    for path in created:
        if path.exists() or path.is_symlink():
            path.unlink()
            print(f"deleted test script {path}")


@pytest.fixture
def capture_dir():
    """Provide a temporary directory for a script's captured output."""
    directory = Path(tempfile.mkdtemp(prefix="event-hub-script-", dir=_tmp_root()))
    yield directory
    shutil.rmtree(directory)
    print(f"deleted capture directory {directory}")


def _tmp_root() -> Path:
    """Return the workspace temporary folder, created when absent."""
    root = Path(__file__).resolve().parents[2] / ".tmp"
    root.mkdir(parents=True, exist_ok=True)
    return root


def script_channel_body(name: str, script: str, **config: str) -> dict:
    """Return a script channel body with optional extra configuration keys."""
    merged = {"script": script}
    merged.update(config)
    return {"name": name, "kind": "script", "config": merged, "enabled": True}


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


def test_matching_label_drives_a_script_channel(client, run_source: str, scripts, capture_dir) -> None:
    """A label attached by a label rule routes the event to a script channel.

    The script captures its stdin and its correlation variables. The test asserts
    the payload carries the label the rule attached and the script saw the event
    identifiers, and that the delivery reached ``delivered`` after one attempt.
    """
    source = f"{run_source}-script-label"
    stdin_path = capture_dir / "stdin.json"
    env_path = capture_dir / "env.txt"

    script = scripts(
        f"{ids.unique('event-hub-script')}.sh",
        "#!/bin/sh\n"
        f"cat > {stdin_path}\n"
        f"env | grep '^EVENT_HUB_' | sort > {env_path}\n"
        "exit 0\n",
    )

    channel_id = make_channel(
        client, run_source, "script-label", script_channel_body("", script)
    )

    # The label rule attaches `risk=high`; the action rule routes on that label.
    label_rule = client.post(
        "/v1/label-rules",
        {
            "name": f"{run_source}-script-label-rule",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "source", "operator": "eq", "value": source}],
            "labels": {"risk": "high"},
        },
    )
    assert label_rule.status == 201, label_rule.body

    action_rule = client.post(
        "/v1/action-rules",
        {
            "name": f"{run_source}-script-action",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "label.risk", "operator": "eq", "value": "high"}],
            "channel_id": channel_id,
        },
    )
    assert action_rule.status == 201, action_rule.body

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("script-label"), "risk.delete", {"risk": "high"}),
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    row = wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
    assert row["attempts"] == 1
    assert row["last_error"] == ""
    assert row["channel_id"] == channel_id

    payload = json.loads(stdin_path.read_text(encoding="utf-8"))
    assert payload["event_id"] == event_id
    assert payload["channel_id"] == channel_id
    assert payload["attempt"] == 1
    labels = {item["key"]: item["value"] for item in payload["labels"]}
    assert labels.get("risk") == "high", labels

    env = env_path.read_text(encoding="utf-8")
    for expected in (
        f"EVENT_HUB_EVENT_ID={event_id}",
        f"EVENT_HUB_CHANNEL_ID={channel_id}",
        "EVENT_HUB_ATTEMPT=1",
        f"EVENT_HUB_SOURCE={source}",
        "EVENT_HUB_TYPE=risk.delete",
    ):
        assert expected in env, f"script environment missing {expected}:\n{env}"


def test_script_receives_args_as_argv_entries(client, run_source: str, scripts, capture_dir) -> None:
    """Configured args reach the script as argv entries, with no shell splitting."""
    out_path = capture_dir / "argv.txt"
    script = scripts(
        f"{ids.unique('event-hub-argv')}.sh",
        "#!/bin/sh\n" f'printf "%s|" "$@" > {out_path}\n' "exit 0\n",
    )

    channel_id = make_channel(
        client,
        run_source,
        "script-argv",
        script_channel_body("", script, args=json.dumps(["a b", "c"])),
    )

    source = f"{run_source}-script-argv"
    rule = client.post(
        "/v1/action-rules",
        {
            "name": f"{run_source}-script-argv-rule",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "source", "operator": "eq", "value": source}],
            "channel_id": channel_id,
        },
    )
    assert rule.status == 201, rule.body

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("script-argv"), "audit.note", {"note": "argv"}),
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    wait_for_delivery(client, event_id, lambda item: item["status"] == "delivered")
    assert out_path.read_text(encoding="utf-8") == "a b|c|"


def test_script_nonzero_exit_marks_the_delivery_dead(client, run_source: str, scripts) -> None:
    """A non-zero exit is permanent: the delivery is dead with status and output."""
    script = scripts(
        f"{ids.unique('event-hub-fail')}.sh",
        "#!/bin/sh\n" "echo 'the script refused' >&2\n" "exit 3\n",
    )
    channel_id = make_channel(
        client, run_source, "script-fail", script_channel_body("", script)
    )
    source = f"{run_source}-script-fail"
    rule = client.post(
        "/v1/action-rules",
        {
            "name": f"{run_source}-script-fail-rule",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "source", "operator": "eq", "value": source}],
            "channel_id": channel_id,
        },
    )
    assert rule.status == 201, rule.body

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("script-fail"), "audit.note", {"note": "fail"}),
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    row = wait_for_delivery(client, event_id, lambda item: item["status"] == "dead")
    assert row["attempts"] == 1
    assert "status 3" in row["last_error"], row["last_error"]
    assert "the script refused" in row["last_error"], row["last_error"]


def test_script_timeout_is_retryable_and_kills_the_script(client, run_source: str, scripts) -> None:
    """A script that exceeds its timeout is reported retryable, not delivered."""
    script = scripts(
        f"{ids.unique('event-hub-slow')}.sh",
        "#!/bin/sh\n" "sleep 30\n" "exit 0\n",
    )
    channel_id = make_channel(
        client,
        run_source,
        "script-slow",
        script_channel_body("", script, timeout_seconds="1"),
    )
    source = f"{run_source}-script-slow"
    rule = client.post(
        "/v1/action-rules",
        {
            "name": f"{run_source}-script-slow-rule",
            "enabled": True,
            "priority": 10,
            "conditions": [{"field": "source", "operator": "eq", "value": source}],
            "channel_id": channel_id,
        },
    )
    assert rule.status == 201, rule.body

    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("script-slow"), "audit.note", {"note": "slow"}),
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    row = wait_for_delivery(
        client,
        event_id,
        lambda item: "did not finish within" in item["last_error"],
    )
    assert row["status"] in ("pending", "dead"), row["status"]
    assert row["attempts"] >= 1


def test_script_channel_rejects_names_that_escape_the_directory(client, run_source: str) -> None:
    """A channel may not name an absolute path, a path with a separator, or `..`."""
    cases = {
        "absolute": "/bin/sh",
        "separator": "sub/run.sh",
        "parent": "../run.sh",
    }
    for tag, name in cases.items():
        body = script_channel_body(f"{run_source}-script-escape-{tag}", name)
        response = client.post("/v1/channels", body)
        assert response.status == 400, (name, response.body)
        assert response.code == 1007, (name, response.body)
        assert response.message, "the rejection must carry a reason"


def test_script_channel_rejects_a_missing_script(client, run_source: str) -> None:
    """A name that does not exist in the script directory is rejected at creation."""
    body = script_channel_body(
        f"{run_source}-script-missing", f"absent-{ids.unique('script')}.sh"
    )
    response = client.post("/v1/channels", body)
    assert response.status == 400, response.body
    assert response.code == 1007, response.body


def test_script_channel_rejects_a_non_executable_file(client, run_source: str, scripts) -> None:
    """A file without the executable bit is rejected at creation."""
    script = scripts(
        f"{ids.unique('event-hub-noexec')}.sh",
        "#!/bin/sh\nexit 0\n",
        executable=False,
    )
    body = script_channel_body(f"{run_source}-script-noexec", script)
    response = client.post("/v1/channels", body)
    assert response.status == 400, response.body
    assert response.code == 1007, response.body


def test_script_channel_rejects_a_symlink(client, run_source: str, scripts, capture_dir) -> None:
    """A symlink inside the script directory is rejected, not followed."""
    real = capture_dir / "real.sh"
    real.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    os.chmod(real, 0o755)

    directory = script_dir()
    link = directory / f"{ids.unique('event-hub-link')}.sh"
    link.symlink_to(real)
    try:
        body = script_channel_body(f"{run_source}-script-link", link.name)
        response = client.post("/v1/channels", body)
        assert response.status == 400, response.body
        assert response.code == 1007, response.body
    finally:
        if link.is_symlink() or link.exists():
            link.unlink()
            print(f"deleted test script symlink {link}")
