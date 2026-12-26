"""Service lifecycle for integration tests.

The service is started as a child process and stopped by the exact pid this module
recorded. Stopping by name is forbidden: ``killall`` and ``pkill -f`` can signal a
process another agent started in the same workspace, and a pattern match can also
hit the test runner's own command line.

Readiness is proven by polling ``/healthz`` rather than by sleeping. A sleep that is
too short produces a flaky suite, and a sleep that is too long hides a slow start.
"""

from __future__ import annotations

import os
import signal
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path

DEFAULT_BASE_URL = "http://127.0.0.1:8005"
READY_TIMEOUT_SECONDS = 30.0
POLL_INTERVAL_SECONDS = 0.2
STOP_TIMEOUT_SECONDS = 15.0


class ServiceError(RuntimeError):
    """Report a lifecycle failure with the reason a test needs."""


def base_url() -> str:
    """Return the base URL of the service under test."""
    return os.environ.get("EVENT_HUB_TEST_BASE_URL", DEFAULT_BASE_URL).rstrip("/")


def healthy(url: str, timeout: float = 2.0) -> bool:
    """Report whether the health endpoint answers successfully."""
    try:
        with urllib.request.urlopen(f"{url}/healthz", timeout=timeout) as response:
            return response.status == 200
    except (urllib.error.URLError, OSError):
        return False


def wait_until_ready(url: str, timeout: float = READY_TIMEOUT_SECONDS) -> None:
    """Poll the health endpoint until it answers or the timeout expires."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if healthy(url):
            return
        time.sleep(POLL_INTERVAL_SECONDS)
    raise ServiceError(f"service at {url} did not become ready within {timeout}s")


class Service:
    """Own one service process started by this test run."""

    def __init__(
        self,
        binary: Path,
        url: str,
        log_path: Path,
        env: dict[str, str] | None = None,
    ) -> None:
        self.binary = binary
        self.url = url
        self.log_path = log_path
        self.env = env
        self.process: subprocess.Popen | None = None

    def start(self) -> None:
        """Start the process and wait until it answers."""
        if self.process is not None:
            raise ServiceError("service already started by this handle")
        if not self.binary.is_file():
            raise ServiceError(f"binary not found: {self.binary}")
        self.log_path.parent.mkdir(parents=True, exist_ok=True)
        log = self.log_path.open("ab")
        try:
            self.process = subprocess.Popen(
                [str(self.binary)],
                stdout=log,
                stderr=subprocess.STDOUT,
                start_new_session=True,
                env=self.env,
            )
        finally:
            log.close()
        try:
            wait_until_ready(self.url)
        except ServiceError:
            self.stop()
            raise

    def stop(self) -> None:
        """Stop the exact process this handle started, then reap it."""
        process = self.process
        if process is None:
            return
        self.process = None
        if process.poll() is not None:
            return
        os.kill(process.pid, signal.SIGTERM)
        try:
            process.wait(timeout=STOP_TIMEOUT_SECONDS)
        except subprocess.TimeoutExpired:
            os.kill(process.pid, signal.SIGKILL)
            process.wait(timeout=STOP_TIMEOUT_SECONDS)

    def __enter__(self) -> "Service":
        """Start the service for a context manager."""
        self.start()
        return self

    def __exit__(self, *_: object) -> None:
        """Stop the service when the context exits."""
        self.stop()


def binary_path() -> Path:
    """Return the binary the suite starts."""
    override = os.environ.get("EVENT_HUB_TEST_BINARY")
    if override:
        return Path(override)
    return Path(__file__).resolve().parents[3] / "bin" / "event_hub"


def log_path() -> Path:
    """Return the log file the suite writes."""
    override = os.environ.get("EVENT_HUB_TEST_LOG")
    if override:
        return Path(override)
    return Path(__file__).resolve().parents[3] / ".tmp" / "integration-service.log"
