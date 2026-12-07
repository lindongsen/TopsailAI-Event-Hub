#!/usr/bin/env python3
"""Replace a channel.

Calls PUT /v1/channels/{id}. The body replaces the stored channel, so every field
the caller wants to keep must be present. The URL is validated when the channel is
stored, not when a delivery is attempted, so a bad address fails here rather than
silently at delivery time.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Replace one channel."""
    parser = build_parser("Replace a channel.")
    parser.add_argument("--channel-id", required=True, help="Identifier, prefixed chan_.")
    parser.add_argument(
        "--body",
        required=True,
        help='Replacement channel object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request(
        "PUT", f"/v1/channels/{args.channel_id}", payload=read_body(args.body)
    )
    emit(status, body)


if __name__ == "__main__":
    main()
