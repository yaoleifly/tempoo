//go:build !windows

package realpath

import "path/filepath"

// Native is fs.realpathSync.native: realpath(3), which EvalSymlinks
// follows the same links as.
func Native(p string) (string, error) { return filepath.EvalSymlinks(p) }
