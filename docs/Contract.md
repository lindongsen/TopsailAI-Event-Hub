---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# event_hub Contract

Principle layer. Defines technical boundaries, cross-boundary behavior, ownership, invariants, and forbidden crossings. Endpoint fields, types, and error codes belong in `docs/API.md`, not here.

## Component boundary

`event_hub` is one independent component among several: `netlog-observer`,
`conntrack-collector`, `event_hub`, and `notification-proxy`. They have no shared
process, storage, configuration, or vocabulary. Each has its own owner and its
own contract, and none of them encodes another's concepts.

- A sibling component reaches `event_hub` only across a seam this document
  defines: as a producer at intake (S-01), or as the destination of an action
  (S-07). It never reaches through a shared database, a shared process, or a
  shared configuration file.
- The intake boundary does not care who the producer is. `netlog-observer` is a
  collector: it filters on its own side, with its own rules, and sends what
  passed its filter to `event_hub` over that boundary. The filtering decision
  belongs to the collector, not to `event_hub`.
- A producer's own classification terms stay with the producer. A `netlog`
  record whose severity is `high` carries `high` as netlog's concept; `event_hub`
  has no severity vocabulary, and no severity field, enum, default, column, or
  rule operator assumes one. A rule may match the word `high`, but as an
  ordinary comparison against what arrived, not because the service knows it.
- Sibling concerns are not `event_hub`'s concern: netlog severity, the conntrack
  record format, and `notification-proxy` channel routing are defined and owned
  elsewhere. None of them may become a field, a column, an enum, a validation
  rule, or a hardcoded constant here.

## Core design

`event_hub` is about two mechanisms, and everything else in this contract exists
to support them:

1. **A rule determines tags for a received event.** An operator writes a rule
   that matches an event by some comparison and the rule determines the tag or
   tags the event carries. The existing implementation is the label rule: a
   condition of field-operator-value comparisons, combined with AND, whose match
   attaches its labels.
2. **A policy acts on tags.** An operator writes a policy that selects events by
   tag and triggers a behaviour when one matches. The existing implementation is
   the action rule: it matches on `label.<key>` and its match produces a
   delivery attempt.

The design words and the stored identifiers name the same two concepts, with one
spelling in the API, schema, and code. A *tag* is a **label**: a key-value pair
attached to an event and matched through `label.<key>`. A *policy* is an
**action rule**. Neither gets a second spelling.

The tag vocabulary is `event_hub`'s own definition. A producer never sends a tag.
A tag exists only because a rule of `event_hub` matched and named it, and both
the name and its meaning belong to that rule. A rule may match a `netlog` record
whose severity is `high` and assign a tag named `netlog-high`: `high` is netlog's
term, `netlog-high` is `event_hub`'s tag, and neither depends on the other.

## Boundary map

```text
producer (app / log pipeline)
        |  HTTP POST
        v
  [ intake boundary ]
        |
        +--> signal rule evaluation (signals only)
        |
        v
  label rule evaluation  --->  event store (PostgreSQL or SQLite)
        |                            |
        v                            v
  action rule evaluation         query boundary
        |                            |
        v                            v
  delivery worker  ---------->  consumer (by type / source / label / time)
        |
        v
  [ action adaptor boundary ]  one-shot child process per action
        |            |            |            |
        v            v            v            v
   webhook      local notification  script    email
   (adaptor)    (adaptor)          (adaptor) (adaptor)
```

## Seams

### S-01 Producer to intake

- **Sides:** external producer, `event_hub` intake.
- **Direction:** inbound.
- **Transport:** HTTP POST, JSON body.
- **Exchanged semantics:** a CloudEvents envelope for risk operations; a raw signal for error logs.
- **Error behavior:** a malformed payload is rejected with a client error naming the offending field. A rejected payload is never partially stored.
- **Timeout and retry:** the producer may retry freely. Idempotency is guaranteed by `(source, id)`, so a retried submission does not duplicate the record.
- **Compatibility rule:** the four CloudEvents attributes `id`, `source`, `specversion`, `type` are required and stable. Additional attributes are additive.
- **Producer independence:** who produces does not change this seam. A collector such as `netlog-observer` filters on its own side and sends what passed; `event_hub` does not evaluate or reproduce that filtering, and it does not read the producer's own classification terms as its own. What arrives is ordinary data, compared against by rules, not a vocabulary the service shares.
- **Owner:** `event_hub`.

### S-02 Intake to event store

- **Sides:** intake service, the SQL engine selected by `EVENT_HUB_DATABASE_DRIVER` (PostgreSQL by default, SQLite for a single-node install).
- **Direction:** outbound write.
- **Transport:** SQL over the configured engine. The statements are written in the subset both engines accept, so the seam does not change with the engine; only bootstrap and the delivery claim differ.
- **Exchanged semantics:** an event record with origin fields (`source`, `type`, `intake_path`, `signal_rule_id`), envelope attributes, payload, evaluated labels, and timestamps. No caller identity is stored.
- **Error behavior:** governed by the audit-write invariant below.
- **Ownership:** `event_hub` is the sole writer of its own database. No other service writes these tables.
- **Owner:** `event_hub`.

### S-03 Event store to delivery

- **Sides:** event store, delivery worker.
- **Direction:** internal read then outbound write.
- **Transport:** in-process, then HTTP POST to the configured channel.
- **Exchanged semantics:** the event content plus the delivery attempt outcome.
- **Error behavior:** a delivery failure never removes or mutates the event. The attempt is recorded and retried with backoff until the configured limit, then marked `dead`.
- **Ordering and consistency:** delivery is at-least-once. Duplicate delivery is acceptable; event loss is not.
- **Owner:** `event_hub`.

### S-04 Identity boundary

- **Sides:** caller, `event_hub` middleware.
- **Direction:** inbound.
- **Transport:** HTTP headers.
- **Exchanged semantics:** `x-external-user-id` identifies the caller. It is the only identity mechanism; there is no bearer token and no administrator role. Identity carries one meaning only: access permission and management permission. It states who may read which records, and it says nothing about the data itself.
- **Error behavior:** absent identity is rejected. An empty or whitespace-only `x-external-user-id` is treated as absent, not as a valid identity.
- **Compatibility rule:** `x-external-user-id` is the designated integration point for a future external account and permission system, where it will gate query access. The MVP validates it and stores nothing; introducing caller-scoped authorization later will require a schema change and a query change, which is accepted deliberately. Because identity is a permission input and not a data attribute, it must never be used to classify, label, route, or deliver an event.
- **Owner:** `event_hub`.

### S-05 Event store to consumer

- **Sides:** event store, query consumer.
- **Direction:** outbound read.
- **Transport:** HTTP GET, JSON response.
- **Exchanged semantics:** stored events selected by origin fields (`source`, `type`, `intake_path`), label key-value pairs, and time range, with `offset`/`limit` pagination. Label filters combine with each other and with the other filters using AND.
- **Error behavior:** an unknown event identifier yields not-found. An invalid filter value yields a client error naming the filter. The MVP does not scope query results by caller, because identity is not stored; this is a documented limitation, not a guarantee.
- **Consistency:** an event is queryable by label as soon as its creation is reported successful. There is no eventual-consistency window between storage and label visibility.
- **Owner:** `event_hub`.

### S-05A Web dashboard to query API

- **Sides:** browser dashboard, `event_hub` query and rule-management APIs.
- **Direction:** outbound read from the service to the browser.
- **Transport:** same-origin static assets at `/ui/`, then HTTP GET requests to existing `/v1` endpoints.
- **Exchanged semantics:** signal rules, label rules, action rules (policies), events with labels (tags), the distinct filter values offered as event dropdowns, one event's full record for the detail view, and delivery records as policy trigger status.
- **Error behavior:** one failed API request is shown on its panel without hiding successful panels; the next five-second poll retries it.
- **Identity handling:** the caller identity is chosen by the operator in the browser and stays in that browser only; the dashboard ships no default identity, sends the identity only as the documented request header, and requests nothing while the field is empty. When the deployment configures a caller identity list, the page offers it as a dropdown; the list is deployment configuration, never stored data, and an empty list leaves the free-text field in place. The identity never reaches storage, so the seam stores nothing about the operator.
- **Consistency:** the dashboard is a periodically refreshed view, not a transaction. Each panel reflects its API response from the latest completed poll.
- **Compatibility rule:** the dashboard consumes only documented HTTP API responses. It never opens SQLite, imports a database client, or reads database files.
- **Owner:** `event_hub`; the independently structured static project lives under `web/`.

### S-06 Rule configuration boundary

- **Sides:** operator, `event_hub` rule management.
- **Direction:** inbound write, then internal read by the evaluation path.
- **Transport:** HTTP, JSON body.
- **Exchanged semantics:** three independent rule types, each with its own lifecycle: signal rules decide event creation, label rules attach labels, action rules select a channel. An action rule selects a channel and nothing else; the channel's kind decides the behaviour, and the kind set is owned by the deployment rather than by the caller. See S-07.
- **Error behavior:** an invalid rule is rejected and not stored. A stored rule takes effect for subsequent evaluations without a restart.
- **Consistency:** rule changes are read at evaluation time. A rule update does not retroactively reclassify already stored events.
- **Core of the product:** this seam configures the two mechanisms the product is built on. A rule compares an event and determines the tags it carries; a policy selects events by tag and triggers a behaviour. Everything else in this contract supports those two, and neither may be read as subordinate to another component's concept.
- **Owner:** `event_hub`.

### S-07 Event Hub to action adaptor

- **Sides:** `event_hub` delivery path, an external adaptor process.
- **Direction:** outbound, one-shot per action.
- **Transport:** a child process spawned by Event Hub. One JSON object per line on stdin is the request; one JSON object per line on stdout is the response. stdout is the protocol channel and carries nothing else; diagnostics go to stderr and are never parsed as protocol.
- **Exchanged semantics:** the request carries the action (`validate` at channel create and update, `execute` for one delivery attempt), a request identifier the adaptor must echo, the channel kind, name, and config, and for `execute` the delivery payload and a timeout. The response carries an `ok` / `retryable` / `reason` triple plus a `result` string holding what the action produced. The adaptor performs the action and validates its own config keys; it holds no authority beyond that one action. The adaptor decides the outcome by its own semantics, and Event Hub records that outcome as the delivery's `result_status` without interpreting the adaptor's output.
- **What must not cross:** caller identity, database access, and any authority beyond the single action. The adaptor receives no credentials of its own and no Event Hub configuration.
- **Ownership of the boundary:** Event Hub owns which kinds exist, the child lifecycle, the timeout, the outcome classification, and the retry policy. The adaptor owns how the action is performed. Neither side may reach across this line: Event Hub never interprets an adaptor's config keys, and an adaptor never decides whether to retry.
- **Error behavior:** a well-formed response is the commitment. A timeout is retryable, because a stalled destination recovers. A missing or non-executable binary is permanent, because it is a deployment error. No response, malformed JSON, a protocol-version mismatch, or a `request_id` mismatch is permanent, because the adaptor is broken rather than the destination. The `reason` is bounded in length and stored in the delivery record, so an adaptor must never put a credential in it.
- **Process lifecycle:** the child runs in its own process group, because an adaptor may spawn its own children. On timeout or completion the whole group is killed, never just the direct child, or the adaptor's real work survives as an orphan. The response read is bounded in both time and bytes, so a chatty or hostile adaptor cannot grow the service's memory without bound.
- **Compatibility rule:** the protocol version is stated on every message in both directions and a mismatch is rejected, so an adaptor built against a different contract fails loudly instead of silently answering a question it did not understand. Adding a field is additive; changing or removing one is a new protocol version.
- **Failure isolation:** a missing adaptor degrades rather than blocking startup. The service still accepts events and serves the other kinds, and the failure is loud at channel creation and at delivery, never silent.
- **Owner:** `event_hub` owns the protocol and the driver; each adaptor is owned by whoever maintains that kind.
- **Specification:** the complete wire contract, including the request and response schemas, framing rules, bounds, outcome classification, naming convention, manifest grammar, and a guide for writing a new adaptor, is defined in `docs/Protocol.md`. That document is the authoritative specification for anyone implementing a new adaptor.

## Invariants

1. **No silent event loss.** A submission reported as successful is durably stored. A storage failure is reported as a failure, never as success.
2. **Idempotent intake.** The same `(source, id)` yields one stored event and a stable identifier.
3. **Event immutability.** Stored event content is never modified. State changes are appended as separate records.
4. **Delivery failure is not event failure.** A failed action leaves the event intact and queryable.
5. **Identity is never empty.** An empty or whitespace-only identity is rejected rather than normalized into a valid one.
6. **Identity is validated but not persisted.** Every request must carry a non-empty `x-external-user-id`, and it is checked at the boundary. The MVP stores no identity column and does not partition queries by caller; the header is reserved for a future external account and permission system.
7. **Identity expresses permission only.** Identity exists solely to decide, in a future version, who may read which records. It expresses access permission and management permission and nothing else: it is never a description of the data, never a classification input, and never influences labelling, routing, or delivery. Two identical occurrences from two different callers must produce identical stored records.
8. **Fail-closed by default on audit write failure.** The default configuration refuses the operation rather than discarding the audit record. This is configurable, and the non-default mode must log the degradation.
9. **Labels are operator-defined, never service-defined.** The service stores and evaluates label rules but hardcodes no label key or value. An event matching no rule is stored unlabelled rather than rejected, because an unclassified event is still evidence.
10. **Labels are queryable.** Every label attached to a stored event is usable as a query filter on that event. A label that cannot be queried is a defect, not a limitation.
11. **Rule types stay separate.** A signal rule never attaches labels, a label rule never suppresses an event, and an action rule never mutates an event. Conflating them makes behaviour unpredictable and untestable.
12. **Origin is a field, identity is not.** Every stored record carries explicit origin fields that survive storage. No stored record carries an identity field. Origin answers where data came from; identity answers who may read it, and the MVP stores only the former.
13. **Event, labels, and action intent commit together.** An event row, its label rows, and the delivery rows its action rules selected are written in one transaction. If any of those writes fails the whole transaction rolls back and the submission is reported as a failure, consistent with the fail-closed default. A record that exists without the labels its rules assigned is never left behind, because a silently unlabelled audit record is worse than a retryable failure and makes label evaluation untrustworthy. A record that exists without the delivery rows its action rules selected is never left behind either, because the action would be silently lost while the audit trail looked complete. Both intake paths use this same transaction, so a directly submitted event and a signal-derived event cannot diverge.
14. **Redaction happens on read, never on write.** Sensitive payload fields are masked in responses and preserved in storage, because an audit record must stay truthful. Redaction matches field names case-insensitively at any depth inside the payload, using a default list extended by configuration rather than replaced by it.
15. **Behaviour kinds are a closed enumeration owned by the deployment, not by the caller.** An action rule selects a channel and nothing else; it never runs a caller-supplied script and never calls a caller-supplied arbitrary URL. A kind is performed by an external adaptor process, but the set of kinds and the binary that performs each one is fixed at startup from a deployment manifest only the process owner can set. An API caller picks a *kind* and supplies *config*; it can never name a binary. This is what keeps the extension point from becoming a remote-code-execution entry point. The `script` kind preserves that line rather than crossing it: the deployment owns a script directory (`EVENT_HUB_SCRIPT_DIR`), a channel names only a bare executable file name inside it, and an absolute path, a path separator, `..`, a symlink, and a non-executable file are all rejected; no shell is involved, so the caller chooses among scripts the deployment placed there, never a program of its own. The `email` kind keeps the same line from the other side: the mailbox account is deployment configuration read from the adaptor's environment, and a channel names only recipients, a subject, and a body, so a caller can never point the service at an SMTP host of its choosing and no credential is ever stored in a channel row the API returns. Adding a kind is therefore a deployment change plus a product decision, never a configuration value an API caller can invent. The MVP ships four kinds: webhook notification, local message notification, script execution, and email notification. The concept and its stored identifiers share one spelling: the table is `action_rules`, the path is `/v1/action-rules`, and the delivery field is `action_rule_id`. The identifier prefix stays `arule_`, which is opaque to callers and reads as an abbreviation of "action rule".
16. **A tag is defined by `event_hub`, never by a producer.** A producer sends data and a classification of its own, and it never sends a tag. A tag exists because a rule of `event_hub` matched and named it, so both the name and the meaning belong to that rule. A tag may be named after a producer's own term, for example `netlog-high` after netlog's `high` severity, and that name still means what `event_hub`'s rule says it means. No producer's word becomes a tag, a column, or an enum unless a rule of `event_hub` defines it, and reading a producer's vocabulary into storage is not a shortcut that is allowed.
17. **Sibling components share no vocabulary with `event_hub`.** `netlog-observer`, `conntrack-collector`, `event_hub`, and `notification-proxy` are independent components, and each keeps its own vocabulary: netlog severity, the conntrack record format, and `notification-proxy` channel routing are none of them `event_hub`'s. They reach `event_hub` only across S-01 as a producer or S-07 as an action adaptor, never through a shared database, process, or configuration file. A concept from a sibling that becomes a field, column, enum, validation rule, or constant here is a boundary breach, not an extension.
18. **Retention is bounded and never discards a planned action.** A stored event is removed once it is older than the configured retention window, together with its labels and deliveries, in one transaction and in bounded batches. An event that still has a `pending` delivery is skipped, because its action has not been attempted yet and deleting it would silently drop a planned notification; a later sweep removes it once the delivery reaches a terminal status. The retention window is configuration and must be positive: there is no unbounded "keep forever" mode, because unbounded growth is the defect the sweep exists to prevent. A sweep failure is logged and retried on the next interval rather than terminating the process.

## Origin and identity

These are two different questions and the MVP answers only the first.

| Question | Concept | MVP behaviour |
|---|---|---|
| Where did this record come from? | origin | answered by stored fields |
| Who is allowed to read this record? | identity | not answered; no identity is stored |

Identity has exactly one purpose: to decide, in a future version, who may read which records. It expresses access permission and management permission, and nothing else. It is not a description of the data, it is not a classification input, and it never influences how an event is labelled, routed, or delivered. A record's meaning must be fully determined by its origin fields and its labels, so that two identical occurrences from two different callers produce identical stored records.

Origin is expressed by fields on the record, not by the caller's identity. A record's origin must remain answerable after storage, without consulting the request that created it. The origin fields are:

- **`source`** — the producing system, from the CloudEvents `source` attribute. Identifies which application or pipeline sent the record.
- **`type`** — the kind of occurrence, from the CloudEvents `type` attribute.
- **`intake_path`** — which entry point accepted the record: a directly submitted event or a signal that matched a signal rule. This distinguishes a risk operation from an error log even when both carry the same `source`.
- **`signal_rule_id`** — for a signal-derived event, the rule that caused it to become an event. Empty for a directly submitted event.

Consequences that must hold:

- Origin is queryable. `source`, `type`, and `intake_path` are filter dimensions, so an operator can ask "show me everything from the payment service" or "show me everything that arrived as an error log".
- Identity is never a substitute for origin. Two records from the same caller but different `source` values are different origins; two records from different callers but the same `source` are the same origin.
- The MVP cannot answer "who submitted this record". That is a deliberate consequence of storing no identity, and it must not be worked around by writing the caller header into a payload field, a label, or a free-text column. Doing so would smuggle identity into storage and make the future permission integration ambiguous.
- When a permission system is integrated later, identity becomes an authorization input at the boundary, and nothing else. It does not retroactively become an origin field, and origin fields do not become authorization inputs.

## Forbidden crossings

- No service other than `event_hub` writes `event_hub` tables.
- The delivery worker must not read or write the event store outside its own repository interface.
- Producers must not write to the database directly; all intake goes through the HTTP boundary.
- The Web dashboard must not read SQLite or any other database directly; all displayed data comes from documented Event Hub HTTP APIs.
- The intake path must not depend on the delivery path succeeding.
- The label evaluation path must not depend on any action rule existing.
- The MVP must not present itself as providing caller-scoped isolation. Identity is validated at the boundary but not stored, so every caller reads the same event pool; claiming otherwise would misrepresent the guarantee.
- The caller identity must never be written into storage, including into a payload field, a label, or a free-text column. Origin fields describe where data came from; smuggling identity into them would make the future permission integration ambiguous.
- No sibling component may be reached through a shared database, a shared process, or a shared configuration file. `netlog-observer`, `conntrack-collector`, `event_hub`, and `notification-proxy` are independent, and a sibling's concept must never become a field, a column, an enum, a validation rule, or a constant here.
- `event_hub` must never introduce a severity vocabulary. A producer's severity is data that arrived; the service compares against it as ordinary text and never parses it into an enum, validates it, or ships a default for it.

## Payload redaction

Sensitive payload fields are masked in every response that returns event data. The
stored record keeps the original value, because an audit trail that has been
rewritten is not an audit trail.

Matching rules:

- The field name is compared case-insensitively.
- Matching applies at any depth inside the payload, including inside nested objects
  and inside objects held in arrays.
- A matched value is replaced with `***` regardless of its original type, so a
  reader cannot infer the value from its shape.
- The default list is extended by `EVENT_HUB_REDACT_FIELDS`, never replaced by it.
  An operator can add a field name but cannot remove a default one, so a
  deployment cannot silently weaken the baseline.

Default field names: `password`, `passwd`, `secret`, `client_secret`, `token`,
`access_token`, `refresh_token`, `api_key`, `apikey`, `authorization`, `cookie`,
`set-cookie`, `private_key`, `credential`, `credentials`, `session_key`.

Redaction is a read-path concern only. It must not alter the stored payload, the
label evaluation input, or the delivery payload, because those are the record and
its consequences rather than a presentation of them.

## Failure and compatibility principles

- A transient storage failure blocks or fails the request; it never degrades into a warning that the caller cannot see.
- A permanent storage failure surfaces as an error to the caller.
- The project is unreleased and has no deployed database, so there is no schema upgrade path. A schema change is applied by editing the single migration file and recreating a development database; no compatibility layer, no additive-only rule, and no migration chain is maintained.
- The CloudEvents envelope is the compatibility contract with producers; internal storage layout may change freely.
- A stored rule's meaning may change with a schema edit, because no database holds rules that must survive an upgrade. The CloudEvents envelope, not the rule schema, is what producers depend on.

## Implementation constraints

- The service is written in Go and builds with the standard Go toolchain without CGO.
- Database migrations are embedded in the binary at build time. The service must not read migration files from disk at runtime.
- Configuration is read once at startup and passed downward as explicit values; business logic does not read process environment directly.

## Non-goals

Boundary concerns deliberately out of scope for the MVP: multi-tenant isolation policy, caller-scoped query authorization, tamper-evident storage, and multi-instance coordination. See section F of `docs/Acceptance_Criteria.md`.
