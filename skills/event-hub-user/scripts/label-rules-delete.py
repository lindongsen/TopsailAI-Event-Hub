#!/usr/bin/env python3
"""Delete a label rule.

Calls DELETE /v1/label-rules/{id}. Labels already attached to stored events stay
attached, because a label records what was decided when the event arrived and
deleting the rule does not rewrite history.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Delete one label rule."""
    parser = build_parser("Delete a label rule.")
    parser.add_argument("--rule-id", required=True, help="Identifier, prefixed lrule_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("DELETE", f"/v1/label-rules/{args.rule_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
