#!/usr/bin/env python3
"""Replace an action rule.

Calls PUT /v1/action-rules/{id}. The body replaces the stored rule, so every field
the caller wants to keep must be present. ``channel_id`` is validated again, so a
replacement cannot point at a channel that no longer exists.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Replace one action rule."""
    parser = build_parser("Replace an action rule.")
    parser.add_argument("--rule-id", required=True, help="Identifier, prefixed arule_.")
    parser.add_argument(
        "--body",
        required=True,
        help='Replacement rule object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request(
        "PUT", f"/v1/action-rules/{args.rule_id}", payload=read_body(args.body)
    )
    emit(status, body)


if __name__ == "__main__":
    main()
