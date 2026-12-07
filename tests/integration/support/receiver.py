"""Loopback webhook receiver for delivery tests.

The behaviour under test is an HTTP call, so the receiver is a real HTTP server
rather than a stub. Replacing the call with a mock would test the mock, and the
retry policy is exactly the part a mock cannot reproduce: the worker decides what
to do next from the status code the destination actually returned.

The receiver records the arrival time of every request. Retry spacing is the
property B1 names, and it cannot be observed from the delivery row alone: the row
holds the next eligible time, not when a request actually arrived.

The port is ephemeral and reported through ``url``. A fixed port would collide
with a developer's own receiver and with a parallel run, and the collision would
surface as an unrelated failure.
"""

from __future__ import annotations

import json
import threading
import time
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any


@dataclass
class Arrival:
    """One request the receiver accepted."""

    at: float
    path: str
    body: Any


@dataclass
class Receiver:
    """Own one loopback HTTP server and the requests it received."""

    status: int = 200
    arrivals: list[Arrival] = field(default_factory=list)
    _server: ThreadingHTTPServer | None = None
    _thread: threading.Thread | None = None
    _lock: threading.Lock = field(default_factory=threading.Lock)

    def start(self) -> "Receiver":
        """Bind an ephemeral port and serve in a background thread."""
        if self._server is not None:
            raise RuntimeError("receiver already started by this handle")

        receiver = self

        class Handler(BaseHTTPRequestHandler):
            """Answer every POST with the configured status and record it."""

            def do_POST(self) -> None:  # noqa: N802 - the base class names it
                """Record the request, then answer with the configured status."""
                length = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(length) if length else b""
                receiver.record(self.path, raw)
                self.send_response(receiver.status)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"ok":true}')

            def log_message(self, *_: object) -> None:
                """Stay silent, so the test output carries only test results."""

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self._server = server
        self._thread = thread
        return self

    def record(self, path: str, raw: bytes) -> None:
        """Store one arrival with its timestamp and parsed body."""
        text = raw.decode("utf-8", errors="replace")
        try:
            body: Any = json.loads(text) if text else None
        except json.JSONDecodeError:
            body = text
        with self._lock:
            self.arrivals.append(Arrival(time.monotonic(), path, body))

    @property
    def url(self) -> str:
        """Return the URL a channel should point at."""
        if self._server is None:
            raise RuntimeError("receiver is not started")
        host, port = self._server.server_address[:2]
        return f"http://{host}:{port}/hook"

    def bodies(self) -> list[Any]:
        """Return the parsed body of every arrival, in arrival order."""
        with self._lock:
            return [arrival.body for arrival in self.arrivals]

    def times(self) -> list[float]:
        """Return the arrival time of every request, in arrival order."""
        with self._lock:
            return [arrival.at for arrival in self.arrivals]

    def gaps(self) -> list[float]:
        """Return the seconds between consecutive arrivals."""
        times = self.times()
        return [later - earlier for earlier, later in zip(times, times[1:])]

    def wait_for(self, count: int, timeout: float = 60.0) -> bool:
        """Wait until at least ``count`` requests arrived, or the timeout expires."""
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            with self._lock:
                if len(self.arrivals) >= count:
                    return True
            time.sleep(0.05)
        return False

    def stop(self) -> None:
        """Stop the server this handle started and release its port."""
        server = self._server
        thread = self._thread
        self._server = None
        self._thread = None
        if server is None:
            return
        server.shutdown()
        server.server_close()
        if thread is not None:
            thread.join(timeout=5.0)

    def __enter__(self) -> "Receiver":
        """Start the receiver for a context manager."""
        return self.start()

    def __exit__(self, *_: object) -> None:
        """Stop the receiver when the context exits."""
        self.stop()
