#!/usr/bin/env python3
"""Create a label rule.

Calls POST /v1/label-rules. A label rule attaches labels to an event whose
attributes match its conditions. It never decides whether an event exists and
never suppresses one, and it may not match on ``label.<key>``; that condition
belongs to an action rule.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Create one label rule."""
    parser = build_parser("Create a label rule that attaches labels to events.")
    parser.add_argument(
        "--body",
        required=True,
        help='Rule object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request(
        "POST", "/v1/label-rules", payload=read_body(args.body)
    )
    emit(status, body)


if __name__ == "__main__":
    main()
