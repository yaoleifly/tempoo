package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// sbMoreItems is the thread menu's More submenu: what a row's menu offers
// but few reach for, folded away so the menu itself stays short (Discord:
// Been — a right click that showed two dozen items read as alarming).
// item and check draw one entry each and report its click.
func (a *App) sbMoreItems(c *ui.Context, p *theme.Palette, t *api.Thread,
	item func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool,
	check func(key string, icon *ui.SVG, label string, on bool) bool, close func()) {
	gtd := a.sidebarMode == "gtd"
	proj := a.sidebarMode == "project"
	if !sbIsCron(t) && item("share", luShare2, p.Foreground, i18n.T("sidebar.contextMenu.shareAsImage", "Share as image…"), p.Foreground) {
		a.ux46Share(t) // ux46_share_item.go
		close()
	}
	if !a.generating[t.ID] && item("dedupe-replies", luLayers, p.Foreground, i18n.T("chat.dedupeReplies.menu", "Remove duplicate replies"), p.Foreground) {
		a.dedupeReplies(t.ID, "")
		close()
	}
	if a.persMakeMainOffer(t) {
		if item("pmain", d6UserRoundCheck, p.Foreground, i18n.T("sidebar.contextMenu.makePersonalMain", "Make Alma's main chat"), p.Foreground) {
			a.persMakeMain(t.ID) // d6_persona.go, as Settings → Personal agent's Make main
			close()
		}
	}
	if !sbIsRun(t) {
		a.leadThreadMenuItems(c, p, t, item, check, close) // lead_ui.go: Hand off…, Lead mode
	}
	if a.sb.teamHosting && !sbIsRun(t) {
		shared := sbThreadMeta(t).TeamShared
		on := shared != nil && shared != false
		label := i18n.T("sidebar.contextMenu.shareWithTeam", "Share with team")
		if on {
			label = i18n.T("sidebar.contextMenu.stopSharingWithTeam", "Stop sharing with team")
		}
		if item("team", sbIUsers, p.Foreground, label, p.Foreground) {
			a.sbShareWithTeam(t.ID, !on)
			close()
		}
	}
	if !gtd && t.IsFavorited {
		ic, fg := luStar, p.MutedForeground
		label := i18n.T("sidebar.contextMenu.pinFavorite", "Add to Project Card")
		if t.IsFavoritePinned {
			ic, fg = sbIStarFill, sbAmber
			label = i18n.T("sidebar.contextMenu.unpinFavorite", "Remove from Project Card")
		}
		if item("pinfav", ic, fg, label, p.Foreground) {
			a.sbToggleFavoritePin(t.ID)
			close()
		}
	}
	if ws := a.ux44Project(t); ws != "" {
		if item("card", sbIIdCard, p.Foreground, i18n.T("projectCard.open", "Project card"), p.Foreground) { // ux39_project_scope.go
			a.pjOpenProjectCard(ws)
			close()
		}
	}
	if a.ux41Offer(t) && !a.generating[t.ID] {
		if item("toproj", luFolderPlus, p.Foreground, i18n.T("sidebar.contextMenu.turnIntoProject", "Turn into project"), p.Foreground) { // ux39_project_scope.go
			a.ux41Turn(t)
			close()
		}
	}
	if lbl, ok := a.ux39MenuLabel(t); ok {
		if item("scope", luFolderTree, p.Foreground, lbl, p.Foreground) { // ux39_project_scope.go
			a.ux39Toggle(t)
			close()
		}
	}
	if lbl, ok := a.ux45Label(t); ok {
		if item("autosettle", sbIClock, p.Foreground, lbl, p.Foreground) { // ux25_autosettle.go
			a.ux45Toggle(t)
			close()
		}
	}
	if !proj && !ux38Archived(t) {
		if item("show-in-project", luTarget, p.Foreground, sbShowInProjectLabel(), p.Foreground) { // sb_reveal.go
			a.sbReveal(t.ID, true)
			close()
		}
	}
}

// sbMoreCount is how many entries More would hold: none, and it is not
// offered at all.
func (a *App) sbMoreCount(c *ui.Context, p *theme.Palette, t *api.Thread) int {
	n := 0
	a.sbMoreItems(c, p, t, func(string, *ui.SVG, ui.Color, string, ui.Color) bool {
		n++
		return false
	}, func(string, *ui.SVG, string, bool) bool {
		n++
		return false
	}, func() {})
	return n
}
