package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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

	btnW float32 // the header buttons' widths, for wsHeaderFit

	picker wsPickerState
	pins   wsPinsState
}

// The filled Star (fill-current).
var siWsStarFilled = lucide(`<path fill="currentColor" d="M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"></path>`)

const (
	wsBaseSize = 13.0 // text-base at the 13px root
	wsBaseLH   = 1.4  // its line height
	wsIconBtnW = 22.8 // size="icon" h-8 w-8 under the density rules
	wsIconBtnH = 26.0
)

func (a *App) settingsWorkspace(c *ui.Context, p *theme.Palette) {
	st := pageState[wsState](&a.sw, "workspace")
	if !st.asked {
		st.asked = true
		a.wsLoadWorkspaces(st)
		a.wsLoadHosts(st)
	}
	sgStack(c, func() {
		a.n1WsProjectsCard(c, p, st) // n1: e4daf3ae restyle (was wsProjectsCard)
		a.n1WsHostsCard(c, p, st)    // n1: (was wsHostsCard)
		sAdvanced(c, p, "workspace", wsAdvancedAnchors, func() { a.wsAdvancedRows(c, p) })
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
		_, err := client.WSCreateRemoteHost(a.ctx, target, "")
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

// wsErrorBox is the deleteError alert: red-50 box, AlertCircle, X.
func wsErrorBox(c *ui.Context, p *theme.Palette, st *wsState) {
	fg, bg, bd := ui.Hex("#a16e67"), ui.Hex("#fef2f2"), ui.Hex("#fecaca")
	if p.Dark {
		fg, bg, bd = ui.Hex("#c2918e"), ui.Hex("#3e1f1d").Alpha(0.3), ui.Hex("#734843")
	}
	ui.Row(c).Margin(0, 0, sgStackY, 0).Padding(sgListItemPad).Radius(sgRadius).Border(sgRule, bd).Background(bg).Gap(sgIconX).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, siWsCircleAlert).Size(16, 16).Shrink(0).TextColor(fg).Margin(sgTextY, 0, 0, 0)
		ui.Text(c, st.deleteErr).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
		b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("common.close", "Close"))
		if b.Hovered() {
			b.Background(rowHover(p))
		}
		b.Children(func() { ui.Icon(c, siWsX).Size(14, 14).TextColor(fg) })
		if b.Clicked() {
			st.deleteErr = ""
		}
	})
}

// wsRowSurface is a list row: p-3 rounded-lg border bg-card,
// hover:bg-muted transition-colors.
func wsRowSurface(e ui.Element, p *theme.Palette) ui.Element {
	bg := p.Card
	if !p.Dark {
		bg = ui.Hex("#f8fafc")
	}
	if e.Hovered() {
		bg = p.Muted
	}
	return e.Padding(sgListItemPad).Gap(sgListItemPad).AlignItems(ui.Center).Radius(sgRadius).Border(sgRule, p.Border).Background(bg).
		Transition(colorFade(hoverDuration))
}

func (a *App) wsRow(c *ui.Context, p *theme.Palette, st *wsState, w api.WSWorkspace, defaultID string) {
	T := i18n.T
	isGit := st.git[w.ID]
	isDefault := defaultID != "" && defaultID == w.ID
	editing := st.editingID == w.ID
	row := ui.Row(c)
	wsRowSurface(row, p).Children(func() {
		icon := siWsFolderOpen
		if w.RemoteHostID != nil && *w.RemoteHostID != "" {
			icon = siWsServer
		}
		ui.Icon(c, icon).Size(20, 20).Shrink(0).TextColor(p.MutedForeground)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			if editing {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
					in := g2Input(c.Key("ws-rename"), p, &st.editingName, "", 0).Grow(1).AutoFocus()
					if in.Submitted() {
						a.wsSaveEdit(st, w.ID)
					} else if in.Focused() && c.Shortcut(0, ui.KeyEscape) {
						st.editingID, st.editingName = "", ""
					}
					if wsGhostIcon(c, p, siWsCheck, T("common.save", "Save"), p.Foreground, ui.Color{}, false).Clicked() {
						a.wsSaveEdit(st, w.ID)
					}
					if wsGhostIcon(c, p, siWsX, T("common.cancel", "Cancel"), p.Foreground, ui.Color{}, false).Clicked() {
						st.editingID, st.editingName = "", ""
					}
				})
				return
			}
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, w.Name).FontSize(wsBaseSize).FontWeight(500).LineHeight(czDenLH()).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
				if isDefault {
					wsTag(c, siWsStarFilled, T("workspace.isDefault", "Default"), p.Primary, p.Primary.Alpha(0.1))
				}
				if w.IsTemporary {
					wsTag(c, nil, T("workspace.temporary", "Temp"), p.MutedForeground, p.Muted)
				}
				if w.IsWorktree && w.WorktreeBranch != nil && *w.WorktreeBranch != "" {
					wsBadge(c, p, siWsGitBranch, *w.WorktreeBranch, p.Foreground, p.Secondary, ui.Transparent)
				}
				if isGit && !w.IsWorktree {
					wsBadge(c, p, siWsGitBranch, "Git", p.MutedForeground, ui.Color{}, p.Border)
				}
			})
			path := w.Path
			if w.RemoteHostID != nil && *w.RemoteHostID != "" {
				name := "remote"
				for _, h := range st.hosts {
					if h.ID == *w.RemoteHostID {
						name = h.Name
					}
				}
				path = name + ":" + w.Path
			}
			ui.Text(c, path).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
		if editing {
			return
		}
		ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Shrink(0).Children(func() {
			if isGit && !w.IsWorktree {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Margin(0, sgInlineX, 0, 0).Tooltip(T("workspace.autoWorktreeDescription", "")).Children(func() {
					if wsSmallSwitch(c, p, T("workspace.autoWorktree", "Auto Worktree"), w.AutoWorktree) {
						on := !w.AutoWorktree
						a.wsPatch(st, w.ID, map[string]any{"autoWorktree": on},
							func(x *api.WSWorkspace) { x.AutoWorktree = on },
							func(x *api.WSWorkspace) { x.AutoWorktree = !on })
					}
					ui.Text(c, T("workspace.autoWorktree", "Auto Worktree")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
				if w.AutoWorktree {
					a.wsBranchInput(c, p, st, w)
				}
			}
			if w.IsTemporary {
				ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Margin(0, sgInlineX, 0, 0).Children(func() {
					if wsSmallSwitch(c, p, T("workspace.showInList", "Show in list"), w.ShowInList) {
						on := !w.ShowInList
						a.wsPatch(st, w.ID, map[string]any{"showInList": on},
							func(x *api.WSWorkspace) { x.ShowInList = on },
							func(x *api.WSWorkspace) { x.ShowInList = !on })
					}
					ui.Text(c, T("workspace.showInList", "Show in list")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			}
			starTitle := T("workspace.setAsDefault", "Set as Default")
			starFg, starHover, starIcon := p.MutedForeground, p.Primary, siWsStar
			if isDefault {
				starTitle, starFg, starIcon = T("workspace.clearDefault", "Clear Default"), p.Primary, siWsStarFilled
			}
			if wsGhostIcon(c, p, starIcon, starTitle, starFg, starHover, true).Clicked() {
				if isDefault {
					a.wsSetDefault("")
				} else {
					a.wsSetDefault(w.ID)
				}
			}
			if w.RemoteHostID == nil || *w.RemoteHostID == "" {
				title := T("workspace.openInExplorer", "Open in File Explorer")
				if runtime.GOOS == "darwin" {
					title = T("workspace.openInFinder", "Open in Finder")
				}
				if wsGhostIcon(c, p, siWsFolderOpen, title, p.Foreground, ui.Color{}, true).Clicked() {
					openExternal("file://" + w.Path)
				}
			}
			if wsGhostIcon(c, p, siWsPin, T("workspace.pins.buttonTitle", "Pinned references"), p.Foreground, ui.Color{}, true).Clicked() {
				a.wsOpenPins(st, w)
			}
			if wsGhostIcon(c, p, siWsPencil, T("common.edit", "Edit"), p.Foreground, ui.Color{}, true).Clicked() {
				st.editingID, st.editingName = w.ID, w.Name
			}
			if wsGhostIcon(c, p, siWsTrash2, T("common.delete", "Delete"), p.MutedForeground, p.Destructive, true).Clicked() {
				a.wsDeleteWorkspace(st, w.ID)
			}
		})
	})
}

// wsBranchInput is the base-branch Input (h-6 w-28 text-xs mr-2): it
// starts from the stored value and saves on blur or Enter.
func (a *App) wsBranchInput(c *ui.Context, p *theme.Palette, st *wsState, w api.WSWorkspace) {
	if st.branch == nil {
		st.branch, st.branchFocused = map[string]*string{}, map[string]bool{}
	}
	v := st.branch[w.ID]
	if v == nil {
		s := ""
		if w.AutoWorktreeBaseBranch != nil {
			s = *w.AutoWorktreeBaseBranch
		}
		v = &s
		st.branch[w.ID] = v
	}
	in := ui.TextInputBase(c.Key("ws-branch-"+w.ID), v).Placeholder(i18n.T("workspace.autoWorktreeBaseBranch", "Base Branch")).
		PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).FontSize(textXs).LineHeight(lhXs).
		Size(91, 19.5).Padding(0, sgInputPadX).Radius(radiusMd).Border(sgRule, p.Input).Margin(0, sgInlineX, 0, 0).
		Tooltip(i18n.T("workspace.autoWorktreeBaseBranchDescription", `Optional. e.g. "develop" or "feat/abc", a branch only on this computer, or "HEAD" for the project's current checkout. If left empty, the remote default branch will be used.`))
	if p.Dark {
		in.Background(p.Input.Alpha(0.3))
	}
	focused := in.Focused()
	g2FocusRing(in, p, focused)
	was := st.branchFocused[w.ID]
	st.branchFocused[w.ID] = focused
	if in.Submitted() || (was && !focused) {
		val := strings.TrimSpace(*v)
		cur := ""
		if w.AutoWorktreeBaseBranch != nil {
			cur = *w.AutoWorktreeBaseBranch
		}
		if val != cur {
			var next any
			var ptr *string
			if val != "" {
				next, ptr = val, &val
			}
			prev := w.AutoWorktreeBaseBranch
			a.wsPatch(st, w.ID, map[string]any{"autoWorktreeBaseBranch": next},
				func(x *api.WSWorkspace) { x.AutoWorktreeBaseBranch = ptr },
				func(x *api.WSWorkspace) { x.AutoWorktreeBaseBranch = prev })
		}
	}
}

// wsSmallSwitch was a Switch at three quarters; it is the same switch as
// everywhere else now (switchIn).
func wsSmallSwitch(c *ui.Context, p *theme.Palette, label string, on bool) bool {
	return sSwitch(c, p, label, on)
}

// wsTag is the span text-xs px-1.5 py-0.5 rounded tag (Default, Temp).
func wsTag(c *ui.Context, icon *ui.SVG, label string, fg, bg ui.Color) ui.Element {
	return ui.Row(c).Padding(sgTextY, sgIconX).Radius(sgTagRadius).Background(bg).Gap(sgTight).AlignItems(ui.Center).Shrink(0).Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(10, 10).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1)
	})
}

// wsBadge is Badge (text-xs, an icon with mr-1); bg zero is none.
func wsBadge(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, fg, bg, border ui.Color) ui.Element {
	b := ui.Row(c).Padding(sgChipPadY, sgChipPadX).Radius(radiusMd).AlignItems(ui.Center).Gap(sgTight).Shrink(0).Border(sgRule, border)
	if bg != (ui.Color{}) {
		b.Background(bg)
	}
	return b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(10, 10).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg).MaxLines(1)
	})
}

// wsGhostIcon is Button size="icon" variant="ghost" className="h-8 w-8"
// with a 16px icon (13 at the density): fg, and hoverFg when hovered
// (zero keeps fg).
func wsGhostIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, fg, hoverFg ui.Color, tooltip bool) ui.Element {
	b := ui.ButtonBase(c).Size(wsIconBtnW, wsIconBtnH).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label(label)
	if tooltip {
		b.Tooltip(label)
	}
	if b.Hovered() {
		b.Background(rowHover(p))
		if hoverFg != (ui.Color{}) {
			fg = hoverFg
		}
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(fg) })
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

func (a *App) wsHostsCard(c *ui.Context, p *theme.Palette, st *wsState) {
	T := i18n.T
	sCard(c, p, func() {
		ui.Column(c).Margin(0, 0, sgStackY, 0).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siWsServer).Size(18, 18).Shrink(0).TextColor(p.Foreground)
				sH3(c, p, T("workspace.remote.hostsTitle", "Remote Hosts"), 0)
			})
			ui.Text(c, T("workspace.remote.hostsDescription", "")).FontSize(textSm).LineHeight(lhSm).
				TextColor(p.MutedForeground).Margin(sgTight, 0, 0, 0)
		})
		ui.Column(c).Margin(0, 0, sgStackY, 0).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				in := g2Input(c.Key("ws-new-host"), p, &st.newHost, "user@host", 0).Font(theme.FontMono).Grow(1).Shrink(1).MaxWidth(312)
				if in.Submitted() {
					a.wsAddHost(st)
				}
				dis := strings.TrimSpace(st.newHost) == "" || st.addingHost
				if wsButton(c, p, btnPrimary, siWsPlus, 4.875, T("workspace.remote.connect", "Connect"), swControlH, dis, st.addingHost).Clicked() {
					a.wsAddHost(st)
				}
			})
			if st.addHostErr != "" {
				ui.Text(c, st.addHostErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Margin(sgHintY, 0, 0, 0)
			}
		})
		if len(st.hosts) == 0 {
			ui.Column(c).Padding(sgEmptyPadY, 0).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, siWsServer).Size(40, 40).TextColor(p.MutedForeground).Opacity(0.5).Margin(0, 0, sgHintY, 0)
				ui.Text(c, T("workspace.remote.noHosts", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
			return
		}
		sStack(c, 6.5, func() {
			for _, h := range st.hosts {
				a.wsHostRow(c.Key("host-"+h.ID), p, st, h)
			}
		})
	})
}

func (a *App) wsHostRow(c *ui.Context, p *theme.Palette, st *wsState, h api.WSRemoteHost) {
	T := i18n.T
	res := st.tests[h.ID]
	status := "unknown"
	if res != nil {
		status = "error"
		if res.OK {
			status = "connected"
		}
	} else if h.Status != nil && h.Status.State != "" {
		status = h.Status.State
	}
	wsRowSurface(ui.Row(c), p).Children(func() {
		dot, title := p.MutedForeground.Alpha(0.4), T("workspace.remote.notChecked", "Not checked")
		switch status {
		case "connected":
			dot, title = ui.Hex("#7ba791"), T("workspace.remote.connected", "Connected")
		case "error":
			dot, title = p.Destructive, T("workspace.remote.connectionFailed", "Connection failed")
		}
		ui.Box(c).Size(sgDotSm, sgDotSm).Radius(sgDotSm / 2).Shrink(0).Background(dot).Tooltip(title)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.Name).FontSize(wsBaseSize).FontWeight(500).LineHeight(czDenLH()).TextColor(p.Foreground).MaxLines(1).Shrink(1).MinWidth(0)
				if h.Source == "ssh_config" {
					wsBadge(c, p, nil, "ssh config", p.MutedForeground, ui.Color{}, p.Border)
				}
				if h.WorkspaceCount > 0 {
					ui.Text(c, T("workspace.remote.projectCount", "{{count}} project(s)", "count", h.WorkspaceCount)).
						FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
				}
			})
			line := h.SSHTarget
			switch {
			case res != nil && res.OK && res.LatencyMs != nil:
				line += " · " + strconv.Itoa(*res.LatencyMs) + "ms"
			case res != nil && !res.OK && res.Error != "":
				line += " · " + res.Error
			case res == nil && h.Status != nil && h.Status.State == "error" && h.Status.Error != "":
				line += " · " + h.Status.Error
			}
			ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
		testing := st.testingID == h.ID
		label := T("workspace.remote.test", "Test")
		if testing {
			label = T("workspace.remote.testing", "Testing...")
		}
		if wsButton(c, p, btnOutlineSm, nil, 4.875, label, 26, testing, testing).Clicked() {
			a.wsTestHost(st, h.ID)
		}
		if wsGhostIcon(c, p, siWsTrash2, T("common.delete", "Delete"), p.MutedForeground, p.Destructive, true).Clicked() {
			a.wsDeleteHost(st, h.ID)
		}
	})
}

// wsHeaderFit is the width CSS flexbox gives the "Show temporary" label
// in the Projects header (0: its own). The left column and the right
// group shrink in proportion to their max-content widths, and the right
// group, which only the label lets shrink, stops at the label's longest
// word; the left column takes the rest. mygo does not hand a clamped
// item's share back, so the label's width is set here.
func (a *App) wsHeaderFit(c *ui.Context, st *wsState, w float32) float32 {
	if w <= 0 || st.btnW <= 0 {
		return 0
	}
	T := i18n.T
	measure := func(s string, size float32, weight int) float32 {
		mw, _ := c.MeasureText(0, ui.Span{Text: s, Size: size, Weight: weight})
		return mw
	}
	leftMax := max(measure(T("workspace.title", "Projects"), 14.625, 500),
		measure(T("workspace.defaultWorkspaceDescription", ""), textSm, 400))
	label := T("workspace.showTemporary", "Show temporary")
	labelMax := measure(label, textSm, 400)
	var labelMin float32
	for _, word := range strings.Fields(label) {
		labelMin = max(labelMin, measure(word, textSm, 400))
	}
	rightFixed := 35.75 + 6.5 + 13 + 13 + st.btnW
	rightMax := rightFixed + labelMax
	over := leftMax + rightMax - w
	if over <= 0 {
		return 0
	}
	share := over * rightMax / (leftMax + rightMax)
	return max(labelMin, labelMax-share) + 0.01
}
