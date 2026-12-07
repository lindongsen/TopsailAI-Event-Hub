#!/usr/bin/env python3
"""Store one audit event.

Calls POST /v1/events. The body is a CloudEvents-shaped object; ``id``,
``source``, ``specversion``, and ``type`` are required. A repeated
``(source, id)`` pair returns 200 with ``created: false`` rather than storing a
second record.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Submit one event."""
    parser = build_parser("Store one audit event.")
    parser.add_argument(
        "--body",
        required=True,
        help='Event object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("POST", "/v1/events", payload=read_body(args.body))
    emit(status, body)


if __name__ == "__main__":
    main()
