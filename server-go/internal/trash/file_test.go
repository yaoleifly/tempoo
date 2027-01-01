package trash

import (
	"os"
	"path/filepath"
	"testing"
)

// File takes one file and leaves the one beside it, on every platform.
func TestFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	old := Home
	Home = func() (string, error) { return home, nil }
	t.Cleanup(func() { Home = old })
	gone, kept := filepath.Join(home, "alma trash test 2026-12-31_归档.md"), filepath.Join(home, "kept.md")
	for _, p := range []string{gone, kept} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := File(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
	if err := File(gone); err == nil {
		t.Fatal("a missing file is no success")
	}
}
