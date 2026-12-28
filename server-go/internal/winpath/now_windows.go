//go:build windows

package winpath

import (
	"strings"

	"golang.org/x/sys/windows"
)

// Now is the PATH a program started from Explorer would get now: the
// computer's and the user's, read from the registry by Windows itself.
// "" when it can't be read.
func Now() string {
	var token windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token) != nil {
		return ""
	}
	defer token.Close()
	env, err := token.Environ(false)
	if err != nil {
		return ""
	}
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, "path") {
			return v
		}
	}
	return ""
}
