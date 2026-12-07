---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: ..
ProjectCode: EVENT_HUB
programming_language: go
---

# A field type error is reported as "body must be a JSON object"

## Symptom

`POST /v1/label-rules` returns the same message for two different failures:

```text
{"code":1001,"message":"malformed label rule body: body must be a JSON object",...}
```

The message is returned when the body is genuinely not an object, and also when the
body is a well-formed object whose `labels` field has the wrong type.

## Reproduction

Three requests, all answered with the identical message:

```text
POST /v1/label-rules   {"name":"probe-array","labels":["risk=high"],"conditions":[]}
POST /v1/label-rules   []
POST /v1/label-rules   {"name":"probe-str","labels":"risk=high","conditions":[]}
```

The first and second bodies are not objects, so the message is accurate. The third
body is an object; only `labels` is a string where an object is expected, and the
message still claims the body is not an object.

## Root cause

`parseLabelRule` in `src/services/label_service.go` decodes the raw body into a
typed struct:

```go
var request labelRuleRequest
if err := json.Unmarshal(raw, &request); err != nil {
    return nil, fmt.Errorf("%w: body must be a JSON object", ErrMalformedLabelRuleBody)
}
```

`json.Unmarshal` returns an error for both failure classes: a body that is not an
object, and an object whose field cannot be decoded into the target type. The
handler maps every such error to one hardcoded sentence, so the sentence describes
only the first class.

## Impact

A caller who sends `labels` as a string or an array is told to fix the body shape,
which is already correct. The caller then re-sends the same body with cosmetic
changes and receives the same message, because the actual defect is the field type.
The real cause is only discoverable by reading the source.

The same pattern applies to every field in `labelRuleRequest`: `conditions` with a
wrong element type, `priority` as a string, and `enabled` as a string all produce
the same misleading sentence.

## Detection gap

No test asserts the message for a field type error. The unit tests cover a body that
is not an object and a body whose rule fails validation, so both branches are
exercised, but the branch where decoding fails on a field type is not distinguished
from the branch where the body is not an object. The defect surfaced only when a BDD
scenario sent `labels` as an array and the failure message pointed at the wrong
cause.

## Resolution

The decoder's own error was not reported verbatim. It names the Go type it could not
fill, for example `json: cannot unmarshal string into Go struct field
labelRuleRequest.labels of type map[string]string`. `labelRuleRequest` and
`map[string]string` are internal: a caller sends JSON and cannot act on a Go type, so
publishing them would tie the response to the current struct layout.

Instead `src/utils/jsonerror.go` translates the decoder error into JSON vocabulary.
It reads `*json.UnmarshalTypeError`, which carries the field path, the target type,
and the JSON kind the caller actually sent:

| Body | Message |
| --- | --- |
| `[]` | `body must be a JSON object, not a JSON array` |
| `not json` | `body is not valid JSON: invalid character 'o' in literal null (expecting 'u')` |
| `{"labels":"risk=high"}` | `field "labels" must be a JSON object, not a JSON string` |
| `{"labels":["risk=high"]}` | `field "labels" must be a JSON object, not a JSON array` |
| `{"priority":"high"}` | `field "priority" must be a JSON number, not a JSON string` |
| `{"conditions":[{"field":1}]}` | `field "conditions.field" must be a JSON string, not a JSON number` |

The same translation replaced the fixed sentence at all six decode sites, not only
the label rule one: `label_service.go` (label rule), `signal_service.go` (signal and
signal rule), `action_service.go` (channel and action rule), and `event_service.go`
(event). Every site had the identical defect, so fixing one would have left five
copies of the same misleading message.

The business code stays `1001`, the error identities are unchanged, and the HTTP
status stays 400, so no caller contract changed; only the message became accurate.

## Status

Fixed on 2026-12-06. `src/utils/jsonerror.go` holds the translation, six call sites
use it, and `tests/unit/jsonerror_test.go` plus one field-type test per service cover
both failure classes. Verified against the running service: the five bodies above
return the messages in the table.
