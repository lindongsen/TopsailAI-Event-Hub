---
name: event-hub-user
description: |
  Operate the event_hub event management service for a single caller identity.
  Stores CloudEvents-shaped audit records, promotes raw log signals into events
  through signal rules, classifies events with label rules, and triggers a
  configured action on matching events through action rules. Four action kinds
  ship today, a webhook notification, a local message notification, running a
  deployment-owned script, and sending an email through a mailbox account the
  deployment configures, and the delivery outcome of every attempt is recorded.

  Use this skill whenever a task involves recording an audit event, ingesting a
  log signal, defining or editing a rule, wiring an action destination, or checking
  whether a notification was actually delivered.

  Common user intents:

  Recording audit events:
  - "Record that user 8842 deleted invoice 1200"
  - "Submit an audit event for the payment service"
  - "Store these fifty audit records in one request"
  - "Log a risk operation from the billing service"

  Ingesting log signals:
  - "Send this error log line as a signal"
  - "Promote error logs from app-logs into audit events"
  - "Why did my signal not become an event"

  Querying stored events:
  - "Show me the audit events from the payment service"
  - "List every risk.delete event from today"
  - "Find events labelled risk=high"
  - "Get the details of event evt_be87af053abe52055c6e796f"
  - "Which events came in through the signal path"

  Classifying events:
  - "Tag failed logins as high risk"
  - "Attach biz_domain=settlement to settlement events"
  - "List the label rules I have"
  - "Change the priority of the failed-login rule"
  - "Delete the obsolete label rule"

  Routing actions:
  - "Create a webhook channel for the oncall team"
  - "Send high risk events to the oncall webhook"
  - "Point the action rule at a different channel"
  - "Disable the action rule for the settlement channel"
  - "List all my channels and action rules"

  Checking delivery:
  - "Was the notification for event X delivered"
  - "Show me the failed deliveries"
  - "Which deliveries are still pending"
  - "Why did this delivery die"
  - "How many attempts did the webhook take"

  Health and readiness:
  - "Is event_hub up"
  - "Check whether event_hub can reach its database"

  This skill is user-scoped only. event_hub has no admin role, no bearer
  authentication, and no admin API key, so there is no administrative skill.
references:
  - references/api-reference.md
scripts:
  - scripts/_client.py
  - scripts/health.py
  - scripts/events-create.py
  - scripts/events-create-batch.py
  - scripts/events-list.py
  - scripts/events-get.py
  - scripts/signals-submit.py
  - scripts/signal-rules-list.py
  - scripts/signal-rules-create.py
  - scripts/signal-rules-get.py
  - scripts/signal-rules-update.py
  - scripts/signal-rules-delete.py
  - scripts/label-rules-list.py
  - scripts/label-rules-create.py
  - scripts/label-rules-get.py
  - scripts/label-rules-update.py
  - scripts/label-rules-delete.py
  - scripts/channels-list.py
  - scripts/channels-create.py
  - scripts/channels-get.py
  - scripts/channels-update.py
  - scripts/channels-delete.py
  - scripts/action-rules-list.py
  - scripts/action-rules-create.py
  - scripts/action-rules-get.py
  - scripts/action-rules-update.py
  - scripts/action-rules-delete.py
  - scripts/deliveries-list.py
  - scripts/deliveries-get.py
config:
  - config/skill-config.yaml
---

# event-hub-user

## Overview

This skill gives an AI agent user-scoped access to the `event_hub` REST API. It
covers the whole business surface: audit event intake, signal promotion, label
rules, action rules, notification channels, and delivery inspection.

`event_hub` is an event management service. It stores what happened, decides
which occurrences deserve an action, and records whether that action reached its
destination. Four action kinds ship today, a webhook notification, a local
message notification, running a deployment-owned script, and sending an email
through a mailbox account the deployment configures. It is not a log
store and not a metrics system: it keeps
structured records that an operator can query later and prove.

## API Base URL

The default base URL is:

```text
http://localhost:8005
```

Override it with the `EVENT_HUB_URL` environment variable, the `--api-url` option,
or `api_base_url` in `config/skill-config.yaml`.

## Authentication

Every endpoint except `GET /healthz` requires the header:

```text
x-external-user-id: <external_id>
```

The scripts read the value from `EXTERNAL_USER_ID`, then from
`/run/event_hub/event_hub.env`, then from `--external-id`.

There is no admin role. `event_hub` permanently exposes no bearer authentication,
no admin API key, and no `DATA_HUB_ADMIN_API_KEY` support. This is a contract
decision, not an unfinished feature, so do not look for an admin skill or an admin
credential.

Identity gates access only. It is never stored in any table, label, payload field,
or delivery record. Two callers submitting the same event produce identical stored
records, so never expect identity to appear in a response.

A missing identity produces a clear error from the script before any request is
sent, rather than an unexplained `401`.

## Capabilities

### Audit events

- Submit one event, or many in one request.
- Query stored events by `type`, `source`, `intake_path`, label pairs, and a
  millisecond creation range.
- Read one event by identifier.

### Signals

- Submit a raw log signal for evaluation against the enabled signal rules.
- A signal that matches no rule is accepted and produces nothing. That is a normal
  outcome, not a failure, and the response reports `matched: false`.
- Manage the signal rules that decide whether a signal becomes an event.

### Label rules

- Attach labels to events whose attributes match a rule.
- Manage the label rules, including priority, which decides the winner when two
  rules assign the same label key.

### Channels and action rules

- Manage notification channels. A channel names a kind, one of `webhook`,
  `local_notify`, `script`, or `email`, plus the configuration that kind requires.
  A `script` channel names a bare executable file name inside the script
  directory the deployment configures through `EVENT_HUB_SCRIPT_DIR`; an
  absolute path, a separator, and `..` are rejected at channel creation.
  An `email` channel names only recipients, a subject, and a body: the mailbox
  account is deployment configuration read by the adaptor from its own
  environment, so a channel can never name an SMTP host or carry a password.
- Manage action rules that trigger a behaviour on a matching event. An action rule
  selects a channel, and the channel's kind decides the behaviour.
- An action rule may match on labels through `label.<key>`; a signal rule and a
  label rule may not.

### Deliveries

- List deliveries by event, channel, action rule, status, or result status.
- Read one delivery to see its attempt count, the outcome of its most recent
  attempt (`result_status`), the content that attempt produced (`result`), and
  the reason of its last failure.

Deliveries are read-only. There is no create endpoint by design: a delivery row is
created only by the intake path, inside the transaction that stores the event, so a
delivery can never exist without an event behind it.

## Three rule types, three questions

The service keeps three rule types separate, and confusing them is the most common
mistake:

| Rule type | Answers | May match `label.<key>` |
|---|---|---|
| Signal rule | Should this raw signal become an event? | no |
| Label rule | Which labels does this event carry? | no |
| Action rule | What should happen to this event? | yes |

A signal rule never attaches labels and never selects a channel. A label rule never
decides whether an event exists. An action rule never creates, modifies, or
suppresses an event.

## Reading a response

Every response uses the same envelope. `code: 0` means success; any other value is
a business error whose HTTP status carries the matching class.

The scripts print the raw response body unchanged, so a field the API returns is
never hidden by a reformatting layer. The exit code is `0` when `code` is `0` and
non-zero otherwise, so a caller can branch without parsing the body.

Two response shapes need care:

- `data` inside an event is a JSON string, because it is stored as text. Parse it
  to read the payload.
- A channel `config.url` is masked in every response, because it may embed a token
  in its userinfo or query string. The mask is not an error and the stored value is
  unchanged.

## Payload redaction

Sensitive payload fields are masked in `GET /v1/events` and `GET /v1/events/{id}`.
The stored record keeps the original value, because an audit trail that has been
rewritten is not an audit trail.

Built-in names: `password`, `passwd`, `secret`, `client_secret`, `token`,
`access_token`, `refresh_token`, `api_key`, `apikey`, `authorization`, `cookie`,
`set-cookie`, `private_key`, `credential`, `credentials`, `session_key`.

`EVENT_HUB_REDACT_FIELDS` adds names to that list; it never removes one.

Redaction does not apply to the delivery payload. The destination needs the real
value to act on it.

## API Reference

See `references/api-reference.md` for the endpoint contract. It is a projection of
`docs/API.md`, which is the source of truth; when the two disagree, `docs/API.md`
wins.

## Scripts

There is one script per endpoint, named after the operation, so the set of scripts
is the set of endpoints and a missing endpoint is visible rather than hidden behind
a subcommand switch.

`scripts/_client.py` holds the shared HTTP, configuration, and error handling. It is
a library, not a command; run the endpoint scripts.

Every script accepts `--api-url`, `--external-id`, and `--timeout`, and prints the
response body.

```text
EXTERNAL_USER_ID="ext-001" ./scripts/health.py
EXTERNAL_USER_ID="ext-001" ./scripts/events-create.py --body '{"id":"evt-1","source":"app-payments","specversion":"1.0","type":"risk.delete","data":{"amount":1200}}'
EXTERNAL_USER_ID="ext-001" ./scripts/events-list.py --type risk.delete --limit 10
EXTERNAL_USER_ID="ext-001" ./scripts/events-get.py evt_be87af053abe52055c6e796f
EXTERNAL_USER_ID="ext-001" ./scripts/deliveries-list.py --status dead
./scripts/events-create.py --help
```

## Configuration

Scripts resolve configuration in this order, highest priority first:

1. Command-line option, for example `--api-url`.
2. Environment variable, for example `EVENT_HUB_URL` or `EXTERNAL_USER_ID`.
3. `/run/event_hub/event_hub.env`.
4. `config/skill-config.yaml`.

The caller identity is never stored in `config/skill-config.yaml`, because a
committed file must not carry an identity that belongs to one deployment.

## Error handling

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

`1001` and `1007` are distinct on purpose: `1001` means the request could not be
parsed, `1007` means the request parsed but describes a rule that cannot be
evaluated. A `1007` names the offending condition or target, so read the message
rather than retrying the same body.

A `503` with `1006` means a dependency is unreachable. Retrying is reasonable; a
`1008` means a durable write failed, which is a storage problem rather than a
request problem.
