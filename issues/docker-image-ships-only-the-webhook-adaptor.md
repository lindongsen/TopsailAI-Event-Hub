---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# The container image ships only the webhook adaptor, so `local_notify` and `script` channels are rejected

## Symptom

A deployment running the image built from `deploy/Dockerfile` can create a
`webhook` channel but not a `local_notify` or a `script` channel: the service
resolves a channel kind to a binary named `event-hub-adaptor-<kind>` in its own
directory, and the image contains only `event-hub-adaptor-webhook`.

## Root cause

`deploy/Dockerfile` builds one adaptor module and copies one binary:

```dockerfile
RUN mkdir -p /out/adaptors \
    && cd adaptors/webhook && go build ... -o /out/adaptors/event-hub-adaptor-webhook ./cmd/...
COPY --from=builder /out/adaptors/event-hub-adaptor-webhook /app/event-hub-adaptor-webhook
```

`local_notify` and `script` are shipped kinds in `src/adaptors/registry.go` and
in the `Makefile` `ADAPTOR_KINDS` list, so the host build produces all of them
while the image produces one. The Dockerfile comment already states the
consequence ("an image without them starts cleanly and then rejects every
channel of that kind"), so the gap is known and was never closed.

## Impact

Two of the shipped action kinds are unavailable in the only artifact the
deployment guide tells an operator to build. A `local_notify` or `script`
channel created against the image is rejected at channel creation, and the
operator has no signal that the image, not the request, is at fault.

## Suggested resolution

Build and copy every kind in `ADAPTOR_KINDS` in the image, keeping the list in
one place so a new kind cannot be added to the host build and forgotten in the
image. The `email` kind was added to the Dockerfile in the same change that
introduced it; `local_notify` and `script` were not, and closing that gap is a
separate change because it cannot be verified on a host without Docker.
