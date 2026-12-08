//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// setChildProcessGroup puts the notifier in its own process group.
//
// The group is what makes termination complete. A desktop notifier such as
// notify-send may fork a daemon that outlives the child, and that daemon is not
// the direct child of this process. Killing only the direct child would leave it
// running as an orphan that keeps doing work nobody is waiting for.
func setChildProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// openLogAppend opens the log destination for appending.
//
// The file is created when it does not exist, so a headless host needs no
// pre-provisioned path, and it is opened for append only, so a notifier never
// truncates a log another process is writing to.
func openLogAppend(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}
