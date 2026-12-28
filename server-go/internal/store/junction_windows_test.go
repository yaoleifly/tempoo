package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Scoop links current to a version directory, then data to persistent storage.
func TestDatabaseThroughJunctions(t *testing.T) {
	root := t.TempDir()
	version := filepath.Join(root, "version")
	persist := filepath.Join(root, "persist", "data")
	for _, dir := range []string{version, persist} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	current := filepath.Join(root, "current")
	for link, target := range map[string]string{current: version, filepath.Join(version, "data"): persist} {
		if out, err := exec.Command("cmd", "/d", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v %s", err, out)
		}
	}

	path := filepath.Join(current, "data", DBFile)
	if err := CreateIncremental(path); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE marker (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	// The physical path must see the same database, including its WAL.
	real, err := Open(filepath.Join(persist, DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()
	if ok, err := TableExists(real, "marker"); err != nil || !ok {
		t.Fatalf("marker through real path: found=%v, err=%v", ok, err)
	}
}
