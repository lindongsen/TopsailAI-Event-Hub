#!/usr/bin/env python3
"""Replace the mutable fields of a signal rule.

Calls PUT /v1/signal-rules/{id}. The body shape is the same as create.
``rule_id`` and ``create_at_ms`` are preserved; ``update_at_ms`` is refreshed.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Update one signal rule."""
    parser = build_parser("Replace the mutable fields of a signal rule.")
    parser.add_argument("rule_id", help="Stored rule identifier, for example rule_...")
    parser.add_argument(
        "--body",
        required=True,
        help='Rule object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request(
        "PUT", f"/v1/signal-rules/{args.rule_id}", payload=read_body(args.body)
    )
    emit(status, body)


if __name__ == "__main__":
    main()
