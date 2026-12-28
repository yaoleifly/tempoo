package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/webfiles"
)

// The Web UI of alma-server: this app compiled for browsers (GOOS=js
// GOARCH=wasm, main_js.go), a static site the server serves from
// resources/web (electron/server.ts, ALMA_WEB_DIR). almapack stages it into
// every package; `almapack -web-only <dir>` (pnpm build:web) builds it alone.

// webAssets are the page's own files beside the app (resources/web: the
// PWA manifest and home-screen icons).
const webAssets = "resources/web"

// buildWeb builds the site into dir: index.html, Go's loader, the app's
// WebAssembly and the big files it fetches when it needs them
// (internal/webfiles), all named by their content so the server may let
// browsers keep them (the page itself is never cached), the wasm only
// gzipped (the server sends it as is), and the PWA files.
func buildWeb(wt, dir, version string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".web-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	out := filepath.Join(stage, "alma.wasm")
	ldflags := "-s -w -X github.com/egoist/mygo.production=1 -X main.version=" + version
	logf("Compiling the Web UI (js/wasm)")
	if err := command(wt, []string{"GOOS=js", "GOARCH=wasm"}, "go", "build", "-trimpath", "-tags", "mygo_noinspector", "-ldflags", ldflags, "-o", out, "."); err != nil {
		return err
	}
	wasm, err := os.ReadFile(out)
	if err != nil {
		return err
	}
	if err := os.Remove(out); err != nil {
		return err
	}
	goroot, err := output(wt, "go", "env", "GOROOT")
	if err != nil {
		return err
	}
	loader, err := os.ReadFile(filepath.Join(strings.TrimSpace(goroot), "lib", "wasm", "wasm_exec.js"))
	if err != nil {
		return err
	}
	wasmName := "alma." + contentHash(wasm) + ".wasm"
	loaderName := "wasm_exec." + contentHash(loader) + ".js"
	gz, err := gzipped(wasm)
	if err != nil {
		return err
	}
	// The gzipped copy alone: the server sends it as is, or unzips it for
	// a browser that takes no gzip. The plain one was another 42 MB in
	// every update, the wasm changing with every release (Discord: tangcuyu).
	files := map[string][]byte{
		wasmName + ".gz": gz,
		loaderName:       loader,
	}
	names, err := addWebFiles(wt, files)
	if err != nil {
		return err
	}
	files["index.html"] = []byte(webPage(wasmName, loaderName, names))
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(stage, name), b, 0o644); err != nil {
			return err
		}
	}
	if err := copyTree(filepath.Join(wt, webAssets), stage); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(stage, dir); err != nil {
		return err
	}
	logf("Web UI: %s (%.1f MB, %.1f MB gzipped)", dir, float64(len(wasm))/1e6, float64(len(gz))/1e6)
	return nil
}

// addWebFiles adds the files of webfiles.Paths to files, the page's by
// their names there, and returns those names by the app's. Fonts go gzipped
// like the wasm; the others are compressed already.
func addWebFiles(wt string, files map[string][]byte) (map[string]string, error) {
	names := map[string]string{}
	for name, path := range webfiles.Paths {
		b, err := os.ReadFile(filepath.Join(wt, path))
		if err != nil {
			return nil, err
		}
		ext := filepath.Ext(name)
		hashed := strings.TrimSuffix(name, ext) + "." + contentHash(b) + ext
		names[name] = hashed
		if ext == ".ttf" {
			if b, err = gzipped(b); err != nil {
				return nil, err
			}
			hashed += ".gz"
		}
		files[hashed] = b
	}
	return names, nil
}

func gzipped(b []byte) ([]byte, error) {
	var gz bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	err := zw.Close()
	return gz.Bytes(), err
}

func contentHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:6])
}

// webPage is the shell: a spinner while the app loads, then the app's
// window, which fills the page. The bar colours are the default themes'
// window backgrounds (main.go). The app's fetch starts before the loader's:
// it is what the page waits for. files are the names of internal/webfiles.
//
// Safari keeps no answer over 10 MB, unzipped, and fetched the whole app at
// every reload (#164): there the page keeps the gzipped file itself, in
// IndexedDB, which plain http has too. Without a store, or with a broken
// one, it loads as elsewhere. Other browsers keep the file, and what they
// compiled it to along with it, which they would not for an answer made on
// the page.
func webPage(wasm, loader string, files map[string]string) string {
	list, _ := json.Marshal(files) // sorted by name
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover" />
    <meta name="color-scheme" content="light dark" />
    <title>Alma</title>
    <link rel="icon" type="image/png" href="icon-192.png" />
    <link rel="manifest" href="manifest.webmanifest" />
    <link rel="apple-touch-icon" href="apple-touch-icon.png" />
    <meta name="theme-color" media="(prefers-color-scheme: light)" content="#ffffff" />
    <meta name="theme-color" media="(prefers-color-scheme: dark)" content="#282c34" />
    <meta name="mobile-web-app-capable" content="yes" />
    <meta name="apple-mobile-web-app-capable" content="yes" />
    <meta name="apple-mobile-web-app-title" content="Alma" />
    <style>
      html { -webkit-tap-highlight-color: transparent; }
      html, body { margin: 0; height: 100%%; overflow: hidden; overscroll-behavior: none; background: light-dark(#ffffff, #282c34); }
      body { display: flex; align-items: center; justify-content: center; color: #8e8e93;
        font: 13px system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
      .spinner { width: 24px; height: 24px; animation: spin .8s steps(12) infinite; }
      .spinner line { stroke: currentColor; stroke-width: 2; stroke-linecap: round; }
      @keyframes spin { to { transform: rotate(360deg); } }
      .error { max-width: 80%%; white-space: pre-wrap; font: 12px ui-monospace, Menlo, monospace; }
    </style>
  </head>
  <body>
    <svg class="spinner" viewBox="0 0 24 24" role="progressbar" aria-label="Loading">
      <g transform="translate(12 12)">%[3]s</g>
    </svg>
    <script>
      window.almaFiles = %[4]s
      const wasm = "%[1]s"
      const whole = () => fetch(wasm)
      const asked = (r) => new Promise((ok, no) => { r.onsuccess = () => ok(r.result); r.onerror = () => no(r.error) })
      const orLate = (p) => Promise.race([p.catch(() => {}), new Promise((ok) => setTimeout(ok, 1000))])
      const kept = async () => {
        const open = indexedDB.open("alma-web", 1)
        open.onupgradeneeded = () => open.result.createObjectStore("files")
        const db = await orLate(asked(open))
        if (db) db.onversionchange = () => db.close()
        const store = (mode) => db.transaction("files", mode).objectStore("files")
        const old = db && await orLate(asked(store("readonly").get(wasm)))
        let zipped = old && old.stream()
        if (!zipped) {
          const r = await fetch(wasm + "?packed")
          if (!r.ok) throw new Error(r.status)
          zipped = r.body
          if (db) {
            const [now, copy] = zipped.tee()
            zipped = now
            new Response(copy).blob().then((b) => { const s = store("readwrite"); s.clear(); s.put(b, wasm) }).catch(() => {})
          }
        }
        return new Response(zipped.pipeThrough(new DecompressionStream("gzip")), { headers: { "Content-Type": "application/wasm" } })
      }
      const safari = navigator.vendor.startsWith("Apple") && "DecompressionStream" in window
      const app = safari ? kept() : whole()
      app.catch(() => {})
    </script>
    <script src="%[2]s"></script>
    <script>
      const go = new Go()
      const start = (app) => WebAssembly.instantiateStreaming(app, go.importObject)
      start(app)
        .catch((e) => { if (!safari) throw e; try { indexedDB.deleteDatabase("alma-web") } catch {} return start(whole()) })
        .then((r) => go.run(r.instance))
        .catch((e) => {
          const p = document.createElement("p")
          p.className = "error"
          p.textContent = "Alma did not load: " + e
          document.body.replaceChildren(p)
        })
    </script>
  </body>
</html>
`, wasm, loader, spinnerLines(), list)
}

func spinnerLines() string {
	var b strings.Builder
	for i := range 12 {
		fmt.Fprintf(&b, `<line y1="-5.5" y2="-10" opacity="%.2f" transform="rotate(%d)" />`, max(1-0.08*float64(i), 0.2), -30*i)
	}
	return b.String()
}
