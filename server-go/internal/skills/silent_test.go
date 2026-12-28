package skills

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/fsanswer"
)

// Skills linked into a folder that never answers are left out after one short
// wait; the others are found (#584).
func TestScanLeavesOutSilentLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege")
	}
	dir, docs := t.TempDir(), t.TempDir()
	md := func(d, name string) {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\nx"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	md(filepath.Join(dir, "near"), "near")
	for _, n := range []string{"far1", "far2", "far3"} {
		md(filepath.Join(docs, n), n)
		if err := os.Symlink(filepath.Join(docs, n), filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(scanDir(dir, "user")); got != 4 {
		t.Fatalf("%d skills before, want 4", got)
	}
	t.Cleanup(fsanswer.Silence(docs))
	for i, most := range []time.Duration{skillWait + 2*time.Second, time.Second} {
		start := time.Now()
		got := scanDir(dir, "user")
		if len(got) != 1 {
			t.Fatalf("scan %d: %d skills, want 1", i, len(got))
		}
		if d := time.Since(start); d > most {
			t.Fatalf("scan %d took %v, want at most %v", i, d, most)
		}
	}
}
