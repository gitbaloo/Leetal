//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
)

// isolateProcess puts cmd in a process group of its own, so that stopping it
// also stops anything it started.
func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
