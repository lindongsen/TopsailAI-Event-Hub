"""Acceptance A15 through A20, A26, A27, and B3: reading stored events.

An event is an audit record, so the read side must be exact: a filter that returns
one extra record hides a real one behind a page boundary, and a filter that misses
one makes an operator believe nothing happened.

Every query here is scoped to a source this run owns, so a historical row can never
make a correct service fail.
"""

from __future__ import annotations

import time

import pytest

from support import ids

pytestmark = pytest.mark.integration


def envelope(source: str, event_id: str, event_type: str, data: dict) -> dict:
    """Return a valid CloudEvents envelope."""
    return {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": event_type,
        "data": data,
    }


def create_rule(
    client, name: str, conditions: list[dict], labels: dict, priority: int = 10
) -> str:
    """Create an enabled label rule and return its identifier."""
    response = client.post(
        "/v1/label-rules",
        {
            "name": name,
            "enabled": True,
            "priority": priority,
            "conditions": conditions,
            "labels": labels,
        },
    )
    assert response.status == 201, response.body
    return response.data["rule_id"]


def label_map(detail) -> dict:
    """Return the labels of an event detail response as a mapping."""
    return {item["key"]: item["value"] for item in detail.data["labels"]}


def test_one_label_filter_returns_only_carrying_events(client, run_source: str) -> None:
    """A15: a single label pair narrows the listing to events that carry it."""
    source = f"{run_source}-a15"
    create_rule(
        client,
        f"{run_source}-a15-rule",
        [
            {"field": "source", "operator": "eq", "value": source},
            {"field": "data.result", "operator": "eq", "value": "fail"},
        ],
        {"risk": "high"},
    )

    risky = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), "auth.login", {"result": "fail"}),
    )
    safe = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), "auth.login", {"result": "ok"}),
    )
    assert risky.status == 201, risky.body
    assert safe.status == 201, safe.body

    filtered = client.get(
        "/v1/events", query={"source": source, "label": "risk=high", "limit": 100}
    )
    assert filtered.status == 200
    assert filtered.data["total"] == 1
    assert filtered.data["list"][0]["event_id"] == risky.data["event_id"]

    unfiltered = client.get("/v1/events", query={"source": source, "limit": 100})
    assert unfiltered.data["total"] == 2


def test_two_label_filters_combine_with_and(client, run_source: str) -> None:
    """A16: two label pairs require both, so a partial match is excluded."""
    source = f"{run_source}-a16"
    create_rule(
        client,
        f"{run_source}-a16-rule",
        [{"field": "source", "operator": "eq", "value": source}],
        {"risk": "high", "team": "billing"},
    )

    both = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert both.status == 201, both.body

    detail = client.get(f"/v1/events/{both.data['event_id']}")
    assert label_map(detail) == {"risk": "high", "team": "billing"}

    matched = client.get(
        "/v1/events",
        query={"source": source, "label": ["risk=high", "team=billing"], "limit": 100},
    )
    assert matched.status == 200
    assert matched.data["total"] == 1

    partial = client.get(
        "/v1/events",
        query={"source": source, "label": ["risk=high", "team=platform"], "limit": 100},
    )
    assert partial.status == 200
    assert partial.data["total"] == 0


def test_label_filter_combines_with_type_and_time_range(
    client, run_source: str
) -> None:
    """A17: a label filter is ANDed with `type` and with a time range."""
    source = f"{run_source}-a17"
    create_rule(
        client,
        f"{run_source}-a17-rule",
        [{"field": "source", "operator": "eq", "value": source}],
        {"risk": "high"},
    )

    before = int(time.time() * 1000)
    login = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "auth.login", {"n": 1})
    )
    order = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 2})
    )
    after = int(time.time() * 1000)
    assert login.status == 201, login.body
    assert order.status == 201, order.body

    by_type = client.get(
        "/v1/events",
        query={"source": source, "label": "risk=high", "type": "auth.login", "limit": 100},
    )
    assert by_type.status == 200
    assert by_type.data["total"] == 1
    assert by_type.data["list"][0]["event_id"] == login.data["event_id"]

    in_range = client.get(
        "/v1/events",
        query={
            "source": source,
            "label": "risk=high",
            "create_at_ms": f"{before}-{after}",
            "limit": 100,
        },
    )
    assert in_range.status == 200
    assert in_range.data["total"] == 2

    out_of_range = client.get(
        "/v1/events",
        query={
            "source": source,
            "label": "risk=high",
            "create_at_ms": f"{after + 60000}-",
            "limit": 100,
        },
    )
    assert out_of_range.status == 200
    assert out_of_range.data["total"] == 0


def test_label_filtered_pages_do_not_overlap_or_skip(client, run_source: str) -> None:
    """A18: two pages partition the full set, with no overlap and no gap.

    Checking that the pages differ proves only that they are not identical. The
    union of the two pages must equal the full set, which is the property that
    matters when an operator pages through an audit trail.
    """
    source = f"{run_source}-a18"
    create_rule(
        client,
        f"{run_source}-a18-rule",
        [{"field": "source", "operator": "eq", "value": source}],
        {"risk": "high"},
    )

    created = []
    for index in range(5):
        response = client.post(
            "/v1/events",
            envelope(source, ids.unique("evt"), "order.created", {"n": index}),
        )
        assert response.status == 201, response.body
        created.append(response.data["event_id"])

    full = client.get(
        "/v1/events", query={"source": source, "label": "risk=high", "limit": 100}
    )
    assert full.status == 200
    assert full.data["total"] == 5

    first = client.get(
        "/v1/events",
        query={"source": source, "label": "risk=high", "offset": 0, "limit": 2},
    )
    second = client.get(
        "/v1/events",
        query={"source": source, "label": "risk=high", "offset": 2, "limit": 2},
    )
    third = client.get(
        "/v1/events",
        query={"source": source, "label": "risk=high", "offset": 4, "limit": 2},
    )

    first_ids = [row["event_id"] for row in first.data["list"]]
    second_ids = [row["event_id"] for row in second.data["list"]]
    third_ids = [row["event_id"] for row in third.data["list"]]

    assert len(first_ids) == 2
    assert len(second_ids) == 2
    assert len(third_ids) == 1
    assert set(first_ids) & set(second_ids) == set()
    assert set(first_ids) & set(third_ids) == set()
    assert set(second_ids) & set(third_ids) == set()
    assert set(first_ids) | set(second_ids) | set(third_ids) == set(created)
    assert first.data["total"] == second.data["total"] == third.data["total"] == 5


def test_labelled_event_is_queryable_immediately(client, run_source: str) -> None:
    """A19: a labelled event is visible to a filter as soon as it is stored.

    A delay here would mean the label rows commit after the event row, which the
    contract forbids: a stored event must already carry the labels its rules
    assigned.
    """
    source = f"{run_source}-a19"
    create_rule(
        client,
        f"{run_source}-a19-rule",
        [{"field": "source", "operator": "eq", "value": source}],
        {"risk": "high"},
    )

    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert created.status == 201, created.body

    filtered = client.get(
        "/v1/events", query={"source": source, "label": "risk=high", "limit": 100}
    )
    assert filtered.status == 200
    assert filtered.data["total"] == 1
    assert filtered.data["list"][0]["event_id"] == created.data["event_id"]


def test_label_value_with_punctuation_and_non_ascii_filters_exactly(
    client, run_source: str
) -> None:
    """A20: a value with a colon, a space, and Chinese characters filters exactly.

    A colon and a space are the two characters most likely to be mishandled by a
    query builder that concatenates strings, and Chinese characters prove the
    encoding survives the round trip.
    """
    source = f"{run_source}-a20"
    tricky = "结算: 高风险"
    create_rule(
        client,
        f"{run_source}-a20-rule",
        [{"field": "source", "operator": "eq", "value": source}],
        {"biz_domain": tricky},
    )

    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert created.status == 201, created.body

    detail = client.get(f"/v1/events/{created.data['event_id']}")
    assert label_map(detail) == {"biz_domain": tricky}

    filtered = client.get(
        "/v1/events",
        query={"source": source, "label": f"biz_domain={tricky}", "limit": 100},
    )
    assert filtered.status == 200
    assert filtered.data["total"] == 1
    assert filtered.data["list"][0]["event_id"] == created.data["event_id"]

    wrong = client.get(
        "/v1/events",
        query={"source": source, "label": "biz_domain=结算", "limit": 100},
    )
    assert wrong.status == 200
    assert wrong.data["total"] == 0


def test_each_dimension_returns_its_own_set(client, run_source: str) -> None:
    """A26: `type`, `source`, `intake_path`, and a time range each narrow correctly.

    The pagination bounds are checked here too, because a filter that ignores the
    bound would return the whole table and still look correct on a small set.
    """
    source = f"{run_source}-a26"
    other = f"{run_source}-a26-other"
    client.post(
        "/v1/signal-rules",
        {
            "name": f"{run_source}-a26-signal",
            "enabled": True,
            "priority": 10,
            "conditions": [
                {"field": "source", "operator": "eq", "value": source},
                {"field": "type", "operator": "eq", "value": "log.error"},
            ],
        },
    )

    before = int(time.time() * 1000)
    direct = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "risk.delete", {"n": 1})
    )
    promoted = client.post(
        "/v1/signals",
        {"id": ids.unique("sig"), "source": source, "type": "log.error"},
    )
    elsewhere = client.post(
        "/v1/events", envelope(other, ids.unique("evt"), "risk.delete", {"n": 2})
    )
    after = int(time.time() * 1000)
    assert direct.status == 201, direct.body
    assert promoted.status == 201, promoted.body
    assert elsewhere.status == 201, elsewhere.body

    by_source = client.get("/v1/events", query={"source": source, "limit": 100})
    assert by_source.data["total"] == 2

    by_type = client.get(
        "/v1/events", query={"source": source, "type": "risk.delete", "limit": 100}
    )
    assert by_type.data["total"] == 1
    assert by_type.data["list"][0]["event_id"] == direct.data["event_id"]

    by_path = client.get(
        "/v1/events", query={"source": source, "intake_path": "signal", "limit": 100}
    )
    assert by_path.data["total"] == 1
    assert by_path.data["list"][0]["event_id"] == promoted.data["event_id"]

    by_time = client.get(
        "/v1/events",
        query={"source": source, "create_at_ms": f"{before}-{after}", "limit": 100},
    )
    assert by_time.data["total"] == 2

    bounded = client.get("/v1/events", query={"source": source, "limit": 1})
    assert bounded.data["total"] == 2
    assert len(bounded.data["list"]) == 1
    assert bounded.data["limit"] == 1

    over_limit = client.get("/v1/events", query={"source": source, "limit": 5000})
    assert over_limit.status == 400
    assert over_limit.code == 1001

    bad_path = client.get(
        "/v1/events", query={"source": source, "intake_path": "sideways"}
    )
    assert bad_path.status == 400
    assert bad_path.code == 1001


def test_detail_read_reports_present_and_missing(client, run_source: str) -> None:
    """A27: an existing event reads with 200, a missing one with 404 and 1003."""
    source = f"{run_source}-a27"
    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert created.status == 201, created.body

    present = client.get(f"/v1/events/{created.data['event_id']}")
    assert present.status == 200
    assert present.data["event_id"] == created.data["event_id"]
    assert present.data["source"] == source

    missing = client.get("/v1/events/evt_000000000000000000000000")
    assert missing.status == 404
    assert missing.code == 1003


def test_no_endpoint_modifies_a_stored_event(client, run_source: str) -> None:
    """B3: an event is append only, so no route updates or patches one.

    Each mutating method is probed against a real event identifier, and the stored
    record is read back afterwards. A route that answered but changed nothing would
    pass a status-only check, so the read-back compares the type and the update
    timestamp as well.
    """
    source = f"{run_source}-b3"
    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "order.created", {"n": 1})
    )
    assert created.status == 201, created.body
    event_id = created.data["event_id"]

    before = client.get(f"/v1/events/{event_id}")
    assert before.status == 200

    for method in ("PUT", "PATCH", "DELETE"):
        response = client.request(method, f"/v1/events/{event_id}", payload={"type": "x"})
        assert response.status in (404, 405), (
            f"{method} on an event must not be routed, got {response.status}"
        )

    after = client.get(f"/v1/events/{event_id}")
    assert after.status == 200
    assert after.data["type"] == before.data["type"]
    assert after.data["update_at_ms"] == before.data["update_at_ms"]


def test_facets_report_the_distinct_values_of_stored_events(
    client, run_source: str
) -> None:
    """A43: the facets read lists the distinct sources, types, and labels.

    The dashboard fills its filter dropdowns from this response, so a value that
    is stored but missing here cannot be chosen, and a value that is listed but
    not stored would offer an empty result. The run owns its source prefix, so
    the assertions look for this run's values inside the returned lists rather
    than expecting the whole table to hold only them.
    """
    source = f"{run_source}-a43"
    create_rule(
        client,
        f"{run_source}-a43-rule",
        [
            {"field": "source", "operator": "eq", "value": source},
            {"field": "data.result", "operator": "eq", "value": "fail"},
        ],
        {"risk": "high"},
    )
    created = client.post(
        "/v1/events", envelope(source, ids.unique("evt"), "auth.login", {"result": "fail"})
    )
    assert created.status == 201, created.body

    facets = client.get("/v1/events/facets")
    assert facets.status == 200, facets.body
    assert source in facets.data["sources"]
    assert "auth.login" in facets.data["types"]
    assert {"key": "risk", "value": "high"} in facets.data["labels"]


def test_facets_require_a_caller_identity(client) -> None:
    """A43: the facets read is an authenticated data endpoint like the list."""
    response = client.get("/v1/events/facets", external_id="")

    assert response.status == 401
    assert response.code == 1002


def test_detail_read_carries_the_event_payload(client, run_source: str) -> None:
    """A44: the detail read returns the stored payload the page displays."""
    source = f"{run_source}-a44"
    created = client.post(
        "/v1/events",
        envelope(source, ids.unique("evt"), "order.created", {"order": 42, "state": "open"}),
    )
    assert created.status == 201, created.body

    detail = client.get(f"/v1/events/{created.data['event_id']}")
    assert detail.status == 200, detail.body
    assert detail.data["data"]
    assert "order" in detail.data["data"]
