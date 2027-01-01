//go:build !windows

package iabchrome

import (
	"io"
	"os"
	"os/exec"
	"syscall"
)

const supported = true

// spawn starts the browser with its DevTools pipes on file descriptors 3
// (what it reads) and 4 (what it writes), in its own process group.
func spawn(bin string, args, env []string, dir string, stderr io.Writer) (cmd *exec.Cmd, r io.ReadCloser, w io.WriteCloser, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, nil, nil, err
	}
	cmd = exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stderr = stderr
	cmd.ExtraFiles = []*os.File{inR, outW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = inR.Close()
	_ = outW.Close()
	if err != nil {
		_ = inW.Close()
		_ = outR.Close()
		return nil, nil, nil, err
	}
	return cmd, outR, inW, nil
}

func killGroup(pid int) {
	if pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func alive(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) == nil }
