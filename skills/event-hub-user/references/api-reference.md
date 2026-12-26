# event_hub API reference

This file is a projection of `docs/API.md`, which is the source of truth. When the
two disagree, `docs/API.md` wins and this file is corrected. It exists so an agent
can read the endpoint contract without loading the full service document.

## Base URL and authentication

Default base URL: `http://localhost:8005`. Override with `EVENT_HUB_URL`.

Every endpoint except `GET /healthz` and `GET /metrics` requires:

```text
x-external-user-id: <external_id>
```

The value is trimmed. A present but empty or whitespace-only header is treated as
missing and rejected with `401` and code `1002`.

`event_hub` has no admin role. There is no bearer authentication, no admin API key,
and no `DATA_HUB_ADMIN_API_KEY` support. This is a contract decision, not an
unfinished feature.

Identity gates access only. It is never stored in any table, label, payload field,
or delivery record, and it carries no meaning about the data itself.

## Response envelope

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

`code` is `0` on success. Any other value is a business error and the HTTP status
carries the matching class. `data` is `null` on failure.

A caller may supply `X-Request-Id`; it is echoed unchanged in the response header
and in `request_id`.

## Error codes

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

## Health

### GET /healthz

No authentication. Reports service and database status.

`200` when the database is reachable, `503` when it is not.

```json
{
  "code": 0,
  "message": "ok",
  "data": { "status": "ok", "version": "dev", "database": "ok" }
}
```

`data.database` is one of `ok`, `unreachable`, or `unconfigured`.

## Metrics

### GET /metrics

No authentication. Prometheus text exposition format,
`Content-Type: text/plain; version=0.0.4; charset=utf-8`.

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `event_hub_events_received_total` | counter | `intake_path` | Events stored, split by the path that produced them. |
| `event_hub_deliveries_total` | counter | `status` | Deliveries that reached a terminal status. |
| `event_hub_delivery_attempts_total` | counter | none | Webhook attempts, successful or not. |
| `event_hub_deliveries_pending` | gauge | none | Deliveries still waiting for a successful attempt. |

Counters are incremented when a write commits, not when a request arrives. The
gauge is computed from the delivery table on every scrape.

The endpoint exposes counts only. It never renders event content, payload fields,
channel URLs, or caller identities.

## Events

An event is one CloudEvents-shaped record. Required attributes: `id`, `source`,
`specversion`, `type`.

### Origin fields

Every stored event carries four origin fields. They answer where the record came
from, never who submitted it.

| Field | Meaning |
|---|---|
| `source` | The producing system, copied from the CloudEvents `source` attribute. |
| `type` | The kind of occurrence, copied from the CloudEvents `type` attribute. |
| `intake_path` | `direct` for a submitted event, `signal` for a signal that matched a rule. |
| `signal_rule_id` | The signal rule that produced the event. Empty for a direct submission. |

### Payload redaction

Sensitive payload fields are masked in every response that returns event data. The
stored record keeps the original value.

| Rule | Behaviour |
|---|---|
| Name matching | Case-insensitive. |
| Depth | Any depth inside `data`, including nested objects and objects held in arrays. |
| Replacement | The value becomes `***` regardless of its original type. |
| Configuration | `EVENT_HUB_REDACT_FIELDS` adds names to the built-in list; it never removes one. |
| Numeric fidelity | A number the caller never asked to hide keeps its exact digits. |

Built-in names: `password`, `passwd`, `secret`, `client_secret`, `token`,
`access_token`, `refresh_token`, `api_key`, `apikey`, `authorization`, `cookie`,
`set-cookie`, `private_key`, `credential`, `credentials`, `session_key`.

Endpoints that redact: `GET /v1/events/{id}` and `GET /v1/events`. The create
endpoints return identifiers and counts only, so they carry no payload to mask.

### Event identifier

`event_id` is derived deterministically from `(source, id)` as `evt_` followed by
the first 24 hexadecimal characters of their SHA-256 digest. `cloud_event_id`
preserves the producer's original `id`.

### Labels

A label is a key-value pair attached to a stored event. Labels are produced by
label rules and appear in the `labels` array of every response that returns an
event object, ordered by key. An event with no labels returns an empty array.

### POST /v1/events

Stores one directly submitted event.

```json
{
  "id": "evt-100",
  "source": "app-payments",
  "specversion": "1.0",
  "type": "risk.delete",
  "subject": "invoice/8842",
  "data": { "actor": "svc-billing", "amount": 1200 }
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

Body capped at 1 MiB.

`201` when the record is new:

```json
{ "code": 0, "message": "success", "data": { "event_id": "evt_be87af053abe52055c6e796f", "created": true } }
```

`200` when the same `(source, id)` was already stored, with `created: false`.

A missing required attribute is rejected with `1001`, and the message names the
rejected field, for example `invalid event: specversion is required`.

### POST /v1/events/batch

Stores several events in one request. The body is a JSON array of the same objects
accepted by `POST /v1/events`, capped at 1 MiB.

A batch is not a transaction. One invalid item does not discard the valid items.

`200` with a per-item outcome:

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "results": [
      { "index": 0, "event_id": "evt_8c69c9b7378e86be769cd40d", "created": true },
      { "index": 1, "created": false, "error": "invalid event: specversion is required" },
      { "index": 2, "event_id": "evt_f6ae76be86e7a44fbdb731a5", "created": true }
    ],
    "success": 2,
    "failed": 1
  }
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

Lists stored events.

| Parameter | Type | Default | Description |
|---|---|---|---|
| `type` | string | none | Exact match on `type`. |
| `source` | string | none | Exact match on `source`. |
| `intake_path` | string | none | `direct` or `signal`. Any other value is rejected with `1001`. |
| `label` | string | none | Repeatable `<key>=<value>`. Several occurrences are combined with AND. |
| `create_at_ms` | string | none | Millisecond range `{start}-{end}`. Either bound may be omitted. |
| `offset` | int | `0` | Number of matching records to skip. |
| `limit` | int | `20` | Page size. Must not exceed `100`. |

A `label` value is split on the first `=` only, so a value may contain `=`, a
colon, a space, or non-ASCII text. An empty value is valid.

`200`:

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
  }
}
```

`total` counts every matching record, not just the returned page. Results are
ordered by `create_at_ms` descending, then by `id` ascending.

`data` is returned as a JSON string because it is stored as text. A caller that
needs the object parses it.

### GET /v1/events/{id}

Returns one stored event. `{id}` is the `event_id` value.

`200` with the same event object shown in `GET /v1/events`, or `404` with `1003`.

### GET /v1/events/facets

Returns the distinct filter values present in stored events, so a client can offer
dropdowns instead of free-text filters.

Each list is read with `GROUP BY` plus `ORDER BY` and bounded to 200 entries. An
empty store returns empty arrays rather than `null`.

`200`:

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
  }
}
```

The route is registered before `GET /v1/events/{id}`, so the static path is
matched first and `facets` is never read as an event identifier.

## Signals

A signal is a raw observation from a log pipeline. It is not an event. It becomes
an event only when an enabled signal rule matches it, so `POST /v1/signals` is not
an alias for `POST /v1/events`.

A signal that matches no enabled rule is accepted and produces nothing. That is a
normal outcome, not an error.

### Signal rule object

| Field | Type | Meaning |
|---|---|---|
| `rule_id` | string | Server-generated, `rule_` plus 24 hexadecimal characters. |
| `name` | string | Operator-facing name. Required. |
| `enabled` | boolean | Whether the rule participates in evaluation. Defaults to `true`. |
| `priority` | integer | Evaluation order. Higher priority is evaluated first. |
| `conditions` | array | One or more conditions, combined with AND. At least one is required. |
| `create_at_ms` | integer | Creation time in milliseconds. Preserved across updates. |
| `update_at_ms` | integer | Last modification time in milliseconds. |

A rule with no conditions is rejected, because it would promote every signal.

### Condition

| Field | Type | Meaning |
|---|---|---|
| `field` | string | `source`, `type`, or `data.<key>`. |
| `operator` | string | One of `eq`, `ne`, `contains`, `prefix`, `exists`. |
| `value` | string | Comparison value. Must be empty for `exists`. |

| Operator | Matches when |
|---|---|
| `eq` | The field value equals `value`. |
| `ne` | The field value differs from `value`. A missing field never matches. |
| `contains` | The field value contains `value` as a substring. |
| `prefix` | The field value starts with `value`. |
| `exists` | The field is present. |

Conditions are combined with AND, so adding a condition can only narrow a rule.

### Evaluation order

Enabled rules are evaluated by `priority` descending, then `rule_id` ascending. The
first match wins and produces exactly one event.

### POST /v1/signals

Evaluates one raw signal against the enabled rules.

```json
{
  "id": "sig-1",
  "source": "app-logs",
  "type": "log.error",
  "data": { "level": "error", "message": "connection refused" }
}
```

`id`, `source`, and `type` are required. `data` is optional.

`201` when a rule matched and the event was stored:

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
  }
}
```

`200` when no rule matched:

```json
{
  "code": 0,
  "message": "success",
  "data": { "signal_id": "sig_4f1c0a9b7d2e5a83c6b1f0d4", "matched": false, "created": false }
}
```

`signal_id` is derived deterministically from `(source, id)`.

`400` with `1001` when the body is malformed or a required attribute is missing.
`503` with `1006` when the promoted event cannot be stored and
`EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED` is `true`.

### GET /v1/signal-rules

Returns every stored rule, including disabled ones, in evaluation order.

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
  }
}
```

### POST /v1/signal-rules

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

`name` and `conditions` are required. `enabled` defaults to `true`; an explicit
`false` is preserved. `priority` defaults to `0`.

`201` with the stored rule. `400` with `1007` when the rule is unusable.

### GET /v1/signal-rules/{id}

`200` with the rule object, or `404` with `1003`.

### PUT /v1/signal-rules/{id}

Replaces the mutable fields. Same body shape as `POST /v1/signal-rules`. `rule_id`
and `create_at_ms` are preserved; `update_at_ms` is refreshed.

`200` with the updated rule, `400` with `1007`, or `404` with `1003`.

### DELETE /v1/signal-rules/{id}

`200` with `{ "deleted": true }`, or `404` with `1003`.

## Label rules

A label rule attaches labels to an event whose attributes match its conditions. It
never decides whether an event exists and never suppresses one.

Conditions use the same fields and operators as a signal rule: `source`, `type`,
and `data.<key>`, with `eq`, `ne`, `contains`, `prefix`, and `exists`.

### GET /v1/label-rules

Returns every stored rule, including disabled ones, in evaluation order.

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
  }
}
```

### POST /v1/label-rules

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
| `enabled` | bool | no | Defaults to `true`; an explicit `false` is preserved. |
| `priority` | int | no | Higher wins when two rules assign the same label key. Defaults to `0`. |
| `conditions` | array | yes | At least one condition. All must match. |
| `labels` | object | yes | At least one key-value pair. Keys must not be empty; values may be empty. |

`201` with the stored rule.

`400` with `1001` when the body cannot be decoded. The message names the offending
field and the JSON kind it expects, so a body that is not an object and a body whose
field has the wrong type are reported differently. `400` with `1007` when the
rule is unusable, including an empty condition list, an empty label set, an empty
label key, an unknown operator, an unknown field, a missing value, or a value
supplied for `exists`.

The two codes are distinct: `1001` means the request could not be parsed, `1007`
means the request parsed but describes a rule that cannot be evaluated.

### GET /v1/label-rules/{id}

`200` with the rule object, or `404` with `1003`.

### PUT /v1/label-rules/{id}

Replaces the mutable fields. Same body shape as `POST /v1/label-rules`. `rule_id`
and `create_at_ms` are preserved; `update_at_ms` is refreshed.

`200` with the updated rule, or `404` with `1003`.

### DELETE /v1/label-rules/{id}

`200` with `{ "deleted": true }`, or `404` with `1003`.

## Channels

A channel is a delivery destination. It is a separate resource from an action rule
so that one address change is a single edit rather than an edit to every rule that
uses it.

`event_hub` supports four channel kinds today: `webhook`, `local_notify`,
`script`, and `email`. The kind set is not fixed in the service. A deployment may name any kind in its
adaptor manifest, but a caller can never name a program: a channel carries a kind
and configuration, and the deployment decides which adaptor performs it.

### Channel object

| Field | Type | Meaning |
|---|---|---|
| `channel_id` | string | Identifier, prefixed `chan_`. |
| `name` | string | Operator-facing name. Required, non-empty. |
| `kind` | string | Delivery kind. `webhook`, `local_notify`, `script`, and `email` are shipped; a deployment may add more through its adaptor manifest. |
| `config` | object | Kind-specific settings, validated by the adaptor that performs the kind. |
| `enabled` | boolean | Whether the channel may be used. Defaults to `true`. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |

Configuration keys by kind:

| Kind | Key | Required | Meaning |
|---|---|---|---|
| `webhook` | `url` | yes | `http` or `https` URL with a non-empty host. |
| `local_notify` | `notifier` | yes | One of `desktop`, `wall`, `log`. |
| `local_notify` | `path` | no | File name the `log` notifier appends to, inside the directory the deployment configures. A path is rejected. |
| `local_notify` | `title` | no | Notification title. Defaults to the event type. |
| `local_notify` | `timeout_seconds` | no | Per-attempt budget, capped by the deployment timeout. |
| `script` | `script` | yes | Bare file name of an executable inside the directory the deployment configures through `EVENT_HUB_SCRIPT_DIR`. An absolute path, a separator, `..`, a symlink, and a non-executable file are rejected. |
| `script` | `args` | no | JSON array of strings given as a string, for example `"[\"--flag\",\"value\"]"`. Verbatim argv; no shell. At most 32 entries. |
| `script` | `timeout_seconds` | no | Per-channel budget, capped by the deployment timeout. Defaults to 10 seconds, at most 5 minutes. |
| `email` | `to` | yes | Comma-separated recipient addresses. At most 20 entries, each at most 320 bytes. A value carrying a line break is rejected. |
| `email` | `cc` | no | Carbon-copy recipients in the same form and with the same bounds as `to`. |
| `email` | `subject` | no | Message subject, at most 512 bytes. Defaults to the event type and the event's own subject. A value carrying a line break is rejected. |
| `email` | `body` | no | Message body, at most 64 KiB. Defaults to a readable summary of the delivery. |
| `email` | `timeout_seconds` | no | Per-channel budget, capped by the deployment timeout. Defaults to 10 seconds, at most 5 minutes. |

An `email` delivery sends one plain-text message through the mailbox account the
deployment configured. The account is deployment configuration read by the adaptor
from its own environment (`EVENT_HUB_EMAIL_SMTP_HOST`, `EVENT_HUB_EMAIL_SMTP_PORT`,
`EVENT_HUB_EMAIL_USERNAME`, `EVENT_HUB_EMAIL_PASSWORD`, `EVENT_HUB_EMAIL_FROM`,
`EVENT_HUB_EMAIL_TLS`), so a channel can never name an SMTP host, a username, or a
password. A server that accepts the message reaches `delivered` with
`result_status` `success`; a 5xx reply reaches `dead` with the reply in `last_error`
and `result_status` `failure`; a 4xx reply, a timeout, or a transport failure stays
`pending` and is retried. The server's final reply, for example
`250 2.0.0 message accepted`, is kept as `result` in both outcomes, bounded to 4096
bytes. The account password never appears in `last_error` or `result`.

A `script` delivery writes one JSON object to the script's stdin (`delivery_id`,
`event_id`, `action_rule_id`, `channel_id`, `attempt`, `source`, `type`, `labels`)
and exports the same identifiers as `EVENT_HUB_*` variables. Exit status 0
reaches `delivered` with `result_status=success` and the script's stdout in
`result`; a non-zero exit reaches `dead` with `result_status=failure`, the stdout
in `result`, and the exit status plus the tail of the script's stderr in
`last_error`; exceeding the budget is retryable.

Configuration is validated when the channel is stored, not when a delivery is
attempted. Validation is delegated to the adaptor that performs the kind, so a
kind-specific rule is stated once, in the place that enforces it.

The URL is masked in every response, because it may embed a token in its userinfo
or query string. The scheme, host, and path are kept because they identify the
destination; the userinfo, query, and fragment become `***`:

```text
stored:  https://user:supersecret@hooks.example.com/path?token=abc123
returned: https://***@hooks.example.com/path?***
```

The mask is not an error and the stored value is unchanged, so delivery still
reaches the real address. A caller that needs the real URL reads it from the
deployment configuration, never from this API.

### GET /v1/channels

Returns every stored channel, including disabled ones.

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
  }
}
```

### POST /v1/channels

```json
{
  "name": "oncall webhook",
  "kind": "webhook",
  "config": { "url": "https://hooks.example.com/oncall" },
  "enabled": true
}
```

`201` with the stored channel.

`400` with `1001` for a malformed body or a missing `name`.

`400` with `1007` when the `kind` is empty, or when the channel's configuration is
rejected by the adaptor that performs the kind. The message carries the reason the
adaptor reported, for example `config.url must use http or https` for a `webhook`
channel, or `config.notifier must be one of desktop, wall, log` for a
`local_notify` channel, `config.script must be a file name, not a path` for a
`script` channel, or `config.to is required` for an `email` channel. An `email`
channel that names a key the adaptor does not read, such as `smtp_host`,
`username`, or `password`, is rejected the same way, because the mailbox account
is deployment configuration and never a channel field.

### GET /v1/channels/{id}

`200` with the channel object, or `404` with `1003`.

### PUT /v1/channels/{id}

Replaces the stored channel. Same body shape as `POST /v1/channels`.

`200` with the updated channel, or `404` with `1003`.

### DELETE /v1/channels/{id}

`200` with `{ "deleted": true }`, or `404` with `1003`.

## Action rules

An action rule decides what happens to an event whose attributes match its
conditions. An action rule selects a channel, and the channel's kind decides the
behaviour. It never creates, modifies, or suppresses an event.

Conditions use the same operators as a signal rule. Unlike a signal rule or a label
rule, an action rule may also match on labels through the `label.<key>` field.

The concept and its stored identifiers share one spelling. The path is
`/v1/action-rules`, the table is `action_rules`, and a delivery reports
`action_rule_id`. The identifier prefix stays `arule_`, which is opaque to callers
and reads as an abbreviation of "action rule".

| Rule type | `source` | `type` | `data.<key>` | `label.<key>` |
|---|---|---|---|---|
| Signal rule | allowed | allowed | allowed | rejected |
| Label rule | allowed | allowed | allowed | rejected |
| Action rule | allowed | allowed | allowed | **allowed** |

### Action rule object

| Field | Type | Meaning |
|---|---|---|
| `rule_id` | string | Identifier, prefixed `arule_`. |
| `name` | string | Operator-facing name. Required, non-empty. |
| `enabled` | boolean | Whether the rule may fire. Defaults to `true`. |
| `priority` | int | Evaluation order, higher first. |
| `conditions` | array | At least one condition. All must hold. |
| `channel_id` | string | Target channel. Must reference an existing channel. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |

`channel_id` is validated when the rule is stored. A rule pointing at a channel
that does not exist would match an event and then have nowhere to deliver it.

### GET /v1/action-rules

Returns every stored rule, including disabled ones, in evaluation order.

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
  }
}
```

### POST /v1/action-rules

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

`201` with the stored rule.

`400` with `1001` for a malformed body or a missing `name`.

`400` with `1007` for an empty `conditions` array, an unknown operator, a field
outside the allowed scope, or a `channel_id` that references no existing channel.

### GET /v1/action-rules/{id}

`200` with the rule object, or `404` with `1003`.

### PUT /v1/action-rules/{id}

Replaces the stored rule. Same body shape as `POST /v1/action-rules`.

`200` with the updated rule, or `404` with `1003`.

### DELETE /v1/action-rules/{id}

`200` with `{ "deleted": true }`, or `404` with `1003`.

## Deliveries

A delivery records one attempt series to notify a channel about an event. It is a
separate record from the event because delivery can fail, retry, and eventually
give up while the event itself stays intact and queryable.

A delivery row is created only by the intake path, inside the transaction that
stores the event. There is no create endpoint on purpose: a delivery with no event
behind it would be a notification about nothing.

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
| `result` | string | Content the adaptor produced for the most recent attempt, bounded to 4096 bytes. Empty when the adaptor produced nothing. |
| `create_at_ms` | int64 | Creation time in milliseconds. |
| `update_at_ms` | int64 | Last update time in milliseconds. |
| `next_attempt_at_ms` | int64 | Earliest time the next attempt may run. `0` means immediately eligible. |

### Delivery status

| Status | Meaning |
|---|---|
| `pending` | Waiting for an attempt, or waiting for a retry after a retryable failure. |
| `delivered` | An attempt succeeded. |
| `dead` | The attempt budget is exhausted, or the destination rejected the payload permanently. |

There is no `retrying` status. A retryable failure leaves the row `pending` and
increments `attempts`, so the count of `pending` rows is exactly the backlog an
operator can act on.

A `dead` row is kept rather than deleted: it is the evidence that a notification was
never delivered.

### Delivery result status

`result_status` records the outcome of the most recent attempt, separately from
`status`, which records where the row stands in the retry lifecycle.

| Value | Meaning |
|---|---|
| `success` | The most recent attempt succeeded. |
| `failure` | The most recent attempt failed, whether or not a retry remains. |
| empty | No attempt has run yet. |

A retryable failure leaves `status` at `pending` while `result_status` is already
`failure`, so the two fields answer different questions. The adaptor decides the
outcome: a script delivery succeeds when the script exits `0` and fails on any
other exit status; a webhook delivery succeeds on a `2xx` response; an email
delivery succeeds when the SMTP server accepts the message.

`result` holds what the adaptor produced for that attempt, bounded to 4096 bytes
and truncated on a character boundary. For a script delivery it is the script's
stdout; for a webhook delivery it is the destination's reply body; for an email
delivery it is the SMTP server's final reply. It is empty
when the adaptor produced nothing.

### Retry policy

A `4xx` response is a permanent failure and the row becomes `dead` immediately.
Two exceptions stay retryable: `408` and `429`.

A `5xx` response, a transport failure, and a timeout are retryable. The row stays
`pending` until the budget is exhausted.

A retryable failure does not leave the row immediately claimable. The wait grows
with the attempt count, starting at the configured backoff base and doubling up to
a 30 second cap, and it is stored in `next_attempt_at_ms`.

### Webhook request body

The worker sends one `POST` per attempt to the channel URL, with
`Content-Type: application/json`:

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
  "labels": [{ "key": "risk", "value": "high" }],
  "create_at_ms": 1796295882262
}
```

`data` is deliberately a string, not a nested object, so the delivered copy cannot
drift from the stored one.

The payload carries no caller identity, because identity is not stored and has no
meaning about the data.

Redaction does not apply to the delivery payload. The destination is an
operator-controlled system that needs the real value to act on it.

### GET /v1/deliveries

Returns stored deliveries matching the query, newest first.

| Query parameter | Meaning |
|---|---|
| `event_id` | Only deliveries of this event. |
| `channel_id` | Only deliveries to this channel. |
| `action_rule_id` | Only deliveries selected by this action rule. |
| `status` | Only deliveries in this status. |
| `result_status` | Only deliveries whose most recent attempt has this outcome: `success` or `failure`. Any other value is refused with `400` and `1001`. |
| `offset` | Page offset, default `0`. |
| `limit` | Page size, default `20`, clamped to `100`. A value above the cap is clamped silently rather than rejected. |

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
        "result_status": "failure",
        "result": "",
        "attempts": 1,
        "last_error": "connection refused",
        "create_at_ms": 1796295882262,
        "update_at_ms": 1796295883262
      }
    ],
    "total": 1,
    "offset": 0,
    "limit": 20
  }
}
```

`400` with `1001` when `limit` is not a positive integer, `offset` is negative, or
`result_status` is neither `success` nor `failure`.

`503` with `1006` when the delivery store is unreachable.

### GET /v1/deliveries/{id}

`200` with the delivery object, or `404` with `1003`.

## Endpoint inventory

Twenty-nine business endpoints. `GET /metrics` is excluded because it is an
operator scrape target rather than a business API, and the skill does not wrap it.

| Group | Count | Endpoints |
|---|---|---|
| Health | 1 | `GET /healthz` |
| Events | 5 | `POST /v1/events`, `POST /v1/events/batch`, `GET /v1/events`, `GET /v1/events/facets`, `GET /v1/events/{id}` |
| Signals | 1 | `POST /v1/signals` |
| Signal rules | 5 | `GET`, `POST`, `GET /{id}`, `PUT /{id}`, `DELETE /{id}` on `/v1/signal-rules` |
| Label rules | 5 | `GET`, `POST`, `GET /{id}`, `PUT /{id}`, `DELETE /{id}` on `/v1/label-rules` |
| Channels | 5 | `GET`, `POST`, `GET /{id}`, `PUT /{id}`, `DELETE /{id}` on `/v1/channels` |
| Action rules | 5 | `GET`, `POST`, `GET /{id}`, `PUT /{id}`, `DELETE /{id}` on `/v1/action-rules` |
| Deliveries | 2 | `GET /v1/deliveries`, `GET /v1/deliveries/{id}` |
