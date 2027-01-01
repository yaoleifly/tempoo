package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Open in editor, after T3Code's editor.openFavorite: ⌘O opens the open
// chat's workspace in the editor chosen in Settings → General → Coding
// Agent, the first one found on this computer until one is chosen. The
// file manager is always there to fall back on. Beside the workspace in
// the title, a code icon does the same, its tooltip naming the editor
// and the key.

// edApp is an editor: its macOS app, by name or where it was found, and
// its command elsewhere.
type edApp struct{ id, name, mac, cli string }

var edApps = []edApp{
	{"cursor", "Cursor", "Cursor", "cursor"},
	{"vscode", "VS Code", "Visual Studio Code", "code"},
	{"zed", "Zed", "Zed", "zed"},
	{"windsurf", "Windsurf", "Windsurf", "windsurf"},
	{"vscode-insiders", "VS Code Insiders", "Visual Studio Code - Insiders", "code-insiders"},
	{"sublime", "Sublime Text", "Sublime Text", "subl"},
	{"xcode", "Xcode", "Xcode", ""},
}

const (
	edFiles = "files" // the file manager
	edPref  = "editor.favorite"
)

func edFilesName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Finder"
	case "windows":
		return "File Explorer"
	}
	return "Files"
}

var (
	edMu    sync.Mutex
	edFound []edApp
	edDone  bool
)

// edDetect finds the editors on this computer, once (tests replace it).
var edDetect = func() []edApp {
	edMu.Lock()
	defer edMu.Unlock()
	if edDone {
		return edFound
	}
	edDone = true
	home, _ := os.UserHomeDir()
	for _, e := range edApps {
		if runtime.GOOS == "darwin" {
			if e, ok := edMacFind(e, []string{"/Applications", filepath.Join(home, "Applications")}); ok {
				edFound = append(edFound, e)
			}
		} else if e.cli != "" {
			if _, err := exec.LookPath(e.cli); err == nil {
				edFound = append(edFound, e)
			}
		}
	}
	return edFound
}

// edRun starts a program and leaves it running, with no console window
// on Windows (tests replace it).
var edRun = func(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	edNoConsole(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// edLookPath and edIsFile look for an editor's program (tests replace
// them).
var (
	edLookPath = exec.LookPath
	edIsFile   = func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && !fi.IsDir()
	}
)

// edWinExes are the programs editors' Windows commands start: code.cmd
// is a batch file cmd.exe runs, and Code.exe beside its bin folder takes
// the same arguments without it.
var edWinExes = map[string]string{
	"vscode":          "Code.exe",
	"vscode-insiders": "Code - Insiders.exe",
	"cursor":          "Cursor.exe",
	"windsurf":        "Windsurf.exe",
}

// edProgram is the program that opens a file in e on goos, "" when e is
// not on this computer. On Windows a batch command gives way to the
// editor's own program, found up its folders (VS Code: bin\code.cmd and
// Code.exe; Cursor: resources\app\bin\cursor.cmd and Cursor.exe), so
// no cmd.exe stands between.
func edProgram(goos string, e edApp) string {
	if e.cli == "" {
		return ""
	}
	p, err := edLookPath(e.cli)
	if err != nil || p == "" {
		return ""
	}
	if goos != "windows" {
		return p
	}
	if ext := strings.ToLower(filepath.Ext(p)); ext != ".cmd" && ext != ".bat" {
		return p
	}
	exe := edWinExes[e.id]
	if exe == "" {
		return p
	}
	dir := edWinDir(p)
	for i := 0; i < 4; i++ {
		if c := dir + `\` + exe; edIsFile(c) {
			return c
		}
		up := edWinDir(dir)
		if up == dir {
			break
		}
		dir = up
	}
	return p
}

// edWinDir is a Windows path's folder, read the same on any computer
// (tests run on all three).
func edWinDir(p string) string {
	i := strings.LastIndexAny(p, `\/`)
	switch {
	case i < 0:
		return p
	case i == 2 && p[1] == ':': // C:\x → C:\
		return p[:3]
	case i == 0:
		return p[:1]
	}
	return p[:i]
}

// edFavorite is the chosen editor if it is still here, else the first
// one found, else the file manager.
func (a *App) edFavorite() (id, name string) {
	found := edHere()
	var want string
	artPrefGet(edPref, &want)
	for _, e := range found {
		if e.id == want {
			return e.id, e.name
		}
	}
	if want != edFiles && len(found) > 0 {
		return found[0].id, found[0].name
	}
	return edFiles, edFilesName()
}

// edOptions are the choices for Settings: the editors found, the user's
// own, the file manager, then picking another app (edChoose).
func edOptions() []selOpt {
	var out []selOpt
	for _, e := range edHere() {
		out = append(out, selOpt{e.id, e.name})
	}
	return append(out, selOpt{edFiles, edFilesName()},
		selOpt{edChoose, i18n.T("settings.codingAgent.editorChoose", "Choose app…")})
}

// edOpen opens path with the editor id.
func edOpen(id, path string) error {
	if e, ok := edByID(id); ok && id != edFiles {
		// On macOS an app; the user's own may be a program instead.
		if runtime.GOOS == "darwin" && (id != edOwn || strings.EqualFold(filepath.Ext(e.mac), ".app")) {
			return edRun("open", "-a", e.mac, path)
		}
		if p := edProgram(runtime.GOOS, e); p != "" {
			return edRun(p, path)
		}
	}
	switch runtime.GOOS {
	case "darwin":
		return edRun("open", path)
	case "windows":
		return edRun("explorer", path)
	}
	return edRun("xdg-open", path)
}

// ux17OpenEditor is ⌘O: the open chat's workspace in the chosen editor.
func (a *App) ux17OpenEditor() {
	key := a.current
	sel := a.cmpWsSelection(key)
	if sel.id == "" {
		a.showToast(i18n.T("chat.noWorkspaceToOpen", "This chat has no workspace to open"))
		return
	}
	ws := a.cmpWsFind(sel.id)
	if ws == nil { // not fetched yet: once the list is in
		a.cmpWsLoad(false, func() {
			if a.current == key && a.cmpWsFind(sel.id) != nil {
				a.ux17OpenEditor()
			}
		})
		return
	}
	if fi, err := os.Stat(ws.Path); ws.RemoteHostID != nil || err != nil || !fi.IsDir() {
		a.showToast(i18n.T("chat.workspaceNotHere", "This workspace isn't on this computer"))
		return
	}
	id, _ := a.edFavorite()
	if err := edOpen(id, ws.Path); err != nil {
		a.showError(err.Error())
	}
}

// edIsLocal reports whether path, a workspace's folder, is one this computer
// can open; a server it lies on is the user's own (pathKnow).
func edIsLocal(path string) bool {
	pathKnow(path)
	return pathIs(path, pathFolder)
}

// ux17EditorCrumb is the code icon beside the title's workspace, when an
// editor is here to open it in (the name itself reveals the folder);
// right-click lists the others.
func (a *App) ux17EditorCrumb(c *ui.Context, p *theme.Palette, path string) {
	if !a.featOn(featOpenEditor) { // features_shown.go
		return
	}
	id, name := a.edFavorite()
	if id == edFiles || path == "" || !edIsLocal(path) {
		return
	}
	tip := strings.ReplaceAll(i18n.T("chat.openInEditorName", "Open in {{name}}"), "{{name}}", name)
	if v, ok := a.palBinding("openInEditor"); ok && v != "" {
		tip += "  " + kbLabel(v)
	}
	b := ui.ButtonBase(c.Key("cv-open-editor")).AlignItems(ui.Center).Label(tip).Tooltip(tip).Shrink(0)
	l := a.cvMetaLook() // chatview_title.go: a tool's box in the title strip
	fg := l.button(b, p, false)
	size, top := l.icon, l.iconTop
	if !l.strip {
		size, top = 11, 1
	}
	// Right-click picks another editor, which becomes the one ⌘O opens
	// (T3Code's Open in menu).
	b.ContextMenu(func(m *ui.Menu) {
		for _, o := range edOptions() {
			if o.value == edChoose {
				if m.Item(o.label).Chosen() {
					a.edPick(a.win, func(id string) {
						if err := edOpen(id, path); err != nil {
							a.showError(err.Error())
						}
					})
				}
				continue
			}
			if m.Item(o.label).Radio(o.value == id).Chosen() {
				artPrefSet(edPref, o.value)
				if err := edOpen(o.value, path); err != nil {
					a.showError(err.Error())
				}
			}
		}
	})
	b.Children(func() {
		ui.Icon(c, luCode).Size(size, size).TextColor(fg).Margin(top, 0, 0, 0)
	})
	if b.Clicked() {
		if err := edOpen(id, path); err != nil {
			a.showError(err.Error())
		}
	}
}
