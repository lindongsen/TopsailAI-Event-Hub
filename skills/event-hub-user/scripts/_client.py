"""Shared HTTP client for the event-hub-user skill scripts.

This module is a library, not a command. Run the endpoint scripts instead.

Configuration is resolved in four levels, highest priority first:

1. Command-line option, for example ``--api-url``.
2. Environment variable, for example ``EVENT_HUB_URL``.
3. ``/run/event_hub/event_hub.env``.
4. ``config/skill-config.yaml``.

The caller identity is never read from ``config/skill-config.yaml``, because a
committed file must not carry an identity that belongs to one deployment.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any

DEFAULT_API_URL = "http://localhost:8005"
DEFAULT_TIMEOUT = 30
ENV_FILE = "/run/event_hub/event_hub.env"
CONFIG_RELATIVE_PATH = "config/skill-config.yaml"
IDENTITY_VARIABLE = "EXTERNAL_USER_ID"
URL_VARIABLE = "EVENT_HUB_URL"
TIMEOUT_VARIABLE = "EVENT_HUB_TIMEOUT"


def skill_root() -> Path:
    """Return the skill folder that contains this library."""
    return Path(__file__).resolve().parent.parent


def load_env_file(path: str) -> dict[str, str]:
    """Read KEY=VALUE pairs from an env file without touching os.environ.

    Returning a dictionary rather than mutating the process environment keeps the
    four configuration levels distinguishable, so a value from the env file can
    never masquerade as an environment variable.
    """
    values: dict[str, str] = {}
    candidate = Path(path)
    if not candidate.is_file():
        return values
    try:
        with candidate.open("r", encoding="utf-8") as handle:
            for line in handle:
                line = line.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                key, _, value = line.partition("=")
                key = key.strip()
                if key:
                    values[key] = value.strip().strip('"').strip("'")
    except OSError:
        return values
    return values


def read_config_file(path: Path) -> dict[str, str]:
    """Read the flat ``key: value`` configuration file.

    The file is a small flat mapping that this skill owns, so a minimal parser is
    used instead of adding a YAML dependency to a skill that otherwise needs only
    the standard library.
    """
    values: dict[str, str] = {}
    if not path.is_file():
        return values
    try:
        with path.open("r", encoding="utf-8") as handle:
            for line in handle:
                stripped = line.strip()
                if not stripped or stripped.startswith("#") or ":" not in stripped:
                    continue
                key, _, value = stripped.partition(":")
                key = key.strip()
                value = value.strip().strip('"').strip("'")
                if key:
                    values[key] = value
    except OSError:
        return values
    return values


def resolve_config(
    cli_api_url: str | None = None,
    cli_external_id: str | None = None,
    cli_timeout: int | None = None,
) -> dict[str, Any]:
    """Resolve the effective configuration from the four documented levels."""
    file_values = read_config_file(skill_root() / CONFIG_RELATIVE_PATH)
    env_values = load_env_file(ENV_FILE)

    api_url = (
        cli_api_url
        or os.environ.get(URL_VARIABLE)
        or env_values.get(URL_VARIABLE)
        or file_values.get("api_base_url")
        or DEFAULT_API_URL
    )

    # The identity is deliberately absent from the config-file level.
    external_id = (
        cli_external_id
        or os.environ.get(IDENTITY_VARIABLE)
        or env_values.get(IDENTITY_VARIABLE)
        or ""
    )

    raw_timeout: Any = (
        cli_timeout
        or os.environ.get(TIMEOUT_VARIABLE)
        or env_values.get(TIMEOUT_VARIABLE)
        or file_values.get("request_timeout")
        or DEFAULT_TIMEOUT
    )
    try:
        timeout = int(raw_timeout)
    except (TypeError, ValueError):
        raise SystemExit(f"invalid request timeout: {raw_timeout!r}")

    return {
        "api_url": str(api_url).rstrip("/"),
        "external_id": str(external_id).strip(),
        "timeout": timeout,
    }


def read_body(value: str) -> Any:
    """Parse a ``--body`` argument as inline JSON or as ``@path``."""
    text = value
    if value.startswith("@"):
        path = Path(value[1:])
        try:
            text = path.read_text(encoding="utf-8")
        except OSError as exc:
            raise SystemExit(f"cannot read body file {path}: {exc}")
    try:
        return json.loads(text)
    except json.JSONDecodeError as exc:
        raise SystemExit(f"--body is not valid JSON: {exc}")


class EventHubClient:
    """Thin HTTP client for the event_hub REST API."""

    def __init__(self, config: dict[str, Any]) -> None:
        self.api_url = config["api_url"]
        self.external_id = config["external_id"]
        self.timeout = config["timeout"]

    def _headers(self, require_identity: bool) -> dict[str, str]:
        if require_identity and not self.external_id:
            raise SystemExit(
                f"{IDENTITY_VARIABLE} is required. Set it in the environment, or "
                f"add it to {ENV_FILE}, or pass --external-id."
            )
        headers: dict[str, str] = {}
        if self.external_id:
            headers["x-external-user-id"] = self.external_id
        return headers

    def _url(self, path: str, query: dict[str, Any] | None) -> str:
        url = f"{self.api_url}{path}"
        if not query:
            return url
        params: list[tuple[str, str]] = []
        for key, value in query.items():
            if value is None:
                continue
            if isinstance(value, list):
                for item in value:
                    params.append((key, str(item)))
            else:
                params.append((key, str(value)))
        if not params:
            return url
        return url + "?" + urllib.parse.urlencode(params, doseq=True)

    def request(
        self,
        method: str,
        path: str,
        payload: Any = None,
        query: dict[str, Any] | None = None,
        require_identity: bool = True,
    ) -> tuple[int, bytes]:
        """Perform one request and return ``(status, raw_body)``.

        The raw body is returned unchanged so the caller can print exactly what
        the service sent.
        """
        url = self._url(path, query)
        headers = self._headers(require_identity)
        data: bytes | None = None
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(url, data=data, method=method)
        for key, value in headers.items():
            request.add_header(key, value)
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                return response.status, response.read()
        except urllib.error.HTTPError as exc:
            return exc.code, exc.read()
        except urllib.error.URLError as exc:
            raise SystemExit(f"cannot reach {url}: {exc.reason}")


def emit(status: int, body: bytes) -> None:
    """Print the response body unchanged and exit with a meaningful code.

    The body is printed verbatim, so a field the API returns is never hidden by a
    reformatting layer. The exit code is derived from the business code, so a
    caller can branch without parsing JSON.
    """
    text = body.decode("utf-8", errors="replace")
    business_code = 0
    try:
        parsed = json.loads(text)
        if isinstance(parsed, dict):
            business_code = parsed.get("code", 0)
    except json.JSONDecodeError:
        parsed = None

    if business_code != 0:
        print(text, file=sys.stderr)
        raise SystemExit(1)
    if text:
        print(text)
    raise SystemExit(0 if status < 400 else 1)


def build_parser(description: str) -> argparse.ArgumentParser:
    """Create a parser carrying the three options every script accepts."""
    parser = argparse.ArgumentParser(description=description)
    parser.add_argument(
        "--api-url",
        default=None,
        help=f"Base URL of the event_hub API. Defaults to ${URL_VARIABLE} or the config file.",
    )
    parser.add_argument(
        "--external-id",
        default=None,
        help=f"Caller identity. Defaults to ${IDENTITY_VARIABLE} or {ENV_FILE}.",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=None,
        help=f"Request timeout in seconds. Defaults to ${TIMEOUT_VARIABLE} or the config file.",
    )
    return parser


def client_from_args(args: argparse.Namespace) -> EventHubClient:
    """Build a client from parsed command-line arguments."""
    return EventHubClient(
        resolve_config(
            cli_api_url=args.api_url,
            cli_external_id=args.external_id,
            cli_timeout=args.timeout,
        )
    )
