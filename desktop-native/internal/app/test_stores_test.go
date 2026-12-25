package app

import (
	"fmt"
	"os"
	"path/filepath"
)

// The tests keep their own local stores. With the computer's real ones, what
// one test left there (a project's filter on "p1") changed what a later run
// saw, and a run on a computer with Alma wrote into that Alma's files.
func init() {
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("alma-app-test-%d", os.Getpid()))
	cvLocalPath = func() string { return filepath.Join(dir, "native-local-storage.json") }
	if os.Getenv("ALMA_NATIVE_PREFS") == "" {
		os.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "ui-prefs.json"))
	}
}
