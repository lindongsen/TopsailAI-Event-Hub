---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: ..
ProjectCode: EVENT_HUB
programming_language: go
---

# event_hub

`event_hub` is a stateless REST microservice, written in Go, that turns risk operations and error logs into stored, queryable events, labels them, and triggers a configured action on the ones that matter. In the MVP the only action kind is a webhook notification.

The authoritative acceptance criteria live in `docs/Acceptance_Criteria.md`. This overview is orientation only and must not be treated as a second specification.

## What problem it solves

Two independent event sources feed one event service:

| Source | Entry point | Semantics |
|---|---|---|
| Risk operation | `POST /v1/events` | Submitted by application instrumentation; already an event, so it skips signal rules |
| Error log | `POST /v1/signals` | Raw signal; becomes an event only when a configured signal rule matches |

The two paths are deliberately separate. A risk operation carries business meaning that would be lost if it were parsed as a log line; an error log is raw data that needs rule evaluation. Merging them serves neither. They converge at label evaluation, so both entry points classify events the same way.

After storage the two paths stay distinguishable, because every record carries origin fields: `source` and `type` from the CloudEvents envelope, `intake_path` recording which entry point accepted it, and `signal_rule_id` recording which rule promoted a signal. Data has no identity, only origin: a stored record says where it came from, never who submitted it.

## Three kinds of rule

The service keeps three rule types separate, because they answer different questions:

| Rule type | Question | Effect |
|---|---|---|
| Signal rule | Should this raw signal become an event? | Creates an event, or nothing |
| Label rule | What labels does this event carry? | Attaches labels; never suppresses |
| Action rule | What should happen to this event? | In the MVP, produces a delivery attempt; never mutates the event |

All three are stored in the database and managed through the API, so classification and routing change without a redeploy.

## Labels and label query

A label is an arbitrary key-value pair such as `risk: high` or `level: critical`. The service hardcodes no label key or value; the vocabulary belongs to the operator and is defined by label rules.

Labels are a query dimension, not decoration. `GET /v1/events` filters by label key-value pairs, combined with AND against each other and against `type`, `source`, and time range. An event is queryable by label as soon as its creation succeeds. Configuring a classification is only worth doing because it can then be used to find events.

## Scope of the MVP

The MVP proves one end-to-end chain:

```
data source -> signal rule -> label rule -> event storage -> label query
                                  |
                                  v
                           action rule -> action delivery
```

Deliberately excluded from the MVP: web UI, WeChat/DingTalk channels, tamper-evident hash chain, multi-tenant isolation, HA, event replay, CEL rules, and alert silencing/inhibition/grouping. See section F of `docs/Acceptance_Criteria.md` for the full exclusion list and the reason for each.

## Extension seam

The MVP is single-tenant and stores no caller identity. `x-external-user-id` is required and validated at the API boundary, but it is not written to any table and does not partition queries. It is reserved as the integration point for a future external account and permission system. Every caller therefore reads the same event pool; the MVP does not claim caller-scoped isolation, and adding it later will require a schema change and a query change.

## Layout

```text
event_hub/
  cmd/                  # service entry point
  src/
    config/             # configuration loading and validation
    db/migrations/      # schema migrations, embedded at build time
    handlers/           # HTTP handlers
    middleware/         # authentication and request middleware
    models/             # data models
    repositories/       # persistence access
    routes/             # route registration
    services/           # business logic
    utils/              # shared helpers
  docs/                 # acceptance criteria, API reference, configuration
  skills/               # AI-agent skill: single user-facing skill, no admin skill
  tests/
    unit/               # Go unit tests
    integration/        # Python integration tests
    bdd/                # Gherkin acceptance scenarios
  issues/               # defect and gap records
  deploy/               # container build, compose, and deployment guide
```

## Deploy

`deploy/DEPLOYMENT.md` explains how to build the image, configure it, and start it
against the shared PostgreSQL. `deploy/event_hub.secrets.env.example` is the
configuration template; the real secrets file is gitignored.

## Status

Implemented. The service exposes 28 business endpoints plus `/metrics`, stores nine
tables created by one embedded migration, and is covered by unit tests at 86.1
percent, 94 passing integration tests, and 16 passing BDD scenarios. The acceptance
criteria in `docs/Acceptance_Criteria.md` are the authority on what is built; three
items there remain manual checks because each needs a PostgreSQL instance the test
run owns.
