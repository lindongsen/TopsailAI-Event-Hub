---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: ..
ProjectCode: EVENT_HUB
programming_language: go
---

# Deliveries list limit documented as 100/1000 but implemented as 20/100

## Symptom

`docs/API.md` states for `GET /v1/deliveries`:

> `limit` | Page size, default `100`, clamped to `1000`.

The running service returns `limit: 20` when the parameter is omitted and clamps
`limit=5000` to `100`.

## Reproduction

```text
GET /v1/deliveries
GET /v1/deliveries?limit=5000
```

Observed: `data.limit` is `20` and `100`.

## Root cause

`handlers.NewDeliveryHandler` is constructed with `cfg.DefaultListLimit` and
`cfg.MaxListLimit`, the same shared list-limit configuration the event handler
uses. Those default to `20` and `100`. The delivery handler therefore behaves
exactly like the event handler, and the document was written against an assumed
delivery-specific pair of values that no code path implements.

## Impact

A caller that trusts the document requests `limit=100` expecting the default page
size and receives a page of 20, silently truncating a backlog review. A caller that
expects a clamp at `1000` and passes `500` receives `100`.

The skill reference `skills/event-hub-user/references/api-reference.md` is a
projection of `docs/API.md`, so the wrong numbers were copied there too.

## Resolution

Correct the document rather than the code. The shared list-limit configuration is
the documented design: `EVENT_HUB_DEFAULT_LIST_LIMIT` and
`EVENT_HUB_MAX_LIST_LIMIT` govern list page size for the service, and a
delivery-only pair would be a second source of truth for one fact.

Both `docs/API.md` and the skill reference now state default `20` and clamp `100`,
and the clamp is described as silent rather than an error, which is what the code
does.

## Detection gap

The unit suite asserts the delivery handler's paging behaviour against the
configured values, so it passed. No test compared the documented numbers with the
configured ones, and the document was never exercised by a request that omitted
`limit`. The mismatch surfaced only when the skill reference was written by reading
the document and then probing the live endpoint.

## Closed

Closed on 2026-12-04. The document was corrected rather than the code, because the
shared list-limit configuration is the single source of truth for page size.

Evidence that the two sides now agree:

| Check | Result |
|---|---|
| `docs/API.md` line 1057 | states default 20 and clamp 100 |
| `skills/event-hub-user/references/api-reference.md` line 797 | the same wording |
| `GET /v1/deliveries` with no `limit` | `limit: 20`, `offset: 0` |
| `GET /v1/deliveries?limit=5000` | `code: 0`, `limit: 100`, clamped silently rather than rejected |
| `tests/integration/test_config.py` | `test_the_documented_default_page_size_is_the_one_the_service_applies` asserts the applied default equals the documented one |

The detection gap is now covered: a test compares the documented default with the
value the running service applies, so a future divergence fails a test instead of
waiting to be noticed while writing documentation.
