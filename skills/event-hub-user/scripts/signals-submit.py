#!/usr/bin/env python3
"""Submit one raw log signal for evaluation against the enabled signal rules.

Calls POST /v1/signals. A signal is not an event: it becomes an event only when
an enabled signal rule matches it. A signal that matches no rule is accepted and
produces nothing, which is a normal outcome reported as ``matched: false``.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Submit one signal."""
    parser = build_parser("Submit one raw log signal for rule evaluation.")
    parser.add_argument(
        "--body",
        required=True,
        help='Signal object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request("POST", "/v1/signals", payload=read_body(args.body))
    emit(status, body)


if __name__ == "__main__":
    main()
