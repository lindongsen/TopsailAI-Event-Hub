#!/usr/bin/env python3
"""Store several audit events in one request.

Calls POST /v1/events/batch. The body is a JSON array of event objects. A batch
is not a transaction: one invalid item does not discard the valid items, and the
response reports a per-item outcome.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Submit a batch of events."""
    parser = build_parser("Store several audit events in one request.")
    parser.add_argument(
        "--body",
        required=True,
        help='JSON array of event objects, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    payload = read_body(args.body)
    if not isinstance(payload, list):
        raise SystemExit("--body must be a JSON array for the batch endpoint")
    status, body = client.request("POST", "/v1/events/batch", payload=payload)
    emit(status, body)


if __name__ == "__main__":
    main()
