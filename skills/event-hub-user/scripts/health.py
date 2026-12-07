#!/usr/bin/env python3
"""Check whether event_hub is up and can reach its database.

Calls GET /healthz. This endpoint is unauthenticated by contract, so no caller
identity is required; requiring one would make the script unable to answer the
single question it exists for.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Run the health check."""
    parser = build_parser("Check event_hub health and database reachability.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", "/healthz", require_identity=False)
    emit(status, body)


if __name__ == "__main__":
    main()
