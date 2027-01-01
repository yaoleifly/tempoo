package app

import (
	"os"
	"path/filepath"
	"testing"
)

// Settings → General → Advanced "Open log folder" opens userData/logs,
// making it first when nothing was logged yet.
func TestSettingsOpenLogFolder(t *testing.T) {
	data := t.TempDir()
	t.Setenv("ALMA_DATA_DIR", data)
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	var opened []string
	prev := fa6OpenPath
	fa6OpenPath = func(p string) error { opened = append(opened, p); return nil }
	t.Cleanup(func() { fa6OpenPath = prev })

	sh := newSettingsHarness(t, "general", 4000)
	sh.frames(20)
	if sh.tt.HasText("Open log folder") {
		t.Fatal("Open Log Folder shows while Advanced is shut")
	}
	sh.click(t, "Advanced")
	sh.frames(30)
	sh.click(t, "Open log folder")
	sh.frames(5)
	want := filepath.Join(data, "logs")
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("opened %q, want [%q]", opened, want)
	}
	if st, err := os.Stat(want); err != nil || !st.IsDir() {
		t.Fatalf("logs folder not made: %v", err)
	}
}
