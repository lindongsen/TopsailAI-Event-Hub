---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
severity: critical
status: resolved
---

# `local_notify` accepts a caller-supplied log path, giving any API caller an arbitrary file-append primitive

## Summary

The `local_notify` adaptor's `log` notifier appends to the file named by
`config.path`. `logPath` returns that value verbatim with no restriction, so a
caller who can create a channel can make the service append attacker-chosen text
to any path the service process can write.

## Affected code

- `adaptors/local_notify/cmd/event-hub-adaptor-local_notify/main.go`
  - `logPath` (around line 300): returns `channel.Config[ConfigKeyPath]` with only
    a whitespace trim. No allowlist, no directory restriction, no symlink check.
  - `validate` (around line 122): calls `logPath` and only propagates its error, so
    an unrestricted path passes channel validation.
  - `writeLog` (around line 227): opens the returned path for append and writes the
    rendered notification line.

## Why this matters

Contract invariant 15 states that a caller must never be able to name a program,
because that is what keeps the extension point from becoming a remote-code-execution
entry point. A caller-controlled write path is the same class of defect by another
route: the caller does not choose the program, but it chooses where the service
writes, and the content is partly caller-controlled through the event payload.

Concrete consequences available to any caller with channel-create permission:

- Append to a log file the service rotates or reads, corrupting an audit trail.
- Append to a file another process on the host reads as configuration or input.
- Fill a filesystem by targeting a partition with little free space, because the
  write is unbounded in count and the line is only bounded in length.
- Follow a symlink placed by another local user, writing through it.

The default path `/tmp/event-hub-local-notify.log` is also a world-writable
location, so the same primitive exists even without `config.path` on a shared host.

## Expected behaviour

The write target must be deployment configuration, not caller configuration, for
the same reason the kind-to-binary mapping is: only the process owner may decide
where the service writes.

## Suggested fix

1. Move the log destination out of channel `config` into the adaptor's own
   environment or a deployment-supplied argument, so a channel cannot name it.
2. If a per-channel path must remain, restrict it to a deployment-configured
   directory, resolve it, and reject anything outside that directory.
3. Reject a path that is a symlink, and open with `O_NOFOLLOW` where supported.
4. Bound the total bytes written per channel, so a caller cannot fill a disk.
5. Add an acceptance item covering the restriction, and a unit test that proves a
   path outside the allowed directory is rejected at channel validation.

## Detection gap

The seam was designed around "a caller cannot name a program", and that property
was written into Contract invariant 15 and into acceptance item A34. The review
checked the program axis and not the write-target axis, so a caller-controlled
filesystem path passed. The general rule: when a boundary forbids one kind of
caller-controlled capability, enumerate every capability of that class the new
component exposes, not only the one the invariant names.

## Resolution

Fixed by taking suggested fix 2, with the directory supplied by the deployment and
the channel reduced to a file name inside it.

- `logPath` now takes the adaptor `settings` and joins the deployment directory
  with the channel-supplied name. It rejects an absolute name, a name containing a
  path separator, a name containing `..`, a resolved target outside the directory,
  and a target that is a symlink.
- The directory comes from `EVENT_HUB_LOCAL_NOTIFY_LOG_DIR`, read once in
  `loadSettings` at startup and passed down as an explicit parameter. A value that
  is not an absolute path is rejected, because a relative directory would resolve
  against whatever working directory the service happened to start with.
- The default is `/tmp`, chosen so the notifier works on a host that grants no
  privileged location. The default file name is
  `event-hub-local-notify.log`.
- `config.path` is now documented as a file name rather than a path.

### Verification

Driven against the real binary over the protocol, with the log directory set to a
temporary directory:

- `validate` with `/etc/passwd` is rejected: `config.path must be a file name, not
  an absolute path`.
- `validate` with `../../etc/passwd` and with `sub/x.log` are rejected:
  `config.path must be a file name, not a path`.
- `validate` with a symlink named `evil.log` pointing at `/etc/passwd` is
  rejected: `config.path must not be a symlink`.
- `validate` with `ok.log`, and with no `path` at all, are accepted.
- `execute` with `real.log` succeeds and the line lands inside the log directory.
- `execute` with `/tmp/should-not-exist.log` is rejected and creates no file.

Unit tests in `adaptors/local_notify/cmd/event-hub-adaptor-local_notify/main_test.go`
cover the same cases plus the settings loader.

### Negative control

The tests were proven capable of failing. With the confinement block removed, all
eight escape cases failed, and the output showed a real escape: `../../etc/passwd`
resolved to `/tmp/etc/passwd`, outside the log directory. The source was restored
byte-identically and re-verified green.

An earlier perturbation using `false && A || B` did **not** break the test, because
Go parses that as `(false && A) || B`, so the separator check still ran. A
perturbation must disable the whole check, not one operand of it.

### Remaining

Suggested fix 4, bounding total bytes written per channel, is **not** implemented.
A caller can still grow one file without limit inside the log directory, because
the line is bounded but the count is not. The escape is closed; the disk-filling
consequence is reduced but not eliminated.
