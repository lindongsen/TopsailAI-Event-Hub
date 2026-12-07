#!/usr/bin/env python3
"""List action rules.

Calls GET /v1/action-rules. Every stored rule is returned, including disabled ones,
in evaluation order: priority descending, then rule_id ascending.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """List every action rule."""
    parser = build_parser("List action rules in evaluation order.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", "/v1/action-rules")
    emit(status, body)


if __name__ == "__main__":
    main()
