"""Unique run identifiers for integration tests.

The service deduplicates events on ``(source, id)``, so a fixed producer id makes a
second run silently do nothing: the event is reported as not created, no delivery
row is written, and every downstream assertion passes against stale data. Giving
each run its own suffix is what makes a rerun meaningful.
"""

from __future__ import annotations

import os
import time
import uuid

_RUN_SUFFIX = os.environ.get("EVENT_HUB_TEST_RUN_SUFFIX") or (
    f"{int(time.time())}-{uuid.uuid4().hex[:6]}"
)


def run_suffix() -> str:
    """Return the suffix that identifies this test run."""
    return _RUN_SUFFIX


def unique(prefix: str) -> str:
    """Return a value that is unique within this run and across runs."""
    return f"{prefix}-{_RUN_SUFFIX}-{uuid.uuid4().hex[:6]}"


def source(prefix: str = "it") -> str:
    """Return a source name scoped to this run.

    Cleanup deletes by this prefix, so every row a test creates must carry it.
    """
    return f"{prefix}-{_RUN_SUFFIX}"
