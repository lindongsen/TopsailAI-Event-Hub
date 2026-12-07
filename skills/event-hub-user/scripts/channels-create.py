#!/usr/bin/env python3
"""Create a channel.

Calls POST /v1/channels. A channel is a delivery destination, kept separate from
an action rule so that one address change is a single edit rather than an edit to
every rule that uses it. Only the ``webhook`` kind is accepted, and it requires
``config.url`` with an http or https scheme and a non-empty host.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Create one channel."""
    parser = build_parser("Create a webhook channel.")
    parser.add_argument(
        "--body",
        required=True,
        help='Channel object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("POST", "/v1/channels", payload=read_body(args.body))
    emit(status, body)


if __name__ == "__main__":
    main()
