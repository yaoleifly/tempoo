//go:build !windows

package winpath

// Now is Windows' only: elsewhere a login shell is asked instead.
func Now() string { return "" }
