//go:build !windows

package trash

// File moves one file to the trash. Windows has it too (the Recycle Bin),
// where Item, for folders, is not supported.
func File(path string) error { return Item(path) }
