//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// waitDelay bounds how long cmd.Run waits for the pipes after the group is
// killed. A script that leaves a helper holding stdout would otherwise keep the
// copy goroutines alive until the helper exited.
const waitDelay = 5 * time.Second

// setChildProcessGroup puts the script in its own process group.
//
// The group is what makes termination complete. A script commonly starts a
// helper, and that helper is not the direct child of this process. Killing only
// the direct child would leave it running as an orphan that keeps doing work
// nobody is waiting for.
func setChildProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup kills the script's whole process group.
//
// The negative identifier addresses the group rather than the single process. It
// is derived from the child this attempt started, so it can only reach the group
// that attempt created. The fallback covers a group identifier that cannot be
// addressed for any reason.
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}
