#!/usr/bin/env python3
"""Fetch one channel.

Calls GET /v1/channels/{id}. The URL is masked by the service; the scheme, host,
and path are kept because they identify the destination, while the userinfo,
query, and fragment become ``***``.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Fetch one channel by identifier."""
    parser = build_parser("Fetch one channel. The URL is masked in the response.")
    parser.add_argument("--channel-id", required=True, help="Identifier, prefixed chan_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", f"/v1/channels/{args.channel_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
