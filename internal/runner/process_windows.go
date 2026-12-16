package runner

import (
	"os/exec"
	"syscall"
)

// isolateProcess keeps a console window from flashing up for every run.
func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
