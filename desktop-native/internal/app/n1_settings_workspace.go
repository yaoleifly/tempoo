package app

import (
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Projects page: the projects, the worktrees their chats get, and the
// computers they can be on. Actions and loading are settings_workspace.go's.

const (
	n1WsIconSm = 26.0 // Button size="icon-sm" (size-8)
	n1WsIconXs = 19.5 // Button size="icon-xs" (size-6)
)

// n1WsProjectsCard is the projects, and what new chats in them do.
func (a *App) n1WsProjectsCard(c *ui.Context, p *theme.Palette, st *wsState) {
	T := i18n.T
	defaultID := a.sw.str("general.defaultWorkspaceId")
	if st.deleteErr != "" {
		n1WsErrorBox(c, p, st)
	}
	list, count := a.wsVisible(st), ""
	if len(list) > 0 {
		count = strconv.Itoa(len(list))
	}
	sGroupActs(c.Key("n1ws-projects"), p, T("workspace.title", "Projects"), count, func() {
		if sActText(c.Key("remote"), p, btnGhost, siWsServer, T("workspace.remote.selectRemoteFolder", "Remote folder…"), false) {
			a.wsOpenPicker(st)
		}
		if sActText(c.Key("add"), p, btnGhost, siWsPlus, T("workspace.addWorkspace", "Add project"), false) {
			a.wsAddWorkspace(st)
		}
	}, func() {
		switch {
		case st.loading && len(list) == 0:
			sLoadingRow(c, p)
		case len(list) == 0:
			sEmptyRow(c, p, T("workspace.noWorkspaces", "No projects yet"), "")
		default:
			for i := range list {
				a.n1WsRow(c, p, st, list[i], defaultID)
			}
		}
	})
	sGroup(c.Key("n1ws-worktrees"), p, T("workspace.worktrees", "Worktrees"), func() {
		all := a.wsAutoWorktreeAll()
		if sSwitchRow(c, p, T("workspace.autoWorktreeAll", "Auto worktree for all projects"),
			T("workspace.autoWorktreeAllDescription", "New chats in every Git project start in their own worktree"), all, false) {
			a.wsSaveGeneral("autoWorktreeAll", !all)
		}
		clean := a.wsAutoCleanupWorktrees()
		if sSwitchRow(c, p, T("workspace.autoCleanupWorktrees", "Clean up finished worktrees"),
			T("workspace.autoCleanupWorktreesDescription", ""), clean, false) {
			a.wsSaveGeneral("autoCleanupWorktrees", !clean)
		}
	})
}

// n1WsIconBtn is Button size="icon-sm" variant="ghost" with a 14px icon:
// fg, hoverFg on hover (zero keeps fg), at opacity op (0..1).
func n1WsIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, fg, hoverFg ui.Color, size float32, op float32) ui.Element {
	b := ui.ButtonBase(c).Size(size, size).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
	bg := ui.Transparent
	if b.Hovered() {
		bg = hoverFill(p)
		if hoverFg != (ui.Color{}) {
			fg = hoverFg
		}
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	if op < 1 {
		b.Opacity(op)
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	return b.Children(func() { ui.Icon(c, icon).Size(14, 14).TextColor(fg) })
}

// n1WsErrorBox says why a project could not be deleted.
func n1WsErrorBox(c *ui.Context, p *theme.Palette, st *wsState) {
	sgNote(c, p.Destructive.Alpha(0.3), ui.Transparent).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, siWsCircleAlert).Size(14, 14).Shrink(0).TextColor(p.Destructive)
		ui.Text(c, st.deleteErr).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		if n1WsIconBtn(c, p, siWsX, i18n.T("common.close", "Close"), p.MutedForeground, p.Foreground, n1WsIconXs, 1).Clicked() {
			st.deleteErr = ""
		}
	})
}

// n1WsRow is a project: its name over its folder. A Git project's branch
// button gives each new chat a worktree of its own, and the branch those
// start from can be typed beside it.
func (a *App) n1WsRow(c *ui.Context, p *theme.Palette, st *wsState, w api.WSWorkspace, defaultID string) {
	T := i18n.T
	isDefault := defaultID != "" && defaultID == w.ID
	editing := st.editingID == w.ID
	remote := w.RemoteHostID != nil && *w.RemoteHostID != ""
	worktrees := st.git[w.ID] && !w.IsWorktree
	all := a.wsAutoWorktreeAll()
	icon, path := siWsFolder, w.Path
	if remote {
		icon = siWsServer
		name := "remote"
		for _, h := range st.hosts {
			if h.ID == *w.RemoteHostID {
				name = h.Name
			}
		}
		path = name + ":" + w.Path
	}
	it := sItem{icon: icon, name: w.Name, sub: path, subMono: true, keep: st.branchFocused[w.ID]}
	it.badges = func() {
		if isDefault {
			mgBadgeOf(c, p, mgB{label: T("workspace.isDefault", "Default"), strong: true})
		}
		if w.IsTemporary {
			mgBadge(c, p, T("workspace.temporary", "Temp"), false)
		}
		if w.IsWorktree && w.WorktreeBranch != nil && *w.WorktreeBranch != "" {
			mgBadgeOf(c, p, mgB{label: *w.WorktreeBranch, icon: siWsGitBranch})
		}
	}
	if editing {
		it.body = func() {
			ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Children(func() {
				in := g2Input(c.Key("n1ws-rename"), p, &st.editingName, "", 0).Grow(1).AutoFocus()
				if in.Submitted() {
					a.wsSaveEdit(st, w.ID)
				} else if in.Focused() && c.Shortcut(0, ui.KeyEscape) {
					st.editingID, st.editingName = "", ""
				}
				if sItemAct(c, p, siWsCheck, T("common.save", "Save"), 1) {
					a.wsSaveEdit(st, w.ID)
				}
				if sItemAct(c, p, siWsX, T("common.cancel", "Cancel"), 1) {
					st.editingID, st.editingName = "", ""
				}
			})
		}
		sItemRow(c, p, "n1ws-"+w.ID, it)
		return
	}
	if w.IsTemporary {
		it.tail = func() {
			label := T("workspace.showInList", "Show in list")
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			if sSwitch(c, p, label, w.ShowInList) {
				on := !w.ShowInList
				a.wsPatch(st, w.ID, map[string]any{"showInList": on},
					func(x *api.WSWorkspace) { x.ShowInList = on },
					func(x *api.WSWorkspace) { x.ShowInList = !on })
			}
		}
	}
	it.acts = func(op float32) {
		if worktrees {
			branchOp := op
			if w.AutoWorktreeBaseBranch != nil && *w.AutoWorktreeBaseBranch != "" {
				branchOp = 1
			}
			if w.AutoWorktree || all {
				ui.Box(c).Margin(0, sgIconX, 0, 0).Opacity(branchOp).Children(func() { a.n1WsBranchInput(c, p, st, w) })
			}
			if !all {
				a.n1WsWorktreeButton(c, p, st, w, op)
			}
		}
		if isDefault {
			if n1WsIconBtn(c, p, siWsStarFilled, T("workspace.clearDefault", "Clear default"), p.Foreground, p.Foreground, n1WsIconSm, 1).Clicked() {
				a.wsSetDefault("")
			}
		} else if sItemAct(c, p, siWsStar, T("workspace.setAsDefault", "Set as default"), op) {
			a.wsSetDefault(w.ID)
		}
		if !remote {
			title := T("workspace.openInExplorer", "Open in File Explorer")
			if runtime.GOOS == "darwin" {
				title = T("workspace.openInFinder", "Open in Finder")
			}
			if sItemAct(c, p, siWsFolderOpen, title, op) {
				openExternal("file://" + w.Path)
			}
		}
		if sItemAct(c, p, siWsPin, T("workspace.pins.buttonTitle", "Pinned references"), op) {
			a.wsOpenPins(st, w)
		}
		if sItemAct(c, p, siWsPencil, T("common.edit", "Edit"), op) {
			st.editingID, st.editingName = w.ID, w.Name
		}
		if sItemDel(c, p, siWsTrash2, T("common.delete", "Delete"), op) {
			a.wsDeleteWorkspace(st, w.ID)
		}
	}
	sItemRow(c, p, "n1ws-"+w.ID, it)
}

// n1WsBranchInput is the base-branch Input, now h-7 w-28 font-mono
// text-xs; it saves on blur or Enter like wsBranchInput.
func (a *App) n1WsBranchInput(c *ui.Context, p *theme.Palette, st *wsState, w api.WSWorkspace) {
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
	in := ui.TextInputBase(c.Key("n1ws-branch-"+w.ID), v).Placeholder(i18n.T("workspace.autoWorktreeBaseBranch", "Base branch")).
		PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).
		Size(91, 22.75).Padding(0, sgInputPadX).Radius(radiusMd).Border(sgRule, p.Input).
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

// n1WsHostsCard is the computers projects can be on, and where to add one.
func (a *App) n1WsHostsCard(c *ui.Context, p *theme.Palette, st *wsState) {
	T := i18n.T
	sGroup(c.Key("n1ws-hosts"), p, T("workspace.remote.hostsTitle", "Remote hosts"), func() {
		for _, h := range st.hosts {
			a.n1WsHostRow(c, p, st, h)
		}
		sRowOf(c.Key("n1ws-host-add"), p, sRowSpec{title: T("workspace.remote.addTitle", "Add a host"), alert: st.addHostErr, control: func() {
			in := g2Input(c.Key("n1ws-new-host"), p, &st.newHost, "user@host", 0).Font(theme.FontMono).Width(sTextW)
			if in.Submitted() {
				a.wsAddHost(st)
			}
			dis := strings.TrimSpace(st.newHost) == "" || st.addingHost
			if wsButton(c, p, btnOutlineSm, nil, sgIconX, T("workspace.remote.connect", "Connect"), 26, dis, st.addingHost).Clicked() {
				a.wsAddHost(st)
			}
		}})
	})
}

func (a *App) n1WsHostRow(c *ui.Context, p *theme.Palette, st *wsState, h api.WSRemoteHost) {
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
	it := sItem{icon: siWsServer, name: h.Name, sub: h.SSHTarget, subMono: true, alert: status == "error"}
	switch {
	case res != nil && res.OK && res.LatencyMs != nil:
		it.sub += " · " + strconv.Itoa(*res.LatencyMs) + "ms"
	case res != nil && !res.OK && res.Error != "":
		it.sub += " · " + res.Error
	case res == nil && h.Status != nil && h.Status.State == "error" && h.Status.Error != "":
		it.sub += " · " + h.Status.Error
	}
	it.badges = func() {
		switch status {
		case "connected":
			ui.Box(c).Size(sgDotSm, sgDotSm).Radius(sgDotSm / 2).Shrink(0).Background(ui.Hex("#7ba791")).Tooltip(T("workspace.remote.connected", "Connected"))
		case "error":
			ui.Box(c).Size(sgDotSm, sgDotSm).Radius(sgDotSm / 2).Shrink(0).Background(p.Destructive).Tooltip(T("workspace.remote.connectionFailed", "Connection failed"))
		}
		if h.Source == "ssh_config" {
			mgBadge(c, p, "ssh config", false)
		}
	}
	if h.WorkspaceCount > 0 {
		it.tail = func() {
			ui.Text(c, T("workspace.remote.projectCount", "{{count}} project(s)", "count", h.WorkspaceCount)).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
		}
	}
	testing := st.testingID == h.ID
	it.keep = testing
	it.acts = func(op float32) {
		label := T("workspace.remote.test", "Test")
		if testing {
			label = T("workspace.remote.testing", "Testing…")
		}
		if wsButton(c, p, btnGhost, nil, sgIconX, label, 26, testing, testing).Opacity(op).Clicked() {
			a.wsTestHost(st, h.ID)
		}
		if sItemDel(c, p, siWsTrash2, T("common.delete", "Delete"), op) {
			a.wsDeleteHost(st, h.ID)
		}
	}
	sItemRow(c, p, "n1host-"+h.ID, it)
}

// n1WsWorktreeButton gives a project's new chats a worktree each. On, it
// stays in the row, filled.
func (a *App) n1WsWorktreeButton(c *ui.Context, p *theme.Palette, st *wsState, w api.WSWorkspace, op float32) {
	fg := p.MutedForeground
	if w.AutoWorktree {
		fg, op = p.Foreground, 1
	}
	b := n1WsIconBtn(c.Key("n1ws-worktree"), p, siWsGitBranch, i18n.T("workspace.autoWorktree", "Auto worktree"), fg, p.Foreground, n1WsIconSm, op)
	if w.AutoWorktree {
		b.Background(p.Foreground.Alpha(0.08))
	}
	if b.Clicked() {
		on := !w.AutoWorktree
		a.wsPatch(st, w.ID, map[string]any{"autoWorktree": on},
			func(x *api.WSWorkspace) { x.AutoWorktree = on },
			func(x *api.WSWorkspace) { x.AutoWorktree = !on })
	}
}
