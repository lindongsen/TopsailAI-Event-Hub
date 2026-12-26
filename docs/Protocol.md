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
- **MaxResultBytes: 4096 bytes.** Bounds the result an adaptor reports. The result is stored in `deliveries.result` and returned by the API, so it is bounded for the same reason as the reason: an unbounded value would grow the stored row and every response that lists a delivery. It is larger than the reason because a result is the evidence of what the action did, not a summary of why it failed. Event Hub truncates rune-safely rather than rejects, and replaces invalid UTF-8 before bounding, because the stored column is text and PostgreSQL refuses invalid bytes.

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
| `channel.kind` | string | Yes | The channel kind (e.g., `webhook`, `local_notify`, `script`, `email`). |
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
  "reason": "",
  "result": ""
}
```

| Field | Type | Required | Description |
|---|---|---|---|
| `protocol` | string | Yes | Must be `event_hub.action.v1`. |
| `request_id` | string | Yes | Must echo the `request_id` from the request. |
| `ok` | boolean | Yes | Reports whether the action happened. |
| `retryable` | boolean | Yes | Reports whether another attempt could succeed. Only meaningful when `ok` is false. |
| `reason` | string | No | Describes the failure. Must carry no credential. Bounded to 512 bytes. |
| `result` | string | No | What the action produced, for example a script's standard output or a destination's reply. Must carry no credential, because it is stored in `deliveries.result` and returned by the API. Bounded to 4096 bytes, truncated rune-safely. |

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
- `script` → `event-hub-adaptor-script`
- `email` → `event-hub-adaptor-email`

The deployment manifest maps a kind to the binary that performs it. The manifest is deployment configuration, never an API field.

## Manifest

The manifest is a JSON document mapping a channel kind to the adaptor binary that performs it:

```json
{
  "webhook": "/opt/bin/event-hub-adaptor-webhook",
  "local_notify": "/opt/bin/event-hub-adaptor-local_notify",
  "script": "/opt/bin/event-hub-adaptor-script",
  "email": "/opt/bin/event-hub-adaptor-email"
}
```

The manifest is set through `EVENT_HUB_ACTION_ADAPTOR_MANIFEST`. When empty, each shipped kind is resolved to `event-hub-adaptor-<kind>` next to the service binary and then on `PATH`, so a plain build needs no configuration.

A kind named in the manifest overrides the default resolution. An unparseable document or a kind with no binary is reported as a startup warning rather than refusing startup, so one missing optional binary cannot take down a working deployment.

## The script Adaptor

`script` is the adaptor that turns a deployment-owned script into a behaviour kind. It is the smallest useful adaptor and the one to copy when a deployment needs a behaviour the shipped kinds do not provide: calling a chat webhook, restarting a service, uploading a report - each is a script in the deployment's script directory.

### Configuration

| Key | Required | Meaning |
|---|---|---|
| `script` | Yes | The bare file name of an executable script inside the script directory. An absolute path, a separator, `..`, a symlink, and a non-executable file are rejected. |
| `args` | No | A JSON array of strings, supplied as a string because every channel `config` value is a string. At most 32 entries, each at most 4096 bytes; entries become argv verbatim and no shell parses them. |
| `timeout_seconds` | No | Per-channel bound on one attempt. Defaults to 10 seconds and may not exceed 5 minutes; the request timeout caps it further. |

The script directory is deployment configuration, read once at adaptor startup from `EVENT_HUB_SCRIPT_DIR` (default `/tmp/event_hub_scripts`). It must be an absolute path; a relative value refuses startup. A channel can select a file name inside it and nothing else, which is what keeps the kind set deployment-owned while the caller still names no program.

### Execute

The adaptor spawns the named script as a child process in its own process group, with no shell between them. One JSON object is written to the script's stdin:

```json
{
  "delivery_id": "dlv_...",
  "event_id": "evt_...",
  "action_rule_id": "arule_...",
  "channel_id": "chan_...",
  "attempt": 1,
  "source": "orders",
  "type": "risk.operation",
  "labels": [{"key": "risk", "value": "high"}],
  "payload": {},
  "create_at_ms": 1710000000000
}
```

The same identifiers are exported as environment variables, so a shell script can read them without parsing stdin: `EVENT_HUB_DELIVERY_ID`, `EVENT_HUB_EVENT_ID`, `EVENT_HUB_ACTION_RULE_ID`, `EVENT_HUB_CHANNEL_ID`, `EVENT_HUB_ATTEMPT`, `EVENT_HUB_SOURCE`, and `EVENT_HUB_TYPE`.

### Outcome

| Condition | Response | Resulting delivery status | `result_status` |
|---|---|---|---|
| Exit status 0 | ok, `result` holds the script's stdout | `delivered` | `success` |
| Non-zero exit status | permanent failure, reason names the status and carries a 512-byte tail of the script's stderr, `result` holds the script's stdout | `dead` | `failure` |
| Exceeded the time budget | retryable failure, whole process group killed, `result` holds whatever stdout was captured | `pending`, retried per policy | `failure` |
| Script missing or not executable | permanent failure | `dead` | `failure` |

The script's stdout is the result and is kept in both outcomes, bounded to 4096 bytes. Its stderr is diagnostics and is never parsed as protocol; its tail is attached to the failure reason only, and when stderr is empty the reason falls back to the stdout tail so a script that explains itself on stdout is still diagnosable.

## The email Adaptor

`email` sends one plain-text message through the mailbox account the deployment configured. The account is deployment configuration, read once at adaptor startup from the process environment, and a channel can never name it: a channel that could name an SMTP host, a username, or a password would let any caller with channel-create permission send mail through an account of its choosing and would store the credential in a row the API returns.

### Configuration

| Key | Required | Meaning |
|---|---|---|
| `to` | Yes | A comma-separated list of recipient addresses. At most 20 entries, each at most 320 bytes. A value carrying a line break is rejected, because it becomes a header and an SMTP envelope command. |
| `cc` | No | Carbon-copy recipients in the same form and with the same bounds as `to`. |
| `subject` | No | The message subject, at most 512 bytes. Defaults to the event type and the event's own subject. A value carrying a line break is rejected. |
| `body` | No | The message body, at most 64 KiB. Defaults to a readable summary of the delivery: its identifiers, source, type, labels, and payload. |
| `timeout_seconds` | No | Per-channel bound on one attempt. Defaults to 10 seconds and may not exceed 5 minutes; the request timeout caps it further. |

The mailbox account is read from the adaptor's environment: `EVENT_HUB_EMAIL_SMTP_HOST` (required), `EVENT_HUB_EMAIL_SMTP_PORT` (default 587), `EVENT_HUB_EMAIL_USERNAME`, `EVENT_HUB_EMAIL_PASSWORD`, `EVENT_HUB_EMAIL_FROM` (required), and `EVENT_HUB_EMAIL_TLS` (`starttls` default, `tls`, or `none`). A missing or malformed value refuses startup rather than defaulting, because a mail sender that starts with a wrong account fails at the first delivery, when the notification that mattered is already late. `none` is accepted only for a loopback host, because a credential sent in plaintext to another host is readable by anything on the path. The full table is in `docs/Environment_Variables.md`.

A `config` key the adaptor does not read is rejected rather than ignored, so a channel that tries to name `smtp_host`, `username`, or `password` fails at creation with the reason naming the key. Ignoring it would store a credential in a row the API returns and would leave the operator believing the channel uses an account it never touches.

### Execute

The adaptor opens one SMTP session, authenticates with `AUTH PLAIN` when a username is configured, and sends one `text/plain; charset=UTF-8` message. The headers are written by the adaptor rather than by a library so every value that reaches a header is checked for a line break first, which is what keeps a caller-supplied subject from injecting a header of its own. The subject is Q-encoded, the body is normalised to CRLF, and the `Message-ID` carries the request identifier so a reader can correlate the mail with the delivery record.

### Outcome

| Condition | Response | Resulting delivery status | `result_status` |
|---|---|---|---|
| The server accepted the message | ok, `result` holds the server's final reply | `delivered` | `success` |
| 5xx reply from the server | permanent failure, reason carries the reply, `result` holds the reply | `dead` | `failure` |
| 4xx reply, timeout, or transport failure | retryable failure, `result` holds the reply when one arrived | `pending`, retried per policy | `failure` |
| The server offers no STARTTLS while `EVENT_HUB_EMAIL_TLS=starttls` | permanent failure, reason names the condition | `dead` | `failure` |
| A certificate that does not verify | permanent failure | `dead` | `failure` |
| The account password appears in a diagnostic | replaced with `***` before the reason is written | — | — |

The result is the SMTP server's final reply to the message, for example `250 2.0.0 message accepted`, bounded to 4096 bytes and scrubbed of the account password the same way the reason is. It is kept in both outcomes, because the reply is the evidence of what the server did with the message.

The reason is bounded to 512 bytes and never carries the account password: `net/smtp` does not echo it, and the adaptor scrubs it a second time for a server that quotes the command it received.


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
- `adaptors/script/` — the script adaptor (runs a deployment-owned script and is the smallest template for a new kind).
- `adaptors/email/` — the email adaptor (sends one plain-text message through a deployment-configured mailbox account; its README explains the account setup and a complete trigger example).
