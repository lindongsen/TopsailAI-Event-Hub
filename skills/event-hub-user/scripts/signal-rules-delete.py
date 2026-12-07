#!/usr/bin/env python3
"""Delete a signal rule.

Calls DELETE /v1/signal-rules/{id}. Deleting a rule does not remove events it
already promoted, because those events are audit records.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Delete one signal rule."""
    parser = build_parser("Delete a signal rule.")
    parser.add_argument("rule_id", help="Stored rule identifier, for example rule_...")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("DELETE", f"/v1/signal-rules/{args.rule_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
