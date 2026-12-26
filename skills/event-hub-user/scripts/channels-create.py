#!/usr/bin/env python3
"""Create a channel.

Calls POST /v1/channels. A channel is a delivery destination, kept separate from
an action rule so that one address change is a single edit rather than an edit to
every rule that uses it. The ``kind`` is one of ``webhook``, ``local_notify``,
``script``, or ``email``, and its ``config`` must satisfy the rule of that kind: a
``webhook`` requires ``config.url`` with an http or https scheme and a non-empty
host, a ``script`` requires ``config.script`` with a bare file name inside
the deployment script directory, and an ``email`` requires ``config.to`` with
recipient addresses. The mailbox account an ``email`` channel sends through is
deployment configuration, never a channel field.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Create one channel."""
    parser = build_parser("Create a notification channel.")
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
