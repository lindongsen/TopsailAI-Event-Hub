#!/usr/bin/env python3
"""Fetch one delivery.

Calls GET /v1/deliveries/{id}. Read-only. ``attempts`` is incremented when a worker
claims the row, before the HTTP call, so a row with ``attempts`` greater than zero
and status ``pending`` is one whose last attempt failed retryably and whose next
attempt waits until ``next_attempt_at_ms``.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Fetch one delivery by identifier."""
    parser = build_parser("Fetch one delivery. Read-only.")
    parser.add_argument("--delivery-id", required=True, help="Identifier, prefixed dlv_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", f"/v1/deliveries/{args.delivery_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
