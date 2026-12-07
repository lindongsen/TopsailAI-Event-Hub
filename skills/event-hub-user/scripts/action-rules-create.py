#!/usr/bin/env python3
"""Create an action rule.

Calls POST /v1/action-rules. An action rule decides which channel receives an event
whose attributes match its conditions. It never creates, modifies, or suppresses an
event.

Unlike a signal rule or a label rule, an action rule may match on labels through the
``label.<key>`` field; the other two rule types reject that field. ``channel_id``
must reference an existing channel, because a rule that matched an event and then
had nowhere to deliver it would lose the action.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit, read_body


def main() -> None:
    """Create one action rule."""
    parser = build_parser(
        "Create an action rule. label.<key> conditions are allowed only here."
    )
    parser.add_argument(
        "--body",
        required=True,
        help='Rule object as JSON, or @path to a file holding it.',
    )
    args = parser.parse_args()
    client = client_from_args(args)
    status, body = client.request(
        "POST", "/v1/action-rules", payload=read_body(args.body)
    )
    emit(status, body)


if __name__ == "__main__":
    main()
