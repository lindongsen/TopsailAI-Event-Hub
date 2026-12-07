"""HTTP client for integration tests.

The client returns the parsed envelope together with the status code, so a test can
assert on both the transport outcome and the business code. It never raises on a
non-2xx response, because a test that expects a rejection needs the body to assert
the error code.
"""

from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from typing import Any


@dataclass(frozen=True)
class Response:
    """One HTTP response with its parsed body."""

    status: int
    body: Any

    @property
    def code(self) -> int:
        """Return the business code, or a sentinel when the body is not an envelope."""
        if isinstance(self.body, dict):
            return int(self.body.get("code", -1))
        return -1

    @property
    def data(self) -> Any:
        """Return the payload of a successful envelope."""
        if isinstance(self.body, dict):
            return self.body.get("data")
        return None

    @property
    def message(self) -> str:
        """Return the human-readable message of the envelope."""
        if isinstance(self.body, dict):
            return str(self.body.get("message", ""))
        return ""


class Client:
    """Minimal REST client bound to one base URL and one identity."""

    def __init__(self, base_url: str, external_id: str, timeout: int = 30) -> None:
        self.base_url = base_url.rstrip("/")
        self.external_id = external_id
        self.timeout = timeout

    def request(
        self,
        method: str,
        path: str,
        payload: Any = None,
        query: dict[str, Any] | None = None,
        external_id: str | None = None,
        raw: bytes | None = None,
    ) -> Response:
        """Perform one request and return the status with the parsed body.

        ``external_id`` overrides the bound identity so a test can prove the
        identity boundary without building a second client.

        ``raw`` sends the given bytes verbatim instead of encoding ``payload``.
        A test that asserts byte-level fidelity cannot go through ``json.dumps``,
        because the encoder normalises the very text under test: ``1.50`` becomes
        ``1.5`` before the request leaves the process.
        """
        url = self.base_url + path
        if query:
            pairs = [
                (key, value)
                for key, value in query.items()
                if value is not None
                for value in (value if isinstance(value, list) else [value])
            ]
            if pairs:
                url = url + "?" + urllib.parse.urlencode(pairs)

        headers: dict[str, str] = {}
        identity = self.external_id if external_id is None else external_id
        if identity:
            headers["x-external-user-id"] = identity

        data: bytes | None = raw
        if data is None and payload is not None:
            data = json.dumps(payload).encode("utf-8")
        if data is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(url, data=data, method=method)
        for key, value in headers.items():
            request.add_header(key, value)

        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                return Response(response.status, _parse(response.read()))
        except urllib.error.HTTPError as exc:
            return Response(exc.code, _parse(exc.read()))
        except urllib.error.URLError as exc:
            raise AssertionError(f"cannot reach {url}: {exc.reason}") from exc

    def get(self, path: str, **kwargs: Any) -> Response:
        """Perform a GET request."""
        return self.request("GET", path, **kwargs)

    def post(self, path: str, payload: Any = None, **kwargs: Any) -> Response:
        """Perform a POST request."""
        return self.request("POST", path, payload=payload, **kwargs)

    def put(self, path: str, payload: Any = None, **kwargs: Any) -> Response:
        """Perform a PUT request."""
        return self.request("PUT", path, payload=payload, **kwargs)

    def delete(self, path: str, **kwargs: Any) -> Response:
        """Perform a DELETE request."""
        return self.request("DELETE", path, **kwargs)


def _parse(raw: bytes) -> Any:
    """Parse a response body as JSON, falling back to text."""
    text = raw.decode("utf-8", errors="replace")
    if not text:
        return None
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return text
