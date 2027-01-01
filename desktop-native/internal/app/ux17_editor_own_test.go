package app

import (
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Cursor's macOS app is called Grok Build since 2026-11-30: it is found by
// either name, opened where it was found, and shown under the one it has.
func TestEdMacFind(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	app := func(d, name string) string {
		p := filepath.Join(d, name+".app")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cursor := edApps[0]
	dirs := []string{dir, other}
	if _, ok := edMacFind(cursor, dirs); ok {
		t.Fatal("found an editor in empty folders")
	}
	old := app(dir, "Cursor")
	if e, ok := edMacFind(cursor, dirs); !ok || e.name != "Cursor" || e.mac != old {
		t.Fatalf("before the rename: %+v %v", e, ok)
	}
	now := app(other, "Grok Build")
	if e, ok := edMacFind(cursor, dirs); !ok || e.id != "cursor" || e.name != "Grok Build" || e.mac != now {
		t.Fatalf("after the rename: %+v %v", e, ok)
	}
	zed := app(other, "Zed")
	if e, ok := edMacFind(edApps[2], dirs); !ok || e.name != "Zed" || e.mac != zed {
		t.Fatalf("an editor with one name: %+v %v", e, ok)
	}
}

// An app the user picks joins the editors, opens workspaces, and goes from
// the list once it is gone from the computer.
func TestEdOwnApp(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	dir := t.TempDir()
	vscode := edApps[1]
	vscode.mac = filepath.Join(dir, "Visual Studio Code.app")
	od, or, op := edDetect, edRun, edProduct
	t.Cleanup(func() { edDetect, edRun, edProduct = od, or, op })
	edDetect = func() []edApp { return []edApp{vscode} }
	var ran []string
	edRun = func(name string, args ...string) error { ran = append([]string{name}, args...); return nil }

	name, ext := "winc", ""
	switch runtime.GOOS {
	case "darwin":
		ext = ".app"
	case "windows":
		ext = ".exe"
	}
	path := filepath.Join(dir, name+ext)
	if ext == ".app" {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	a, _ := liveApp()
	if id, _ := a.edFavorite(); id != "vscode" {
		t.Fatalf("favorite before = %q", id)
	}
	if err := edSetOwn(runtime.GOOS, path); err != nil {
		t.Fatal(err)
	}
	if id, n := a.edFavorite(); id != edOwn || n != "winc" {
		t.Fatalf("favorite = %q %q", id, n)
	}
	var vals []string
	for _, o := range edOptions() {
		vals = append(vals, o.value)
	}
	if want := []string{"vscode", edOwn, edFiles, edChoose}; !slices.Equal(vals, want) {
		t.Fatalf("options = %q; want %q", vals, want)
	}
	if err := edOpen(edOwn, "/p"); err != nil {
		t.Fatal(err)
	}
	want := []string{path, "/p"}
	if ext == ".app" {
		want = []string{"open", "-a", path, "/p"}
	}
	if !slices.Equal(ran, want) {
		t.Fatalf("ran %q; want %q", ran, want)
	}

	// A line only where the app is built on VS Code.
	edProduct = func(string, string) string { return "" }
	if argv, u := edAtCommand(runtime.GOOS, edOwn, "/p/a.go", 4, 0); argv != nil || u != "" {
		t.Fatalf("at a line: %q %q", argv, u)
	}
	edProduct = func(string, string) string { return "winc" }
	want = []string{path, "--goto", "/p/a.go:4"}
	if ext == ".app" {
		want = []string{"open", "-a", path, "winc://file/p/a.go:4"}
	}
	if argv, _ := edAtCommand(runtime.GOOS, edOwn, "/p/a.go", 4, 0); !slices.Equal(argv, want) {
		t.Fatalf("at a line = %q; want %q", argv, want)
	}

	// Picking an app Alma knows is choosing that editor; a file that can't
	// be run is refused, and the choice stays.
	if runtime.GOOS == "darwin" {
		if err := edSetOwn("darwin", vscode.mac+"/"); err != nil {
			t.Fatal(err)
		}
		if id, _ := a.edFavorite(); id != "vscode" {
			t.Fatalf("a known app = %q", id)
		}
	}
	artPrefSet(edPref, edOwn)
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := edSetOwn(runtime.GOOS, note); err == nil {
		t.Fatal("a text file became the editor")
	}
	if id, _ := a.edFavorite(); id != edOwn {
		t.Fatalf("after a refusal = %q", id)
	}

	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if id, _ := a.edFavorite(); id != "vscode" {
		t.Fatalf("gone from the computer = %q", id)
	}
}

// product.json is read from the app's own folder on each system.
func TestEdProduct(t *testing.T) {
	put := func(parts ...string) {
		f := filepath.Join(parts...)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(`{"nameShort":"X","urlProtocol":"x"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	mac, win := filepath.Join(dir, "X.app"), filepath.Join(dir, "X")
	put(mac, "Contents", "Resources", "app", "product.json")
	put(win, "resources", "app", "product.json")
	for _, c := range []struct{ goos, path, want string }{
		{"darwin", mac, "x"},
		{"windows", filepath.Join(win, "X.exe"), "x"},
		{"linux", filepath.Join(win, "bin", "x"), "x"},
		{"darwin", filepath.Join(dir, "Y.app"), ""},
		{"linux", filepath.Join(dir, "Y", "bin", "y"), ""},
	} {
		if got := edProduct(c.goos, c.path); got != c.want {
			t.Errorf("%s %s = %q; want %q", c.goos, c.path, got, c.want)
		}
	}
}

func TestEdAppName(t *testing.T) {
	for in, want := range map[string]string{
		"/Applications/Winc.app":        "Winc",
		`C:\Users\x\winc\winc.exe`:      "winc",
		"/home/x/Winc-1.2.AppImage":     "Winc-1.2",
		"/usr/bin/kate":                 "kate",
		"/opt/some.editor/some.editor2": "some.editor2",
	} {
		if got := edAppName(in); got != want {
			t.Errorf("%s = %q; want %q", in, got, want)
		}
	}
}

// Settings › General: the last choice opens the panel, and the app picked
// there is the editor from then on. Nothing picked changes nothing.
func TestEdChooseInSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Winc")
	switch runtime.GOOS {
	case "darwin":
		path += ".app"
	case "windows":
		path += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	od, op := edDetect, edPickFile
	t.Cleanup(func() { edDetect, edPickFile = od, op })
	grok := edApps[0]
	grok.name = "Grok Build"
	edDetect = func() []edApp { return []edApp{grok, edApps[2]} }
	asked := make(chan string, 1)
	edPickFile = func(*mygo.Window) string { return <-asked }

	sh := newSettingsHarness(t, "general", 4000)
	sh.frames(10)
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "ed-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			png.Encode(f, sh.tt.Image())
		}
	}
	choose := func(from, picked string) {
		t.Helper()
		sh.click(t, from)
		sh.frames(20)
		shot("menu")
		sh.click(t, "Choose app…")
		asked <- picked
		time.Sleep(20 * time.Millisecond)
		sh.frames(20)
	}
	choose("Grok Build", "")
	if id, _ := sh.a.edFavorite(); id != "cursor" {
		t.Fatalf("nothing picked, favorite = %q", id)
	}
	choose("Grok Build", path)
	if id, n := sh.a.edFavorite(); id != edOwn || n != "Winc" {
		t.Fatalf("favorite = %q %q", id, n)
	}
	if !sh.tt.HasText("Winc") {
		t.Fatal("the row doesn't show the app picked")
	}
	i18n.SetLanguage("zh")
	sh.a.redrawAll()
	sh.frames(5)
	sh.click(t, "Winc")
	sh.frames(20)
	shot("zh")
}
