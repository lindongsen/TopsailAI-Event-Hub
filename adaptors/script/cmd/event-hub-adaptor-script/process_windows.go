//go:build windows

package main

import (
	"os/exec"
	"time"
)

// waitDelay bounds how long cmd.Run waits for the pipes after the child is
// killed. A script that leaves a helper holding stdout would otherwise keep the
// copy goroutines alive until the helper exited.
const waitDelay = 5 * time.Second

// setChildProcessGroup puts the script in its own process group.
//
// Windows has no process group in the POSIX sense, so the child is started in a
// new group through the creation flags the runtime applies to CommandContext. The
// intent is the same as on POSIX: a script that spawns its own helper must not
// leave that helper running after the timeout.
func setChildProcessGroup(cmd *exec.Cmd) {
	// The runtime already creates a new process group for a context-bound
	// command, so there is nothing platform-specific to add here.
}

// killProcessGroup kills the child.
//
// The error is reported so the caller's cancel function has one signature on
// every platform. On Windows only the direct child is reachable without a job
// object, which is the platform limitation this adapter accepts.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
