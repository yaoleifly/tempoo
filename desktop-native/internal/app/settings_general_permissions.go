package app

import (
	"slices"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"

	"github.com/egoist/mygo/ui"
)

// autoApprovePath is the switch from before the permission modes. It outranks
// every chat's own mode, and "Run every tool without asking from now on" on an
// approval card still turns it on.
const autoApprovePath = "security.autoApproveToolRequests"

// permissionRows are what asks before it runs, in one place: Alma's own chats,
// then the coding agents (X: @LockUrLep).
func (a *App) permissionRows(c *ui.Context, p *theme.Palette) {
	s, T := &a.sw, i18n.T
	asks := !s.on(autoApprovePath)
	if a.sb.toolDefault == "" { // a server from before the modes
		s.toggleRow(c, p, "settings-general-permissions", autoApprovePath,
			T("settings.general.permissionRequest.autoApprove", "Auto-approve all tool requests"),
			T("settings.generalShort.autoApprove", "Tools run without asking"), false)
	} else {
		a.permDefaultRow(c, p)
		asks = a.permDefaultMode() != herdr.PermissionModeBypass
	}
	if asks {
		s.toggleRow(c, p, "settings-general-high-risk-only", "security.askOnlyForHighRiskCommands",
			T("settings.general.permissionRequest.highRiskOnly", "Ask only for high-risk commands"),
			T("settings.generalShort.highRiskOnly", "Commands the tool model rates low or medium risk run without asking"), false)
	}
	if !s.on("general.herdrEnabled") {
		return
	}
	s.toggleRow(c, p, "settings-general-herdr-skip-perms", "general.herdrSkipPermissions",
		T("settings.general.herdrSkipPermissions", "Start coding agents without permission prompts"), "", false)
	// hds_perm.go: show/hide inline permission shield buttons in Herdr sidebar & chat composer (Discord: Ian).
	s.toggleRow(c, p, "settings-general-herdr-show-perm-button", "general.herdrShowPermissionButton",
		T("settings.general.herdrShowPermissionButton", "Show Herdr permission mode button"),
		T("settings.generalShort.herdrShowPermissionButton", "Show the permission shield button in the Herdr sidebar and chat toolbar (right-click menu stays available)"), false)
}

// permDefaultMode is what a chat nobody chose a mode for does: everything,
// while the old switch is on.
func (a *App) permDefaultMode() string {
	if a.sw.on(autoApprovePath) {
		return herdr.PermissionModeBypass
	}
	if m := a.sw.str(cmpPermDefaultPath); slices.Contains(cmpPermModes, m) {
		return m
	}
	return herdr.PermissionModeAsk
}

// setPermDefaultMode takes the old switch off with it: left on, it would
// outrank the mode just picked.
func (a *App) setPermDefaultMode(mode string) {
	s := &a.sw
	if s.on(autoApprovePath) {
		s.set(autoApprovePath, false)
	}
	s.set(cmpPermDefaultPath, mode)
}

// permDefaultRow is the mode of every chat nobody chose one for (X:
// @LockUrLep: "must I choose in each chat?").
func (a *App) permDefaultRow(c *ui.Context, p *theme.Palette) {
	s, mode := &a.sw, a.permDefaultMode()
	desc := cmpPermDetail(mode)
	var reset func()
	if mode != herdr.PermissionModeAsk {
		reset = func() { a.setPermDefaultMode(herdr.PermissionModeAsk) }
	}
	if mode == herdr.PermissionModeBypass { // its words are of one chat
		desc = i18n.T("settings.generalShort.autoApprove", "Tools run without asking")
	}
	var opts []selOpt
	for _, m := range cmpPermModes {
		opts = append(opts, selOpt{m, hdsPermShortLabel(m)})
	}
	a2Mark(c, p, "settings-general-permissions", sRowOf(c.Key("default-permission-mode"), p, sRowSpec{
		title: i18n.T("settings.general.permissionRequest.defaultMode", "Default permission mode"), desc: desc, reset: reset,
		control: func() {
			if v, ok := s.rowSelect(c, p, "default-permission-mode", mode, opts); ok && v != mode {
				a.setPermDefaultMode(v)
			}
		}}))
}
