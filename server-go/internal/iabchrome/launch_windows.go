package iabchrome

import (
	"errors"
	"io"
	"os/exec"
)

// Go cannot hand a Windows process more than its three standard handles by
// number, which --remote-debugging-pipe needs. The desktop app has its own
// browser there.
const supported = false

func spawn(string, []string, []string, string, io.Writer) (*exec.Cmd, io.ReadCloser, io.WriteCloser, error) {
	return nil, nil, nil, errors.New("not supported on Windows")
}

func killGroup(int) {}

func alive(int) bool { return false }
