package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The Go this app is built with still has the line the package replaces. When
// this fails after a new Go: look at retake in src/runtime/proc.go, and at
// postmortem 660 for how the wakeups were counted.
func TestSr1PatchFitsThisGo(t *testing.T) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Skip(err)
	}
	proc, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "src", "runtime", "proc.go"))
	if err != nil {
		t.Fatal(err)
	}
	patched, ok := sr1Patch(proc)
	if !ok {
		t.Fatalf("%s does not have %q once", runtime.Version(), sr1Old)
	}
	if n := strings.Count(string(patched), sr1New); n != 1 {
		t.Fatalf("the patched file has the new line %d times", n)
	}
	if strings.Contains(string(patched), sr1Old) {
		t.Fatal("the old line is still there")
	}
}

func TestSr1PatchLeavesAnotherGoAlone(t *testing.T) {
	for _, src := range []string{"", "package runtime", sr1Old + "\n" + sr1Old} {
		if _, ok := sr1Patch([]byte(src)); ok {
			t.Errorf("patched %q", src)
		}
	}
}

// The environment builds with the replaced file, wherever the toolchain is,
// among the modules too, where go itself refuses to replace a file.
func TestSr1OverlayReachesTheBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	env, gocmd, err := sr1Overlay(".", dir)
	if err != nil {
		if runtime.GOOS == "windows" { // a link needs a right there
			t.Skip(err)
		}
		t.Fatal(err)
	}
	cmd := exec.Command(gocmd, "list", "-json=GoFiles,Dir", "runtime")
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	var flags string
	for _, v := range env {
		if f, ok := strings.CutPrefix(v, "GOFLAGS="); ok {
			flags = f
		}
	}
	list, err := os.ReadFile(strings.TrimPrefix(flags[strings.Index(flags, "-overlay="):], "-overlay="))
	if err != nil {
		t.Fatal(err)
	}
	var overlay struct{ Replace map[string]string }
	if err := json.Unmarshal(list, &overlay); err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Dir     string
		GoFiles []string
	}
	if err := json.Unmarshal(out, &pkg); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	src := overlay.Replace[filepath.Join(pkg.Dir, "proc.go")]
	if src == "" {
		t.Fatalf("go takes its runtime from %s, the overlay replaces %v", pkg.Dir, overlay.Replace)
	}
	if b, err := os.ReadFile(src); err != nil || !strings.Contains(string(b), sr1New) {
		t.Fatalf("%s is not the patched file (%v)", src, err)
	}
}
