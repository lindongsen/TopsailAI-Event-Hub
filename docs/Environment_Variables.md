---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# Environment Variables

This document is the runtime configuration reference for `event_hub`. The authoritative implementation is `src/config/config.go`; every default and validation rule below is derived from `DefaultConfig`, `applyEnv`, and `Validate` rather than from a design proposal.

## Loading precedence

The supported precedence, from highest to lowest, is:

1. Process environment variables
2. `.env.local` in the startup directory
3. `.env` in the startup directory
4. Built-in defaults from `DefaultConfig`

Process environment values remain authoritative over both dotenv files. The dotenv files are loaded in descending priority order because the loader never overrides a key that is already set; loading `.env` first would let it shadow `.env.local`.

Empty environment values are treated as unset. Invalid integer or boolean text falls back to the current default before validation. Positive-value and cross-field constraints are then enforced by `Validate`, which refuses to start the service.

## Core service and database

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_PORT` | No | `8005` | HTTP listener port. Valid range is `0` through `65535`. |
| `EVENT_HUB_HOST` | No | Empty | HTTP bind address. An empty value binds all interfaces. |
| `EVENT_HUB_DATABASE_DRIVER` | No | `postgres` | SQL engine to use. Accepted values are exactly `postgres` and `sqlite`, matched case-insensitively; any other value refuses startup rather than failing on the first query. |
| `EVENT_HUB_DATABASE_DSN` | Yes | `host=127.0.0.1 port=5432 user=event_hub dbname=event_hub sslmode=disable` | Connection target. Its meaning depends on `EVENT_HUB_DATABASE_DRIVER`. **PostgreSQL:** a connection string; the database name is replaced with the fixed constant `event_hub` during bootstrap, so the `dbname` here is not authoritative, and every other setting including `sslmode` is preserved. In key/value form, omit an empty password or use `password=''`; never place a space immediately after `password=` before another parameter. **SQLite:** a file path such as `/var/lib/event_hub/event_hub.db`, or a `file:` URI, or `:memory:`. The parent directory is created when absent. The service appends `_pragma=foreign_keys(1)`, `_pragma=busy_timeout(5000)`, `_pragma=journal_mode(WAL)`, and `_txlock=immediate`; if the DSN already sets `_pragma=` or `_txlock=`, the caller's settings are used unchanged. **`:memory:`** is supported by the service: bootstrap migrates on the connection pool the service keeps, so the schema survives for the process lifetime. It is rejected by the standalone `Migrate` entry point, which opens and closes its own connection and would therefore discard the database, and it is unsuitable for production because all data is lost when the process exits. |
| `EVENT_HUB_SHUTDOWN_TIMEOUT_SECONDS` | No | `10` | Grace period for in-flight requests during shutdown. Must be positive. |

## Choosing an engine

`EVENT_HUB_DATABASE_DRIVER` selects the engine; the default is PostgreSQL, so an
existing deployment needs no change. The two engines differ in what bootstrap does
and in how concurrency is handled, and both differences are automatic:

| Aspect | `postgres` | `sqlite` |
|---|---|---|
| Bootstrap | Connects to the `postgres` maintenance database and creates `event_hub` when absent. | Creates the parent directory of the file when absent; the file itself is created on first connect. |
| Pool | 25 open connections, 5 idle, one-hour lifetime. | One connection, so writers are serialized instead of failing with `SQLITE_BUSY`. |
| Row locking | `FOR UPDATE SKIP LOCKED` lets several workers claim deliveries in parallel. | The single-writer transaction replaces row locking; the claim query omits the clause. |
| Pragmas | Not applicable. | `foreign_keys`, `busy_timeout`, `journal_mode(WAL)`, and `_txlock=immediate` are appended to the DSN. |

SQLite is intended for a development checkout and a single-node install. It is not a
substitute for PostgreSQL where several service instances share one database: the
single-writer design assumes one process owns the file.

Example SQLite configuration:

```dotenv
EVENT_HUB_DATABASE_DRIVER=sqlite
EVENT_HUB_DATABASE_DSN=/var/lib/event_hub/event_hub.db
```

## Audit behaviour

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED` | No | `true` | Behaviour when an audit record cannot be persisted. `true` refuses the operation instead of discarding the record. `false` allows the operation and logs the degradation at warning level. |

## Query limits

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_DEFAULT_LIST_LIMIT` | No | `20` | Page size used when a caller omits `limit`. Must be positive and must not exceed `EVENT_HUB_MAX_LIST_LIMIT`. |
| `EVENT_HUB_MAX_LIST_LIMIT` | No | `100` | Upper bound accepted for a caller-supplied `limit`. Must be positive. |

## Delivery

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_DELIVERY_MAX_ATTEMPTS` | No | `5` | Attempt budget for one delivery. A row that reaches the budget becomes `dead` and is kept as evidence that the notification was never delivered. Must be positive. |
| `EVENT_HUB_DELIVERY_BACKOFF_BASE_MS` | No | `1000` | Wait before the second attempt in milliseconds. Later attempts double the wait. Must be positive. |
| `EVENT_HUB_DELIVERY_TIMEOUT_SECONDS` | No | `10` | Upper bound for one action attempt. A destination that accepts the connection and then stalls must not hold a worker slot forever. The budget bounds the adaptor process as well, because it belongs to the deployment rather than to one transport. Must be positive. |
| `EVENT_HUB_DELIVERY_POLL_INTERVAL_MS` | No | `1000` | How often the worker looks for pending deliveries, in milliseconds. Must be positive. |
| `EVENT_HUB_ACTION_ADAPTOR_MANIFEST` | No | Empty | Path to a JSON document mapping a channel kind to the adaptor binary that performs it, for example `{"webhook": "/opt/bin/event-hub-adaptor-webhook"}`. This is deployment configuration and never an API field: a kind-to-binary mapping a request could set would make the service a remote-code-execution entry point. Only the process owner can write the file. When empty, each shipped kind is resolved to `event-hub-adaptor-<kind>` next to the service binary and then on `PATH`, so a plain build needs no configuration. A kind named here overrides the default resolution. An unparseable document or a kind with no binary is reported as a startup warning rather than refusing startup, so one missing optional binary cannot take down a working deployment; channels of that kind are rejected at creation and at delivery. |

The worker runs inside the service process and is stopped through the same shutdown path as the HTTP server, so a restart leaves no orphan process behind.

Each action is performed by an external adaptor process, one child per action,
driven over stdin and stdout. The child runs in its own process group and the
whole group is killed once the response is read or the attempt times out, so an
adaptor that spawns its own helpers cannot leave an orphan behind. See
`Contract.md` seam S-07 for the boundary and `docs/API.md` for the channel kinds.

## Retention

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_RETENTION_DAYS` | No | `30` | How long a stored event is kept, in days. An event whose `create_at_ms` is older than this window is removed by the retention sweep together with its labels and deliveries. Must be positive; there is no "keep forever" value, because unbounded growth is the failure the sweep exists to prevent. |
| `EVENT_HUB_RETENTION_INTERVAL_MS` | No | `3600000` | How often the retention sweep runs, in milliseconds. Must be positive. |
| `EVENT_HUB_RETENTION_BATCH_SIZE` | No | `500` | Upper bound on how many events one delete transaction removes, so a large backlog is drained in bounded steps instead of one long transaction that holds the write lock. Must be positive. |

The sweep runs inside the service process on its own worker and is stopped through the same shutdown path as the HTTP server. An event that still has a `pending` delivery is skipped by the sweep: its action has not been attempted yet, and removing the event would silently discard a planned notification. Such an event is picked up by a later sweep once its delivery reaches a terminal status.

## Action adaptor configuration

Each adaptor is an independent program with its own configuration. The variables
below are read by the adaptor process, not by the service, so they belong to the
deployment that installs the adaptor.

| Variable | Adaptor | Required | Default | Description |
|---|---|---|---|---|
| `EVENT_HUB_LOCAL_NOTIFY_LOG_DIR` | `local_notify` | No | `/tmp` | Directory the `log` notifier appends to. Must be an absolute path; a relative value refuses startup, because a relative directory would resolve against whatever working directory the service happened to start with. A channel may only choose a file name inside this directory, never the directory itself: a channel that could name a path would let any caller with channel-create permission append chosen text to any file the service can write. See the project issue `local-notify-caller-controlled-log-path`. |
| `EVENT_HUB_SCRIPT_DIR` | `script` | No | `/tmp/event_hub_scripts` | Directory the `script` adaptor looks for channel-named scripts in. Must be an absolute path; a relative value refuses startup, because a relative directory would resolve against whatever working directory the adaptor happened to start with. A channel may only choose a bare file name inside this directory, never a path: a channel that could name a path would let any caller with channel-create permission run any program the service can run. The directory itself is created by the deployment and holds only scripts the deployment placed there; a channel naming a file that is missing, not executable, a symlink, an absolute path, a path containing a separator, or a name containing `..` is rejected at channel creation. |
| `EVENT_HUB_EMAIL_SMTP_HOST` | `email` | Yes | Empty | Host name of the SMTP server the mailbox account lives on. A missing or empty value refuses adaptor startup, because a mail sender that starts without an account fails at the first delivery, when the notification that mattered is already late. A channel can never set this: the account belongs to the deployment, and a channel that could name a host would let any caller with channel-create permission send mail through an account of its choosing. |
| `EVENT_HUB_EMAIL_SMTP_PORT` | `email` | No | `587` | Port of the SMTP server. Must be an integer from 1 to 65535; anything else refuses startup. 587 is the submission port that starts in plaintext and upgrades with STARTTLS, and 465 is the implicit-TLS port. |
| `EVENT_HUB_EMAIL_USERNAME` | `email` | No | Empty | Account name used to authenticate. An empty value selects an unauthenticated relay, which is what a loopback test server offers. When set, the adaptor authenticates with `AUTH PLAIN`. |
| `EVENT_HUB_EMAIL_PASSWORD` | `email` | Conditional | Empty | Password or authorization code of the account. Required when `EVENT_HUB_EMAIL_USERNAME` is set, and refused when it is set without a username. It is never logged, never placed in a response reason, and scrubbed to `***` if a server quotes it back in a diagnostic. |
| `EVENT_HUB_EMAIL_FROM` | `email` | Yes | Empty | Sender address placed in the `From` header and the SMTP envelope. A missing or empty value refuses startup. A value carrying a line break is rejected, because it becomes a header and an envelope command. |
| `EVENT_HUB_EMAIL_TLS` | `email` | No | `starttls` | Accepted values are exactly `starttls`, `tls`, and `none`. `starttls` connects in plaintext and upgrades, and a server that offers no STARTTLS is a permanent failure rather than a silent downgrade. `tls` connects over TLS from the first byte. `none` sends in plaintext and is accepted only for a loopback host, because a credential sent in plaintext to another host is readable by anything on the path. |

## Logging

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_LOG_LEVEL` | No | `info` | Accepted values are exactly `debug`, `info`, `warn`, `error`. |
| `EVENT_HUB_LOG_OUTPUT` | No | `stdout` | Accepted values are exactly `stdout` and `file`. |
| `EVENT_HUB_LOG_FILE_PATH` | Conditional | Empty | Required when `EVENT_HUB_LOG_OUTPUT=file`. |
| `EVENT_HUB_LOG_MAX_SIZE_MB` | No | `100` | Size in megabytes that triggers rotation. Must be positive. |
| `EVENT_HUB_LOG_MAX_BACKUPS` | No | `10` | Number of rotated files retained. Must be positive. |
| `EVENT_HUB_LOG_MAX_AGE_DAYS` | No | `30` | Maximum age in days of a rotated file. Must be positive. |

Rotation is implemented in application code through a portable library, so it never depends on an operating-system tool such as `logrotate`. Rotated files are compressed.

## Payload redaction

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_REDACT_FIELDS` | No | Empty | Comma-separated field names added to the built-in redaction list. It extends the default list and never replaces it, so a deployment cannot remove a baseline field. Names are matched case-insensitively at any depth inside the payload. |

The built-in list is `password`, `passwd`, `secret`, `client_secret`, `token`, `access_token`, `refresh_token`, `api_key`, `apikey`, `authorization`, `cookie`, `set-cookie`, `private_key`, `credential`, `credentials`, `session_key`. A matched value is replaced with `***` in responses only; the stored payload keeps the original value.

## Web dashboard

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_DASHBOARD_IDENTITIES` | No | Empty | Comma-separated caller identities the dashboard offers as a dropdown, served at `GET /ui/identities.json`. The service stores no identity, so this list is deployment configuration rather than stored data. An empty list keeps the dashboard's free-text identity field. |

## Test-only variables

| Variable | Required | Default | Description |
|---|---|---|---|
| `EVENT_HUB_TEST_DATABASE_DRIVER` | No | `EVENT_HUB_DATABASE_DRIVER`, else `postgres` | Used only by the Go unit suite and the Python integration/BDD suites to select the engine they inspect. Accepts `postgres` or `sqlite`. It is never read by the service. |
| `EVENT_HUB_TEST_DATABASE_DSN` | No | `EVENT_HUB_DATABASE_DSN`, else the default DSN above | Used only by the test suites to reach the database the service uses. It is never read by the service. |

## Variables this service does not read

`event_hub` deliberately reads no admin credential. There is no `DATA_HUB_ADMIN_API_KEY` support, no bearer authentication, and no admin role, so an operator cannot accidentally enable an administrative surface that the contract does not define.
