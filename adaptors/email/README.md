---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: ../..
ProjectCode: EVENT_HUB
programming_language: go
---

# The email action adaptor

`event-hub-adaptor-email` sends one plain-text email message when an action rule
matches an event. It is the `email` channel kind: an operator creates a channel of
kind `email`, names who receives the message, and points an action rule at that
channel.

The mailbox account is **deployment configuration**. It is read once at adaptor
startup from the process environment, never from a channel row. A channel chooses
who receives a message and what it says; it can never choose which account sends
it. That is what keeps a credential out of the database and out of every API
response, and what stops a caller with channel-create permission from sending mail
through an account of their choosing.

## Configure the mailbox account

Set these variables in the environment of the Event Hub service, because the
service starts the adaptor as a child process and the child inherits its
environment. The template `deploy/event_hub.secrets.env.example` carries the same
block with empty values.

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `EVENT_HUB_EMAIL_SMTP_HOST` | Yes | — | Host name of the SMTP server. A missing or empty value refuses adaptor startup. |
| `EVENT_HUB_EMAIL_SMTP_PORT` | No | `587` | Port of the SMTP server, 1 to 65535. 587 is the submission port that starts in plaintext and upgrades with STARTTLS; 465 is the implicit-TLS port. |
| `EVENT_HUB_EMAIL_USERNAME` | No | empty | Account name used to authenticate. Empty selects an unauthenticated relay. When set, the adaptor authenticates with `AUTH PLAIN`. |
| `EVENT_HUB_EMAIL_PASSWORD` | Conditional | empty | Password or authorization code of the account. Required when `EVENT_HUB_EMAIL_USERNAME` is set, and refused when it is set without a username. |
| `EVENT_HUB_EMAIL_FROM` | Yes | — | Sender address placed in the `From` header and the SMTP envelope. A missing or empty value refuses startup. |
| `EVENT_HUB_EMAIL_TLS` | No | `starttls` | `starttls` connects in plaintext and upgrades; `tls` connects over TLS from the first byte; `none` sends in plaintext and is accepted only for a loopback host. |

A missing or malformed value refuses adaptor startup rather than defaulting,
because a mail sender that starts with a wrong account fails at the first
delivery, when the notification that mattered is already late. The adaptor exits
with its message on stderr, so creating an `email` channel is rejected with that
message as the reason, and the service keeps serving the other kinds.

The password is never logged, never placed in a response reason, and scrubbed to
`***` if a server quotes it back in a diagnostic. Keep it in the deployment's
secrets file, never in a channel row and never in a document.

### Example: a submission-port account

```text
EVENT_HUB_EMAIL_SMTP_HOST=smtp.example.com
EVENT_HUB_EMAIL_SMTP_PORT=587
EVENT_HUB_EMAIL_USERNAME=oncall@example.com
EVENT_HUB_EMAIL_PASSWORD=<the account password or authorization code>
EVENT_HUB_EMAIL_FROM=oncall@example.com
EVENT_HUB_EMAIL_TLS=starttls
```

### Example: an implicit-TLS account on port 465

```text
EVENT_HUB_EMAIL_SMTP_HOST=smtp.example.com
EVENT_HUB_EMAIL_SMTP_PORT=465
EVENT_HUB_EMAIL_USERNAME=oncall@example.com
EVENT_HUB_EMAIL_PASSWORD=<the account password or authorization code>
EVENT_HUB_EMAIL_FROM=oncall@example.com
EVENT_HUB_EMAIL_TLS=tls
```

### Example: a local test server

```text
EVENT_HUB_EMAIL_SMTP_HOST=127.0.0.1
EVENT_HUB_EMAIL_SMTP_PORT=2525
EVENT_HUB_EMAIL_FROM=event-hub@localhost
EVENT_HUB_EMAIL_TLS=none
```

`none` is accepted only for a loopback host, because a credential sent in
plaintext to another host is readable by anything on the path. With no username
the adaptor sends without authenticating, which is what a loopback test server
offers.

## Create an email channel

A channel of kind `email` carries the recipients and the message text. Every
`config` value is a string, because the channel `config` object is a string map.

| Key | Required | Meaning |
|---|---|---|
| `to` | Yes | Comma-separated recipient addresses. At most 20 entries, each at most 320 bytes. |
| `cc` | No | Carbon-copy recipients, same form and bounds as `to`. |
| `subject` | No | Message subject, at most 512 bytes. Defaults to the event type and the event's own subject. |
| `body` | No | Message body, at most 64 KiB. Defaults to a readable summary of the delivery: its identifiers, source, type, labels, and payload. |
| `timeout_seconds` | No | Per-channel bound on one attempt. Defaults to 10 seconds and may not exceed 5 minutes. |

A value carrying a line break is rejected, because it becomes a header and an
SMTP envelope command.

```json
{
  "name": "oncall email",
  "kind": "email",
  "config": {
    "to": "oncall@example.com,lead@example.com",
    "cc": "audit@example.com",
    "subject": "event_hub: high risk event"
  },
  "enabled": true
}
```

`POST /v1/channels` with that body stores the channel and returns its
`channel_id`. The configuration is validated when the channel is stored, not when
a delivery is attempted: a malformed address is rejected with `400` and code
`1007` at creation, because discovering it during an incident is too late.

A key the adaptor does not read is rejected too, so a channel that tries to carry
`smtp_host`, `username`, or `password` fails at creation with the reason naming
the key. The mailbox account belongs to the deployment, never to a channel: a
channel that could name an account would let any caller with channel-create
permission send mail through an account of its choosing and would store the
credential in a row the API returns.

## Send a message: a complete trigger example

The chain is the same as for every other kind: a label rule attaches a label, an
action rule selects events by that label, and the channel performs the action.

### Create the channel

```text
POST /v1/channels
x-external-user-id: ops-oncall

{
  "name": "oncall email",
  "kind": "email",
  "config": { "to": "oncall@example.com" },
  "enabled": true
}
```

The response carries `channel_id`, for example `chan_9f2c1d7a4b6e8f0a1c3d5e7b`.

### Attach a label to the events that matter

```text
POST /v1/label-rules
x-external-user-id: ops-oncall

{
  "name": "failed logins are risky",
  "enabled": true,
  "priority": 10,
  "conditions": [
    { "field": "type", "operator": "eq", "value": "auth.login" },
    { "field": "data.result", "operator": "eq", "value": "fail" }
  ],
  "labels": { "risk": "high" }
}
```

### Route the labelled events to the channel

```text
POST /v1/action-rules
x-external-user-id: ops-oncall

{
  "name": "high risk to oncall email",
  "enabled": true,
  "priority": 10,
  "conditions": [
    { "field": "label.risk", "operator": "eq", "value": "high" }
  ],
  "channel_id": "chan_9f2c1d7a4b6e8f0a1c3d5e7b"
}
```

### Submit an event

```text
POST /v1/events
x-external-user-id: ops-oncall

{
  "id": "evt-100",
  "source": "app-payments",
  "specversion": "1.0",
  "type": "auth.login",
  "subject": "user/8842",
  "data": { "result": "fail", "actor": "svc-billing" }
}
```

The label rule attaches `risk=high`, the action rule matches it, and the service
starts the adaptor once for the delivery. The adaptor opens one SMTP session,
authenticates when a username is configured, and sends one
`text/plain; charset=UTF-8` message to `oncall@example.com`.

### Check the outcome

```text
GET /v1/deliveries?event_id=<the event_id from step 4>
x-external-user-id: ops-oncall
```

| Condition | `status` | `result_status` | `result` |
|---|---|---|---|
| The server accepted the message | `delivered` | `success` | the server's final reply, for example `250 2.0.0 message accepted` |
| 5xx reply from the server | `dead` | `failure` | the reply |
| 4xx reply, timeout, or transport failure | `pending`, retried per policy | `failure` | the reply when one arrived |
| The server offers no STARTTLS while `EVENT_HUB_EMAIL_TLS=starttls` | `dead` | `failure` | empty |
| A certificate that does not verify | `dead` | `failure` | empty |

A 5xx reply, a missing STARTTLS offer, and a certificate that does not verify are
permanent, because retrying cannot change them. A 4xx reply, a timeout, and a
transport failure are retryable. The reason is bounded to 512 bytes and never
carries the account password; the result is bounded to 4096 bytes and scrubbed the
same way.

## What the message looks like

The adaptor writes the headers itself rather than through a library, so every
value that reaches a header is checked for a line break first. That is what keeps
a caller-supplied subject from injecting a header of its own. The subject is
Q-encoded, the body is normalised to CRLF, and the `Message-ID` carries the
request identifier so a reader can correlate the mail with the delivery record.

When the channel names no subject, the subject is the event type and the event's
own subject, so two events of the same type are distinguishable without opening
the message. When the channel names no body, the body is a readable summary of the
delivery: its identifiers, source, type, labels, and payload.

## Build and test

The adaptor is an independent Go module. It builds, tests, and lints with nothing
but the Go toolchain, so it can be lifted into its own repository and released on
its own schedule with Event Hub absent.

```text
make -C adaptors/email build BIN_DIR=../../bin
make -C adaptors/email test
make -C adaptors/email lint
```

`make -C adaptors/email test` also compiles the binary and drives it the way Event
Hub does — one JSON request line on stdin, one JSON response line on stdout — so
the wire contract is proved inside this project. Those checks are skipped under
`go test -short`.

The binary name is part of the contract: Event Hub resolves a channel kind to a
binary named `event-hub-adaptor-<kind>` next to the service binary and then on
`PATH`. A deployment that places the binary elsewhere names it in
`EVENT_HUB_ACTION_ADAPTOR_MANIFEST`.

## References

- `docs/Protocol.md` — the action protocol and the "The email Adaptor" section.
- `docs/API.md` — the channel object, the `email` configuration keys, and the
  delivery outcome fields.
- `docs/Environment_Variables.md` — the full `EVENT_HUB_EMAIL_*` table.
- `docs/Contract.md` seam S-07 — the adaptor boundary.
