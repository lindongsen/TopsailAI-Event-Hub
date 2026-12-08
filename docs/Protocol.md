---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# Event Hub Action Adaptor Protocol

This document defines the wire contract between Event Hub and an action adaptor. It is the authoritative specification for anyone implementing a new adaptor. The protocol is versioned as `event_hub.action.v1`.

## Overview

An action adaptor is an independent program that performs one kind of action. Event Hub never links an adaptor and never runs a caller-supplied script: it starts a binary that the deployment manifest named, hands it one JSON request on stdin, and reads one JSON response from stdout.

The boundary is deliberately narrow. Event Hub owns which kinds exist, the child lifecycle, the timeout, and the outcome classification. The adaptor owns how the action is performed and how its own configuration is validated.

## Process Lifecycle

Event Hub spawns the adaptor as a one-shot child process for each action:

1. Event Hub starts the binary in its own process group.
2. Event Hub writes one JSON request to the child's stdin, terminated by a newline.
3. Event Hub closes stdin so the child sees end of input.
4. Event Hub reads one JSON response from the child's stdout, terminated by a newline.
5. The child exits. Event Hub kills the entire process group (not just the direct child) to prevent orphans.

The child runs in its own process group because an adaptor may spawn its own children. On timeout or completion the whole group is killed, never just the direct child, or the adaptor's real work survives as an orphan.

## Framing Rules

- **One JSON object per line.** The request is one line on stdin; the response is one line on stdout.
- **Newline-terminated.** Both the request and the response end with `\n`.
- **stdout is the protocol channel.** It carries nothing else. Diagnostics go to stderr and are never parsed as protocol.
- **stderr is diagnostics.** Event Hub retains the tail (bounded to 4096 bytes) and attaches it to a failure reason when the adaptor exits without explaining itself.

## Bounds

- **MaxResponseBytes: 64 KiB.** Bounds one response line. A legitimate response is a few hundred bytes. The bound is what keeps a chatty or hostile adaptor from growing the service's memory without limit.
- **MaxReasonBytes: 512 bytes.** Bounds the reason an adaptor reports. The reason is stored in `deliveries.last_error` and returned by the API, so an unbounded or credential-bearing reason would leak into every response that lists a delivery. Event Hub truncates rather than rejects, because the failure it describes is still worth recording.
- **MaxStderrBytes: 4096 bytes.** Bounds how much of an adaptor's diagnostics is retained.

## Protocol Version

Both sides state the protocol version on every message:

```json
{"protocol": "event_hub.action.v1", ...}
```

Event Hub rejects a mismatch, so an adaptor built against a different contract fails loudly instead of silently answering a question it did not understand.

Adding a field is additive. Changing or removing one is a new protocol version.

## Actions

Event Hub asks an adaptor to do one of two things:

### `validate`

Asks whether a channel configuration is usable. It runs at channel create and update, so a malformed destination is caught when the operator configures it rather than during an incident.

### `execute`

Asks the adaptor to perform one delivery attempt.

## Request Schema

The request is the single JSON object an adaptor reads from stdin.

```json
{
  "protocol": "event_hub.action.v1",
  "action": "execute",
  "request_id": "dlv_abc123",
  "channel": {
    "kind": "webhook",
    "name": "oncall webhook",
    "config": {
      "url": "https://example.com/hook"
    }
  },
  "payload": { ... },
  "timeout_ms": 10000
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `protocol` | string | Yes | Must be `event_hub.action.v1`. |
| `action` | string | Yes | `validate` or `execute`. |
| `request_id` | string | Yes | Unique identifier for this request. The adaptor must echo it in the response. |
| `channel` | object | Yes | The channel the action is performed for. |
| `channel.kind` | string | Yes | The channel kind (e.g., `webhook`, `local_notify`). |
| `channel.name` | string | Yes | The channel name. |
| `channel.config` | object | Yes | Kind-specific configuration. The adaptor owns the keys and their validation. |
| `payload` | object | No | The delivery payload. Present only for `execute`. |
| `timeout_ms` | integer | No | The budget Event Hub allows for this action, in milliseconds. The adaptor may use it to bound its own work, but Event Hub enforces it independently. |

The channel identifier is not included because an adaptor has no use for it and the narrower the request, the less an adaptor can infer about the system.

## Response Schema

The response is the single JSON object an adaptor writes to stdout.

```json
{
  "protocol": "event_hub.action.v1",
  "request_id": "dlv_abc123",
  "ok": true,
  "retryable": false,
  "reason": ""
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `protocol` | string | Yes | Must be `event_hub.action.v1`. |
| `request_id` | string | Yes | Must echo the `request_id` from the request. |
| `ok` | boolean | Yes | Reports whether the action happened. |
| `retryable` | boolean | Yes | Reports whether another attempt could succeed. Only meaningful when `ok` is false. |
| `reason` | string | No | Describes the failure. Must carry no credential. Bounded to 512 bytes. |

## Outcome Classification

Event Hub classifies the outcome of one action attempt:

| Outcome | `ok` | `retryable` | Meaning |
|---|---|---|---|
| Success | `true` | (ignored) | The destination accepted the action. |
| Permanent failure | `false` | `false` | Another attempt would not succeed. The delivery is marked dead. |
| Retryable failure | `false` | `true` | Another attempt could succeed. The delivery is retried. |

Event Hub also classifies failures that occur outside the adaptor:

| Failure | `retryable` | Reason |
|---|---|---|
| Timeout | `true` | A stalled destination recovers. |
| Missing or non-executable binary | `false` | A deployment error. |
| No response, malformed JSON, protocol-version mismatch, `request_id` mismatch | `false` | The adaptor is broken rather than the destination. |

## Error Behavior

A well-formed response is the commitment. The adaptor must always write a response, even on failure. A process that exits without answering leaves Event Hub with a broken-adaptor failure and no explanation, so the failure is always reported through the protocol instead.

The `reason` is bounded in length and stored in the delivery record, so an adaptor must never put a credential in it.

## Naming Convention

The binary name is part of the contract. Event Hub resolves a channel kind to a binary named:

```
event-hub-adaptor-<kind>
```

For example:
- `webhook` → `event-hub-adaptor-webhook`
- `local_notify` → `event-hub-adaptor-local_notify`

The deployment manifest maps a kind to the binary that performs it. The manifest is deployment configuration, never an API field.

## Manifest

The manifest is a JSON document mapping a channel kind to the adaptor binary that performs it:

```json
{
  "webhook": "/opt/bin/event-hub-adaptor-webhook",
  "local_notify": "/opt/bin/event-hub-adaptor-local_notify"
}
```

The manifest is set through `EVENT_HUB_ACTION_ADAPTOR_MANIFEST`. When empty, each shipped kind is resolved to `event-hub-adaptor-<kind>` next to the service binary and then on `PATH`, so a plain build needs no configuration.

A kind named in the manifest overrides the default resolution. An unparseable document or a kind with no binary is reported as a startup warning rather than refusing startup, so one missing optional binary cannot take down a working deployment.

## How to Write a New Adaptor

1. **Create a new directory** under `adaptors/<kind>/` (or in a separate repository).

2. **Create a `go.mod`** that depends on the shared protocol package:

   ```go
   module eventhub/adaptor-<kind>

   go 1.25.12

   require eventhub/adaptorprotocol v0.0.0

   replace eventhub/adaptorprotocol => ../shared
   ```

3. **Create `cmd/event-hub-adaptor-<kind>/main.go`** that:
   - Reads one request from stdin using `protocol.ReadRequest()`.
   - Performs the action.
   - Writes one response to stdout using `protocol.WriteResponse()`.

4. **Create a `Makefile`** with targets `build`, `test`, `lint`, `fmt`, `vet`, `clean`, `help`.

5. **Build the binary** as `event-hub-adaptor-<kind>`.

6. **Add the kind to the deployment manifest** or place the binary next to the service binary.

## Example: Minimal Adaptor

```go
package main

import (
	"fmt"
	"os"

	"eventhub/adaptorprotocol/protocol"
)

func main() {
	request, err := protocol.ReadRequest()
	if err != nil {
		fmt.Fprintf(os.Stderr, "adaptor: %v\n", err)
		os.Exit(1)
	}

	// Perform the action.
	// For this example, always succeed.
	response := protocol.Ok(request.RequestID)

	if err := protocol.WriteResponse(response); err != nil {
		fmt.Fprintf(os.Stderr, "adaptor: %v\n", err)
		os.Exit(1)
	}
}
```

## Example: Failed Delivery

```go
response := protocol.Fail(request.RequestID, "destination refused the connection", true)
```

## Example: Permanent Failure

```go
response := protocol.Fail(request.RequestID, "configuration is invalid", false)
```

## Security Constraints

- **The adaptor receives no credentials of its own and no Event Hub configuration.** It holds no authority beyond the single action.
- **The adaptor never decides whether to retry.** Event Hub owns the retry policy.
- **The `reason` must carry no credential.** It is stored in the delivery record and returned by the API.
- **The kind-to-binary mapping is deployment configuration.** A caller can never name a binary. This is what keeps the extension point from becoming a remote-code-execution entry point.

## Ownership

- **Event Hub** owns the protocol and the driver: which kinds exist, the child lifecycle, the timeout, the outcome classification, and the retry policy.
- **Each adaptor** is owned by whoever maintains that kind: how the action is performed and how its own configuration is validated.

Neither side may reach across this line: Event Hub never interprets an adaptor's config keys, and an adaptor never decides whether to retry.

## References

- `docs/Contract.md` seam S-07 — the boundary definition.
- `docs/PRD.md` section "行为是受控枚举，不是任意脚本" — the design philosophy.
- `docs/Environment_Variables.md` — `EVENT_HUB_ACTION_ADAPTOR_MANIFEST` and adaptor configuration.
- `adaptors/shared/protocol/` — the shared protocol package (Go implementation).
- `adaptors/webhook/` — the webhook adaptor (reference implementation).
- `adaptors/local_notify/` — the local_notify adaptor (reference implementation).