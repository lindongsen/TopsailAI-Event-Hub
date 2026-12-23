# event_hub deployment

This document describes how to build, configure, and run the event_hub service as
a container. It covers the default topology: one container, one shared PostgreSQL.
The service is stateless apart from the database, so scaling out means running more
containers behind a load balancer, with one caveat about the delivery worker
described under "Scaling".

The service also supports SQLite, selected by `EVENT_HUB_DATABASE_DRIVER=sqlite`.
That mode is for a development checkout and a single-node install, and it is
described under "Running without PostgreSQL". It is not a substitute for PostgreSQL
when several containers share one database.

`docs/Environment_Variables.md` is the authority on every configuration key. This
document explains the deployment decisions and never restates the key table.

## What the image contains

The image is a single static binary on Alpine. It contains no migration directory,
because the migrations are embedded in the binary at compile time. That is what
makes the image work identically in a container and on a developer machine: there
is no path to mount, no working directory to get right, and no way for the image to
run a schema older than the code it ships.

The build stage copies only `go.mod`, `go.sum`, `cmd/`, and `src/`. `deploy/` is
never copied, so `.env`, `.env.local`, and `deploy/*.secrets.env` cannot reach any
image layer regardless of what the root `.dockerignore` says.

The container runs as uid/gid 1000, not root. The service writes no file by
default: logs go to stdout and every record lives in the database. Only
`EVENT_HUB_LOG_OUTPUT=file` needs a writable path, and an operator who selects that
mode must mount one.

## Build the image

Run from the repository root, because the build context must be that
root:

```
docker build -f deploy/Dockerfile -t event-hub:$(date -u +%Y%m%d%H%M%S) .
```

Tags are immutable `YYYYMMDDHHMMSS` timestamps. A mutable `latest` may exist as an
additional convenience alias but must never be the only tag, because a tag that
moves makes "which code is running" unanswerable.

## Configure

Copy the template and set the required value:

```
cp deploy/event_hub.secrets.env.example deploy/event_hub.secrets.env
chmod 600 deploy/event_hub.secrets.env
```

`EVENT_HUB_DATABASE_DSN` is the only required key. `EVENT_HUB_DATABASE_DRIVER`
selects the engine and defaults to `postgres`, so a PostgreSQL deployment needs no
change. For PostgreSQL, the database name inside the DSN is replaced with the fixed
constant `event_hub` during startup, so the `dbname` in the DSN is not authoritative;
every other setting, including `sslmode`, is preserved.

In key/value DSN form, omit an empty password or write `password=''`. Never leave a
space immediately after `password=` before another parameter: the driver then reads
the next parameter as part of the password and silently drops `dbname`, and the
client falls back to the default database `postgres`. The service would then run
against the wrong database while reporting success.

The compose file declares `env_file` as `required: true`, so a missing secrets file
fails fast with a clear message instead of starting with an empty DSN.

## Running without PostgreSQL

Setting `EVENT_HUB_DATABASE_DRIVER=sqlite` removes the PostgreSQL dependency. The
DSN becomes a file path, a `file:` URI, or `:memory:`:

```dotenv
EVENT_HUB_DATABASE_DRIVER=sqlite
EVENT_HUB_DATABASE_DSN=/var/lib/event_hub/event_hub.db
```

Bootstrap creates the parent directory when it is absent and the file is created on
first connect, so there is no database to pre-create and no maintenance connection.
The service appends `_pragma=foreign_keys(1)`, `_pragma=busy_timeout(5000)`,
`_pragma=journal_mode(WAL)`, and `_txlock=immediate`; a DSN that already sets
`_pragma=` or `_txlock=` keeps the caller's settings.

`:memory:` is accepted by the service: bootstrap applies the migrations on the
connection pool the service keeps, so the schema lives as long as the process does.
It is not a deployment option, though. The data disappears when the process exits,
and the standalone `Migrate` entry point rejects an in-memory DSN outright, because
it opens and closes its own connection and would leave an empty database behind.
Use a file-backed DSN for anything that must survive a restart.

Two consequences matter for a container. First, the database is a file, so it must
live on a mounted volume; a container-local file is lost when the container is
replaced. Second, the pool is one connection and the delivery claim omits
`FOR UPDATE SKIP LOCKED`, because SQLite has a single writer. That is correct for one
container and wrong for several: do not scale a SQLite deployment horizontally.

The image needs no extra package for this mode. The SQLite driver is pure Go, so the
static binary built with `CGO_ENABLED=0` already contains it.

## Start

PostgreSQL is external middleware that this repository does not orchestrate.
`depends_on` cannot cross compose files, so start in this order:

1. Start the PostgreSQL instance this service connects to.
2. Wait until it is healthy:

   ```
   docker inspect --format '{{.State.Health.Status}}' <postgres-container>
   ```

3. Start this project from `deploy/`:

   ```
   docker compose up -d
   ```

Stop in reverse order: this project first, then the PostgreSQL project. A
`docker compose down` in one project never affects the other.

The application database `event_hub` is created idempotently during the
server's own startup, together with the embedded migrations. This compose file
never creates the database itself and never pre-creates it in the middleware.

## Networking

The compose file attaches the container to an existing external network whose name
comes from `EVENT_HUB_DOCKER_NETWORK`. No subnet and no static address are declared,
because a fixed address belongs to one host's topology and collides on any other.
Create the network once per host when it does not exist:

```
docker network create <name>
export EVENT_HUB_DOCKER_NETWORK=<name>
```

The image tag has no default either, so an unset `EVENT_HUB_IMAGE_TAG` fails the
compose run rather than silently pulling something else:

```
export EVENT_HUB_IMAGE_TAG=<the tag built above>
```

## Verify

The health endpoint is unauthenticated on purpose, so a probe needs no identity
header:

```
GET /healthz
```

A healthy response reports `code: 0` with `data.status`, `data.version`, and
`data.database` all present. A failing database reports a non-zero code and a 503,
which is what makes the container healthcheck meaningful: busybox `wget` exits
non-zero on 4xx and 5xx, so the container is marked unhealthy rather than merely
logging a problem.

Startup logs three lines in order: `database migrations completed` with the applied
and total counts, `delivery worker started` with the poll interval, and
`http server listening` with the bind address. A container that never prints the
third line never became ready, and the first two lines say which step it reached.

`GET /metrics` is also unauthenticated and exposes counters for events received by
intake path and deliveries by terminal status. It is a plain text exposition, not a
Prometheus client library, so it can be scraped but the service carries no
dependency on a metrics registry.

## Scaling

The service is stateless apart from the database, so more containers behind a load
balancer increase intake capacity without coordination. This applies to a PostgreSQL
deployment; a SQLite deployment is single-container by design, because the file has
one writer and the claim query relies on that instead of row locking.

The delivery worker is the exception. Each container runs one worker that claims
pending deliveries from the shared table, so two containers do not duplicate a
delivery: the claim is a conditional update, and a row already claimed is not
claimed again. What two workers do change is the retry timing, because each worker
polls on its own interval. That is acceptable for the MVP and is the reason the
worker is in-process rather than a separate deployment: one container owns the
queue, and the retry schedule stays predictable.

## Failure behaviour

A failed migration aborts the process. There is no `|| true` fallback, because a
server running against a schema it does not understand corrupts data quietly, which
is worse than a container that refuses to start.

A delivery that exhausts its attempt budget becomes `dead` and is kept, not deleted.
The row is the evidence that the notification never arrived; deleting it would make
a lost notification indistinguishable from one that was never planned.

An audit record that cannot be persisted refuses the operation by default
(`EVENT_HUB_AUDIT_WRITE_FAIL_CLOSED=true`). A discarded audit record is a silent
loss of the evidence that the operation happened, so the default fails closed.

## Retention

The event store is bounded by a retention sweep that runs inside the service
process. `EVENT_HUB_RETENTION_DAYS` (default 30) sets the window, measured against
an event's `create_at_ms`; `EVENT_HUB_RETENTION_INTERVAL_MS` (default one hour)
sets how often the sweep runs; `EVENT_HUB_RETENTION_BATCH_SIZE` (default 500)
bounds how many events one delete transaction removes. All three must be positive,
and there is no "keep forever" value, because an event store that only grows is
the defect the sweep exists to prevent.

An event that still has a `pending` delivery is skipped by the sweep, so a planned
notification is never discarded before it has been attempted; a later sweep
removes it once the delivery reaches a terminal status. The removed count is
exposed as `event_hub_events_deleted_total` on `/metrics`, so an operator can see
that the sweep is actually running. A sweep failure is logged and retried on the
next interval rather than terminating the process.

A deployment that needs a longer window raises `EVENT_HUB_RETENTION_DAYS`; it does
not disable the sweep.

## What this deployment does not include

There is no admin role. Every request is authenticated by the `x-external-user-id`
header, and no admin API key is referenced anywhere in the deployment files. A
deployment that needs administrative access to the database uses the database's own
credentials, not an API role.

There is no separate worker deployment, no leader election, and no message broker.
The service reads and writes its database directly, and the delivery queue is a table.
