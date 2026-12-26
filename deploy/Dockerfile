# event_hub runtime image (event-hub)
#
# Build context MUST be the event_hub project root, so every COPY path below is
# relative to that root. Run the build from the repository root:
#
#   docker build -f deploy/Dockerfile \
#     -t event-hub:$(date -u +%Y%m%d%H%M%S) .
#
# Image tags are immutable YYYYMMDDHHMMSS timestamps. Never publish a mutable
# `latest` as the only tag; `latest` may only ever be an additional convenience
# alias.
#
# Optional build arguments:
#   --build-arg GOPROXY=https://proxy.golang.org,direct
#
# Only the paths required to compile the binary are copied (go.mod, go.sum, cmd/, src/, web/). `deploy/` is deliberately never copied, so `.env`, `.env.local` and
# `deploy/*.secrets.env` can never reach any image layer regardless of the root
# `.dockerignore` contents. Database migrations stay embedded in the binary
# (`//go:embed migrations/*.sql`); there is no runtime file read, so the image
# needs no migration directory and works identically in a container and on a
# developer machine.

# Build stage
FROM golang:1.25-alpine AS builder

ARG GOPROXY=https://proxy.golang.org,direct

ENV GOPROXY=${GOPROXY}
ENV CGO_ENABLED=0
ENV GOOS=linux

WORKDIR /src

# Module contract first so dependency download stays cached across source edits.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY src ./src
COPY web ./web

RUN go build -trimpath -ldflags="-s -w" -o /out/event_hub ./cmd

# The action adaptors are separate modules under adaptors/, each depending on the
# shared protocol module through a relative replace directive, so the whole
# adaptors subtree is copied and each kind is built from its own directory. The
# service resolves a channel kind to a binary named event-hub-adaptor-<kind> in
# its own directory; an image without them starts cleanly and then rejects every
# channel of that kind.
COPY adaptors ./adaptors
RUN mkdir -p /out/adaptors \
    && cd adaptors/webhook && go build -trimpath -ldflags="-s -w" -o /out/adaptors/event-hub-adaptor-webhook ./cmd/... \
    && cd ../email && go build -trimpath -ldflags="-s -w" -o /out/adaptors/event-hub-adaptor-email ./cmd/...

# Runtime stage
FROM alpine:3.20.2

WORKDIR /app

# ca-certificates is required for TLS to PostgreSQL and to an HTTPS webhook
# destination. The alpine:3.20.2 base image already ships it as the
# ca-certificates-bundle package (/etc/ssl/certs/ca-certificates.crt), so no
# package install is needed and the build stays offline-capable. curl is NOT
# needed: Alpine ships busybox wget, which the HEALTHCHECK below uses.
#
# The timezone is pinned with TZ rather than by copying a zoneinfo file, because
# tzdata is not installed. Go resolves TZ=UTC without a zoneinfo database, and
# every timestamp this service writes is already UTC.
ENV TZ=UTC

# Fixed non-root identity (uid/gid 1000) so a mounted volume can be chown-ed
# deterministically by an operator or by podSecurityContext in Kubernetes.
RUN addgroup -g 1000 -S app && adduser -u 1000 -S -G app app

COPY --from=builder /out/event_hub /app/event_hub
COPY --from=builder /out/adaptors/event-hub-adaptor-webhook /app/event-hub-adaptor-webhook
COPY --from=builder /out/adaptors/event-hub-adaptor-email /app/event-hub-adaptor-email

# The service writes no file by default: logs go to stdout and every record lives
# in the database. EVENT_HUB_LOG_OUTPUT=file is the only mode that needs a writable
# path, and an operator who selects it must mount one. A SQLite deployment also
# needs a mounted volume for the database file, because a container-local file is
# lost when the container is replaced.
ENV EVENT_HUB_PORT=8005
ENV EVENT_HUB_LOG_OUTPUT=stdout
ENV EVENT_HUB_LOG_LEVEL=info

RUN chown -R app:app /app

USER app

EXPOSE 8005

# busybox wget exits non-zero for 4xx/5xx, so a 503 from GET /healthz (a failing
# component) correctly marks the container unhealthy. /healthz is deliberately
# unauthenticated, so the probe needs no identity header.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null "http://127.0.0.1:${EVENT_HUB_PORT}/healthz" || exit 1

# The binary is PID 1 so SIGTERM reaches the graceful-shutdown handler directly.
# Bootstrap (database creation, then the embedded migrations) runs inside the
# server's own startup path, so there is no separate bootstrap command and no
# `|| true` fallback: a failed migration aborts the process instead of leaving a
# server running against a schema it does not understand.
ENTRYPOINT ["/app/event_hub"]
