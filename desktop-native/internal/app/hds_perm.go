package app

// Per-pane permission tier ("ask" vs "bypass") UI for Herdr coding agent
// panes:
//   - Sidebar row badge + click popover (hdsPermRowMark)
//   - Sidebar right-click submenu (hdsPermSubmenu)
//   - Running chat composer chip + popover (hdcPermChip)
//   - New lazy chat composer chip + popover (hdsLazyPermChip)

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Lucide shield-check (ask every time), shield-half (Claude auto mode), and
// shield-off (full access / bypass).
var (
	hdsIShieldCheck = lucide(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"></path><path d="m9 12 2 2 4-4"></path>`)
	hdsIShieldHalf  = lucide(`<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"></path><path d="M12 22V2"></path>`)
	hdsIShieldOff   = lucide(`<path d="m2 2 20 20"></path><path d="M5 5a1 1 0 0 0-1 1v7c0 5 3.5 7.5 7.67 8.94a1 1 0 0 0 .67.01c2.35-.82 4.48-1.97 5.9-3.71"></path><path d="M9.309 3.652A12.252 12.252 0 0 0 11.24 2.28a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1v7a9.784 9.784 0 0 1-.08 1.264"></path>`)
)

// hdsShowPermButton reports Settings → General → Show Herdr permission mode
// button (general.herdrShowPermissionButton, default on; Discord: Ian). Off
// hides inline permission shield buttons in the Herdr sidebar and composers
// while keeping the sidebar right-click menu available.
func (a *App) hdsShowPermButton() bool {
	if a == nil {
		return true
	}
	return a.rcRoot().settingAt("general.herdrShowPermissionButton") != false
}

// hdsMarkPermSwitch records when the user explicitly switches a pane to "ask"
// so stale pre-restart Claude transcript "auto" lines don't briefly flicker
// back before Claude writes its next record.
func (a *App) hdsMarkPermSwitch(paneKey, mode string) {
	if a == nil || paneKey == "" {
		return
	}
	if mode == herdr.PermissionModeAsk {
		if a.hds.permSwitchedAsk == nil {
			a.hds.permSwitchedAsk = map[string]bool{}
		}
		a.hds.permSwitchedAsk[paneKey] = true
		return
	}
	delete(a.hds.permSwitchedAsk, paneKey)
}

// hdsPermInk is a quiet, desaturated status ink: muted foreground for ask,
// muted slate blue for Claude auto mode, muted warm amber for bypass.
func hdsPermInk(p *theme.Palette, mode string, quiet bool) ui.Color {
	switch mode {
	case herdr.PermissionModeBypass:
		if p.Dark {
			return ui.RGBA(212, 152, 68, 0.88)
		}
		return ui.RGBA(174, 108, 24, 0.90)
	case herdr.PermissionModeAuto:
		if p.Dark {
			return ui.RGBA(116, 174, 224, 0.88)
		}
		return ui.RGBA(56, 114, 172, 0.90)
	}
	if quiet {
		return p.MutedForeground.Alpha(0.42)
	}
	return p.MutedForeground
}

// hdsPermPickInk is a mode's shield in the menu that picks one: asking every
// time is the safe one, green beside the blue and the amber of the others.
func hdsPermPickInk(p *theme.Palette, mode string) ui.Color {
	if mode != herdr.PermissionModeAsk {
		return hdsPermInk(p, mode, false)
	}
	if p.Dark {
		return ui.RGBA(112, 184, 140, 0.88)
	}
	return ui.RGBA(46, 128, 82, 0.90)
}

func hdsPermIcon(mode string) *ui.SVG {
	switch mode {
	case herdr.PermissionModeBypass:
		return hdsIShieldOff
	case herdr.PermissionModeAuto:
		return hdsIShieldHalf
	}
	return hdsIShieldCheck
}

func hdsPermShortLabel(mode string) string {
	switch mode {
	case herdr.PermissionModeBypass:
		return i18n.T("herdr.permission.bypassShort", "Full access")
	case herdr.PermissionModeAuto:
		return i18n.T("herdr.permission.autoShort", "Auto mode")
	}
	return i18n.T("herdr.permission.askShort", "Ask")
}

func hdsPermLabel(mode string) string {
	switch mode {
	case herdr.PermissionModeBypass:
		return i18n.T("herdr.permission.bypass", "Full access")
	case herdr.PermissionModeAuto:
		return i18n.T("herdr.permission.auto", "Auto mode")
	}
	return i18n.T("herdr.permission.ask", "Ask every time")
}

func hdsPermDetail(mode string) string {
	switch mode {
	case herdr.PermissionModeBypass:
		return i18n.T("herdr.permission.bypassDetail", "Skip all permission prompts")
	case herdr.PermissionModeAuto:
		return i18n.T("herdr.permission.autoDetail", "Claude decides when to ask")
	}
	return i18n.T("herdr.permission.askDetail", "Confirm before risky actions")
}

func hdsPermTip(mode string) string {
	switch mode {
	case herdr.PermissionModeBypass:
		return i18n.T("herdr.permission.bypassTip", "Full access (skip prompts) · Click to switch")
	case herdr.PermissionModeAuto:
		return i18n.T("herdr.permission.autoTip", "Auto mode · Click to switch")
	}
	return i18n.T("herdr.permission.askTip", "Ask every time · Click to switch")
}

// hdsPanePermAgent returns the supported agent kind whose remembered permission
// mode should be updated when switching p. Checks p.Agent before p.SessionAgent
// so omp (whose session record reports "pi") saves under "omp".
func hdsPanePermAgent(p herdr.Pane) herdr.AgentKind {
	if herdr.SupportsPermissionMode(p.Agent) {
		return herdr.AgentKind(p.Agent)
	}
	if p.Disconnected != nil && herdr.SupportsPermissionMode(p.Disconnected.Agent) {
		return herdr.AgentKind(p.Disconnected.Agent)
	}
	if p.Sleeping && herdr.SupportsPermissionMode(p.SessionAgent) {
		return herdr.AgentKind(p.SessionAgent)
	}
	return ""
}

func hdsChatPanePermAgent(p herdr.ChatPane) herdr.AgentKind {
	if herdr.SupportsPermissionMode(p.Agent) {
		return herdr.AgentKind(p.Agent)
	}
	if p.Disconnected != nil && herdr.SupportsPermissionMode(p.Disconnected.Agent) {
		return herdr.AgentKind(p.Disconnected.Agent)
	}
	if p.Sleeping && herdr.SupportsPermissionMode(p.SessionAgent) {
		return herdr.AgentKind(p.SessionAgent)
	}
	return ""
}

// hdsRememberPermMode persists the user's last permission mode choice for agent
// in herdr.launch.<agent> so new chats of that agent start in the same mode.
func hdsRememberPermMode(agent herdr.AgentKind, mode string) {
	if !herdr.SupportsPermissionMode(string(agent)) {
		return
	}
	if mode != herdr.PermissionModeAsk && mode != herdr.PermissionModeBypass {
		return
	}
	var pref hdsLaunchPref
	artPrefGet(hdsLaunchPrefKey(agent), &pref)
	pref.PermissionMode = mode
	artPrefSet(hdsLaunchPrefKey(agent), pref)
}

// hdsSavedPermMode returns the remembered permission mode ("ask" | "bypass")
// for agent, or "" when none has been saved.
func hdsSavedPermMode(agent herdr.AgentKind) string {
	if !herdr.SupportsPermissionMode(string(agent)) {
		return ""
	}
	var pref hdsLaunchPref
	if !artPrefGet(hdsLaunchPrefKey(agent), &pref) {
		return ""
	}
	if pref.PermissionMode == herdr.PermissionModeAsk || pref.PermissionMode == herdr.PermissionModeBypass {
		return pref.PermissionMode
	}
	return ""
}

// hdsRememberPerm saves agent's chosen permission mode and refreshes an open,
// untouched new-chat composer for the same agent.
func (a *App) hdsRememberPerm(agent herdr.AgentKind, mode string) {
	hdsRememberPermMode(agent, mode)
	if a != nil && a.hds.creating != nil && a.hds.creating.agent == agent && !a.hds.creating.permTouched &&
		(mode == herdr.PermissionModeAsk || mode == herdr.PermissionModeBypass) {
		a.hds.creating.permSaved = mode
		a.hds.creating.permRestored = true
		a.hds.creating.permMode = mode
	}
}

// resolvePermMode returns the effective permission mode to pass when launching
// cr: explicit choice on this page, else remembered per-agent choice, else any
// already-resolved default on cr or its fetched launch options.
func (cr *hdsCreating) resolvePermMode() string {
	if cr == nil || !herdr.SupportsPermissionMode(string(cr.agent)) {
		return ""
	}
	if !cr.permRestored {
		cr.permRestored = true
		cr.permSaved = hdsSavedPermMode(cr.agent)
	}
	if cr.permTouched && (cr.permMode == herdr.PermissionModeAsk || cr.permMode == herdr.PermissionModeBypass) {
		return cr.permMode
	}
	if cr.permSaved != "" {
		return cr.permSaved
	}
	if cr.permMode == herdr.PermissionModeAsk || cr.permMode == herdr.PermissionModeBypass {
		return cr.permMode
	}
	if cr.launch != nil && cr.launch.opts.DefaultPermissionMode != "" {
		return cr.launch.opts.DefaultPermissionMode
	}
	return ""
}

// hdsPermPopoverBody renders the 2-tier permission selector inside a popover.
// When current is Claude Code's observed "auto" mode, a read-only current row
// is shown above Ask / Full access so neither switchable option is checked and
// either can be picked to switch away from auto.
func hdsPermPopoverBody(c *ui.Context, p *theme.Palette, current, agentName string, sleeping, isNew, busy bool, onPick func(mode string)) {
	ui.Column(c.Key("perm-pop")).FillWidth().Padding(4, 4).Gap(1).Children(func() {
		hdsSection(c, p, i18n.T("herdr.permission.title", "Permission mode"), 3.25)
		if current == herdr.PermissionModeAuto {
			ui.Column(c.Key("cur-auto")).FillWidth().AlignItems(ui.Start).Gap(1.5).Radius(radiusMd).Padding(5, 7.5).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, hdsPermIcon(current)).Size(12, 12).Shrink(0).TextColor(hdsPermInk(p, current, false))
					ui.Text(c, hdsPermLabel(current)).FontSize(12.5).LineHeight(16.0 / 12.5).FontWeight(500).
						TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).SingleLine().Ellipsis("…")
					ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(hdsPermInk(p, current, false))
				})
				ui.Text(c, hdsPermDetail(current)).FontSize(11).LineHeight(14.5 / 11).TextColor(p.MutedForeground).
					PaddingStart(18).TextAlign(ui.Start)
			})
			ui.Box(c).Height(1).Shrink(0).Margin(3.25, 4).Background(p.Border)
		}
		for _, mode := range []string{herdr.PermissionModeAsk, herdr.PermissionModeBypass} {
			mode := mode
			on := current == mode
			b := ui.ButtonBase(c.Key("opt-"+mode)).FillWidth().Column().AlignItems(ui.Start).Gap(1.5).Radius(radiusMd).
				Padding(5, 7.5).Label(hdsPermLabel(mode)).Disabled(busy)
			if !busy && b.Hovered() {
				b.Background(p.Muted)
			}
			b.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, hdsPermIcon(mode)).Size(12, 12).Shrink(0).TextColor(hdsPermPickInk(p, mode))
					ui.Text(c, hdsPermLabel(mode)).FontSize(12.5).LineHeight(16.0 / 12.5).FontWeight(500).
						TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).SingleLine().Ellipsis("…")
					if on {
						ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
					}
				})
				ui.Text(c, hdsPermDetail(mode)).FontSize(11).LineHeight(14.5 / 11).TextColor(p.MutedForeground).
					PaddingStart(18).TextAlign(ui.Start)
			})
			if b.Clicked() && !busy {
				onPick(mode)
			}
		}
		if !isNew {
			note := i18n.T("herdr.permission.restartNote", "Switching restarts {{name}} and keeps this session.", "name", agentName)
			if sleeping {
				note = i18n.T("herdr.permission.sleepNote", "Applies when this chat wakes.")
			}
			ui.Box(c).Height(1).Shrink(0).Margin(3.25, 4).Background(p.Border)
			ui.Text(c, note).FontSize(11).LineHeight(14.5/11).TextColor(p.MutedForeground).Padding(2, 7.5, 4, 7.5).TextAlign(ui.Start)
		}
	})
}

// hdcLiveSettings returns the live AgentSettings for paneKey when it is the
// currently open Herdr chat pane, or nil otherwise.
func (a *App) hdcLiveSettings(paneKey string) *herdr.AgentSettings {
	if a == nil || paneKey == "" {
		return nil
	}
	hdcStatesMu.Lock()
	s := hdcStates[a]
	hdcStatesMu.Unlock()
	if s == nil || s.store == nil || s.key != paneKey {
		return nil
	}
	return s.store.State().Settings
}

// hdsPanePermMode returns the observed permission mode for a sidebar pane,
// also reflecting live Claude transcript auto mode from the active chat store
// when talking to an older backend that only reports "ask" on the pane.
func (a *App) hdsPanePermMode(hostID string, pane herdr.Pane) string {
	mode := herdr.PanePermissionMode(pane)
	isClaude := pane.Agent == "claude" || (pane.Disconnected != nil && pane.Disconnected.Agent == "claude")
	if !isClaude || hostID == "" || pane.ID == "" {
		return mode
	}
	paneKey := hostID + ":" + pane.ID
	st := a.hdcLiveSettings(paneKey)
	stIsAuto := st != nil && strings.EqualFold(st.PermissionMode, "auto")
	if a != nil && a.hds.permSwitchedAsk[paneKey] {
		if pane.PermissionMode == herdr.PermissionModeAuto || pane.PermissionMode == herdr.PermissionModeBypass || !stIsAuto {
			delete(a.hds.permSwitchedAsk, paneKey)
		}
	}
	fencedAsk := a != nil && a.hds.permSwitchedAsk[paneKey]
	if mode == herdr.PermissionModeAsk && stIsAuto && !fencedAsk {
		return herdr.PermissionModeAuto
	}
	return mode
}

// hdsPermRowMark draws the glanceable permission shield inside a sidebar row
// for Claude Code and Codex panes, opening a quick 2-option popover on click.
// Returns true if the badge was clicked (so the row itself doesn't navigate).
func (a *App) hdsPermRowMark(c *ui.Context, p *theme.Palette, sel hdsSel, cv herdr.Conversation, lit *sbLit) bool {
	if !a.hdsShowPermButton() {
		if a != nil && a.hds.permPop.open {
			a.hds.permPop.open = false
			a.hds.permPopID = ""
		}
		return false
	}
	if !herdr.PaneCanSetPermission(cv.Pane) || sel.Host == nil {
		return false
	}
	s := &a.hds
	mode := a.hdsPanePermMode(sel.Host.ID, cv.Pane)
	paneKey := sel.Host.ID + ":" + cv.Pane.ID
	busy := sel.State.Restarts[cv.Pane.ID].Running()
	openHere := s.permPop.open && s.permPopID == paneKey
	tip := hdsPermTip(mode)

	b := ui.ButtonBase(c.Key("perm-"+cv.Pane.ID)).Size(18, 18).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(tip).Tooltip(tip)
	hov := b.Hovered() && !busy
	if hov || openHere {
		b.Background(p.Foreground.Alpha(0.06))
	}
	b.Transition(colorFade(hoverDuration))
	ink := hdsPermInk(p, mode, !hov && !openHere)
	if hov || openHere {
		if mode == herdr.PermissionModeAsk {
			ink = p.Foreground.Alpha(0.8)
		}
	}
	b.Children(func() {
		if busy {
			hdsSpin(ui.Icon(c, hdsILoader2).Size(10.5, 10.5).TextColor(p.MutedForeground))
			return
		}
		ic := ui.Icon(c, hdsPermIcon(mode)).Size(11.5, 11.5).Shrink(0).TextColor(ink)
		if mode == herdr.PermissionModeAsk && !hov && !openHere {
			lit.lightAll(sbInk{ic, ink})
		}
	})
	clicked := false
	if b.Clicked() {
		clicked = true
		if !busy {
			if openHere {
				s.permPop.open = false
				s.permPopID = ""
			} else {
				s.permPopID = paneKey
				s.permPop.beside = true
				s.permPop.open = true
			}
		}
	}
	if s.permPopID == paneKey {
		s.permPop.beside = true
		pane := cv.Pane
		store := sel.Store
		a.cmpCard(c, p, b, &s.permPop, 228, 6, func(_ ui.Element) {
			hdsPermPopoverBody(c, p, mode, herdr.PaneAgentName(pane), pane.Sleeping, false, busy, func(next string) {
				s.permPop.open = false
				s.permPopID = ""
				a.hdsRememberPerm(hdsPanePermAgent(pane), next)
				if next != mode && store != nil {
					a.hdsMarkPermSwitch(paneKey, next)
					store.SetPermissionMode(pane, next)
				}
			})
		})
	}
	return clicked
}

// hdsPermSubmenu renders the "Permission mode ›" submenu in the sidebar row
// right-click context menu.
func (a *App) hdsPermSubmenu(c *ui.Context, p *theme.Palette, sel hdsSel, m hdsCtxMenu, x, y float32, open bool) ui.Element {
	s := &a.hds
	if m.permPane == nil || sel.Store == nil {
		return ui.Element{}
	}
	pane := *m.permPane
	hostID := ""
	if sel.Host != nil {
		hostID = sel.Host.ID
	}
	cur := a.hdsPanePermMode(hostID, pane)
	busy := sel.State.Restarts[pane.ID].Running()

	const sw = 216
	sp := ctxMenuPanel(c, "hds-ctx-sub-perm", p, sw).Absolute().Left(x).Top(y)
	sp.Children(func() {
		if cur == herdr.PermissionModeAuto {
			ui.Row(c.Key("perm-cur-auto")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(5, 8).Children(func() {
				ui.Icon(c, hdsPermIcon(cur)).Size(13, 13).Shrink(0).TextColor(hdsPermInk(p, cur, false))
				ui.Text(c, hdsPermLabel(cur)).FontSize(12.5).LineHeight(16.0 / 12.5).TextColor(p.MutedForeground).
					Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).SingleLine().Ellipsis("…")
				ui.Icon(c, luCheck).Size(14, 14).TextColor(hdsPermInk(p, cur, false)).Shrink(0)
			})
			ui.Box(c).Height(1).Shrink(0).Margin(2, 6).Background(p.Border)
		}
		for _, mode := range []string{herdr.PermissionModeAsk, herdr.PermissionModeBypass} {
			mode := mode
			on := cur == mode
			var tr func()
			if on {
				tr = func() { ui.Icon(c, luCheck).Size(14, 14).TextColor(p.Foreground).Shrink(0) }
			}
			item := sbMenuItem(c, p, "perm-"+mode, hdsPermIcon(mode), hdsPermPickInk(p, mode), hdsPermLabel(mode), p.Foreground, tr)
			if busy {
				item.Disabled(true).Opacity(.5)
			}
			if item.Clicked() && open && !busy {
				s.ctxMenu, s.ctxSubOpen = nil, ""
				a.hdsRememberPerm(hdsPanePermAgent(pane), mode)
				if mode != cur {
					if sel.Host != nil {
						a.hdsMarkPermSwitch(sel.Host.ID+":"+pane.ID, mode)
					}
					sel.Store.SetPermissionMode(pane, mode)
				}
			}
		}
	})
	return sp
}

// hdcResolvePermMode computes the observed permission mode for a running Herdr
// chat pane and whether hdcModeChip should suppress a duplicate "auto mode"
// chip (only for Claude panes when hdcPermChip is visible and already showing
// Auto mode, or while a recent switch to Ask is fencing a stale transcript).
func (a *App) hdcResolvePermMode(ps *hdcPaneSt, st *herdr.AgentSettings) (string, bool) {
	if ps == nil || ps.sel == nil {
		return "", false
	}
	pane := ps.sel.Pane
	mode := pane.EffectivePermissionMode()
	isClaude := pane.Agent == "claude" || pane.SessionAgent == "claude" || (pane.Disconnected != nil && pane.Disconnected.Agent == "claude")
	paneKey := ps.key
	if paneKey == "" && ps.sel.HostID != "" {
		paneKey = ps.sel.HostID + ":" + pane.ID
	}
	stIsAuto := st != nil && strings.EqualFold(st.PermissionMode, "auto")
	if paneKey != "" && a != nil && a.hds.permSwitchedAsk[paneKey] {
		if pane.PermissionMode == herdr.PermissionModeAuto || pane.PermissionMode == herdr.PermissionModeBypass || !stIsAuto {
			delete(a.hds.permSwitchedAsk, paneKey)
		}
	}
	fencedAsk := paneKey != "" && a != nil && a.hds.permSwitchedAsk[paneKey]
	if isClaude && mode == herdr.PermissionModeAsk && stIsAuto && !fencedAsk {
		mode = herdr.PermissionModeAuto
	}
	suppressAuto := isClaude && ((a.hdsShowPermButton() && pane.CanSetPermission() && mode == herdr.PermissionModeAuto) || fencedAsk)
	return mode, suppressAuto
}

// hdcPermChip renders the interactive permission mode chip in a running
// coding agent chat composer tool row. Returns true when hdcModeChip should
// suppress a duplicate "auto mode" chip for this pane.
func (a *App) hdcPermChip(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, restart *hdcRestart, st *herdr.AgentSettings) bool {
	mode, suppressAuto := a.hdcResolvePermMode(ps, st)
	if !a.hdsShowPermButton() {
		if ps != nil {
			ps.permPop.open = false
		}
		return suppressAuto
	}
	if ps == nil || ps.sel == nil || !ps.sel.Pane.CanSetPermission() {
		return suppressAuto
	}
	pane := ps.sel.Pane
	busy := restart.Running()
	label := hdsPermShortLabel(mode)
	tip := hdsPermTip(mode)

	b := ui.ButtonBase(c.Key("hdc-perm-mode")).AlignItems(ui.Center).Gap(3.25).Height(22.75).Padding(0, 5.5).Shrink(0).
		Radius(radiusMd).Label(label).Disabled(busy)
	hov := b.Hovered() && !busy
	if hov || ps.permPop.open {
		b.Background(p.Muted)
	}
	b.Transition(colorFade(hoverDuration))
	fg := hdsPermInk(p, mode, false)
	if (hov || ps.permPop.open) && mode == herdr.PermissionModeAsk {
		fg = p.Foreground
	}
	b = z6Title(c, p, b, tip)
	b.Children(func() {
		if busy {
			hdcSpin(c, 10, p.MutedForeground)
		} else {
			ui.Icon(c, hdsPermIcon(mode)).Size(10.5, 10.5).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine()
	})
	if b.Clicked() && !busy {
		ps.permPop.top = true
		ps.permPop.open = !ps.permPop.open
	}
	ps.permPop.top = true
	paneKey := ps.key
	if paneKey == "" && ps.sel.HostID != "" {
		paneKey = ps.sel.HostID + ":" + pane.ID
	}
	a.cmpCard(c, p, b, &ps.permPop, 228, 6, func(_ ui.Element) {
		hdsPermPopoverBody(c, p, mode, pane.AgentName(), pane.Sleeping, false, busy, func(next string) {
			ps.permPop.open = false
			a.hdsRememberPerm(hdsChatPanePermAgent(pane), next)
			if next != mode {
				a.hdsMarkPermSwitch(paneKey, next)
				a.hdcSetPermissionMode(ps.sel, next)
			}
		})
	})
	return suppressAuto
}

// hdsLazyPermChip renders the per-chat permission tier picker on a new
// coding agent chat before its first message is sent.
func (a *App) hdsLazyPermChip(c *ui.Context, p *theme.Palette, cr *hdsCreating, l *hdsLaunch) {
	if !a.hdsShowPermButton() {
		if cr != nil {
			cr.permPop.open = false
		}
		return
	}
	if cr == nil || !herdr.SupportsPermissionMode(string(cr.agent)) {
		return
	}
	if !cr.permRestored {
		cr.permRestored = true
		cr.permSaved = hdsSavedPermMode(cr.agent)
	}
	if !cr.permTouched {
		if cr.permSaved != "" {
			cr.permMode = cr.permSaved
		} else if l != nil && l.opts.DefaultPermissionMode != "" {
			cr.permMode = l.opts.DefaultPermissionMode
		} else if cr.permMode == "" {
			cr.permMode = herdr.DefaultPermissionMode()
		}
	}
	mode := cr.permMode
	if mode != herdr.PermissionModeBypass {
		mode = herdr.PermissionModeAsk
	}
	busy := cr.busy
	label := hdsPermShortLabel(mode)
	tip := hdsPermTip(mode)

	b := ui.ButtonBase(c.Key("hds-lazy-perm")).AlignItems(ui.Center).Gap(3.25).Height(22.75).Padding(0, 5.5).Shrink(0).
		Radius(radiusMd).Label(label).Disabled(busy)
	hov := b.Hovered() && !busy
	if hov || cr.permPop.open {
		b.Background(p.Muted)
	}
	b.Transition(colorFade(hoverDuration))
	fg := hdsPermInk(p, mode, false)
	if (hov || cr.permPop.open) && mode == herdr.PermissionModeAsk {
		fg = p.Foreground
	}
	b = z6Title(c, p, b, tip)
	b.Children(func() {
		ui.Icon(c, hdsPermIcon(mode)).Size(10.5, 10.5).TextColor(fg).Shrink(0)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine()
	})
	if b.Clicked() && !busy {
		cr.permPop.top = true
		cr.permPop.open = !cr.permPop.open
	}
	cr.permPop.top = true
	a.cmpCard(c, p, b, &cr.permPop, 228, 6, func(_ ui.Element) {
		hdsPermPopoverBody(c, p, mode, "", false, true, busy, func(next string) {
			cr.permPop.open = false
			cr.permMode = next
			cr.permTouched = true
			a.hdsRememberPerm(cr.agent, next)
		})
	})
}
