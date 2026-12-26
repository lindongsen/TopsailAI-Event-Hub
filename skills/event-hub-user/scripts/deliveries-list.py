#!/usr/bin/env python3
"""List deliveries.

Calls GET /v1/deliveries. Read-only: there is no create endpoint on purpose,
because a delivery row is created only by the intake path inside the transaction
that stores the event, and a delivery with no event behind it would be a
notification about nothing.

A retryable failure leaves a row ``pending`` and increments ``attempts``, so the
number of ``pending`` rows is exactly the backlog an operator can act on. A ``dead``
row is kept rather than deleted, because it is the evidence that an action was never
delivered.
"""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from _client import build_parser, client_from_args, emit


def main() -> None:
    """List deliveries matching the query, newest first."""
    parser = build_parser(
        "List deliveries. Read-only: delivery rows are created only by intake."
    )
    parser.add_argument("--event-id", default=None, help="Only deliveries of this event.")
    parser.add_argument(
        "--channel-id", default=None, help="Only deliveries to this channel."
    )
    parser.add_argument(
        "--action-rule-id", default=None, help="Only deliveries of this action rule."
    )
    parser.add_argument(
        "--status",
        default=None,
        choices=["pending", "delivered", "dead"],
        help="Only deliveries in this status.",
    )
    parser.add_argument(
        "--result-status",
        default=None,
        choices=["success", "failure"],
        help="Only deliveries whose most recent attempt has this outcome.",
    )
    parser.add_argument("--offset", type=int, default=None, help="Page offset, default 0.")
    parser.add_argument(
        "--limit",
        type=int,
        default=None,
        help="Page size, default 20, clamped to 100. Above the cap is clamped silently.",
    )
    args = parser.parse_args()
    client = client_from_args(args)
    query = {
        "event_id": args.event_id,
        "channel_id": args.channel_id,
        "action_rule_id": args.action_rule_id,
        "status": args.status,
        "result_status": args.result_status,
        "offset": args.offset,
        "limit": args.limit,
    }
    status, body = client.request("GET", "/v1/deliveries", query=query)
    emit(status, body)


if __name__ == "__main__":
    main()
