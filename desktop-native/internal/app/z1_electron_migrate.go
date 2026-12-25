package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// Taking over from the Electron app. Installed Electron users get the
// native app through Electron's own auto-update (latest*.yml on
// updates.alma.now), installed over the Electron app in place. The first
// native launch then carries over what lived only in the Electron
// process: the main window's bounds and the renderer's localStorage. The
// backend data (alma.db, settings, workspaces) is shared already:
// sidecar.DataDir is Electron's userData.
//
// Z1MigrateElectron runs before the first window and is idempotent: the
// window state converts only from Electron's format, and the
// localStorage import runs once, recorded by a marker file.
//
// Electron's localStorage database held every site opened in Alma's browser
// too, and until 0.4.3013 the import took them all: thousands of a site's
// keys, megabytes written again with every setting that changed (postmortem
// 434). z1DropSiteKeys takes them out of what an earlier version imported.

// z1ElectronUserData is Electron's app.getPath('userData') of the "alma"
// package; tests point it elsewhere.
var z1ElectronUserData = func() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "alma")
}

// z1NativeUserData is mygo's PathUserData (UserConfigDir/Alma): the same
// directory as Electron's on macOS and Windows, ~/.config/Alma on Linux.
var z1NativeUserData = func() string {
	d, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return ""
	}
	return d
}

// z1MarkerPath records that the localStorage import ran.
var z1MarkerPath = func() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "alma-native", "electron-imported")
}

// z1LSMaxValue skips values larger than this (caches, drafts of whole
// documents): ui-prefs.json is rewritten whole when something changes.
const z1LSMaxValue = 64 << 10

// Z1AppImageExitAfterInstall reports whether electron-updater's
// AppImageUpdater started this AppImage only to finish an install
// (APPIMAGE_EXIT_AFTER_INSTALL=true, run synchronously while the old app
// quits): the app must exit at once.
func Z1AppImageExitAfterInstall() bool {
	return runtime.GOOS == "linux" && os.Getenv("APPIMAGE_EXIT_AFTER_INSTALL") == "true"
}

// Z1MigrateElectron imports the Electron app's window bounds and
// localStorage. Call it before app.New and the first window.
func Z1MigrateElectron() {
	if os.Getenv("TEMPOO_ALLOW_ELECTRON_IMPORT") != "1" || os.Getenv("ALMA_NO_ELECTRON_IMPORT") == "1" {
		return
	}
	old, native := z1ElectronUserData(), z1NativeUserData()
	if old == "" || native == "" {
		return
	}
	z1MigrateWindowState(filepath.Join(old, "window-state.json"), filepath.Join(native, "window-state.json"))
	if !z1SameDir(old, native) {
		z1CopyIfAbsent(filepath.Join(old, "quick-chat-window-state.json"), filepath.Join(native, "quick-chat-window-state.json"))
	}
	marker := z1MarkerPath()
	if marker == "" {
		return
	}
	ldb := filepath.Join(old, "Local Storage", "leveldb")
	if b, err := os.ReadFile(marker); err == nil {
		if strings.TrimSpace(string(b)) == "1" { // imported with the sites' keys
			z1Background(func() {
				z1DropSiteKeys(ldb)
				_ = os.WriteFile(marker, []byte(z1MarkerDone), 0o644)
			})
		}
		return
	}
	z1ImportLocalStorage(ldb)
	z1RemoveUpdaterCache()
	_ = os.MkdirAll(filepath.Dir(marker), 0o755)
	_ = os.WriteFile(marker, []byte(z1MarkerDone), 0o644)
}

// z1MarkerDone is what the marker says once only Alma's own keys are in the
// native stores; an import that took the sites' keys too wrote "1".
const z1MarkerDone = "2\n"

// z1Background runs fn once the start is over; tests run it at once.
var z1Background = func(fn func()) { time.AfterFunc(5*time.Second, fn) }

// z1OwnOrigin is whether origin is Alma's own page: the packaged app's
// (file://) or its dev server's, rather than a site open in its browser.
func z1OwnOrigin(origin string) bool {
	return strings.HasPrefix(origin, "file://") || origin == "http://localhost:5173"
}

func z1SameDir(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	if runtime.GOOS == "linux" {
		return a == b
	}
	return strings.EqualFold(a, b)
}

// z1ElectronWindowState is Electron's window-state.json (main.ts
// saveWindowState).
type z1ElectronWindowState struct {
	Width       *int  `json:"width"`
	Height      *int  `json:"height"`
	X           *int  `json:"x"`
	Y           *int  `json:"y"`
	IsMaximized *bool `json:"isMaximized"`
}

// z1MigrateWindowState rewrites Electron's state as mygo's
// {"main": WindowState}. src and dst are one file on macOS and Windows: a
// file already in mygo's format is left alone, as is an existing dst.
func z1MigrateWindowState(src, dst string) {
	b, err := os.ReadFile(src)
	if err != nil {
		return
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return
	}
	if _, electron := top["width"]; !electron {
		return // mygo's format already (or unknown)
	}
	var e z1ElectronWindowState
	if json.Unmarshal(b, &e) != nil || e.Width == nil || e.Height == nil || *e.Width < 200 || *e.Height < 150 {
		return
	}
	if !z1SameDir(filepath.Dir(src), filepath.Dir(dst)) {
		if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
	st := mygo.WindowState{Width: *e.Width, Height: *e.Height}
	if e.X != nil && e.Y != nil {
		st.X, st.Y = *e.X, *e.Y
	} else {
		return // mygo has no "centered" state; let it place the window
	}
	if e.IsMaximized != nil {
		st.Maximized = *e.IsMaximized
	}
	out, err := json.MarshalIndent(map[string]mygo.WindowState{"main": st}, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	if os.WriteFile(dst+".tmp", out, 0o644) == nil {
		_ = os.Rename(dst+".tmp", dst)
	}
}

func z1CopyIfAbsent(src, dst string) {
	if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	_ = os.WriteFile(dst, b, 0o644)
}

// z1LSReadAll reads every live localStorage key of the leveldb at dir whose
// origin passes from (nil: any), preferring the packaged app's file:// origin
// over the others.
func z1LSReadAll(dir string, from func(origin string) bool) map[string]string {
	files, _ := os.ReadDir(dir)
	type ent struct {
		c3LSEntry
		key string
	}
	best := map[string]ent{} // origin \x00 key
	add := func(userKey []byte, seq uint64, deleted bool, value []byte) {
		if len(userKey) < 3 || userKey[0] != '_' {
			return
		}
		i := bytes.IndexByte(userKey, 0)
		if i < 1 || i+1 >= len(userKey) {
			return
		}
		origin, enc, raw := string(userKey[1:i]), userKey[i+1], userKey[i+2:]
		if from != nil && !from(origin) {
			return
		}
		var key string
		switch enc {
		case 1:
			r := make([]rune, len(raw))
			for j, c := range raw {
				r[j] = rune(c)
			}
			key = string(r)
		case 0:
			s, ok := c3LSValue(append([]byte{0}, raw...))
			if !ok {
				return
			}
			key = s
		default:
			return
		}
		id := origin + "\x00" + key
		if e, ok := best[id]; ok && e.seq >= seq {
			return
		}
		best[id] = ent{c3LSEntry{seq: seq, deleted: deleted, origin: origin, value: append([]byte{}, value...)}, key}
	}
	for _, f := range files {
		name := f.Name()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		switch filepath.Ext(name) {
		case ".log":
			c3LDBLog(raw, add)
		case ".ldb", ".sst":
			c3LDBTable(raw, add)
		}
	}
	var live []ent
	for _, e := range best {
		if !e.deleted {
			live = append(live, e)
		}
	}
	// file:// last, so it wins; else the newest write wins.
	sort.Slice(live, func(i, j int) bool {
		fi, fj := strings.HasPrefix(live[i].origin, "file://"), strings.HasPrefix(live[j].origin, "file://")
		if fi != fj {
			return fj
		}
		return live[i].seq < live[j].seq
	})
	out := map[string]string{}
	for _, e := range live {
		if v, ok := c3LSValue(e.value); ok {
			out[e.key] = v
		}
	}
	return out
}

// z1LSImported is what the import takes of ls.
func z1LSImported(ls map[string]string) map[string]string {
	for k, v := range ls {
		if len(v) > z1LSMaxValue || strings.HasPrefix(k, "META:") {
			delete(ls, k)
		}
	}
	return ls
}

// z1PrefValue is localStorage's string v as ui-prefs.json holds it: JSON as
// such, another string as a JSON string.
func z1PrefValue(v string) json.RawMessage {
	if json.Valid([]byte(v)) {
		return json.RawMessage(v)
	}
	b, _ := json.Marshal(v)
	return b
}

// z1DropSiteKeys takes the sites' keys an earlier import brought in out of
// the native stores: those Alma's own pages never had and whose value is
// still the site's, as the old database, which stays as it is, proves. What
// it can't prove stays.
func z1DropSiteKeys(dir string) {
	sites := z1LSImported(z1LSReadAll(dir, nil)) // as that import read them
	for k := range z1LSReadAll(dir, z1OwnOrigin) {
		delete(sites, k)
	}
	if len(sites) == 0 {
		return
	}
	same := func(a, b json.RawMessage) bool { // as the file writes them: no spaces, < escaped
		x, errA := json.Marshal(a)
		y, errB := json.Marshal(b)
		return errA == nil && errB == nil && bytes.Equal(x, y)
	}
	artPrefsMu.Lock()
	kept := map[string]json.RawMessage{} // a new map: one made small keeps its size
	held := artPrefsLoad()
	n := len(held)
	for k, raw := range held {
		if v, ok := sites[k]; !ok || !same(raw, z1PrefValue(v)) {
			kept[k] = raw
		}
	}
	artPrefsData = kept
	n -= len(kept)
	artPrefsMu.Unlock()
	if n > 0 {
		artPrefsChanged()
	}
	cvLocalGet("") // loads
	cvLocal.mu.Lock()
	own := map[string]string{}
	for k, held := range cvLocal.m {
		if v, ok := sites[k]; !ok || held != v {
			own[k] = held
		}
	}
	m := len(cvLocal.m) - len(own)
	cvLocal.m = own
	cvLocal.mu.Unlock()
	if m > 0 {
		cvLocalChanged()
	}
	LocalFlush() // before the marker says it is done
	log.Printf("localStorage import: took %d and %d keys of sites back out", n, m)
}

// z1ImportLocalStorage merges the Electron localStorage into the native
// stores that stand in for it, never over a key the native app has set:
// ui-prefs.json (artPrefs: JSON values as such, other strings as JSON
// strings), native-local-storage.json (cvLocal), native-ui-local.json
// (pmLocal), and the files of the debug panel and the crew panel.
func z1ImportLocalStorage(dir string) {
	ls := z1LSImported(z1LSReadAll(dir, z1OwnOrigin))
	if len(ls) == 0 {
		return
	}
	// ui-prefs.json
	artPrefsMu.Lock()
	prefs := artPrefsLoad()
	n := 0
	for k, v := range ls {
		if _, ok := prefs[k]; ok {
			continue
		}
		prefs[k] = z1PrefValue(v)
		n++
	}
	if p := artPrefsPath(); p != "" && n > 0 {
		if all, err := json.Marshal(prefs); err == nil {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, all, 0o644)
		}
	}
	artPrefsMu.Unlock()
	// native-local-storage.json
	cvLocalGet("") // loads
	cvLocal.mu.Lock()
	n = 0
	for k, v := range ls {
		if _, ok := cvLocal.m[k]; !ok {
			cvLocal.m[k] = v
			n++
		}
	}
	b, err := json.Marshal(cvLocal.m)
	cvLocal.mu.Unlock()
	if p := cvLocalPath(); p != "" && err == nil && n > 0 {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o644)
	}
	// native-ui-local.json
	if v, ok := ls["alma-show-external-threads"]; ok {
		pmLocal.Lock()
		pmLocalLoad()
		_, set := pmLocal.m["alma-show-external-threads"]
		pmLocal.Unlock()
		if !set {
			pmLocalSet("alma-show-external-threads", v == "true")
		}
	}
	if v, ok := ls["debug-panel-geometry"]; ok && json.Valid([]byte(v)) {
		z1WriteIfAbsent(cvDbgGeoPath(), []byte(v))
	}
	if v, ok := ls["agent-crew-panel-width"]; ok {
		var w float64
		if json.Unmarshal([]byte(v), &w) == nil && w > 0 {
			z1WriteIfAbsent(cvCrewWidthPath(), []byte(v))
		}
	}
}

func z1WriteIfAbsent(p string, b []byte) {
	if p == "" {
		return
	}
	if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// z1RemoveUpdaterCache deletes electron-updater's download cache
// (updaterCacheDirName "alma-updater"), which held the native installer
// that replaced Electron, and Squirrel.Mac's staging directory.
func z1RemoveUpdaterCache() {
	var dirs []string
	switch runtime.GOOS {
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs,
				filepath.Join(home, "Library", "Caches", "alma-updater"),
				filepath.Join(home, "Library", "Caches", "com.yetone.alma.ShipIt"))
		}
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			dirs = append(dirs, filepath.Join(d, "alma-updater"))
		}
	default:
		if d, err := os.UserCacheDir(); err == nil {
			dirs = append(dirs, filepath.Join(d, "alma-updater"))
		}
	}
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
}

// Z1AfterReady carries over Electron's open-at-login entry, once the app
// is ready: on Windows Electron's Run value has the same name (the
// AppUserModelId com.yetone.alma, mygo's identifier) but no mygo login
// argument, so the setting would read as off.
func Z1AfterReady() {
	if z1ElectronLoginItem() && !mygo.App.OpenAtLogin() {
		_ = mygo.App.SetOpenAtLogin(true)
	}
}
