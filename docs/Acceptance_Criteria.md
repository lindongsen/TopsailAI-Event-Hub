---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
status: approved
---

# event_hub MVP Acceptance Criteria

Version 2.6. Date 2026-12-26. Status approved, and the basis for accepting the MVP implementation.

Change log:

- 2.6 added the `email` behaviour kind as the fourth shipped kind. The mailbox account is deployment configuration read by the adaptor from its own environment (`EVENT_HUB_EMAIL_SMTP_HOST`, `EVENT_HUB_EMAIL_SMTP_PORT`, `EVENT_HUB_EMAIL_USERNAME`, `EVENT_HUB_EMAIL_PASSWORD`, `EVENT_HUB_EMAIL_FROM`, `EVENT_HUB_EMAIL_TLS`), and a channel names only recipients, a subject, and a body, so a caller can neither choose an SMTP host nor store a credential in a channel row. D-2 now names four kinds; A31 covers the email adaptor; A47 was added for the email channel and its outcome classification; F2 and F9 were reworded accordingly.
- 2.5 added the delivery outcome fields: `result_status` marks the most recent attempt as `success` or `failure` (empty before any attempt), and `result` holds what the action produced, bounded to 4096 bytes. A script delivery decides by its exit status, a webhook delivery by whether the destination accepted the request, and a local notification by whether it was emitted. `GET /v1/deliveries` gained the `result_status` and `action_rule_id` filters, an unknown `result_status` is refused with `400` and code `1001`, and the dashboard shows the outcome and filters by it. A25 was reworded, A46 was added, and the PRD's claim that results were recorded in the execution record now names the two fields that carry them.
- 2.4 added event retention: a stored event older than the configured window is removed with its labels and deliveries in bounded batches, an event with a `pending` delivery is kept until that delivery reaches a terminal status, and the removed count is exposed as `event_hub_events_deleted_total`. D5 was added, and Contract gained invariant 18.
- 2.3 stated the component boundary and the two core mechanisms, and replaced the remaining wording that called classification a fixed severity list: an event's classification is a rule that determines the tag or tags the event carries, and a policy that selects events by tag, never a severity vocabulary owned by the service. D-6 now says the same, and a new `Component boundary` section names the sibling components and the rules that keep their vocabulary out.
- 2.2 added the `script` behaviour kind as the third shipped kind. A channel names a bare executable file name inside the script directory the deployment configures through `EVENT_HUB_SCRIPT_DIR`, so a deployment can add a behaviour (send mail, call a chat webhook, run a command) without a code change while a caller still names no program: an absolute path, a separator, `..`, a symlink, and a non-executable file are rejected at channel creation. D-2 now names three kinds; A31 now covers the script adaptor; A36 was added for the delivery outcome and the path rejection; F2 and F9 were reworded accordingly.
- 2.1 closed the write-target axis of the adaptor boundary. Version 2.0 forbade a caller from naming a program, but a `local_notify` channel could still name the file the service appends to, which is the same class of defect by another route: any caller with channel-create permission could append chosen text to any file the service process can write. `config.path` is now a file name inside a deployment-configured directory, and an absolute path, a separator, a `..`, or a symlink is rejected. A35 was added, and the project issue `local-notify-caller-controlled-log-path` records the defect and its resolution.
- 2.0 opened the behaviour kind set to deployment configuration. A kind is performed by an adaptor process that Event Hub drives from the command line, so adding a kind is a deployment change rather than a code change, while a caller still can never name a program: the kind-to-binary mapping lives in `EVENT_HUB_ACTION_ADAPTOR_MANIFEST`, never in an API field. D-2 now names both shipped kinds, `webhook` and `local_notify`; F9 and F10 were reworded to describe the mechanism rather than a closed enumeration; Contract gained seam S-07 for the adaptor boundary.
- 1.9 collapsed the migration chain into a single `001_initial_schema.sql`. The project is unreleased and has no deployed database, so migrations 002, 003, and 004 were merged into 001 and deleted rather than kept as an upgrade path. A schema change is now applied by editing 001 and recreating a development database; there is no compatibility layer and no upgrade path from an older schema. Contract's "schema changes are additive" and "rule schema changes are additive" principles were removed for the same reason, and E8 now states that exactly one migration file exists.
- 1.8 renamed the stored identifiers to match the concept: the table became `action_rules`, the path became `/v1/action-rules`, and the delivery field became `action_rule_id`, applied by migration 004 rather than by editing 001 so a freshly created database and a migrated one converge on the same schema. The identifier prefix stays `arule_`, which is opaque to callers and reads as an abbreviation of "action rule". Contract invariant 15, the API reference, the PRD, and the skill documentation were updated to state that the concept and its identifiers share one spelling.
- 1.7 renamed the third rule type from alert rule to action rule, because the product is an event management service rather than an alerting system: an event is labelled, and a label triggers a behaviour. The MVP's only behaviour kind is webhook notification. Contract gained invariant 15, which states that behaviour kinds are a closed enumeration; D-2 became "MVP action kind"; A-5 and A21 through A24 were reworded; F9 and F10 were added to state that other behaviour kinds and caller-supplied scripts or URLs are explicitly not built.
- 1.6 states that the only purpose of identity is access control: Contract gained invariant 7, "identity expresses permission only"; the S-04 exchanged semantics and compatibility rule now say that identity expresses access and management permission only and must not be used for classification, labelling, routing, or delivery; the "Origin and identity" section explains what identity is for; the Origin section of the PRD was updated to match; acceptance item C5 was added; former invariants 7 through 11 were renumbered 8 through 12.
- 1.5 established that data has no identity, only origin: added the origin fields `source`, `type`, `intake_path`, and `signal_rule_id` with acceptance items A28 through A30; A26 gained an `intake_path` filter; D-4 gained the constraint that identity must never be written to storage; Contract gained an "Origin and identity" section and invariant 12.
- 1.4 rewrote D-4 under a new decision: `external_id` is not persisted and is reserved at the API layer only, as the extension point for a future external account and permission system. A20 (cross-identity label isolation) was removed because it can no longer be satisfied, and replaced with label special-character filtering; Contract invariant 6, S-02, S-04, S-05, the forbidden crossings, and F4 were rewritten to match.
- 1.3 named the three rule types (signal rule, label rule, alert rule) and completed the alert rule acceptance items; added dedicated label query acceptance items; added acceptance items for the Go implementation and the CGO-free build; renumbered group A by module.
- 1.2 added the implementation constraints for D-5 (no administrator role) and D-6 (database-configurable label rules), added label rule acceptance items, changed A7 to filter by label, and removed the administrator content from C1, C3, and E2.
- 1.1 removed the administrator role and the administrator skill, and added label rules to replace a fixed severity enum.
- 1.0 was the first version.

This document is the single source of truth for the `event_hub` MVP acceptance items. Every criterion must map to one concrete command and one concrete expected result; a statement that cannot be falsified is not written here. Requirements and scope are defined by `docs/PRD.md`, boundaries and invariants by `docs/Contract.md`, and this document only turns them into executable acceptance items.

## Acceptance principles

**Falsifiable.** Every criterion maps to one executable command and one explicit expectation. Writing "the system is stable and reliable" says nothing; writing "when the configured database is unavailable, `POST /v1/events` returns 503 rather than 200" is a criterion.

**Bounded.** This document contains a section on what is explicitly not built. Without stating what is out of scope, the MVP grows without limit. **"Nothing that should not have been built was built" is itself an acceptance item.**

**Accept behaviour, not code.** A criterion describes the system behaviour observed from outside, not the internal implementation structure. The implementation may change; the criterion does not.

**Failure paths weigh as much as success paths.** The typical failure of an event service is not "a feature is missing" but "an event was silently lost while success was reported". The reliability group (B) therefore carries no less weight than the functional group (A).

## Component boundary

`event_hub` is one independent component among `netlog-observer`, `conntrack-collector`, `event_hub`, and `notification-proxy`. They share no process, storage, configuration, or vocabulary, and each keeps its own concepts and its own owner. The boundary principles and the seams are stated in `docs/Contract.md`.

- A sibling component reaches `event_hub` only as a producer at intake (S-01) or as the destination of an action (S-07). It never reaches through a shared database, a shared process, or a shared configuration file.
- `netlog-observer` is a collector: it filters on its own side, with its own rules, and sends what passed its filter to `event_hub`. The filtering decision belongs to the collector; `event_hub` neither evaluates nor reproduces it.
- Netlog severity, the conntrack record format, and `notification-proxy` channel routing belong to those components. `event_hub` has no severity vocabulary: no severity field, enum, default, column, or rule operator assumes one, and no sibling's concept becomes a field, column, enum, validation rule, or constant here. A rule may match the word `high` as ordinary text, not because the service knows the term.
- A tag is `event_hub`'s own definition, never something a producer sends. A tag exists because a rule of `event_hub` matched and named it, and both the name and its meaning belong to that rule: a rule may name a tag `netlog-high` after netlog's `high`, and that tag still means what the rule says.
- The two core mechanisms are a rule that matches a received event and determines the tag or tags it carries, and a policy that selects events by those tags and triggers a behaviour.

## MVP goal

Prove that one end-to-end chain holds:

```text
data source → signal rule → label rule → event storage → label query
                                ↓
                         action rule → action delivery
```

The two data source paths are wired separately, and that is a core design decision:

| Path | Entry point | Semantics | Passes through signal rules |
|---|---|---|---|
| Risk operation | `POST /v1/events` | application instrumentation submits directly, carrying who did what to what and when | no, submission is already an event |
| Error log | `POST /v1/signals` | a raw signal that becomes an event only after a signal rule matches | yes |

The reason for separating them: a risk operation carries business semantics of its own, and parsing it as a log would lose the actor; an error log is raw data that needs rule matching. Handling both the same way would serve neither.

The two paths meet at the label rules: whichever entry point an event came from, label rules and action rules process it by the same logic.

## Settled decisions

| ID | Decision | Conclusion | Impact |
|---|---|---|---|
| D-1 | Behaviour when an audit write fails | **fail-closed by default, configurable**. Business operations are rejected by default, and configuration may switch to allowing them while logging a degraded-mode entry | security first; business is affected during a database fault, and that cost is accepted deliberately |
| D-2 | Action kinds | **`webhook`, `local_notify`, `script`, and `email`**, all performed by an external adaptor process. The mailbox account is deployment configuration read by the email adaptor from its own environment, never a channel field | a webhook against a local receiver, a local notification against a recorder command, a script against a deployment-owned file in `EVENT_HUB_SCRIPT_DIR`, and an email against a loopback SMTP server the test starts. The email adaptor is exercised against a loopback SMTP server rather than a real mailbox, because a real mailbox needs a credential and a network the test cannot own; the loopback server proves the protocol exchange, the outcome classification, and the header guards |
| D-3 | Service name and port | **`event_hub` / `8005`** | 8003, 8004, 8098, and 5432 are already taken |
| D-4 | Tenant model | **single tenant for the MVP, and identity is not persisted**. `external_id` is reserved at the API layer only, as the extension point for a future external account and permission system | avoids MVP complexity; the cost is that introducing isolation later needs one schema change, and that cost is accepted explicitly |
| D-5 | Administrator role | **not introduced**. No bearer token, no `DATA_HUB_ADMIN_API_KEY`, no administrator skill | identity exists only as `x-external-user-id`; one API surface serves both routine submission and rule management |
| D-6 | How events are classified | **database-configurable label rules**: a rule matches a received event and determines the tag or tags it carries, and an action rule selects events by those tags | labels are arbitrary key-value pairs; the classification vocabulary belongs to the operator, the service hardcodes no label value, and no severity vocabulary exists here |
| D-7 | Implementation language | **Go**, built with the standard toolchain, **without CGO** | consistent with the other services in the repository; no CGO makes static compilation and containerisation straightforward |
| D-8 | Label query | **labels are a first-class query dimension**, and `GET /v1/events` filters by label key-value | a configured label that cannot be queried is pointless; label query is how the configuration capability pays off |

### Implementation constraints for D-4

`external_id` is **not persisted** in the MVP and exists only as an identity reservation at the API layer. The specific requirements:

- No event, signal, or delivery record **contains** an `external_id` field, and no database table has that column.
- The `x-external-user-id` request header is still mandatory, and the service validates it as non-empty at the API boundary, trimming leading and trailing whitespace before use.
- An empty or whitespace-only `x-external-user-id` counts as missing and returns 401.
- A validated identity **is written to no table** and takes no part in query filtering.
- Every caller in the MVP shares one event pool, and queries are not partitioned by identity. This is a deliberate simplification, it must be recorded honestly, and no isolation capability may be claimed externally.
- Integrating a future external account and permission system will require a new identity column and a changed query path, that is, one schema change. This is the cost accepted deliberately in exchange for a simpler MVP.
- Identity **must not be written to storage in any form**, including into a payload field, a label, or a free-text column. Data has origin, not identity; putting the caller identity into an origin field would make a future permission integration ambiguous.

### Implementation constraints for D-6

Label rules must actually drive classification and must not degrade into a configuration table nobody reads. The specific requirements:

- A label is an arbitrary key-value pair, for example `risk: high`, `level: critical`, or `biz_domain: settlement`. The set of keys and values **is not fixed by the service**; it is defined by the label rules in the database.
- A label rule is stored in the database and holds a name, an enabled flag, a priority, match conditions (field plus operator plus value, combined with AND), and the labels to attach when it matches.
- Evaluation timing is uniform: rules are evaluated once when an event is created, and a directly submitted event and a signal-derived event go through the same rules, so classification does not differ by entry point.
- When several rules match the same label key, **the higher priority wins**, so the same input yields a deterministic result.
- An event that matches no rule **is stored as usual, carries no labels, and is not rejected**. An unclassified event is still evidence, and discarding it is worse than not classifying it.
- The service **must not hardcode** any label value such as `high`, `critical`, or `warning`. The classification vocabulary belongs to the operator, and the service only evaluates the rules.

### Implementation constraints for D-7

The language choice brings several constraints that must be honoured, otherwise "written in Go" is only a different syntax:

- The service is written in Go, and `CGO_ENABLED=0 go build` must succeed and produce an executable.
- Database migration files are embedded into the binary at compile time, and no migration file is read from disk at runtime. The migration package must not import `os` or `path/filepath` in order to locate resources.
- Configuration is read once at startup and passed downward as explicit parameters; business logic does not read process environment variables directly.
- Code files stay under 700 lines and are split by function when they exceed that.

### Implementation constraints for D-8

Label query must actually be usable, not merely "labels are stored". The specific requirements:

- `GET /v1/events` accepts label filters in the form of key-value pairs.
- Multiple label filters combine with **AND**: a returned event must carry every requested label.
- Label filters combine with the other filters (`type`, `source`, time range) using **AND** as well.
- Label query results use the same `offset`/`limit` pagination contract as other queries.
- Once event creation returns successfully, the event **is immediately findable by label**, with no delay window between storage and label visibility.
- Label filtering changes no identity boundary, because the MVP stores no identity; every caller shares one event pool.

## Acceptance criteria

### Group A: core chain

#### A-1 Event intake

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A1 | `POST /v1/events` accepts a CloudEvents envelope, and the four fields `id`, `source`, `specversion`, and `type` are required | submit one valid event | 201, and the response carries `event_id` |
| A2 | Resubmitting the same `(source, id)` returns the same `event_id` and creates no second record | submit the same event twice | both calls return the same `event_id`, and the `GET /v1/events` total does not change |
| A3 | A missing required field returns 400, and the message names the missing field | submit once with each of the four fields removed | all four return 400, and the message names the corresponding field |
| A4 | `POST /v1/events/batch` submits in bulk, reports a result per item on partial failure, and does not roll back as a whole | submit 3 items, one of them invalid | 2 succeed and 1 fails, and the successful items are stored |

#### A-2 Signal rules

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A5 | Signal rules support create, read, update, and delete: a rule holds a name, an enabled flag, and match conditions (field plus operator plus value) | create, read, update, and delete once each | all four operations succeed, and the read returns the complete rule definition |
| A6 | `POST /v1/signals` produces an event when it matches an enabled signal rule and produces none otherwise | configure one rule, then submit one matching and one non-matching signal | the event total increases by 1 only |
| A7 | Signal rules support multiple conditions combined with AND | configure `level == error AND service == payment` | only that combination matches, and other combinations do not |
| A8 | A disabled signal rule takes no part in evaluation | disable the rule, then submit a signal that would match it | no event is produced |

#### A-3 Label rules

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A9 | Label rules support create, read, update, and delete: a rule holds a name, an enabled flag, a priority, match conditions, and the labels to attach when it matches | create, read, update, and delete once each | all four operations succeed, and the read returns the complete rule definition |
| A10 | Label rules are evaluated when an event is created, and a matching event carries the corresponding labels | configure the rule `type == auth.login AND result == fail` to attach `risk: high` | that event carries `risk: high`, and other events do not |
| A11 | When several rules match the same label key, the higher priority wins and the result is deterministic | configure two rules with the same key, different values, and different priorities | the event carries only the value from the higher-priority rule, and resubmitting yields the same result |
| A12 | An event that matches no rule is stored as usual, carries no labels, and is not rejected | submit an event that matches no rule | 201, the event is stored, and its labels are empty |
| A13 | Labels are arbitrary key-value pairs, and the service does not fix the key or value set | configure the custom key `biz_domain` with the value `settlement` | the rule takes effect and the event carries that label, with no service change |
| A14 | Signal-derived events and directly submitted events go through the same label rules | send the same attributes through both entry points | both events carry identical labels |

#### A-4 Label query

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A15 | `GET /v1/events` filters by a single label key-value | create several events with `risk: high` and several without | only the events carrying that label are returned |
| A16 | Multiple label filters combine with AND | query `risk: high` together with `level: critical` | only events carrying both labels are returned |
| A17 | Label filters combine with `type`, `source`, and time range using AND | query a label together with `type` | the results satisfy every condition at once |
| A18 | Label query results follow the `offset`/`limit` pagination contract | create 10 events with the same label and read two pages | the two pages neither overlap nor omit, and the total is correct |
| A19 | An event is findable by label immediately after creation succeeds | create an event with a label and query at once | the first query already matches, with no waiting |
| A20 | Filtering stays correct when a label key or value contains special characters | configure and query label values containing a colon, a space, and Chinese characters | the match is exact, with no SQL injection and no encoding error |

#### A-5 Action rules and delivery

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A21 | Action rules support create, read, update, and delete: a rule holds a name, an enabled flag, match conditions, and a target channel | create, read, update, and delete once each | all four operations succeed, and the read returns the complete rule definition |
| A22 | An event that matches an enabled action rule is delivered to the configured webhook, and the request body carries the event content | start a local HTTP receiver and configure an action rule pointing at it | the request arrives, and the body carries `event_id` |
| A23 | An event that matches no action rule produces no delivery | submit an event that matches no action rule | no delivery record exists, and the event is still queryable |
| A24 | Action rules can match on labels, which routes by risk level | configure `risk: high` to channel A and `risk: low` to channel B | the two kinds of event are delivered to their respective channels |
| A25 | `GET /v1/deliveries` reports the status of each delivery (success, failure, attempt count), and reports the outcome of the most recent attempt in `result_status` together with what the action produced in `result` | produce one success and one failure | both records report the correct status and attempt count, the successful one reports `result_status=success` with its result content, and the failed one reports `result_status=failure` |

#### A-6 Event query

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A26 | `GET /v1/events` filters by `type`, `source`, `intake_path`, and time range, and paginates with `offset`/`limit` | create 10 events with differing attributes and filter by each condition | each condition returns the correct result set, and the pagination boundaries are correct |
| A27 | `GET /v1/events/{id}` returns the detail, and returns 404 when the event does not exist | query once for an existing and once for a missing event | 200 and 404 |
| A28 | Every stored event carries the origin fields `source`, `type`, and `intake_path`, and a signal-derived event additionally carries `signal_rule_id` | submit through both entry points, then query the details | a directly submitted event reports direct intake and an empty `signal_rule_id`; a signal-derived event reports signal intake and the rule that matched |
| A29 | The origin fields are usable as query filters | filter by `source` and by `intake_path` separately | each returns only events from the matching origin |
| A30 | A risk operation and an error log under the same `source` are distinguishable | submit through both entry points using the same `source` | the two events report different `intake_path` values and can be retrieved separately |

#### A-7 Action adaptor boundary

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A31 | A delivery is performed by an external adaptor process, not by code inside the service | configure a `webhook` channel, a `local_notify` channel, a `script` channel, and an `email` channel, submit a matching event for each, and observe the process list during delivery | a child process is spawned per attempt and exits after the attempt; the service binary itself performs no delivery transport |
| A32 | A channel whose kind has no adaptor installed does not block startup or the rest of the service | start the service with a manifest that omits one kind, then create a channel of that kind and submit a matching event | the service starts and serves every other endpoint; the delivery is recorded as a failure with a reason naming the missing kind, and no other delivery is affected |
| A33 | An adaptor that exceeds its time budget is killed together with its descendants | point a `webhook` channel at a receiver that accepts the connection and never responds, set a short delivery timeout, and submit a matching event | the delivery is recorded as a failure, and no adaptor process or descendant survives the timeout |
| A34 | A caller cannot name a program through the API | attempt to create a channel whose `kind` names an arbitrary binary, and attempt to add a binary path to a channel `config` | both are rejected; the kind must be one the deployment configured, and no `config` key selects a program |
| A35 | A caller cannot choose where the service writes through the API | create a `local_notify` channel whose `config.path` is an absolute path, a path containing a separator, a name containing `..`, or a symlink to a file outside the log directory | every case is rejected at channel creation with a reason naming `config.path`; no file outside the deployment-configured log directory is created or modified |
| A36 | A channel can trigger a deployment-owned script, and a caller still cannot name a program | place an executable script in the directory `EVENT_HUB_SCRIPT_DIR` names, create a `script` channel naming only its bare file name, submit an event a matching label rule labels, and then try channels naming an absolute path, a path with a separator, a `..`, a symlink, a missing file, and a non-executable file | the event is delivered by running the script, the script receives the delivery on stdin and the `EVENT_HUB_*` variables, exit status 0 reaches `delivered` with `result_status=success` and the script's stdout in `result`, a non-zero status reaches `dead` with `result_status=failure`, the status and diagnostics tail in `last_error`, and the script's stdout in `result`, and every bad name is rejected at channel creation with code `1007` |
| A47 | A channel can send mail through the deployment's mailbox account, and a caller can neither choose the account nor store a credential | start a loopback SMTP server, configure the email adaptor's environment (`EVENT_HUB_EMAIL_SMTP_HOST`, `EVENT_HUB_EMAIL_SMTP_PORT`, `EVENT_HUB_EMAIL_USERNAME`, `EVENT_HUB_EMAIL_PASSWORD`, `EVENT_HUB_EMAIL_FROM`, `EVENT_HUB_EMAIL_TLS`), create an `email` channel with `config.to`, `config.subject`, and `config.body`, submit an event a matching label rule labels, and then try channels whose `config` names an SMTP host, a username, or a password, and channels whose `config.to` or `config.subject` carries a line break | the message arrives at the loopback server with the configured sender, the channel's recipients, subject, and body, and the delivery reaches `delivered` with `result_status=success`; a 5xx reply reaches `dead` with `result_status=failure` and the reply in `last_error`, a 4xx reply or a timeout stays `pending` and is retried; every account-naming key is rejected at channel creation with code `1007`, and a line break in `to` or `subject` is rejected the same way; the account password never appears in `last_error` |

### Group A-8: Web dashboard

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| A37 | `GET /ui/` serves a read-only dashboard from the dedicated `web/` project | start the service and request the page | 200 with the dashboard HTML |
| A38 | The dashboard shows signal rules, label rules, policies (action rules), events with tags, and policy trigger status (deliveries) | seed one record of each kind and load the page | every panel is populated from its matching Event Hub API |
| A39 | The dashboard supports event, delivery, and free-text rule/policy queries | apply each filter and inspect requests and rows | supported filters are sent to the API; rule and policy text filters are applied in the browser |
| A40 | Visible data refreshes every five seconds without a page reload | observe requests across two refresh intervals | each data endpoint is requested again and the last-refresh indicator advances |
| A41 | The dashboard has no direct database access | inspect all files under `web/` and exercise the page | it contains no SQLite client or database path and makes only Event Hub HTTP API requests |
| A42 | The dashboard reuses the caller identity the operator entered, without inventing one | open the page with an empty browser store, type an identity (without blurring first), reload, and confirm the panels load; then clear the store and reload | the typed identity is remembered and reused on reload with no retyping; an empty identity loads no data and the page states that an identity is required |
| A43 | The event source, type, and tag filters are dropdowns filled from the stored events, not free-text inputs | open the page with an identity and inspect the three filter controls and the requests made | each control is a dropdown whose options are the distinct values returned by `GET /v1/events/facets`, and choosing one sends the matching list filter |
| A44 | An event's full content, including its payload, can be viewed on the page | click the Detail action on an event row | the page requests `GET /v1/events/{id}` and shows the full record with its `data` payload formatted in a modal dialog over the page, closed by its Close button, Escape, or a click on the backdrop |
| A45 | The caller identity is a dropdown when the deployment configured candidate identities | configure `EVENT_HUB_DASHBOARD_IDENTITIES`, open the page, and inspect the identity control and the request made | the control is a dropdown whose options are the configured identities from `GET /ui/identities.json`; choosing one sends it as `x-external-user-id` and remembers it; with no configured list the free-text field stays |
| A46 | The dashboard shows the outcome of each delivery and filters by it | produce one successful and one failed delivery, open the page with an identity, and choose each option of the result filter | each delivery row shows its outcome badge and its result content, and choosing `success` or `failure` sends `result_status` to `GET /v1/deliveries` and narrows the rows to that outcome |

### Group B: reliability

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| B1 | A webhook delivery that meets 5xx retries with backoff, is marked `dead` past the limit, and never loses the event itself | the receiver returns 500 every time | the attempt count matches the configuration, the final status is `dead`, and the event is still queryable |
| B2 | When the configured database is unavailable the intake endpoint returns 503 and never 200 | stop the database (stop PostgreSQL, or point the SQLite DSN at an unwritable path), then submit an event | 503, and no "success" response |
| B3 | A stored event cannot be modified, and only status changes may be appended | inspect the endpoint set and the status change records | no endpoint modifies event content; a status change produces a separate record |
| B4 | Audit write failure behaves per D-1: fail-closed by default, configurable to allow | submit under both configurations while the configured database is unavailable | fail-closed returns 503; allow mode returns success and logs a degraded-mode entry |

### Group C: security

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| C1 | A request without `x-external-user-id` is rejected | a bare request | 401 |
| C2 | An empty or whitespace-only `x-external-user-id` counts as missing | send `"   "` | 401 |
| C3 | The service offers no administrator endpoint and reads no `DATA_HUB_ADMIN_API_KEY` | inspect the route set and the configuration keys | no admin route exists, and the configuration does not reference that variable |
| C4 | Fields marked sensitive in an event payload are redacted on query | submit an event with sensitive fields, then query it | the response carries the redacted value |
| C5 | Identity expresses access and management permission only and takes no part in any data semantics | submit the identical event (same `source` and `id`) under two different `x-external-user-id` values | the stored result and the labels are identical, and identity appears in no stored field, label, or delivery record |

### Group D: operability

| ID | Criterion | How to verify | Expected |
|---|---|---|---|
| D1 | `GET /healthz` needs no authentication and reports the service and database status | a bare request | 200, including the database status |
| D2 | `GET /metrics` emits the Prometheus format and includes the event intake counter | request it and inspect the output | it contains `event_hub_events_received_total` |
| D3 | A missing database is created automatically, and the schema is initialised automatically | drop the database, then start the service | the database and tables are created automatically |
| D4 | Configuration precedence is env, then `.env.local`, then `.env`, then the default | set different values in all three places | the env value takes effect |
| D5 | Stored events older than the retention window are removed together with their labels and deliveries, and an event with a `pending` delivery is kept until that delivery reaches a terminal status | start the service with a short `EVENT_HUB_RETENTION_DAYS`, store one old event with a delivered delivery and one old event with a pending delivery, then wait for a sweep | the first event and its labels and deliveries are gone, the second event is still queryable, and `event_hub_events_deleted_total` increased by the number removed |

### Group E: deliverables

| ID | Criterion |
|---|---|
| E1 | `docs/API.md` covers every endpoint, and examples use the `GET api/v1/xxx` form rather than `curl` |
| E2 | `skills/` holds exactly one skill, `event-hub-user`, covering every API capability (there is no administrator role, hence no administrator skill) |
| E3 | `tests/integration/` is written in Python and covers every item in group A |
| E4 | `Makefile` provides `build`, `test`, `run`, and `lint` |
| E5 | `ports.md` is updated and records 8005 |
| E6 | Unit test coverage is at least 73% |
| E7 | The service is written in Go, and `CGO_ENABLED=0 go build` succeeds and produces an executable |
| E8 | Exactly one migration file, `001_initial_schema.sql`, exists; it is compiled into the binary, and no migration file is read from disk at runtime |

### Group F: explicitly not built

The MVP does not implement the following. **If any of it appears in the MVP, scope has run away and acceptance fails.**

| ID | Not built | Reason |
|---|---|---|
| F2 | WeChat and DingTalk channels | this version ships `webhook`, `local_notify`, `script`, and `email`; chat channel breadth comes later through Apprise, Alertmanager, or a deployment script |
| F3 | Event hash chain and tamper-evident storage | the compliance requirement is unconfirmed, so it is not built yet |
| F4 | Multi-tenant isolation and permission policy | per D-4 identity is not persisted, and every caller in the MVP shares one event pool; `x-external-user-id` is only a reservation for a future external account and permission system |
| F5 | HA, clustering, and leader election | a single instance is enough to verify the chain |
| F6 | Event replay | not required for the MVP |
| F7 | CEL expression rules | the MVP uses JSON conditions, and CEL is a later upgrade path |
| F8 | Alert silencing, inhibition, and grouping | that is Alertmanager's job, and the MVP does not rebuild it |
| F9 | Behaviour kinds other than notification built in | the action rule selects a channel and nothing else. Automatic rollback, automatic blocking, and ticket creation each need their own adaptor and acceptance items, so each is a product decision; the `script` kind lets a deployment supply such a behaviour without changing the service, and the four shipped kinds are all notifications |
| F10 | A caller-supplied script or an arbitrary caller-supplied URL as a behaviour | allowing either turns the service into a remote code execution entry point or a general HTTP client that can probe an internal network. A kind is performed by an adaptor binary the deployment configured, and no API field can name a binary, so neither is reachable. The `script` kind runs only a deployment-owned file inside `EVENT_HUB_SCRIPT_DIR`, named by a bare file name with no separator or `..`, and a caller still cannot name a program |

## How acceptance is executed

- After each criterion is executed, record the command, the actual output, and pass or fail.
- Groups A and B must pass in full.
- Groups C and D must pass in full.
- Group E is checked item by item for file existence and content.
- Group F is confirmed by inspecting the code and the endpoint set.
- Any single failure fails acceptance as a whole; after a repair, rerun that item and the affected regression items.

## Delivery rhythm

After every step the service is runnable and verifiable, so results are visible before the end.

| Step | Content | Standards covered |
|---|---|---|
| 1 | Skeleton: project structure, configuration loading, automatic database and schema creation, healthz | D1, D3, D4, E7, E8 |
| 2 | Event intake and storage | A1-A4, B2, B3, B4 |
| 3 | Signal rules | A5-A8 |
| 4 | Label rules and label query | A9-A20 |
| 5 | Action rules and delivery | A21-A25, B1 |
| 6 | Event query, security, and operability | A26-A27, C1-C4, D2 |
| 7 | Deliverables | E1-E6 |

Once step 1 is done the service starts and answers healthz; once step 2 is done events can be submitted and queried; once step 4 is done events can be retrieved by label.

## Principle-layer documents

`docs/PRD.md` and `docs/Contract.md` are complete and, together with this document, form the acceptance basis: the PRD defines requirements and scope, Contract defines boundaries and invariants, and this document defines the executable acceptance items.

The following documents are completed before the corresponding step begins and do not block the current skeleton work:

- `docs/API.md`: endpoint detail, completed before step 2 begins.
- `docs/Environment_Variables.md`: configuration keys, updated when step 1 completes.
