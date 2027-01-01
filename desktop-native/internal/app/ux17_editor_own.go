package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// An editor Alma doesn't know (X: @ftfy6476): the last choice of "Open
// workspaces in" picks any app on this computer, and it joins the list.

const (
	edOwn     = "custom"        // the app the user picked, as an editor id
	edChoose  = "choose"        // the choice that picks one
	edOwnPref = "editor.custom" // its path
)

// edRenamed are the names editors' macOS apps have taken since. Cursor's
// has been Grok Build.app since 2026-11-30; its identifier, its command
// and its cursor:// links stayed as they were.
var edRenamed = map[string]string{"cursor": "Grok Build"}

// edMacFind is e as found in dirs, its mac the app's path; the new name
// first, as an update can leave the old app behind.
func edMacFind(e edApp, dirs []string) (edApp, bool) {
	for _, name := range []string{edRenamed[e.id], e.mac} {
		if name == "" {
			continue
		}
		for _, dir := range dirs {
			p := filepath.Join(dir, name+".app")
			if _, err := os.Stat(p); err != nil {
				continue
			}
			if name != e.mac {
				e.name = name
			}
			e.mac = p
			return e, true
		}
	}
	return e, false
}

// edOwnApp is the app the user picked, while it is still there.
func edOwnApp() (edApp, bool) {
	var path string
	if !artPrefGet(edOwnPref, &path) || path == "" {
		return edApp{}, false
	}
	if _, err := os.Stat(path); err != nil {
		return edApp{}, false
	}
	return edApp{edOwn, edAppName(path), path, path}, true
}

// edAppName is an app's name by its file: Winc.app, winc.exe,
// Winc.AppImage.
func edAppName(path string) string {
	name := path[strings.LastIndexAny(path, `/\`)+1:]
	switch ext := filepath.Ext(name); strings.ToLower(ext) {
	case ".app", ".exe", ".cmd", ".bat", ".appimage":
		return strings.TrimSuffix(name, ext)
	}
	return name
}

// edHere are the editors to choose from: those found, then the user's own.
func edHere() []edApp {
	found := edDetect()
	if own, ok := edOwnApp(); ok {
		return append(found[:len(found):len(found)], own)
	}
	return found
}

// edByID is the editor id as found on this computer, else as Alma knows
// it.
func edByID(id string) (edApp, bool) {
	for _, list := range [][]edApp{edHere(), edApps} {
		for _, e := range list {
			if e.id == id {
				return e, true
			}
		}
	}
	return edApp{}, false
}

// edRuns reports whether path is something edOpen can start on goos.
func edRuns(goos, path string) bool {
	if goos == "darwin" && strings.EqualFold(filepath.Ext(path), ".app") {
		return true
	}
	_, err := edLookPath(path)
	return err == nil
}

// edSetOwn makes path the chosen editor: one Alma knows as itself,
// anything else as the user's own.
func edSetOwn(goos, path string) error {
	path = strings.TrimRight(path, `/`)
	for _, e := range edDetect() {
		if path == e.mac || path == edProgram(goos, e) {
			artPrefSet(edPref, e.id)
			return nil
		}
	}
	if !edRuns(goos, path) {
		return errors.New(strings.ReplaceAll(i18n.T("settings.codingAgent.editorNotApp", "{{name}} isn't an app that can be opened"), "{{name}}", filepath.Base(path)))
	}
	artPrefSet(edOwnPref, path)
	artPrefSet(edPref, edOwn)
	return nil
}

// edPickFile is the open panel for an app (tests replace it).
var edPickFile = func(parent *mygo.Window) string {
	if !bdPickReady() {
		return ""
	}
	o := mygo.OpenDialogOptions{Parent: parent}
	switch runtime.GOOS {
	case "darwin":
		o.DefaultPath = "/Applications"
		o.Filters = []mygo.FileFilter{{Extensions: []string{"app"}}}
	case "windows":
		o.DefaultPath = os.Getenv("LOCALAPPDATA")
		o.Filters = []mygo.FileFilter{{Name: "Apps", Extensions: []string{"exe", "cmd", "bat"}}}
	}
	paths, err := mygo.Dialog.Open(o)
	if err != nil || len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// edPick lets the user pick an app as their editor, then runs done with
// its id on the UI thread.
func (a *App) edPick(parent *mygo.Window, done func(id string)) {
	go func() {
		path := edPickFile(parent)
		if path == "" {
			return
		}
		a.update(func() {
			if err := edSetOwn(runtime.GOOS, path); err != nil {
				a.showError(err.Error())
				return
			}
			if done != nil {
				id, _ := a.edFavorite()
				done(id)
			}
		})
	}()
}

// edOwnAt is how the user's own app opens loc, a file and its line. Most
// editors are built on VS Code and carry its product.json, which names
// their URL scheme; they take the same links and the same --goto. Others
// open the file alone.
func edOwnAt(goos string, e edApp, loc string) []string {
	scheme := edProduct(goos, e.mac)
	if scheme == "" {
		return nil
	}
	if goos == "darwin" {
		return []string{"open", "-a", e.mac, scheme + "://file" + filepath.ToSlash(loc)}
	}
	return []string{e.mac, "--goto", loc}
}

// edProduct is the URL scheme an app built on VS Code names in its
// product.json, "" for any other app (tests replace it).
var edProduct = func(goos, path string) string {
	files := []string{filepath.Join(path, "Contents", "Resources", "app", "product.json")}
	if goos != "darwin" {
		if p, err := filepath.EvalSymlinks(path); err == nil {
			path = p
		}
		dir := filepath.Dir(path)
		files = []string{ // Code.exe, or bin/code
			filepath.Join(dir, "resources", "app", "product.json"),
			filepath.Join(filepath.Dir(dir), "resources", "app", "product.json"),
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var v struct {
			URLProtocol string `json:"urlProtocol"`
		}
		if json.Unmarshal(b, &v) == nil && v.URLProtocol != "" {
			return v.URLProtocol
		}
	}
	return ""
}
