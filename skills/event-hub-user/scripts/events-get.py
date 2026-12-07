#!/usr/bin/env python3
"""Read one stored audit event.

Calls GET /v1/events/{id}. The identifier is the ``event_id`` value returned by
the intake endpoints, not the producer's own ``id``.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Fetch one event by its stored identifier."""
    parser = build_parser("Read one stored audit event.")
    parser.add_argument("event_id", help="Stored event identifier, for example evt_...")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", f"/v1/events/{args.event_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
