package sidecar

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The Web UI's files are named by their content (cmd/almapack/web.go), so
// every release brings a new alma.<hash>.wasm[.gz], and now and then a new
// wasm_exec.<hash>.js or another of the files it fetches (internal/webfiles).
// A Windows install that the NSIS installer updates in place keeps the old
// ones: File /r overwrites, it never removes, and each release left ~50 MB
// in alma-server\resources\web — 22 GB on the C: drive after a few hundred
// updates (Discord: 西里里). Wb1PruneWeb removes the ones the page no
// longer loads. macOS (a signed bundle swapped whole), the zip swap, the
// AppImage and .deb/.rpm installs replace the whole folder and leave none.

var wb1Versioned = lazyre.New(`^(alma\.[0-9a-f]{8,64}\.wasm|wasm_exec\.[0-9a-f]{8,64}\.js|[a-z-]+\.[0-9a-f]{12}\.(bin|ttf|wav))(\.gz)?$`)

// Wb1PruneWeb clears the Web UI of the app at exe of earlier versions'
// files, on Windows.
func Wb1PruneWeb(exe string) {
	if runtime.GOOS != "windows" || os.Getenv("ALMA_WB1_NO_PRUNE") == "1" {
		return
	}
	dir := filepath.Join(BundleDir(exe), "resources", "web")
	if n, freed := wb1Prune(dir); n > 0 {
		log.Printf("[web] removed %d files of earlier versions from %s (%d MB)", n, dir, freed>>20)
	}
}

// wb1Prune removes from dir the content-named files that its index.html
// does not load, and returns how many it removed and their bytes. A dir
// whose page loads none of them is left alone: then it is not a page
// this knows.
func wb1Prune(dir string) (n int, freed int64) {
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		return 0, 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	used := func(name string) bool {
		return strings.Contains(string(page), `"`+strings.TrimSuffix(name, ".gz")+`"`)
	}
	var stale []os.DirEntry
	kept := 0
	for _, e := range entries {
		if e.IsDir() || !wb1Versioned.MatchString(e.Name()) {
			continue
		}
		if used(e.Name()) {
			kept++
		} else {
			stale = append(stale, e)
		}
	}
	if kept == 0 {
		return 0, 0
	}
	for _, e := range stale {
		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			n++
			freed += size
		}
	}
	return n, freed
}
