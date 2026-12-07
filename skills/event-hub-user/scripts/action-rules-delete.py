#!/usr/bin/env python3
"""Delete an action rule.

Calls DELETE /v1/action-rules/{id}. Deliveries already created by this rule stay
stored, because a delivery is the evidence that a notification was attempted and
deleting the rule does not erase that evidence.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Delete one action rule."""
    parser = build_parser("Delete an action rule.")
    parser.add_argument("--rule-id", required=True, help="Identifier, prefixed arule_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("DELETE", f"/v1/action-rules/{args.rule_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
