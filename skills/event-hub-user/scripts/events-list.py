#!/usr/bin/env python3
"""List stored audit events.

Calls GET /v1/events. Filters combine with AND. ``--label`` is repeatable and is
passed through verbatim: the API splits on the first ``=`` only, so a value may
contain ``=``, a colon, a space, or non-ASCII text.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """List events matching the given filters."""
    parser = build_parser("List stored audit events.")
    parser.add_argument("--type", default=None, help="Exact match on event type.")
    parser.add_argument("--source", default=None, help="Exact match on event source.")
    parser.add_argument(
        "--intake-path",
        default=None,
        help="Either direct or signal. Any other value is rejected with 1001.",
    )
    parser.add_argument(
        "--label",
        action="append",
        default=None,
        help="Repeatable <key>=<value>. Several occurrences combine with AND.",
    )
    parser.add_argument(
        "--create-at-ms",
        default=None,
        help="Millisecond range {start}-{end}. Either bound may be omitted.",
    )
    parser.add_argument("--offset", type=int, default=None, help="Records to skip.")
    parser.add_argument(
        "--limit",
        type=int,
        default=None,
        help="Page size. Must not exceed the server maximum.",
    )
    args = parser.parse_args()
    client = client_from_args(args)
    query = {
        "type": args.type,
        "source": args.source,
        "intake_path": args.intake_path,
        "label": args.label,
        "create_at_ms": args.create_at_ms,
        "offset": args.offset,
        "limit": args.limit,
    }
    status, body = client.request("GET", "/v1/events", query=query)
    emit(status, body)


if __name__ == "__main__":
    main()
