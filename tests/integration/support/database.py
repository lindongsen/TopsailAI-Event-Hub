"""Database helpers for integration tests.

Cleanup is always scoped to the rows a run created, never a table truncation. A
truncation would delete rows another agent or another test run owns, and in a shared
workspace that is data loss rather than cleanup.
"""

from __future__ import annotations

import os
from typing import Any

import psycopg

DEFAULT_DSN = (
    "host=127.0.0.1 port=5432 user=data_hub dbname=data_hub_event_hub sslmode=disable"
)


def dsn() -> str:
    """Return the DSN the service under test uses."""
    return os.environ.get("EVENT_HUB_TEST_DATABASE_DSN", DEFAULT_DSN)


def connect() -> psycopg.Connection:
    """Open one connection to the test database."""
    return psycopg.connect(dsn(), autocommit=True)


def available() -> bool:
    """Report whether the database is reachable."""
    try:
        with connect() as connection:
            connection.execute("SELECT 1")
        return True
    except Exception:
        return False


def scalar(sql: str, params: tuple[Any, ...] = ()) -> Any:
    """Run a query and return its first column of the first row."""
    with connect() as connection:
        row = connection.execute(sql, params).fetchone()
    return None if row is None else row[0]


def count(table: str, where: str = "", params: tuple[Any, ...] = ()) -> int:
    """Count rows in a table, optionally filtered."""
    clause = f" WHERE {where}" if where else ""
    return int(scalar(f"SELECT count(*) FROM {table}{clause}", params) or 0)


def delete_events_by_source_prefix(prefix: str) -> int:
    """Delete events and their dependent rows for one source prefix.

    Dependent rows are removed first so no foreign key blocks the delete. Only rows
    whose source starts with the prefix are touched.
    """
    with connect() as connection:
        event_ids = [
            row[0]
            for row in connection.execute(
                "SELECT id FROM events WHERE source LIKE %s", (prefix + "%",)
            ).fetchall()
        ]
        if not event_ids:
            return 0
        connection.execute(
            "DELETE FROM event_labels WHERE event_id = ANY(%s)", (event_ids,)
        )
        connection.execute(
            "DELETE FROM deliveries WHERE event_id = ANY(%s)", (event_ids,)
        )
        connection.execute("DELETE FROM events WHERE id = ANY(%s)", (event_ids,))
    return len(event_ids)


def delete_named(table: str, column: str, prefix: str) -> int:
    """Delete rows whose named column starts with a prefix."""
    with connect() as connection:
        cursor = connection.execute(
            f"DELETE FROM {table} WHERE {column} LIKE %s", (prefix + "%",)
        )
        return cursor.rowcount or 0
