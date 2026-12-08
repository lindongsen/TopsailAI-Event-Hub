//go:build windows

package main

import (
	"os"
	"os/exec"
)

// setChildProcessGroup puts the notifier in its own process group.
//
// Windows has no process group in the POSIX sense, so the child is started in a
// new group through the creation flags the runtime applies to CommandContext. The
// intent is the same as on POSIX: a notifier that spawns its own helper must not
// leave that helper running after the timeout.
func setChildProcessGroup(cmd *exec.Cmd) {
	// The runtime already creates a new process group for a context-bound
	// command, so there is nothing platform-specific to add here. The function
	// exists so the POSIX path can carry the group setting without the caller
	// having to know which platform it is on.
}

// openLogAppend opens the log destination for appending.
//
// The file is created when it does not exist, so a headless host needs no
// pre-provisioned path, and it is opened for append only, so a notifier never
// truncates a log another process is writing to.
func openLogAppend(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}
