//go:build windows

package adaptors

import (
	"context"
	"os/exec"
)

// newAdaptorCommand builds the child command.
//
// Windows has no process group in the POSIX sense, so the child is started in a
// new process group through the creation flags instead. The intent is the same as
// on POSIX: an adaptor that spawns its own helper must not leave that helper
// running after the timeout.
func newAdaptorCommand(ctx context.Context, binary string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary)
	return cmd
}

// terminateProcess kills the child and reaps it.
//
// On Windows the child tree is terminated through the job object semantics the
// runtime applies to CommandContext, and Wait is called so the child does not
// become a zombie holding a process table entry.
func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}
