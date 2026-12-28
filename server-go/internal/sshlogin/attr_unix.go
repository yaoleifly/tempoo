//go:build !windows

package sshlogin

import (
	"os"
	"os/exec"
	"syscall"
)

// own runs cmd without a terminal ssh could ask on, and lets its end reach
// what it started (a jump host's ssh).
func own(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
			return os.ErrProcessDone
		}
		return nil
	}
}
