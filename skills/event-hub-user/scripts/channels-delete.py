#!/usr/bin/env python3
"""Delete a channel.

Calls DELETE /v1/channels/{id}. An action rule that references the channel is not
deleted with it, so check for referencing rules first when the intent is to stop
deliveries rather than to remove the destination.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """Delete one channel."""
    parser = build_parser("Delete a channel.")
    parser.add_argument("--channel-id", required=True, help="Identifier, prefixed chan_.")
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("DELETE", f"/v1/channels/{args.channel_id}")
    emit(status, body)


if __name__ == "__main__":
    main()
