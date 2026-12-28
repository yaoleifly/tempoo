package screenlive

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// heldHere: a caffeinate waiting for this process runs.
func heldHere() bool {
	out, _ := exec.Command("/usr/bin/pgrep", "-f", "caffeinate -d -i -w "+strconv.Itoa(os.Getpid())).Output()
	return strings.TrimSpace(string(out)) != ""
}

func TestKeepDisplayOnHoldsAndLetsGo(t *testing.T) {
	release := KeepDisplayOn()
	settle(t, "held", heldHere)
	release()
	settle(t, "let go", func() bool { return !heldHere() })
	release() // a second time does nothing
}
