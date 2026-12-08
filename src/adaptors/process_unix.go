//go:build !windows

package adaptors

import (
	"context"
	"os/exec"
	"syscall"
)

// newAdaptorCommand builds the child command with its own process group.
//
// The group is what makes termination complete. An adaptor may spawn its own
// children, such as a desktop notification helper, and those children are not
// the direct child of this process. Killing only the direct child would leave
// them running as orphans that outlive the timeout and keep doing work nobody
// is waiting for.
func newAdaptorCommand(ctx context.Context, binary string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// terminateProcess kills the whole process group of the child and reaps it.
//
// The negative identifier addresses the group rather than the single process.
// Wait is called afterwards so the child is reaped and does not become a zombie
// holding a process table entry for the life of the service, and so the pipes
// this process opened are closed.
func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}

	// A process that already exited cannot be signalled, and the error carries
	// no information worth logging. The fallback covers a group identifier that
	// cannot be addressed for any reason.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
	_ = cmd.Wait()
}
