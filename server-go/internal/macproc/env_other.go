//go:build !darwin && !linux

package macproc

// Env is macOS's and Linux's only.
func Env(int, ...string) map[string]string { return nil }
