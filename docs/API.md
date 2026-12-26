---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# event_hub API Reference

This document is the source of truth for the `event_hub` HTTP REST API. It records every endpoint, request and response schema, authentication rule, and error code. It is updated in the same logical unit as the code that changes it.

All JSON responses use the unified envelope below. The only exception is a future binary endpoint, which does not exist yet.

## Table of Contents

1. [Authentication](#authentication)
2. [Standard Response Format](#standard-response-format)
3. [Web dashboard](#web-dashboard)
4. [Health](#health)
5. [Metrics](#metrics)
6. [Events](#events)
7. [Signals](#signals)
8. [Label Rules](#label-rules)
9. [Channels](#channels)
10. [Action Rules](#action-rules)
11. [Deliveries](#deliveries)
12. [Error Codes](#error-codes)
13. [Implemented Scope](#implemented-scope)

---

## Authentication

`event_hub` has no admin role. It permanently exposes no admin account, no bearer authentication, no admin API key, and no `DATA_HUB_ADMIN_API_KEY` support. This is a deliberate contract decision, not an unfinished feature.

### Caller identity

Every endpoint except `GET /healthz` and `GET /metrics` requires the header:

```text
x-external-user-id: <external_id>
```

The value is trimmed. A present but empty or whitespace-only header is treated as missing and rejected with `401` and business code `1002`. A request that supplies neither a path user identifier nor this header is rejected the same way.

Identity is validated at the boundary and then discarded. It is never written to any table, label, payload field, or delivery record. Its only purpose is to gate access in a future permission system; it carries no meaning about the data itself. Two different callers submitting the same event must produce identical stored records.

`GET /healthz` and `GET /metrics` are deliberately unauthenticated, because an operator must be able to probe the service and a Prometheus scrape configuration must be able to collect metrics without holding an identity.

---

## Standard Response Format

Every JSON response uses the same envelope:

```json
{
  "code": 0,
  "message": "success",
  "data": {},
  "request_id": "req_27bd9acb0099389aa55fb956",
  "timestamp": 1796289273102
}
```

| Field | Type | Description |
|---|---|---|
| `code` | int | Business status code. `0` means success. |
| `message` | string | Human-readable message. |
| `data` | any | Business payload, or `null` on failure. |
| `request_id` | string | Request identifier for tracing. |
| `timestamp` | int64 | Server response time in milliseconds since the Unix epoch. |

### Request correlation

A caller may supply `X-Request-Id`. When present it is echoed unchanged in the response header and in the `request_id` field. When absent, the service generates one with the prefix `req_`.

---

## Web dashboard

### GET /ui/

Serves the read-only operator dashboard. This static route does not require an identity header; the page asks the operator for an identity and sends it as `x-external-user-id` on every `/v1` data request.

The page remembers the identifier the operator typed in that browser (a `localStorage` entry named `event-hub-identity`), so a reload reuses it instead of asking again. It ships no default identity and requests no data while the field is empty; a notice in the page tells the operator to enter one. The remembered value stays in the browser and is sent only as the request header, so it never reaches storage.

### GET /ui/identities.json

Returns the caller identities the deployment configured for the dashboard, as `{"identities": ["..."]}`. The service stores no identity, so this list is deployment configuration (`EVENT_HUB_DASHBOARD_IDENTITIES`) rather than stored data. When the list is non-empty the page turns the identity field into a dropdown; when it is empty the page keeps the free-text field. The route is static content and requires no identity header.

The dashboard reads only these documented APIs: `GET /v1/signal-rules`, `GET /v1/label-rules`, `GET /v1/action-rules`, `GET /v1/events`, `GET /v1/events/facets`, `GET /v1/events/{id}`, and `GET /v1/deliveries`. It never connects to the configured database. It refreshes all panels every five seconds and supports the query parameters documented by the event and delivery list endpoints. The event source, type, and tag filters are dropdowns filled from `GET /v1/events/facets`, and each event row has a Detail action that opens a modal dialog showing the full record from `GET /v1/events/{id}`.
The static assets under `/ui/assets/` are part of the independent `web/` project. Unknown `/ui/` paths return 404 rather than falling back to the dashboard document.

---

## Health

### GET /healthz

Reports service and database status. No authentication is required.

Response `200` when the database is reachable:

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "status": "ok",
    "version": "dev",
    "database": "ok"
  },
  "request_id": "req_27bd9acb0099389aa55fb956",
  "timestamp": 1796289273102
}
```

Response `503` when the database is unreachable or no checker is configured:

```json
{
  "code": 0,
  "message": "degraded",
  "data": {
    "status": "degraded",
    "version": "dev",
    "database": "unreachable"
  },
  "request_id": "req_27bd9acb0099389aa55fb956",
  "timestamp": 1796289273102
}
```

`data.database` is one of `ok`, `unreachable`, or `unconfigured`. A health check that reports `ok` while a dependency is broken would be useless, so an unreachable database always produces `503`.

---

## Metrics

### GET /metrics

Renders the service counters in the Prometheus text exposition format. No authentication is required, for the same reason as the health check: a standard scrape configuration cannot supply a caller identity.

Response `200` with `Content-Type: text/plain; version=0.0.4; charset=utf-8`:

```text
# HELP event_hub_events_received_total Events stored, by intake path.
# TYPE event_hub_events_received_total counter
event_hub_events_received_total{intake_path="direct"} 0
event_hub_events_received_total{intake_path="signal"} 0
# HELP event_hub_events_deleted_total Events removed by the retention sweep.
# TYPE event_hub_events_deleted_total counter
event_hub_events_deleted_total 0
# HELP event_hub_deliveries_total Deliveries that reached a terminal status.
# TYPE event_hub_deliveries_total counter
event_hub_deliveries_total{status="delivered"} 0
event_hub_deliveries_total{status="dead"} 0
# HELP event_hub_delivery_attempts_total Webhook delivery attempts, successful or not.
# TYPE event_hub_delivery_attempts_total counter
event_hub_delivery_attempts_total 0
# HELP event_hub_deliveries_pending Deliveries still waiting for a successful attempt.
# TYPE event_hub_deliveries_pending gauge
event_hub_deliveries_pending 0
```

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `event_hub_events_received_total` | counter | `intake_path` | Events stored, split by the path that produced them. |
| `event_hub_events_deleted_total` | counter | none | Events removed by the retention sweep. |
| `event_hub_deliveries_total` | counter | `status` | Deliveries that reached a terminal status. |
| `event_hub_delivery_attempts_total` | counter | none | Webhook attempts, successful or not. |
| `event_hub_deliveries_pending` | gauge | none | Deliveries still waiting for a successful attempt. |

The label sets are closed. `intake_path` is one of `direct` or `signal`; `status` is one of `delivered` or `dead`. A delivery still waiting for an attempt is reported by the gauge, never by the counter, so one delivery is never counted twice.

Counters are incremented when a write commits, not when a request arrives. A duplicate submission returns success without storing a row, so counting requests would make the metric disagree with the table, and the table is the audit record.

The counting points are:

| Counter | Incremented by |
|---|---|
| `event_hub_events_received_total` | A direct submission or a promoted signal that stored a new event row. A duplicate stores nothing and is not counted. |
| `event_hub_delivery_attempts_total` | One HTTP call to a destination, after it returns. A delivery whose event or channel cannot be loaded never reaches a destination and is not counted as an attempt. |
| `event_hub_deliveries_total` | A delivery whose terminal status was stored, so the metric never claims an outcome the table does not hold. |
| `event_hub_events_deleted_total` | One retention sweep that removed events, counted once per removed event after the delete transaction commits. |

The gauge is computed from the delivery table on every scrape rather than tracked in memory. A tracked gauge drifts the moment a worker crashes between claiming a row and recording the outcome, and a drifted gauge is worse than no gauge because it looks authoritative.

The gauge is omitted until it has been computed once. Reporting zero before the first query would claim an empty backlog when the truth is that nobody looked yet.

A failed backlog query does not fail the scrape. The gauge is omitted, the failure is logged at WARN level, and the counters are still served, because a partial scrape still tells an operator what the counters say while a `500` tells them nothing.

Series are emitted in a fixed order, so two scrapes of an unchanged service produce identical bytes and a diff between them shows change rather than reordering.

The endpoint exposes counts only. It never renders event content, payload fields, channel URLs, or caller identities.

## Events

An event is one CloudEvents-shaped record. Only four attributes are required: `id`, `source`, `specversion`, and `type`. Every other attribute is optional and additive.

### Origin fields

Every stored event carries four origin fields. They answer where the record came from. None of them answers who submitted it.

| Field | Meaning |
|---|---|
| `source` | The producing system, copied from the CloudEvents `source` attribute. |
| `type` | The kind of occurrence, copied from the CloudEvents `type` attribute. |
| `intake_path` | The entry point that accepted the record: `direct` for a submitted event, `signal` for a signal that matched a signal rule. |
| `signal_rule_id` | The signal rule that produced the event. Empty for a directly submitted event. |

`intake_path` exists because one source can produce both a risk operation and an error log. Without it, two records from the same `source` would be indistinguishable after storage.

### Payload redaction

Sensitive payload fields are masked in every response that returns event data. The stored record keeps the original value, because an audit trail that has been rewritten is not an audit trail.

| Rule | Behaviour |
|---|---|
| Name matching | Case-insensitive. `Password`, `PASSWORD`, and `password` all match. |
| Depth | Any depth inside `data`, including nested objects and objects held in arrays. |
| Replacement | The value becomes `***` regardless of its original type. |
| Configuration | `EVENT_HUB_REDACT_FIELDS` adds names to the built-in list. It never removes a built-in name. |
| Numeric fidelity | A number the caller never asked to hide keeps its exact digits. `12345678901234567890` stays intact and `1.50` does not become `1.5`. |

Built-in field names: `password`, `passwd`, `secret`, `client_secret`, `token`, `access_token`, `refresh_token`, `api_key`, `apikey`, `authorization`, `cookie`, `set-cookie`, `private_key`, `credential`, `credentials`, `session_key`.

Redaction applies to responses only. It does not change the stored payload, the input to label evaluation, or the delivery payload.

Endpoints that return event data and therefore redact: `GET /v1/events/{id}` and `GET /v1/events`. `POST /v1/events`, `POST /v1/events/batch`, and `POST /v1/signals` return identifiers and counts only, so they carry no payload to mask.

### Event identifier

`event_id` is derived deterministically from `(source, id)` as `evt_` followed by the first 24 hexadecimal characters of their SHA-256 digest. A retried submission therefore resolves to the same record without a lookup and without a race between concurrent retries. `cloud_event_id` preserves the producer's original `id` so the producer can look the record up with the identifier it sent.

### Labels

A label is a key-value pair attached to a stored event. The vocabulary belongs to the operator: the service never fixes a key or a value, so a classification scheme the service invents cannot describe a business it does not know.

Labels are produced by label rules. A label rule attaches its labels to an event whose attributes match every one of its conditions. Conditions are combined with AND, so adding a condition can only narrow a rule.

| Property | Behaviour |
|---|---|
| Evaluation moment | Once, when the event row is created. A replay of an existing event does not re-evaluate or rewrite its labels. |
| Multiple matches on one key | The rule with the highest `priority` wins. The result is deterministic, so the same event and the same rule set always produce the same labels. |
| No matching rule | The event is stored unlabelled. It is never rejected, because a rule describes an event rather than deciding whether it exists. |
| Both intake paths | A directly submitted event and a signal-derived event are classified by the same rules, so the same attributes produce the same labels through either entry point. |
| Atomicity | The event row and its label rows commit in one transaction. A label write failure rolls the event back and the submission is reported as a failure, so a stored event always carries the labels its rules assigned. |

Labels appear in the `labels` array of every response that returns an event object. An event with no labels returns an empty array.

```json
"labels": [
  {"key": "risk", "value": "high"},
  {"key": "biz_domain", "value": "settlement"}
]
```

The array is ordered by key, so two responses for the same event are comparable.

### POST /v1/events

Stores one directly submitted event. Requires `x-external-user-id`.

Request body:

```json
{
  "id": "evt-100",
  "source": "app-payments",
  "specversion": "1.0",
  "type": "risk.delete",
  "subject": "invoice/8842",
  "data": {
    "actor": "svc-billing",
    "amount": 1200
  }
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `id` | string | yes | Producer event identifier. Unique within `source`. |
| `source` | string | yes | Producing system. |
| `specversion` | string | yes | CloudEvents specification version. |
| `type` | string | yes | Occurrence type. |
| `subject` | string | no | Subject the event refers to. |
| `data` | object | no | Event payload. Stored as JSON text. |

The request body is capped at 1 MiB. A larger body is rejected with `1001` before parsing, so one caller cannot exhaust memory.

Response `201` when the record is new:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "event_id": "evt_be87af053abe52055c6e796f",
    "created": true
  },
  "request_id": "req_69dc17f8fdf2675885577574",
  "timestamp": 1796290721595
}
```

Response `200` when the same `(source, id)` was already stored. The response is not `201` because no new resource was created, and `event_id` is the identifier the producer already holds:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "event_id": "evt_be87af053abe52055c6e796f",
    "created": false
  },
  "request_id": "req_69dc17f8fdf2675885577574",
  "timestamp": 1796290721595
}
```

A missing required attribute is rejected with `1001`, and the message names the rejected field, for example `invalid event: specversion is required`.

### POST /v1/events/batch

Stores several events in one request. Requires `x-external-user-id`.

The body is a JSON array of the same objects accepted by `POST /v1/events`. The body is capped at 1 MiB.

A batch is not a transaction. One invalid item does not discard the valid items, because a producer that retries the whole batch would otherwise never get past a single bad record.

Response `200` with a per-item outcome:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "results": [
      {
        "index": 0,
        "event_id": "evt_8c69c9b7378e86be769cd40d",
        "created": true
      },
      {
        "index": 1,
        "created": false,
        "error": "invalid event: specversion is required"
      },
      {
        "index": 2,
        "event_id": "evt_f6ae76be86e7a44fbdb731a5",
        "created": true
      }
    ],
    "success": 2,
    "failed": 1
  },
  "request_id": "req_69dc17f8fdf2675885577574",
  "timestamp": 1796290721595
}
```

| Field | Type | Description |
|---|---|---|
| `results` | array | One entry per submitted item, in submission order. |
| `results[].index` | int | Zero-based position of the item in the request array. |
| `results[].event_id` | string | Stored identifier. Absent when the item was rejected. |
| `results[].created` | bool | `true` when the item created a new record. |
| `results[].error` | string | Rejection reason. Absent when the item was stored. |
| `success` | int | Number of stored items. |
| `failed` | int | Number of rejected items. |

### GET /v1/events

Lists stored events. Requires `x-external-user-id`.

| Parameter | Type | Default | Description |
|---|---|---|---|
| `type` | string | none | Exact match on `type`. |
| `source` | string | none | Exact match on `source`. |
| `intake_path` | string | none | `direct` or `signal`. Any other value is rejected with `1001`. |
| `label` | string | none | Repeatable. One `<key>=<value>` pair per occurrence. Several occurrences are combined with AND, so an event must carry every requested pair. A malformed pair, or an empty key, is rejected with `1001`. |
| `create_at_ms` | string | none | Millisecond range formatted `{start}-{end}`. Either bound may be omitted, so `1000-` and `-2000` are both valid. |
| `offset` | int | `0` | Number of matching records to skip. |
| `limit` | int | `20` | Page size. Must not exceed `100`. |

`limit` defaults to `EVENT_HUB_DEFAULT_LIST_LIMIT` and is capped by `EVENT_HUB_MAX_LIST_LIMIT`. A `limit` of `0` falls back to the default rather than returning an empty page.

A `label` value is split on the first `=` only, so a value may itself contain `=`, a colon, a space, or non-ASCII text. An empty value is valid, because a label may exist without carrying a payload. Label values are bound as statement parameters, never interpolated, so a value that looks like SQL cannot alter the query.

Label filtering is applied in SQL together with every other dimension, so `total` counts all matches and paging stays correct. A label filter is combined with `type`, `source`, `intake_path`, and `create_at_ms` using AND.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "event_id": "evt_be87af053abe52055c6e796f",
        "cloud_event_id": "evt-100",
        "source": "app-payments",
        "type": "risk.delete",
        "intake_path": "direct",
        "signal_rule_id": "",
        "subject": "invoice/8842",
        "data": "{\"actor\":\"svc-billing\",\"amount\":1200}",
        "create_at_ms": 1796290721595,
        "update_at_ms": 1796290721595
      }
    ],
    "total": 1,
    "offset": 0,
    "limit": 20
  },
  "request_id": "req_69dc17f8fdf2675885577574",
  "timestamp": 1796290721595
}
```

`total` counts every matching record, not just the returned page. Results are ordered by `create_at_ms` descending, then by `id` ascending, so paging never repeats or skips a record.

`data` is returned as a JSON string because it is stored as text. A caller that needs the object parses it.

### GET /v1/events/{id}

Returns one stored event. Requires `x-external-user-id`.

`{id}` is the `event_id` value, for example `evt_be87af053abe52055c6e796f`.

Response `200` with the same event object shown in `GET /v1/events`. Response `404` with code `1003` when no record has that identifier.

### GET /v1/events/facets

Returns the distinct filter values present in stored events, so a client can offer dropdowns instead of free-text filters. Requires `x-external-user-id`.

Each list is read with `GROUP BY` plus `ORDER BY` and bounded to 200 entries, so the response is stable across calls and a deployment with many distinct values cannot turn one request into an unbounded read. An empty store returns empty arrays rather than `null`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "sources": ["app-payments", "app-search"],
    "types": ["risk.delete", "risk.export"],
    "labels": [
      {"key": "risk", "value": "high"},
      {"key": "team", "value": "core"}
    ]
  },
  "request_id": "req_69dc17f8fdf2675885577574",
  "timestamp": 1796290721595
}
```

The route is registered before `GET /v1/events/{id}`, so the static path is matched first and `facets` is never read as an event identifier.

## Signals

A signal is a raw observation from a log pipeline. It is not an event. It becomes an event only when an enabled signal rule matches it, so `POST /v1/signals` is not an alias for `POST /v1/events`.

A signal that matches no enabled rule is accepted and produces nothing. That is a normal outcome, not an error: the response reports `matched: false` so a producer can distinguish "accepted and promoted" from "accepted and ignored".

### Signal rule

A signal rule answers one question: should this raw signal become an event. It never attaches labels and never selects a delivery channel; those are separate rule types.

| Field | Type | Meaning |
|---|---|---|
| `rule_id` | string | Server-generated identifier, `rule_` followed by 24 hexadecimal characters. |
| `name` | string | Operator-facing name. Required. |
| `enabled` | boolean | Whether the rule participates in evaluation. Defaults to `true` when omitted on create. |
| `priority` | integer | Evaluation order. Higher priority is evaluated first. |
| `conditions` | array | One or more conditions, combined with AND. At least one is required. |
| `create_at_ms` | integer | Creation time in milliseconds. Preserved across updates. |
| `update_at_ms` | integer | Last modification time in milliseconds. |

A rule with no conditions is rejected, because it would promote every signal in the system.

### Condition

| Field | Type | Meaning |
|---|---|---|
| `field` | string | `source`, `type`, or `data.<key>`. |
| `operator` | string | One of `eq`, `ne`, `contains`, `prefix`, `exists`. |
| `value` | string | Comparison value. Must be empty for `exists`. |

Operator semantics:

| Operator | Matches when |
|---|---|
| `eq` | The field value equals `value`. |
| `ne` | The field value differs from `value`. A missing field never matches. |
| `contains` | The field value contains `value` as a substring. |
| `prefix` | The field value starts with `value`. |
| `exists` | The field is present. |

A missing field never satisfies a comparison. Treating it as an empty string would make `ne` match every signal that lacks the field, which is the opposite of what an operator expects.

Conditions are combined with AND, so adding a condition can only narrow a rule.

### Evaluation order

Enabled rules are evaluated by `priority` descending, then `rule_id` ascending. The first match wins and produces exactly one event. A signal is one occurrence, so promoting it twice would duplicate the same fact and make the event count meaningless.

### POST /v1/signals

Evaluates one raw signal against the enabled rules. Requires `x-external-user-id`.

Request body:

```json
{
  "id": "sig-1",
  "source": "app-logs",
  "type": "log.error",
  "data": {
    "level": "error",
    "message": "connection refused"
  }
}
```

`id`, `source`, and `type` are required. `data` is optional.

Response `201` when a rule matched and the event was stored:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "signal_id": "sig_4f1c0a9b7d2e5a83c6b1f0d4",
    "matched": true,
    "event_id": "evt_7c772d7b1a9e4f0c5d8b2a63",
    "rule_id": "rule_fdd4e569387025a906c9e5f8",
    "created": true
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `200` when no rule matched:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "signal_id": "sig_4f1c0a9b7d2e5a83c6b1f0d4",
    "matched": false,
    "created": false
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

`signal_id` is derived deterministically from `(source, id)`, so a retried signal resolves to the same identifier.

The promoted event records `intake_path: "signal"` and the `rule_id` that promoted it. A directly submitted event with the same `source` and the same producer `id` remains a separate record, because the event identifier derivation includes the intake path.

Response `400` with code `1001` when the body is malformed or a required attribute is missing. Response `503` with code `1006` when the promoted event cannot be stored and `EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED` is `true`.

### GET /v1/signal-rules

Returns every stored rule, including disabled ones. Requires `x-external-user-id`.

Disabled rules are returned on purpose: a rule an operator switched off must stay visible, otherwise its existence is forgotten.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "rule_id": "rule_fdd4e569387025a906c9e5f8",
        "name": "errors from app-logs",
        "enabled": true,
        "priority": 10,
        "conditions": [
          { "field": "source", "operator": "eq", "value": "app-logs" },
          { "field": "type", "operator": "eq", "value": "log.error" }
        ],
        "create_at_ms": 1710000000000,
        "update_at_ms": 1710000000000
      }
    ],
    "total": 1
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

### POST /v1/signal-rules

Stores a new rule. Requires `x-external-user-id`.

Request body:

```json
{
  "name": "errors from app-logs",
  "enabled": true,
  "priority": 10,
  "conditions": [
    { "field": "source", "operator": "eq", "value": "app-logs" },
    { "field": "type", "operator": "eq", "value": "log.error" }
  ]
}
```

`name` and `conditions` are required. `enabled` defaults to `true` when omitted; an explicit `false` is preserved. `priority` defaults to `0`.

Response `201` with the stored rule. Response `400` with code `1007` when the rule is unusable, including an empty condition list, an unknown operator, an unknown field, a missing value, or a value supplied for `exists`.

### GET /v1/signal-rules/{id}

Returns one stored rule. Requires `x-external-user-id`.

Response `200` with the rule object. Response `404` with code `1003` when no rule has that identifier.

### PUT /v1/signal-rules/{id}

Replaces the mutable fields of a stored rule. Requires `x-external-user-id`.

The request body has the same shape as `POST /v1/signal-rules`. `rule_id` and `create_at_ms` are preserved from the stored rule; `update_at_ms` is refreshed.

Response `200` with the updated rule. Response `400` with code `1007` when the rule is unusable. Response `404` with code `1003` when no rule has that identifier.

### DELETE /v1/signal-rules/{id}

Removes a stored rule. Requires `x-external-user-id`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": { "deleted": true },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `404` with code `1003` when no rule has that identifier.

## Label Rules

A label rule attaches labels to an event whose attributes match its conditions. It never decides whether an event exists and never suppresses one; that question belongs to a signal rule.

Conditions use the same fields and operators as a signal rule: `source`, `type`, and `data.<key>`, with `eq`, `ne`, `contains`, `prefix`, and `exists`.

### GET /v1/label-rules

Returns every stored rule, including disabled ones. Requires `x-external-user-id`.

Disabled rules are returned on purpose: a rule an operator switched off must stay visible, otherwise its existence is forgotten.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "rule_id": "lrule_bace8802b1814fccdaa322dc",
        "name": "failed logins are risky",
        "enabled": true,
        "priority": 10,
        "conditions": [
          { "field": "type", "operator": "eq", "value": "auth.login" },
          { "field": "data.result", "operator": "eq", "value": "fail" }
        ],
        "labels": { "risk": "high" },
        "create_at_ms": 1796295882262,
        "update_at_ms": 1796295882262
      }
    ],
    "total": 1
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

### POST /v1/label-rules

Stores a new rule. Requires `x-external-user-id`.

Request body:

```json
{
  "name": "failed logins are risky",
  "enabled": true,
  "priority": 10,
  "conditions": [
    { "field": "type", "operator": "eq", "value": "auth.login" },
    { "field": "data.result", "operator": "eq", "value": "fail" }
  ],
  "labels": { "risk": "high" }
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `name` | string | yes | Human-readable rule name. |
| `enabled` | bool | no | Defaults to `true` when omitted; an explicit `false` is preserved. |
| `priority` | int | no | Higher wins when two rules assign the same label key. Defaults to `0`. |
| `conditions` | array | yes | At least one condition. All must match. |
| `labels` | object | yes | At least one key-value pair. Keys must not be empty; values may be empty. |

Response `201` with the stored rule.

Response `400` with code `1001` when the body cannot be decoded. The message names the offending field and the JSON kind it expects, so a body that is not an object and a body whose field has the wrong type are reported differently. Response `400` with code `1007` when the rule is unusable, including an empty condition list, an empty label set, an empty label key, an unknown operator, an unknown field, a missing value, or a value supplied for `exists`.

The two codes are distinct because they answer different questions: `1001` means the request could not be parsed, `1007` means the request parsed but describes a rule that cannot be evaluated.

### GET /v1/label-rules/{id}

Returns one stored rule. Requires `x-external-user-id`.

Response `200` with the rule object. Response `404` with code `1003` when no rule has that identifier.

### PUT /v1/label-rules/{id}

Replaces the mutable fields of a stored rule. Requires `x-external-user-id`.

The request body has the same shape as `POST /v1/label-rules`. `rule_id` and `create_at_ms` are preserved from the stored rule; `update_at_ms` is refreshed.

Response `200` with the updated rule. Response `404` with code `1003` when no rule has that identifier.

### DELETE /v1/label-rules/{id}

Removes a stored rule. Requires `x-external-user-id`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": { "deleted": true },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `404` with code `1003` when no rule has that identifier.

---

## Channels

A channel is a delivery destination. It is a separate resource from an action rule so that one address change is a single edit rather than an edit to every rule that uses it.

A channel kind names the adaptor that performs the action. `event_hub` ships four: `webhook`, which posts the event to an HTTP endpoint; `local_notify`, which raises a message on the host running the service; `script`, which runs one executable file the deployment placed in its script directory; and `email`, which sends the event as a mail message through the mailbox account the deployment configured. The kind set is not fixed in the service: a deployment can name any kind in its adaptor manifest, and the service will drive whatever binary that manifest points at. What a caller can never do is name a binary. The kind-to-binary mapping is deployment configuration, so the extension point cannot become a remote-code-execution entry point. See `Contract.md` seam S-07.

A channel kind that cannot be verified end to end is a promise the service cannot keep, so chat kinds are deliberately absent. A deployment that wants them can add a script that sends the chat message and name it through the `script` kind, because what a script does is the deployment's business, not the service's. The `email` kind is shipped because its mailbox account is deployment configuration: the SMTP host, the account, and the password come from the adaptor's own environment, never from a channel row, so a caller with channel-create permission can choose who receives a message and what it says but never which account sends it.

### Channel object

| Field | Type | Meaning |
|---|---|---|
| `channel_id` | string | Identifier, prefixed `chan_`. |
| `name` | string | Operator-facing name. Required, non-empty. |
| `kind` | string | Delivery kind. `webhook`, `local_notify`, `script`, and `email` are shipped; a deployment may add more through its adaptor manifest. |
| `config` | object | Kind-specific settings, validated by the adaptor that performs the kind. |
| `enabled` | boolean | Whether the channel may be used. Defaults to `true` when omitted. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |

Each kind defines its own configuration keys, and the adaptor that performs the kind owns their validation:

| Kind | Keys | Meaning |
|---|---|---|
| `webhook` | `url` | Required. An `http` or `https` URL with a non-empty host. |
| `local_notify` | `notifier` | Required. One of `desktop`, `wall`, `log`. |
| `local_notify` | `path` | Optional. The file name the `log` notifier appends to, inside the directory the deployment configures through `EVENT_HUB_LOCAL_NOTIFY_LOG_DIR`. An absolute path, a path containing a separator, a name containing `..`, and a symlink are all rejected, because a channel that could name a path would let any caller with channel-create permission append chosen text to any file the service can write. |
| `local_notify` | `title` | Optional. The message title. Defaults to the event type. |
| `local_notify` | `timeout_seconds` | Optional. Per-channel bound on one attempt, capped by the deployment timeout. |
| `script` | `script` | Required. The bare file name of an executable script inside the directory the deployment configures through `EVENT_HUB_SCRIPT_DIR`. An absolute path, a path containing a separator, a name containing `..`, a symlink, and a file that is not executable are all rejected, because a channel that could name a path would let any caller with channel-create permission run any program the service can run. |
| `script` | `args` | Optional. A JSON array of strings, supplied as a string because every channel `config` value is a string, for example `"args": "[\"--flag\",\"value\"]"`. At most 32 entries, each at most 4096 bytes. The entries become argv verbatim; no shell parses them. |
| `script` | `timeout_seconds` | Optional. Per-channel bound on one attempt, capped by the deployment timeout. Defaults to 10 seconds and may not exceed 5 minutes. |
| `email` | `to` | Required. A comma-separated list of recipient addresses, at most 20 entries, each at most 320 bytes. A value carrying a line break is rejected, because it becomes a header and an SMTP envelope command. |
| `email` | `cc` | Optional. Carbon-copy recipients in the same form and with the same bounds as `to`. |
| `email` | `subject` | Optional. The message subject, at most 512 bytes. Defaults to the event type and the event's own subject. A value carrying a line break is rejected. |
| `email` | `body` | Optional. The message body, at most 64 KiB. Defaults to a readable summary of the delivery: its identifiers, source, type, labels, and payload. |
| `email` | `timeout_seconds` | Optional. Per-channel bound on one attempt, capped by the deployment timeout. Defaults to 10 seconds and may not exceed 5 minutes. |

A `script` delivery runs the named file as a child process in its own process group and writes one JSON object to the script's stdin describing the delivery: `delivery_id`, `event_id`, `action_rule_id`, `channel_id`, `attempt`, `source`, `type`, and the event's `labels` as an array of `{key, value}`. The same identifiers are exported as `EVENT_HUB_DELIVERY_ID`, `EVENT_HUB_EVENT_ID`, `EVENT_HUB_ACTION_RULE_ID`, `EVENT_HUB_CHANNEL_ID`, `EVENT_HUB_ATTEMPT`, `EVENT_HUB_SOURCE`, and `EVENT_HUB_TYPE`, for scripts that read the environment instead of stdin. The script's exit status decides the outcome: exit status 0 means the delivery succeeded, so `result_status` is `success` and the delivery reaches `delivered`; a non-zero exit is permanent, because the script made a decision, so `result_status` is `failure`, `last_error` carries the exit status and the tail of the script's diagnostics, and the delivery reaches `dead`. The script's standard output is kept as `result` in both cases, bounded to 4096 bytes; its standard error is diagnostics and is never parsed as protocol, and its tail is attached to the failure reason only. Exceeding the time budget is retryable, and the whole process group is killed, never just the direct child.

An `email` delivery sends one plain-text message through the mailbox account the deployment configured for the adaptor. The account is deployment configuration, never a channel field: the SMTP host, port, username, password, sender address, and TLS mode are read by the adaptor process from its own environment (`EVENT_HUB_EMAIL_*`, listed in `docs/Environment_Variables.md`), so a channel row never holds a credential and the API never returns one. A channel chooses only who receives the message and what it says. A 5xx reply from the server, a missing STARTTLS offer, and a certificate that does not verify are permanent, so the delivery reaches `dead` and `result_status` is `failure`; a 4xx reply, a timeout, and a transport failure are retryable. The server's final reply, for example `250 2.0.0 message accepted`, is kept as `result` in both outcomes, bounded to 4096 bytes. The adaptor never puts the account password in the reason or the result, and the reason is bounded to 512 bytes.

Configuration is validated when the channel is stored, not when a delivery is attempted: discovering a malformed address during an incident is too late, because the notification that mattered is already lost. The service asks the adaptor to validate, so a kind-specific rule is stated once, in the adaptor that enforces it, rather than duplicated in the service.

A kind whose adaptor binary is not installed is rejected at channel creation with a clear reason, and the service keeps running for the other kinds.

### GET /v1/channels

Returns every stored channel, including disabled ones. Requires `x-external-user-id`.

Disabled channels are returned on purpose: a channel an operator switched off must stay visible, otherwise its existence is forgotten.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b",
        "name": "oncall webhook",
        "kind": "webhook",
        "config": { "url": "https://hooks.example.com/oncall" },
        "enabled": true,
        "create_at_ms": 1796295882262,
        "update_at_ms": 1796295882262
      }
    ],
    "total": 1
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

### POST /v1/channels

Stores a new channel. Requires `x-external-user-id`.

Request body:

```json
{
  "name": "oncall webhook",
  "kind": "webhook",
  "config": { "url": "https://hooks.example.com/oncall" },
  "enabled": true
}
```

Response `201`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b",
    "name": "oncall webhook",
    "kind": "webhook",
    "config": { "url": "https://hooks.example.com/oncall" },
    "enabled": true,
    "create_at_ms": 1796295882262,
    "update_at_ms": 1796295882262
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `400` with code `1001` for a malformed body or a missing `name`. Response `400` with code `1007` when `kind` is empty; a non-empty kind the deployment has no adaptor for is reported through the adaptor reason below rather than rejected here, so the service does not need to know the kind list to store a channel.

Response `400` with code `1007` when the channel configuration is unusable. The message carries the reason the adaptor reported, for example a `webhook` channel whose `config.url` is missing, has a scheme other than `http` or `https`, or has an empty host, a `local_notify` channel whose `config.notifier` is missing or is not one of `desktop`, `wall`, `log`, a `script` channel whose `config.script` is an absolute path, contains a separator or `..`, is a symlink, or names a file that is missing or not executable, or an `email` channel whose `config.to` is missing, holds an address that does not parse, or carries a line break, or whose `config` names a key the email adaptor does not read, such as `smtp_host`, `username`, or `password`, because the mailbox account is deployment configuration and never a channel field.

### GET /v1/channels/{id}

Returns one channel. Requires `x-external-user-id`.

Response `200` with the channel object, or `404` with code `1003`.

### PUT /v1/channels/{id}

Replaces the stored channel. Requires `x-external-user-id`.

The request body has the same shape as `POST /v1/channels`. Response `200` with the updated channel, or `404` with code `1003`.

### DELETE /v1/channels/{id}

Removes a stored channel. Requires `x-external-user-id`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": { "deleted": true },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `404` with code `1003` when no channel has that identifier.

---

## Action Rules

An action rule decides what happens to an event whose attributes match its conditions. An action rule selects a channel and nothing else; the channel's kind decides what the action actually is. It never creates, modifies, or suppresses an event; those questions belong to signal rules and label rules.

The set of kinds is controlled by the deployment, not by the caller. An action rule never runs a caller-supplied script and never calls a caller-supplied arbitrary URL, because either would turn the service into a remote code execution entry point or a general HTTP client. A kind is performed by an adaptor binary the process owner configured, so adding a kind is a deployment change plus a product decision, not something a request can express.

The concept and its stored identifiers share one spelling. The table is `action_rules`, the path is `/v1/action-rules`, and a delivery reports `action_rule_id`. The identifier prefix stays `arule_`, which is opaque to callers and reads as an abbreviation of "action rule".

Conditions use the same operators as a signal rule: `eq`, `ne`, `contains`, `prefix`, and `exists`. Unlike a signal rule or a label rule, an action rule may also match on labels through the `label.<key>` field, because routing by classification is the reason labels exist.

| Rule type | `source` | `type` | `data.<key>` | `label.<key>` |
|---|---|---|---|---|
| Signal rule | allowed | allowed | allowed | rejected |
| Label rule | allowed | allowed | allowed | rejected |
| Action rule | allowed | allowed | allowed | **allowed** |

A signal rule and a label rule reject `label.<key>` rather than storing a condition that can never hold: a signal carries no labels, and a label rule that read labels would depend on the order in which rules ran.

### Action rule object

| Field | Type | Meaning |
|---|---|---|
| `rule_id` | string | Identifier, prefixed `arule_`. |
| `name` | string | Operator-facing name. Required, non-empty. |
| `enabled` | boolean | Whether the rule may fire. Defaults to `true` when omitted. |
| `priority` | int | Evaluation order, higher first. |
| `conditions` | array | At least one condition. All must hold. |
| `channel_id` | string | Target channel. Must reference an existing channel. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |

`channel_id` is validated when the rule is stored. A rule pointing at a channel that does not exist would match an event and then have nowhere to deliver it, which is a silently lost notification.

### GET /v1/action-rules

Returns every stored rule, including disabled ones, in evaluation order. Requires `x-external-user-id`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "rule_id": "arule_3b8e5c1a9d7f2e4b6c8a0d1f",
        "name": "high risk to oncall",
        "enabled": true,
        "priority": 10,
        "conditions": [
          { "field": "label.risk", "operator": "eq", "value": "high" }
        ],
        "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b",
        "create_at_ms": 1796295882262,
        "update_at_ms": 1796295882262
      }
    ],
    "total": 1
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

### POST /v1/action-rules

Stores a new rule. Requires `x-external-user-id`.

Request body:

```json
{
  "name": "high risk to oncall",
  "enabled": true,
  "priority": 10,
  "conditions": [
    { "field": "label.risk", "operator": "eq", "value": "high" }
  ],
  "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b"
}
```

Response `201` with the stored rule.

Response `400` with code `1001` for a malformed body or a missing `name`.

Response `400` with code `1007` for an empty `conditions` array, an unknown operator, a field outside the allowed scope, or a `channel_id` that references no existing channel.

### GET /v1/action-rules/{id}

Returns one rule. Requires `x-external-user-id`.

Response `200` with the rule object, or `404` with code `1003`.

### PUT /v1/action-rules/{id}

Replaces the stored rule. Requires `x-external-user-id`.

The request body has the same shape as `POST /v1/action-rules`. Response `200` with the updated rule, or `404` with code `1003`.

### DELETE /v1/action-rules/{id}

Removes a stored rule. Requires `x-external-user-id`.

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": { "deleted": true },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `404` with code `1003` when no rule has that identifier.

---

## Deliveries

A delivery records one attempt series to notify a channel about an event. It is a separate record from the event because delivery can fail, retry, and eventually give up while the event itself stays intact and queryable.

A delivery row is created only by the intake path, inside the transaction that stores the event. There is no create endpoint on purpose: a delivery with no event behind it would be a notification about nothing.

### Delivery object

| Field | Type | Meaning |
|---|---|---|
| `delivery_id` | string | Identifier, prefixed `dlv_`. |
| `event_id` | string | The event this delivery notifies about. |
| `action_rule_id` | string | The rule that selected this channel. |
| `channel_id` | string | The destination. |
| `status` | string | `pending`, `delivered`, or `dead`. |
| `attempts` | int | Attempts consumed so far. Incremented when a worker claims the row, before the HTTP call. |
| `last_error` | string | Reason of the most recent failure, empty after a success. |
| `result_status` | string | Outcome of the most recent attempt: `success`, `failure`, or empty when no attempt has run yet. |
| `result` | string | What the action produced, for example a script's standard output or a destination's reply. Bounded to 4096 bytes and carries no credential, because the API returns it. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |
| `next_attempt_at_ms` | int64 | Earliest time the next attempt may run. `0` means immediately eligible. |

### Delivery status

| Status | Meaning |
|---|---|
| `pending` | Waiting for an attempt, or waiting for a retry after a retryable failure. |
| `delivered` | An attempt succeeded. |
| `dead` | The attempt budget is exhausted, or the destination rejected the payload permanently. |

There is no `retrying` status. A retryable failure leaves the row `pending` and increments `attempts`, so the count of `pending` rows is exactly the backlog an operator can act on.

A `dead` row is kept rather than deleted: it is the evidence that a notification was never delivered, and deleting it would erase the only trace of the loss.

### Delivery result status

`result_status` answers what the most recent attempt actually did, while `status` answers whether the attempt series is finished. They are separate fields because a retryable failure leaves the row `pending` while the attempt itself already failed.

| Result status | Meaning |
|---|---|
| `success` | The most recent attempt succeeded. |
| `failure` | The most recent attempt failed, whether or not it will be retried. |
| (empty) | No attempt has run yet. This is not a third outcome: a delivery that was never attempted has no result to report. |

The outcome is decided by the adaptor that performed the action, by its own semantics: a `script` delivery is a success when the script exits 0 and a failure otherwise; a `webhook` delivery is a success when the destination accepts the request; a `local_notify` delivery is a success when the notification is emitted; an `email` delivery is a success when the SMTP server accepts the message. The service does not interpret an adaptor's output.

`result` holds what the action produced, for example a script's standard output or a destination's reply. It is written together with `result_status`, because both come from the same attempt; writing them separately would let a row claim success with no result or a failure carrying a success output. The value is bounded to 4096 bytes, truncated rune-safely, and must carry no credential because the API returns it.

### Retry policy

The attempt budget, the backoff base, the per-attempt timeout, and the worker poll interval are configuration, not constants. See `Environment_Variables.md`.

A `4xx` response is treated as a permanent failure and the row becomes `dead` immediately, because a destination that rejected the payload shape will reject it again. Two exceptions stay retryable: `408` and `429`, which are temporary conditions rather than a verdict on the payload.

A `5xx` response, a transport failure, and a timeout are retryable. The row stays `pending` until the budget is exhausted.

A retryable failure does not leave the row immediately claimable. The wait before the next attempt grows with the attempt count, starting at the configured backoff base and doubling up to a 30 second cap, and it is stored in `next_attempt_at_ms`. The claim query skips a row until that moment arrives, so a destination that is down is not hammered on every poll tick. Without that filter the whole attempt budget would burn out within seconds and a brief outage would turn into a permanently lost action.

The wait is persisted rather than slept inside the worker: a sleeping worker would stop claiming every other delivery queued behind the one that is backing off.

### Webhook request body

The worker sends one `POST` per attempt to the channel URL, with `Content-Type: application/json`. The body is the delivery payload, so a receiver can correlate the notification with the stored records without a second query:

```json
{
  "delivery_id": "dlv_7c1d3a5e9b2f4a6c8d0e1f3a",
  "event_id": "evt_2f8a1c4e6b9d0a3f5c7e9b1d",
  "action_rule_id": "arule_3b8e5c1a9d7f2e4b6c8a0d1f",
  "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b",
  "attempt": 1,
  "source": "app-payments",
  "type": "risk.delete",
  "intake_path": "direct",
  "subject": "invoice/8842",
  "data": "{\"actor\":\"svc-billing\",\"amount\":1200}",
  "labels": [{"key": "risk", "value": "high"}],
  "create_at_ms": 1796295882262
}
```

| Field | Type | Meaning |
|---|---|---|
| `delivery_id` | string | The attempt series this request belongs to. Stable across retries. |
| `event_id` | string | The stored event. |
| `action_rule_id` | string | The rule that selected this channel. |
| `channel_id` | string | The destination. |
| `attempt` | int | Which attempt this request is, starting at `1`. A receiver can use it to deduplicate. |
| `source` | string | Producing system, carried from the event. |
| `type` | string | Occurrence type, carried from the event. |
| `intake_path` | string | `direct` or `signal`, carried from the event. |
| `subject` | string | Subject the event refers to, empty when the producer omitted it. |
| `data` | string | The event payload as a JSON string, not a nested object. It is stored as text, and re-encoding it here would let the delivered copy drift from the stored one. |
| `labels` | array | Labels attached to the event, each with `key` and `value`. |
| `create_at_ms` | int64 | Event creation time in milliseconds. |

The payload carries no caller identity, because identity is not stored and has no meaning about the data. A receiver that needs to know which system produced the event reads `source`, `type`, and `intake_path`.

`data` is deliberately a string. A receiver must parse it to read the payload. Sending it as a nested object would make the delivered copy a second representation of the stored record, and the two could disagree after a redaction or schema change.

Redaction does not apply to the delivery payload. The destination is an operator-controlled system that needs the real value to act on it, and the stored record keeps the real value anyway. Masking here would break the notification without protecting anything.

### GET /v1/deliveries

Returns stored deliveries matching the query, newest first. Requires `x-external-user-id`.

| Query parameter | Meaning |
|---|---|
| `event_id` | Only deliveries of this event. |
| `channel_id` | Only deliveries to this channel. |
| `action_rule_id` | Only deliveries selected by this action rule. |
| `status` | Only deliveries in this status. |
| `result_status` | Only deliveries whose most recent attempt has this outcome: `success` or `failure`. Any other value is refused with `400` and code `1001`, because an unknown value would silently match nothing and read as "no failures" to an operator looking for them. |
| `offset` | Page offset, default `0`. |
| `limit` | Page size, default `20`, clamped to `100`. A value above the cap is clamped silently rather than rejected. |

Response `200`:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "list": [
      {
        "delivery_id": "dlv_7c1d3a5e9b2f4a6c8d0e1f3a",
        "event_id": "evt_2f8a1c4e6b9d0a3f5c7e9b1d",
        "action_rule_id": "arule_3b8e5c1a9d7f2e4b6c8a0d1f",
        "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b",
        "status": "pending",
        "attempts": 1,
        "last_error": "connection refused",
        "result_status": "failure",
        "result": "",
        "create_at_ms": 1796295882262,
        "update_at_ms": 1796295883262
      }
    ],
    "total": 1,
    "offset": 0,
    "limit": 20
  },
  "request_id": "req_abc123",
  "timestamp": 1710000000000
}
```

Response `400` with code `1001` when `limit` is not a positive integer, `offset` is negative, or `result_status` is neither `success` nor `failure`.

Response `503` with code `1006` when the delivery store is unreachable.

### GET /v1/deliveries/{id}

Returns one delivery. Requires `x-external-user-id`.

Response `200` with the delivery object, or `404` with code `1003`.

---

## Error Codes

| Code | HTTP status | Meaning |
|---|---|---|
| `0` | `200` | Success. |
| `1001` | `400` | Invalid request: malformed body, missing required field, or a value outside its allowed range. |
| `1002` | `401` | Unauthorized: no caller identity, or an empty or whitespace-only `x-external-user-id`. |
| `1003` | `404` | Not found. |
| `1004` | `409` | Conflict: the resource already exists or violates a uniqueness rule. |
| `1005` | `500` | Internal error. |
| `1006` | `503` | Service unavailable: a required dependency is unreachable. |
| `1007` | `400` | Rule invalid: a rule definition is malformed or references a missing target. |
| `1008` | `500` | Storage failed: a durable write could not be completed. |

---

## Implemented Scope

This section states exactly what exists today, so the document never describes an endpoint that is not implemented.

| Endpoint | Status |
|---|---|
| `GET /ui/` | Implemented. Serves the read-only operator dashboard. |
| `GET /ui/identities.json` | Implemented. Returns the deployment-configured caller identities offered as the dashboard identity dropdown. |
| `GET /healthz` | Implemented. |
| `GET /metrics` | Implemented. Prometheus text exposition, unauthenticated. |
| `POST /v1/events` | Implemented. `201` on a new record, `200` on a duplicate. |
| `POST /v1/events/batch` | Implemented. `200` with a per-item outcome. |
| `GET /v1/events` | Implemented. Filters `type`, `source`, `intake_path`, `label`, `create_at_ms`; paged by `offset` and `limit`. |
| `GET /v1/events/{id}` | Implemented. `200` or `404`. |
| `GET /v1/events/facets` | Implemented. Distinct `sources`, `types`, and `labels` present in stored events, each bounded to 200 entries. |
| `POST /v1/signals` | Implemented. `201` when a rule matched and the event was stored, `200` when no rule matched. |
| `GET /v1/signal-rules` | Implemented. Returns enabled and disabled rules in evaluation order. |
| `POST /v1/signal-rules` | Implemented. `201` with the stored rule. |
| `GET /v1/signal-rules/{id}` | Implemented. `200` or `404`. |
| `PUT /v1/signal-rules/{id}` | Implemented. `200` or `404`. |
| `DELETE /v1/signal-rules/{id}` | Implemented. `200` or `404`. |
| `GET /v1/label-rules` | Implemented. Returns enabled and disabled rules in evaluation order. |
| `POST /v1/label-rules` | Implemented. `201` with the stored rule. |
| `GET /v1/label-rules/{id}` | Implemented. `200` or `404`. |
| `PUT /v1/label-rules/{id}` | Implemented. `200` or `404`. |
| `DELETE /v1/label-rules/{id}` | Implemented. `200` or `404`. |
| `GET /v1/channels` | Implemented. Returns enabled and disabled channels. |
| `POST /v1/channels` | Implemented. `201` with the stored channel. |
| `GET /v1/channels/{id}` | Implemented. `200` or `404`. |
| `PUT /v1/channels/{id}` | Implemented. `200` or `404`. |
| `DELETE /v1/channels/{id}` | Implemented. `200` or `404`. |
| `GET /v1/action-rules` | Implemented. Returns enabled and disabled rules in evaluation order. |
| `POST /v1/action-rules` | Implemented. `201` with the stored rule. |
| `GET /v1/action-rules/{id}` | Implemented. `200` or `404`. |
| `PUT /v1/action-rules/{id}` | Implemented. `200` or `404`. |
| `DELETE /v1/action-rules/{id}` | Implemented. `200` or `404`. |
| `GET /v1/deliveries` | Implemented. Filters `event_id`, `channel_id`, `action_rule_id`, `status`, `result_status`; paged by `offset` and `limit`. |
| `GET /v1/deliveries/{id}` | Implemented. `200` or `404`. |

Every endpoint above requires `x-external-user-id` except `GET /healthz` and `GET /metrics`, and every one returns the unified envelope. None of them accepts a bearer token.
