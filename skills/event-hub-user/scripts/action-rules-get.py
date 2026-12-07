#!/usr/bin/env python3
"""Fetch one action rule.

Calls GET /v1/action-rules/{id}. Returns the stored rule, or a not-found error when
no rule carries that identifier.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Fetch one action rule by identifier."""
    parser = build_parser("Fetch one action rule.")
    parser.add_argument("--rule-id", required=True, help="Identifier, prefixed arule_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", f"/v1/action-rules/{args.rule_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
