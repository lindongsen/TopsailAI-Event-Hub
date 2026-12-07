"""Database helpers for integration tests.

Cleanup is always scoped to the rows a run created, never a table truncation. A
truncation would delete rows another agent or another test run owns, and in a shared
workspace that is data loss rather than cleanup.

The service supports two engines, so the harness does too. The engine is chosen by
``EVENT_HUB_TEST_DATABASE_DRIVER`` (falling back to the service's own
``EVENT_HUB_DATABASE_DRIVER``), and the DSN by ``EVENT_HUB_TEST_DATABASE_DSN``
(falling back to ``EVENT_HUB_DATABASE_DSN``). Both default to PostgreSQL, matching
the service default, so an existing environment keeps working unchanged.

Statements are written with ``%s`` placeholders, the PostgreSQL spelling. For SQLite
they are rewritten to ``?`` by :func:`_adapt`, which keeps every test file readable
and identical across engines. The one construct that cannot be rewritten textually is
``= ANY(%s)`` with a list argument, because SQLite has no array binding; those call
sites build an explicit ``IN (...)`` list instead.
"""

from __future__ import annotations

import os
import sqlite3
from contextlib import contextmanager
from typing import Any, Iterator

DEFAULT_DSN = (
    "host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable"
)

POSTGRES = "postgres"
SQLITE = "sqlite"


def driver() -> str:
    """Return the engine the suite talks to."""
    value = os.environ.get("EVENT_HUB_TEST_DATABASE_DRIVER")
    if value is None:
        value = os.environ.get("EVENT_HUB_DATABASE_DRIVER", POSTGRES)
    normalised = value.strip().lower()
    if normalised in ("", POSTGRES):
        return POSTGRES
    if normalised == SQLITE:
        return SQLITE
    raise ValueError(
        f"unsupported EVENT_HUB_TEST_DATABASE_DRIVER {value!r}: "
        f"must be {POSTGRES!r} or {SQLITE!r}"
    )


def dsn() -> str:
    """Return the DSN the service under test uses."""
    value = os.environ.get("EVENT_HUB_TEST_DATABASE_DSN")
    if value is None:
        value = os.environ.get("EVENT_HUB_DATABASE_DSN")
    if value is None:
        return DEFAULT_DSN
    return value


def sqlite_path() -> str:
    """Return the on-disk path of the SQLite database.

    The service appends pragmas as a query string, and the ``file:`` URI form is
    accepted by the driver. Neither is understood by :func:`sqlite3.connect`, so both
    are removed here. An in-memory database keeps its ``:memory:`` spelling.
    """
    path = dsn().strip()
    if "?" in path:
        path = path.split("?", 1)[0]
    if path.startswith("file:"):
        path = path[len("file:") :]
    return path


def _adapt(sql: str) -> str:
    """Rewrite PostgreSQL placeholders to the engine's spelling."""
    if driver() == SQLITE:
        return sql.replace("%s", "?")
    return sql


@contextmanager
def connect() -> Iterator[Any]:
    """Open one connection to the test database and close it on exit.

    ``with sqlite3.connect(...)`` is a transaction scope, not a close, so the
    connection is closed explicitly. Leaking one connection per query would exhaust
    the file handles of a long suite.
    """
    if driver() == SQLITE:
        connection = sqlite3.connect(sqlite_path(), isolation_level=None)
        try:
            # Foreign keys are off by default in SQLite, so the ON DELETE CASCADE
            # that keeps label and delivery rows consistent would silently do
            # nothing and cleanup would leave orphans behind.
            connection.execute("PRAGMA foreign_keys = ON")
            connection.execute("PRAGMA busy_timeout = 5000")
            yield connection
        finally:
            connection.close()
        return

    import psycopg  # imported lazily so a SQLite run needs no PostgreSQL driver

    connection = psycopg.connect(dsn(), autocommit=True)
    try:
        yield connection
    finally:
        connection.close()


def available() -> bool:
    """Report whether the database is reachable."""
    try:
        with connect() as connection:
            connection.execute(_adapt("SELECT 1"))
        return True
    except Exception:
        return False


def scalar(sql: str, params: tuple[Any, ...] = ()) -> Any:
    """Run a query and return its first column of the first row."""
    with connect() as connection:
        row = connection.execute(_adapt(sql), params).fetchone()
    return None if row is None else row[0]


def count(table: str, where: str = "", params: tuple[Any, ...] = ()) -> int:
    """Count rows in a table, optionally filtered."""
    clause = f" WHERE {where}" if where else ""
    return int(scalar(f"SELECT count(*) FROM {table}{clause}", params) or 0)


def _in_list(values: list[Any]) -> tuple[str, tuple[Any, ...]]:
    """Render an ``IN (...)`` clause and its parameters for either engine.

    ``= ANY(%s)`` with a list argument is PostgreSQL array binding and has no SQLite
    equivalent, so the list is expanded into one placeholder per value. Both engines
    accept the expanded form, which keeps the two paths identical.
    """
    if not values:
        # An empty IN list is a syntax error on both engines. `IN (NULL)` matches
        # nothing, which is the correct meaning of "no ids".
        return "IN (NULL)", ()
    placeholders = ",".join(["%s"] * len(values))
    return f"IN ({placeholders})", tuple(values)


def delete_events_by_source_prefix(prefix: str) -> int:
    """Delete events and their dependent rows for one source prefix.

    Dependent rows are removed first so no foreign key blocks the delete. Only rows
    whose source starts with the prefix are touched.
    """
    with connect() as connection:
        event_ids = [
            row[0]
            for row in connection.execute(
                _adapt("SELECT id FROM events WHERE source LIKE %s"), (prefix + "%",)
            ).fetchall()
        ]
        if not event_ids:
            return 0
        clause, params = _in_list(event_ids)
        connection.execute(
            _adapt(f"DELETE FROM event_labels WHERE event_id {clause}"), params
        )
        connection.execute(
            _adapt(f"DELETE FROM deliveries WHERE event_id {clause}"), params
        )
        connection.execute(_adapt(f"DELETE FROM events WHERE id {clause}"), params)
    return len(event_ids)


def delete_named(table: str, column: str, prefix: str) -> int:
    """Delete rows whose named column starts with a prefix."""
    with connect() as connection:
        cursor = connection.execute(
            _adapt(f"DELETE FROM {table} WHERE {column} LIKE %s"), (prefix + "%",)
        )
        return cursor.rowcount or 0


def columns() -> list[tuple[str, str]]:
    """Return every (table, column) pair in the application schema.

    The two engines publish their schema in different places: PostgreSQL through
    ``information_schema`` and SQLite through ``PRAGMA table_info``. A test that
    inspects the schema must not hard-code one of them, or it would silently check
    nothing on the other engine.
    """
    if driver() == SQLITE:
        with connect() as connection:
            tables = [
                row[0]
                for row in connection.execute(
                    "SELECT name FROM sqlite_master "
                    "WHERE type = 'table' AND name NOT LIKE 'sqlite_%'"
                ).fetchall()
            ]
            pairs: list[tuple[str, str]] = []
            for table in tables:
                # PRAGMA does not accept a bound parameter, and the table name comes
                # from the schema itself rather than from input.
                for row in connection.execute(f"PRAGMA table_info({table})").fetchall():
                    pairs.append((table, row[1]))
            return pairs

    with connect() as connection:
        rows = connection.execute(
            "SELECT table_name, column_name FROM information_schema.columns "
            "WHERE table_schema = 'public'"
        ).fetchall()
    return [(row[0], row[1]) for row in rows]
