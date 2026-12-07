#!/usr/bin/env python3
"""List channels.

Calls GET /v1/channels. Every stored channel is returned, including disabled
ones. The URL is masked by the service, because it may embed a token in its
userinfo or query string; this script adds no way to see the real value.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """List every channel."""
    parser = build_parser("List channels. URLs are masked in the response.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("GET", "/v1/channels")
    emit(status, body)


if __name__ == "__main__":
    main()
