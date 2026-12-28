//go:build !windows

package herdr

// processFolder is only asked on Windows: elsewhere hc's foreground program
// is the agent itself.
func processFolder(int) string { return "" }
