package macproc

import (
	"os"
	"strconv"
)

// Env is what the environment variables names were set to when process pid
// started, for those that were; nil when it can't be read (gone, or another
// user's).
func Env(pid int, names ...string) map[string]string {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return nil
	}
	return envOf(raw, names)
}
