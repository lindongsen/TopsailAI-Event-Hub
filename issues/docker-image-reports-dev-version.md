---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# The container image reports `version: "dev"` because the Dockerfile injects no version

## Symptom

`GET /healthz` on the deployed container returns
`{"status":"ok","version":"dev","database":"ok"}` although `VERSION` holds
`0.1.2`. The host binary produced by `make build` reports `0.1.2` from the same
commit, so the image is the only artifact that loses the version.

## Reproduction

```text
make build                     # bin/event_hub reports 0.1.2 on /healthz
docker build -f deploy/Dockerfile -t event-hub:<tag> .
docker run ... event-hub:<tag> # /healthz reports "dev"
```

## Root cause

`deploy/Dockerfile` builds the service with a bare linker flag set:

```dockerfile
RUN go build -trimpath -ldflags="-s -w" -o /out/event_hub ./cmd
```

It never passes `-X event_hub/src/routes.Version=<base version>`, which the
`Makefile` `build` target does. `src/routes/router.go` keeps `Version = "dev"` as
the source default, so an image that skips the flag reports that default.

## Impact

The version contract says the binary reports the product version from `VERSION`
and that a build skipping the flag would report `dev`. An image therefore cannot
answer "which build is running" from `/healthz`; an operator must fall back to
comparing the binary digest or the startup log. The documented `/healthz` example
in `docs/API.md` also shows `"dev"`, so the gap is currently invisible in the
documentation.

## Suggested resolution

Add a build argument carrying the base version and pass it as the linker flag,
for example `ARG BASE_VERSION` plus
`-ldflags="-s -w -X event_hub/src/routes.Version=${BASE_VERSION}"`, and supply it
from `scripts/version.sh base` in the build command documented in
`deploy/DEPLOYMENT.md` and the runbooks. Two decision points have to be settled
first: whether the image build reads `VERSION` from the build context instead of
a build argument, and whether the rebuild is part of the next release or a
standalone change.
