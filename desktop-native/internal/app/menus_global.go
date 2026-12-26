package app

import (
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Global shortcuts, alma:// links and the text context menu.

// menusQuickChat is registerQuickChatShortcut with
// settings.keybindings.quickChat: missing is the platform default, ""
// unregisters.
func (a *App) menusQuickChat() {
	s := &a.menus.sys
	acc := "Ctrl+Shift+Space"
	if runtime.GOOS == "darwin" {
		acc = "Command+Shift+Space"
	}
	if kb, ok := a.settingAt("keybindings").(map[string]any); ok {
		if v, ok := kb["quickChat"].(string); ok {
			acc = v
		}
	}
	acc = a2QuickChatAcc(acc) // a2_shortcuts.go: live edit, macOS Ctrl+ to Cmd+
	if acc == s.quick {
		return
	}
	if s.quick != "" {
		mygo.GlobalShortcut.Unregister(s.quick)
		s.quick = ""
	}
	if acc == "" {
		return
	}
	if err := mygo.GlobalShortcut.Register(acc, func() {
		a.update(func() { a.palRun("toggle-quick-chat", "Quick Chat") })
	}); err != nil {
		log.Printf("Failed to register shortcut: %s: %v", acc, err)
		return
	}
	s.quick = acc
}

// menusAppsChanged is registerPromptAppShortcut for every enabled prompt
// app with a shortcut, and unregisterPromptAppShortcut for the rest, each
// time the list loads.
func (a *App) menusAppsChanged() {
	s := &a.menus.sys
	if !s.setUp {
		return
	}
	if s.apps == nil {
		s.apps = map[string]string{}
	}
	want := map[string]string{}
	for _, app := range a.menus.apps {
		if app.Shortcut != nil && *app.Shortcut != "" && (app.Enabled || c2PaKeepShortcut(app.ID, *app.Shortcut) || e2PaStillRegistered(s.apps, app.ID, *app.Shortcut)) { // c2_pa.go, e2_pa.go
			want[app.ID] = *app.Shortcut
		}
	}
	for id, acc := range s.apps {
		if want[id] != acc && !k1PaKeepDeleted(a.menus.apps, want, id, acc) { // k1_pa.go
			mygo.GlobalShortcut.Unregister(acc)
			delete(s.apps, id)
		}
	}
	for _, app := range a.menus.apps {
		acc, ok := want[app.ID]
		if !ok || s.apps[app.ID] == acc {
			continue
		}
		app := app
		if err := mygo.GlobalShortcut.Register(acc, func() {
			a.update(func() { a.palRunPromptApp(app) })
		}); err != nil {
			log.Printf("Failed to register shortcut %s for prompt app %s: %v", acc, app.Name, err)
			continue
		}
		s.apps[app.ID] = acc
	}
}

// MenusRegisterOpenHandlers wires OS open-URL and open-file callbacks. Calling
// it before mygo.App.Run ensures macOS cold-launch Apple Events (Finder "Open
// With" / Dock icon drops / alma:// links) are captured and queued until ready.
func (a *App) MenusRegisterOpenHandlers() {
	if a.menus.sys.openHooksSet {
		return
	}
	a.menus.sys.openHooksSet = true
	mygo.App.OnOpenURL(func(u string) { a.update(func() { a.menusDeliverLink(u) }) })
	mygo.App.OnOpenFile(func(p string) { a.update(func() { a.openPathRequest(p) }) })
}

// menusLinks handles alma:// links and local folder/file arguments from the OS,
// initial launch CLI args, and a second instance's command line; a second
// instance without one only brings the window forward.
func (a *App) menusLinks() {
	if mygo.App.IsPackaged() {
		if err := mygo.App.RegisterURLScheme("alma"); err != nil {
			log.Printf("[DeepLink] %v", err)
		}
	}
	a.MenusRegisterOpenHandlers()
	mygo.Screen.OnDisplaysChanged(func() {
		a.update(func() {
			if a.menusLive() {
				winBringOnScreen(a.win) // win_onscreen.go
			}
		})
	})
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		// mygo delivers the link itself (deliverArgs → OnOpenURL), as it does
		// the launch arguments: delivering it here too doubled every action.
		a.update(func() {
			if paths := openPathsFromArgs(args, workingDir); len(paths) > 0 {
				for _, p := range paths {
					a.openPathRequest(p)
				}
				return
			}
			if menusDeepLink(args) == "" && !a.gd1OnActivate() { // gd1_launch.go
				a.menusShowWindow()
			}
		})
	})
	wd, _ := openPathWorkDir()
	for _, p := range openPathsFromArgs(menusArgs(), wd) {
		a.openPathRequest(p)
	}
}

// menusArgs is the process's own arguments (a launch by link or path on Linux
// and Windows, or direct CLI launch on macOS).
var menusArgs = func() []string { return os.Args[1:] }

// menusDeliverLink is deliverDeepLink plus TeamNavHost's routes:
// alma://team and alma://team/join?link=<invite>, alma://new (?prompt=…),
// a new chat with the prompt in its composer, and alma://open?path=…
// (open a local folder or file in Alma).
func (a *App) menusDeliverLink(raw string) {
	a.menusShowWindow()
	u, err := url.Parse(raw)
	if err != nil || (!strings.EqualFold(u.Scheme, "alma") && !strings.EqualFold(u.Scheme, "tempoo")) {
		return
	}
	a.updRestoreMarkExplicit()
	if a.sessionLinkOpen(raw) { // session_link.go: alma:// or tempoo://thread/<id>
		return
	}
	route := strings.TrimRight(u.Host+u.Path, "/")
	switch route {
	case "auth", "monk/auth":
		a.monkDeliverAuthLink(u)
	case "skill/install", "skills/install":
		a.monkDeliverSkillInstallLink(u)
	case "team/join":
		if palTeamJoin != nil {
			palTeamJoin(a, u.Query().Get("link"))
			return
		}
		a.palRun("open-team", i18n.T("team.title", "Team"))
	case "team":
		a.palRun("open-team", i18n.T("team.title", "Team"))
	case "new", "chat/new":
		a.menusNewChatLink(u.Query().Get("prompt"))
	case "open":
		a.openPathRequest(u.Query().Get("path"))
	}
}

// menusNewChatLink opens a new chat with prompt staged in its composer,
// focused, caret at the end. It is never sent from here: any page or
// script can open an alma:// link, and a prompt can run tools, so the
// person presses Send.
func (a *App) menusNewChatLink(prompt string) {
	a.newChat()
	if prompt == "" {
		return
	}
	k := ""
	a.draft[k] = prompt
	a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus = len([]rune(prompt)), k, &k
}

// palTeamJoin opens the Team page with an invite filled in (the Team
// area registers it).
var palTeamJoin func(a *App, link string)

// menusContextMenu is setupContextMenu for text: Copy with a selection;
// in an editable field, Cut (with a selection), Paste and Select All; on
// a link, Open Link and Copy Link first (br_linkmenu.go).
func menusContextMenu() {
	brLinkMenu()
	ui.EditMenu = func(editable, selected bool) []ui.EditMenuItem {
		var out []ui.EditMenuItem
		if selected {
			out = append(out, ui.EditMenuItem{Label: i18n.T("common.copy", "Copy"), Command: "copy", Accelerator: "CmdOrCtrl+C"})
		}
		if editable {
			if selected {
				out = append(out, ui.EditMenuItem{Label: i18n.T("fileExplorer.contextMenu.cut", "Cut"), Command: "cut", Accelerator: "CmdOrCtrl+X"})
			}
			out = append(out,
				ui.EditMenuItem{Label: i18n.T("fileExplorer.contextMenu.paste", "Paste"), Command: "paste", Accelerator: "CmdOrCtrl+V"},
				ui.EditMenuItem{Label: i18n.T("common.selectAll", "Select All"), Command: "selectAll", Accelerator: "CmdOrCtrl+A"})
		}
		return out
	}
}
