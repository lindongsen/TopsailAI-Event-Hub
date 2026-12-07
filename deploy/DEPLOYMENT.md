# event_hub deployment

This document describes how to build, configure, and run the event_hub service as
a container. It covers one topology: one container, one shared PostgreSQL. The
service is stateless apart from the database, so scaling out means running more
containers behind a load balancer, with one caveat about the delivery worker
described under "Scaling".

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
default: logs go to stdout and every record lives in PostgreSQL. Only
`EVENT_HUB_LOG_OUTPUT=file` needs a writable path, and an operator who selects that
mode must mount one.

## Build the image

Run from the `event_hub/` project root, because the build context must be that
root:

```
docker build -f deploy/Dockerfile -t data-hub-event-hub:$(date -u +%Y%m%d%H%M%S) .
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

`EVENT_HUB_DATABASE_DSN` is the only required key. The database name inside it is
replaced with the fixed constant `data_hub_event_hub` during startup, so the
`dbname` in the DSN is not authoritative; every other setting, including
`sslmode`, is preserved.

In key/value DSN form, omit an empty password or write `password=''`. Never leave a
space immediately after `password=` before another parameter: the driver then reads
the next parameter as part of the password and silently drops `dbname`, and the
client falls back to the default database `postgres`. The service would then run
against the wrong database while reporting success.

The compose file declares `env_file` as `required: true`, so a missing secrets file
fails fast with a clear message instead of starting with an empty DSN.

## Start

PostgreSQL is shared middleware with its own compose project at the repository root
`deploy/postgres/`. `depends_on` cannot cross compose files, so start in this order:

1. Start the shared PostgreSQL project from the repository root `deploy/postgres/`.
2. Wait until it is healthy:

   ```
   docker inspect --format '{{.State.Health.Status}}' data-hub-postgres
   ```

3. Start this project from `event_hub/deploy/`:

   ```
   docker compose up -d
   ```

Stop in reverse order: this project first, then the PostgreSQL project. A
`docker compose down` in one project never affects the other.

The application database `data_hub_event_hub` is created idempotently during the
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

The service is stateless apart from PostgreSQL, so more containers behind a load
balancer increase intake capacity without coordination.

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

## What this deployment does not include

There is no admin role. Every request is authenticated by the `x-external-user-id`
header, and no admin API key is referenced anywhere in the deployment files. A
deployment that needs administrative access to the database uses the database's own
credentials, not an API role.

There is no separate worker deployment, no leader election, and no message broker.
The service reads and writes PostgreSQL directly, and the delivery queue is a table.
