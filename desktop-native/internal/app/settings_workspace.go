package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// WorkspaceSettings.tsx: the Projects card (list, rename, default,
// auto worktree, pins, delete) and the Remote Hosts card, with the
// RemoteFolderPicker and WorkspacePinsDialog dialogs
// (settings_workspace_dialogs.go). Changes go to the backend at once;
// the default project goes through updateSettings like the renderer's.

func init() {
	settingsPages["workspace"] = (*App).settingsWorkspace
}

type wsState struct {
	asked    bool
	loading  bool
	loadSeq  int
	showTemp bool
	list     []api.WSWorkspace
	git      map[string]bool

	hosts      []api.WSRemoteHost
	newHost    string
	addingHost bool
	addHostErr string
	testingID  string
	tests      map[string]*api.WSHostTest

	editingID   string
	editingName string
	deleteErr   string

	branch        map[string]*string // base branch inputs, by workspace id
	branchFocused map[string]bool

	picker wsPickerState
	pins   wsPinsState
}

// The filled Star (fill-current).
var siWsStarFilled = lucide(`<path fill="currentColor" d="M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"></path>`)

func (a *App) settingsWorkspace(c *ui.Context, p *theme.Palette) {
	st := pageState[wsState](&a.sw, "workspace")
	if !st.asked {
		st.asked = true
		a.wsLoadWorkspaces(st)
		a.wsLoadHosts(st)
	}
	sgStack(c, func() {
		a.n1WsProjectsCard(c, p, st)
		a.n1WsHostsCard(c, p, st)
		sAdvanced(c, p, "workspace", wsAdvancedAnchors, func() {
			a.wsAdvancedRows(c, p)
			if sSwitchRow(c, p, i18n.T("workspace.showTemporary", "Show temporary projects"), "", st.showTemp, false) {
				st.showTemp = !st.showTemp
				a.wsLoadWorkspaces(st)
			}
		})
	})
	a.wsPickerDialog(c, p, st)
	a.wsPinsDialog(c, p, st)
}

// ---- loading ----

func (a *App) wsLoadWorkspaces(st *wsState) {
	client := a.client
	if client == nil {
		return
	}
	st.loading = true
	st.loadSeq++
	seq, temp := st.loadSeq, st.showTemp
	go func() {
		list, err := client.WSWorkspaces(a.ctx, temp)
		git := map[string]bool{}
		if err == nil {
			type res struct {
				id string
				ok bool
			}
			ch := make(chan res)
			n := 0
			for _, w := range list {
				if w.IsWorktree {
					continue
				}
				n++
				go func(id string) {
					ok, err := client.WSIsGitRepo(a.ctx, id)
					ch <- res{id, ok && err == nil}
				}(w.ID)
			}
			for range n {
				r := <-ch
				git[r.id] = r.ok
			}
		}
		a.update(func() {
			if seq != st.loadSeq {
				return
			}
			st.loading = false
			if err != nil {
				return
			}
			st.list, st.git = list, git
		})
	}()
}

func (a *App) wsLoadHosts(st *wsState) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		hosts, err := client.WSRemoteHosts(a.ctx)
		if err != nil {
			return
		}
		a.update(func() { st.hosts = hosts })
	}()
}

// wsConfirm is window.confirm: a native message box, then then on OK.
// Headless it never confirms.
func (a *App) wsConfirm(msg string, then func()) {
	if !mygo.App.IsReady() {
		return
	}
	win := a.sw.win
	go func() {
		r, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent: win, Type: mygo.MessageQuestion, Message: msg,
			Buttons:      []string{i18n.T("common.ok", "OK"), i18n.T("common.cancel", "Cancel")},
			CancelButton: 1, DestructiveButtons: []int{0},
		})
		if err == nil && r.Button == 0 {
			a.update(then)
		}
	}()
}

func wsErrMsg(err error) string {
	var we *api.WSError
	if errors.As(err, &we) {
		return we.Message
	}
	return err.Error()
}

// ---- actions ----

func (a *App) wsAddWorkspace(st *wsState) {
	if !mygo.App.IsReady() || a.client == nil {
		return
	}
	client, win := a.client, a.sw.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, CreateDirectories: true})
		if err != nil || len(paths) == 0 || paths[0] == "" {
			return
		}
		path := paths[0]
		name := filepath.Base(path)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = path
		}
		w, err := client.WSCreateWorkspace(a.ctx, path, name, "")
		if err != nil {
			return
		}
		git, _ := client.WSIsGitRepo(a.ctx, w.ID)
		a.update(func() {
			st.list = append([]api.WSWorkspace{*w}, st.list...)
			if st.git == nil {
				st.git = map[string]bool{}
			}
			st.git[w.ID] = git
		})
	}()
}

func (a *App) wsDeleteWorkspace(st *wsState, id string) {
	a.wsConfirm(i18n.T("workspace.deleteConfirm", "Delete this project?"), func() {
		st.deleteErr = ""
		var removed *api.WSWorkspace
		for i, w := range st.list {
			if w.ID == id {
				removed = &st.list[i]
				break
			}
		}
		var gone api.WSWorkspace
		if removed != nil {
			gone = *removed
		}
		st.list = wsFilter(st.list, func(w api.WSWorkspace) bool { return w.ID != id })
		client := a.client
		go func() {
			err := client.WSDeleteWorkspace(a.ctx, id)
			if err == nil {
				return
			}
			a.update(func() {
				if removed != nil {
					st.list = append(st.list, gone)
				}
				if wsErrMsg(err) == "Cannot delete the default workspace" {
					st.deleteErr = i18n.T("workspace.deleteDefaultForbidden", "The default project cannot be deleted.")
				} else {
					st.deleteErr = wsErrMsg(err)
				}
			})
		}()
	})
}

func wsFilter(list []api.WSWorkspace, keep func(api.WSWorkspace) bool) []api.WSWorkspace {
	out := make([]api.WSWorkspace, 0, len(list))
	for _, w := range list {
		if keep(w) {
			out = append(out, w)
		}
	}
	return out
}

// wsPatch applies fn to the workspace optimistically and sends patch,
// undoing fn's change (restore) when the server refuses it.
func (a *App) wsPatch(st *wsState, id string, patch map[string]any, fn, restore func(*api.WSWorkspace)) {
	for i := range st.list {
		if st.list[i].ID == id {
			fn(&st.list[i])
		}
	}
	client := a.client
	if client == nil {
		return
	}
	go func() {
		if err := client.WSUpdateWorkspace(a.ctx, id, patch); err != nil {
			a.update(func() {
				for i := range st.list {
					if st.list[i].ID == id {
						restore(&st.list[i])
					}
				}
			})
		}
	}()
}

func (a *App) wsSaveEdit(st *wsState, id string) {
	name := strings.TrimSpace(st.editingName)
	if name == "" {
		return
	}
	old := ""
	for _, w := range st.list {
		if w.ID == id {
			old = w.Name
		}
	}
	st.editingID, st.editingName = "", ""
	a.wsPatch(st, id, map[string]any{"name": name},
		func(w *api.WSWorkspace) { w.Name = name },
		func(w *api.WSWorkspace) {
			if old != "" {
				w.Name = old
			}
		})
}

// wsSetDefault is handleSetDefaultWorkspace: general.defaultWorkspaceId
// saved at once, outside the window's Save.
func (a *App) wsSetDefault(id string) {
	if id == "" {
		a.wsSaveGeneral("defaultWorkspaceId", nil)
		return
	}
	a.wsSaveGeneral("defaultWorkspaceId", id)
}

// wsAutoWorktreeAll: every git project starts its new chats in a worktree,
// whatever its own Auto Worktree switch says.
func (a *App) wsAutoWorktreeAll() bool { return truthy(a.settingAt("general.autoWorktreeAll")) }

// wsAutoCleanupWorktrees: alma-server removes a worktree's folder once all
// its chats are archived or deleted (electron/worktree-auto-cleanup.ts).
func (a *App) wsAutoCleanupWorktrees() bool {
	return truthy(a.settingAt("general.autoCleanupWorktrees"))
}

// wsWorktreesDirPath is where this computer's worktrees go, the auto
// worktrees of chats and herdr's (electron/worktrees-dir.ts,
// server-go/internal/worktreedir); unset is ~/alma/worktrees (X:
// @lingran7031, whose C drive filled up on Windows).
const wsWorktreesDirPath = "general.worktreesDir"

// wsChatsDirPath is where chats without a project keep their files, a
// folder a day (server-go/internal/threadshttp SessionRoot); unset is
// ~/Documents/Alma. Until now only `alma config set` changed it (Discord:
// aLezy).
const wsChatsDirPath = "general.sessionWorkspaceRoot"

var wsAdvancedAnchors = map[string]bool{
	"settings-workspace-worktrees-dir":       true,
	"settings-workspace-chats-dir":           true,
	"settings-workspace-default-remote":      true,
	"settings-workspace-default-base-branch": true,
	"settings-workspace-branch-prefix":       true,
	"settings-workspace-push-after-commit":   true,
	"settings-workspace-commit-instructions": true,
}

// wsAdvancedRows holds folder locations and the Git defaults for all projects.
func (a *App) wsAdvancedRows(c *ui.Context, p *theme.Palette) {
	a.wsDirRow(c, p, "chats-dir", i18n.T("workspace.chatsDir", "Chat folder"), wsChatsDirPath, "Documents", "Alma")
	a.wsDirRow(c, p, "worktrees-dir", i18n.T("workspace.worktreesDir", "Worktree folder"), wsWorktreesDirPath, "alma", "worktrees")
	a.sw.wsGitRows(c, p)
}

// wsDirRow is one folder: a path field whose placeholder is the default
// (def, under the home folder), and (for this computer's settings) the
// folder picker. Emptied, the setting goes and the default is back.
func (a *App) wsDirRow(c *ui.Context, p *theme.Palette, key, title, path string, def ...string) {
	s := &a.sw
	a2Mark(c, p, "settings-workspace-"+key, sRowOf(c.Key(key), p, sRowSpec{
		title: title,
		control: func() {
			ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(260).AlignItems(ui.Stretch).Children(func() {
					s.netSInput(c, p, path, a.wsDirDefault(def...), false, true)
				})
				if a.rcRemote() { // another computer's settings: its folders aren't this one's
					return
				}
				pick := mgBtn(c.Key(key+"-pick"), p, btnOpt{V: btnOutline, Icon: siWsFolder, IconOnly: true,
					Label: i18n.T("workspace.worktreesDirChoose", "Choose folder…")})
				if pick.Clicked() {
					a.pickFolder(func(dir string) { s.set(path, dir) })
				}
			})
		}}))
}

// wsDirDefault is a folder field's placeholder: the default folder, as this
// computer names it (~ for another computer's).
func (a *App) wsDirDefault(under ...string) string {
	if !a.rcRemote() {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(append([]string{home}, under...)...)
		}
	}
	return "~/" + strings.Join(under, "/")
}

// wsSaveGeneral saves general.<key> at once, outside the window's Save; a
// nil v removes it.
func (a *App) wsSaveGeneral(key string, v any) {
	s := &a.sw
	general := map[string]any{}
	if g, ok := s.saved["general"].(map[string]any); ok {
		general, _ = deepCopy(g).(map[string]any)
	}
	general[key] = v
	apply := func(m map[string]any) {
		if m == nil {
			return
		}
		g, ok := m["general"].(map[string]any)
		if !ok {
			g = map[string]any{}
			m["general"] = g
		}
		if v == nil {
			delete(g, key)
		} else {
			g[key] = v
		}
	}
	prevSaved, _ := deepCopy(s.saved).(map[string]any)
	prevLocal, _ := deepCopy(s.local).(map[string]any)
	prevTree, _ := deepCopy(a.settingsTree).(map[string]any)
	apply(s.saved)
	apply(s.local)
	tree, _ := deepCopy(a.settingsTree).(map[string]any)
	if tree == nil {
		tree = map[string]any{}
	}
	apply(tree)
	a.settingsTree = tree
	client := a.client
	if client == nil {
		return
	}
	go func() {
		err := client.UpdateSettings(a.ctx, map[string]any{"general": general})
		if err != nil {
			a.update(func() { s.saved, s.local, a.settingsTree = prevSaved, prevLocal, prevTree })
		}
	}()
}

func (a *App) wsAddHost(st *wsState) {
	target := strings.TrimSpace(st.newHost)
	if target == "" || st.addingHost || a.client == nil {
		return
	}
	st.addingHost, st.addHostErr = true, ""
	client := a.client
	go func() {
		_, err := client.WSCreateRemoteHost(a.ctx, "", target, "")
		var we *api.WSError
		dup := errors.As(err, &we) && we.Host != nil
		var hosts []api.WSRemoteHost
		if err == nil || dup {
			hosts, _ = client.WSRemoteHosts(a.ctx)
		}
		a.update(func() {
			st.addingHost = false
			if err != nil && !dup {
				st.addHostErr = wsErrMsg(err)
				return
			}
			st.newHost = ""
			if hosts != nil {
				st.hosts = hosts
			}
		})
	}()
}

func (a *App) wsTestHost(st *wsState, id string) {
	if a.client == nil {
		return
	}
	st.testingID = id
	client := a.client
	go func() {
		r, err := client.WSTestRemoteHost(a.ctx, id)
		if err != nil {
			r = &api.WSHostTest{Error: wsErrMsg(err)}
		}
		a.update(func() {
			if st.tests == nil {
				st.tests = map[string]*api.WSHostTest{}
			}
			st.tests[id] = r
			st.testingID = ""
		})
	}()
}

func (a *App) wsDeleteHost(st *wsState, id string) {
	a.wsConfirm(i18n.T("workspace.remote.deleteHostConfirm", "Remove this host?"), func() {
		st.deleteErr = ""
		client := a.client
		go func() {
			err := client.WSDeleteRemoteHost(a.ctx, id)
			a.update(func() {
				if err == nil {
					out := st.hosts[:0:0]
					for _, h := range st.hosts {
						if h.ID != id {
							out = append(out, h)
						}
					}
					st.hosts = out
					return
				}
				var we *api.WSError
				if errors.As(err, &we) && we.WorkspaceCount > 0 {
					st.deleteErr = i18n.T("workspace.remote.deleteHostHasProjects", "This host still has projects and cannot be removed.")
				} else {
					st.deleteErr = wsErrMsg(err)
				}
			})
		}()
	})
}

func (a *App) wsVisible(st *wsState) []api.WSWorkspace {
	if st.showTemp {
		return st.list
	}
	return wsFilter(st.list, func(w api.WSWorkspace) bool { return !w.IsTemporary })
}

// wsButton is Alma's one text button (mgBtn) with an optional leading
// icon; spin swaps the icon for a spinning Loader2. iconGap is kept for
// its callers: mgBtn's own icon gap applies.
func wsButton(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, iconGap float32, label string, h float32, disabled, spin bool) ui.Element {
	_ = iconGap
	if spin {
		icon = siAbLoader2
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: h <= 26.5, Icon: icon, Spin: spin, Label: label, Disabled: disabled}).Shrink(0)
}

// ---- Remote Hosts card ----
