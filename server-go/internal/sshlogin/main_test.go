package sshlogin

import (
	"os"
	"testing"
)

// ssh starts this very program again for an answer.
func TestMain(m *testing.M) {
	if Askpass() {
		return
	}
	// Windows' sshd leaves this to the programs it starts; an ssh among them
	// takes its files for its own and hangs.
	_ = os.Unsetenv("c28fc6f98a2c44abbbd89d6a3037d0d9_POSIX_FD_STATE")
	os.Exit(m.Run())
}
