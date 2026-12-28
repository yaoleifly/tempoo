package screenlive

import (
	"os"
	"os/exec"
	"strconv"
)

// KeepDisplayOn keeps this Mac's display on, and with it unlocked, until
// release. macOS's own caffeinate holds the assertion, and goes with this
// process if it dies first.
func KeepDisplayOn() (release func()) {
	cmd := exec.Command("/usr/bin/caffeinate", "-d", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return func() {}
	}
	go func() { _ = cmd.Wait() }()
	return func() { _ = cmd.Process.Kill() } // nothing once it has been waited for
}
