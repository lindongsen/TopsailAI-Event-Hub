"""Acceptance D2: the metrics endpoint exposes Prometheus text exposition.

The body is parsed line by line rather than searched as a substring. A metric name
appearing in a comment would satisfy a substring check while the sample itself was
missing, and a scrape that returns only comments tells an operator nothing.

The counter assertion is a delta. The service has been running since the harness
started, so an absolute value would depend on what earlier units stored.
"""

from __future__ import annotations

import urllib.request

import pytest

from support import ids

pytestmark = pytest.mark.integration

METRIC_NAMES = (
    "event_hub_events_received_total",
    "event_hub_deliveries_total",
    "event_hub_delivery_attempts_total",
    "event_hub_deliveries_pending",
)


def scrape(base_url: str) -> str:
    """Fetch the metrics body without an identity."""
    with urllib.request.urlopen(f"{base_url}/metrics", timeout=10) as response:
        assert response.status == 200
        assert response.headers.get("Content-Type", "").startswith("text/plain")
        return response.read().decode("utf-8")


def samples(body: str) -> dict[str, list[float]]:
    """Parse the exposition format into sample values keyed by series name.

    Only lines that carry a value are samples. A ``# HELP`` or ``# TYPE`` line names
    a metric without exposing one, so treating it as a sample would let a body of
    comments pass.
    """
    parsed: dict[str, list[float]] = {}
    for line in body.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        name, _, value = line.rpartition(" ")
        if not name or not value:
            continue
        try:
            parsed.setdefault(name, []).append(float(value))
        except ValueError:
            continue
    return parsed


def counter_value(body: str, series: str) -> float:
    """Return the value of one series, or zero when it has not been emitted."""
    values = samples(body).get(series)
    return 0.0 if not values else values[0]


def test_metrics_answers_without_an_identity(base_url: str) -> None:
    """D2: a scrape needs no identity, because a collector holds none."""
    body = scrape(base_url)

    assert body.strip(), "the scrape must not be empty"


def test_metrics_exposes_every_documented_metric(base_url: str) -> None:
    """D2: each documented metric appears as a sample, not only as a comment."""
    parsed = samples(scrape(base_url))

    for name in METRIC_NAMES:
        matching = [series for series in parsed if series.split("{")[0] == name]
        assert matching, f"{name} has no sample; a comment alone is not a metric"


def test_metrics_declares_type_and_help(base_url: str) -> None:
    """D2: every metric carries its type and help text, so a reader can interpret it."""
    body = scrape(base_url)

    for name in METRIC_NAMES:
        assert f"# TYPE {name} " in body, f"{name} has no TYPE line"
        assert f"# HELP {name} " in body, f"{name} has no HELP line"


def test_received_counter_increases_after_a_stored_event(
    client, base_url: str, run_source: str
) -> None:
    """D2: storing an event increments the received counter for its intake path."""
    series = 'event_hub_events_received_total{intake_path="direct"}'
    before = counter_value(scrape(base_url), series)

    created = client.post(
        "/v1/events",
        {
            "id": ids.unique("d2"),
            "source": f"{run_source}-d2",
            "specversion": "1.0",
            "type": "metrics.probe",
            "data": {"n": 1},
        },
    )
    assert created.status == 201, created.body

    after = counter_value(scrape(base_url), series)
    assert after == before + 1, f"expected {before + 1}, got {after}"


def test_duplicate_submission_does_not_increment_the_counter(
    client, base_url: str, run_source: str
) -> None:
    """D2: a duplicate stores nothing, so it must not be counted.

    Counting requests instead of commits would make the metric disagree with the
    table, and the table is the audit record.
    """
    series = 'event_hub_events_received_total{intake_path="direct"}'
    source = f"{run_source}-d2-dup"
    event_id = ids.unique("d2dup")
    body = {
        "id": event_id,
        "source": source,
        "specversion": "1.0",
        "type": "metrics.probe",
        "data": {"n": 1},
    }

    first = client.post("/v1/events", body)
    assert first.status == 201, first.body
    after_first = counter_value(scrape(base_url), series)

    second = client.post("/v1/events", body)
    assert second.status == 200, second.body
    assert second.data["created"] is False

    after_second = counter_value(scrape(base_url), series)
    assert after_second == after_first, "a duplicate must not be counted"


def test_pending_gauge_is_computed_from_the_table(client, base_url: str, run_source: str) -> None:
    """D2: the pending gauge reports the backlog the table holds."""
    from support import database

    body = scrape(base_url)
    parsed = samples(body)
    gauge = parsed.get("event_hub_deliveries_pending")

    assert gauge, "the gauge must be emitted once it has been computed"
    expected = database.count("deliveries", "status = %s", ("pending",))
    # The gauge is read a moment before the count, so a delivery may have moved on
    # between the two reads. The assertion allows that one-row window rather than
    # pretending the two reads are atomic.
    assert abs(gauge[0] - expected) <= 1, f"gauge {gauge[0]} disagrees with table {expected}"


def test_two_scrapes_of_an_unchanged_service_are_identical(base_url: str) -> None:
    """D2: series are emitted in a fixed order, so a diff shows change not reordering."""
    first = scrape(base_url)
    second = scrape(base_url)

    assert first == second, "an unchanged service must produce identical bytes"
