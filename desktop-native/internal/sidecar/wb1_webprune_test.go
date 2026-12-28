package sidecar

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestWb1PruneRemovesEarlierVersions(t *testing.T) {
	dir := t.TempDir()
	page := `<script>window.almaFiles = {"twemoji.bin":"twemoji.0123456789ab.bin"}</script>
<script src="wasm_exec.0a1b2c3d4e5f.js"></script>
<script>WebAssembly.instantiateStreaming(fetch("alma.aabbccddeeff.wasm"), go.importObject)</script>`
	files := map[string]string{
		"index.html":                    page,
		"alma.aabbccddeeff.wasm.gz":     "new",
		"wasm_exec.0a1b2c3d4e5f.js":     "loader",
		"alma.112233445566.wasm.gz":     "old gz",
		"alma.112233445566.wasm":        "old plain",
		"alma.998877665544.wasm":        "older plain",
		"wasm_exec.ffeeddccbbaa.js":     "old loader",
		"twemoji.0123456789ab.bin":      "emoji",
		"twemoji.ba9876543210.bin":      "old emoji",
		"mono-bold.ba9876543210.ttf.gz": "old font",
		"manifest.webmanifest":          "{}",
		"icon-192.png":                  "png",
		"alma.notahash.wasm":            "not ours",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	n, freed := wb1Prune(dir)
	if n != 6 {
		t.Fatalf("removed %d, want 6", n)
	}
	if want := int64(len("old gz") + len("old plain") + len("older plain") + len("old loader") + len("old emoji") + len("old font")); freed != want {
		t.Fatalf("freed %d, want %d", freed, want)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	sort.Strings(left)
	want := []string{"alma.aabbccddeeff.wasm.gz", "alma.notahash.wasm", "icon-192.png", "index.html", "manifest.webmanifest", "twemoji.0123456789ab.bin", "wasm_exec.0a1b2c3d4e5f.js"}
	if len(left) != len(want) {
		t.Fatalf("left %q, want %q", left, want)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Fatalf("left %q, want %q", left, want)
		}
	}
}

func TestWb1PruneLeavesAnUnknownPageAlone(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>something else</html>"), 0o644)
	os.WriteFile(filepath.Join(dir, "alma.112233445566.wasm.gz"), []byte("x"), 0o644)
	if n, _ := wb1Prune(dir); n != 0 {
		t.Fatalf("removed %d from a page that loads none of them", n)
	}
	if n, _ := wb1Prune(filepath.Join(dir, "missing")); n != 0 {
		t.Fatalf("removed %d from a missing dir", n)
	}
}
