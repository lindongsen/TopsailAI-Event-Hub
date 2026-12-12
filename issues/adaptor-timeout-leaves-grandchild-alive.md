---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
---

# Adaptor timeout kills only the direct child, leaving the grandchild alive

## Symptom

`TestProcessTimeoutKillsTheWholeProcessGroup` fails at `HEAD` with no local
change applied:

```
adaptor_process_test.go:378: grandchild "7341" survived the timeout; the driver killed only the child
```

## Reproduction

```bash
# run from the repository root
env PATH=/usr/lib/go-1.22/bin:/usr/local/bin:/usr/bin:/bin \
  go test ./tests/unit/... -run TestProcessTimeoutKillsTheWholeProcessGroup -v
```

The `PATH` override matters: with the repository's own `bin/` on `PATH`, three
unrelated adaptor-resolution tests also fail, which masks this one.

## Impact

An action adaptor that spawns a helper and then exceeds its timeout leaves the
helper running. The service believes the action was abandoned, while the helper
keeps consuming CPU and may still perform the side effect the timeout was meant
to prevent. Repeated timeouts accumulate orphans.

## Suspected cause

The timeout path signals the direct child only. A process started by the adaptor
is in the same process group but is not signalled, so it survives its parent.
The fix is to start the adaptor in its own process group and signal the group on
timeout, then reap it.

## Scope

Outside the version-contract task that discovered it. Recorded here so it is not
lost; not fixed in that task, because the fix belongs to the adaptor driver and
that task's boundary excludes product code.
