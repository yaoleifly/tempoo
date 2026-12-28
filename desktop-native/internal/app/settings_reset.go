package app

import (
	"reflect"
	"runtime"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Per-row reset and per-page Restore defaults (after T3Code's
// SettingsRow resetAction and "Restore defaults"): a row whose value is
// not its default shows a small ↺ before its control, and the page header
// restores every setting the page owns, after a confirm. Defaults come
// from settingsDefaults (settingsApiService.ts's defaultSettings); a path
// with no known default never shows a reset.

func init() {
	// settingsApiService.ts's defaults the pages above did not register.
	for k, v := range map[string]any{
		"general.theme":                        "system",
		"general.autoStart":                    false,
		"general.closeToTray":                  false,
		minimizeToTrayPath:                     false, // menus_a3.go: off keeps minimize as it was
		"general.startMinimized":               false,
		"general.hideDockIcon":                 false,
		"general.dockIconWithWindows":          false,
		"general.hideTrayIcon":                 false,
		"general.trayIconStyle":                trayIconStyleOriginal,
		"general.quickChatHideOnBlur":          false,
		"general.quickChatClickThroughDefault": false,
		"whisper.enabled":                      false,
		"tts.autoReadReplies":                  false,
		"tts.readNotifications":                false,
		"chat.openLinksInApp":                  false, // off unless true: a click opens the system browser
		"chat.browserAutoPip":                  true,  // on unless false
		"chat.browserPipAboveApps":             false, // bp_pip_level.go: off unless true
		"chat.autoSettleDays":                  0.0,
		"chat.autoArchiveInactiveDays":         0.0, // ux_autoarchive.go: Off
		"chat.autoCompact.summaryModel":        "",
		"ui.chatWidth":                         ccwDefault,           // ccw_chatwidth.go: a reading column
		"ui.replyStyle":                        msgReplyStyleDefault, // msg_classic_prose.go
		msgStrongPath:                          "",                   // msg_strong_color.go: the theme's ink
	} {
		if _, ok := settingsDefaults[k]; !ok {
			settingsDefaults[k] = v
		}
	}
}

// settingsResetPaths are the settings each page's Restore defaults puts
// back. Lists (selection actions, labels) and choices with side effects
// outside the window (models, language) stay as they are.
var settingsResetPaths = map[string][]string{
	"general": {
		"security.autoApproveToolRequests", "security.askOnlyForHighRiskCommands", "general.quickChatHideOnBlur", "general.autoStart",
		minimizeToTrayPath, "general.closeToTray", "general.analyticsEnabled", "general.startMinimized",
		"general.hideDockIcon", "general.dockIconWithWindows", "general.hideTrayIcon", "general.trayIconStyle", "general.quickChatInjectScreenContext",
		"general.quickChatClickThroughDefault", "general.chatNotifications", "general.herdrNotifications", "general.notificationSound", "general.notificationsStay", "general.systemNotifications", leadMutePath, leadNeedsYouPath,
		"general.translateTo", "general.keepAwakeWhileAgentsWork", "general.herdrSkipPermissions", "general.herdrShowPermissionButton", "general.herdrDefaultAgent",
		"general.installAgentSkills", "general.herdrEnabled", "general.almaEnabled", "general.herdrRecaps", "general.herdrNewWorkspacesOnTui", "general.autoResumeUsageLimit", hiddenFeaturesPath,
	},
	"ui": {
		"general.theme", "ui.fontFamily", "ui.codeFontFamily", "ui.fontSize", "ui.density", "ui.sidebarMode", "ui.projectThreadSort", leadUnreadPath,
		"ui.showLineNumbers", "ui.wordWrap", "ui.showEditDiffPreview",
		"ui.showMinimap", "ui.useSystemCaret", "ui.sidebarSwitcherTrack", hdsMergePath, leadFoldPath, botDMChatViewPath, "ui.largeWindowCorners", "ui.sidebarWidth", "ui.artifactPanelWidth", "ui.chatWidth", "ui.replyStyle", msgStrongPath,
		"ui.haptics.enabled", "ui.haptics.style", "ui.haptics.strength",
		"terminal.fontFamily", "terminal.fontSize", "terminal.persistTerminals", "terminal.cursorBlink",
		"terminal.confirmClose",
	},
	"chat": {
		"chat.streamResponse", "chat.enableMarkdown", "chat.showTokenUsage", "ui.toolCardDefaultExpand", "chat.autoCollapseReasoning",
		"chat.autoSuggestions.enabled", "chat.showNewChatSuggestions", "chat.incognitoByDefault", "chat.openLinksInApp", "chat.defaultToolSelection", "chat.defaultSkillSelection",
		"chat.soundEffects.enabled", "chat.soundEffects.synthPreset", "chat.soundEffects.volume",
		"chat.autoCompact.enabled", "chat.autoCompact.threshold", "chat.autoCompact.keepRecentMessages",
		"chat.autoCompact.summaryModel", "chat.autoSettleDays", "chat.autoArchiveInactiveDays",
		"chat.singleDollarTextMath", "chat.infographicEnabled", "chat.companionEnabled", "chat.sidebarAlmaCard", "chat.browserAutoPip", "chat.browserPipAboveApps", "tools.hashlineEdit",
		"chat.followUpBehavior", "chat.agentFollowUpBehavior", "chat.imageOffloadAt",
		"chat.maxTurnMinutes", "chat.maxTurnCostUsd", "chat.acpIdleTimeoutMinutes", "chat.acpMaxIdleSessions",
		"chat.listUnpickedSkills", "chat.autoSelectWaitSeconds",
	},
	"whisper": {"whisper.enabled", "whisper.model", "whisper.language", "tts.autoReadReplies", "tts.readNotifications"},
}

// settingsNum is a JSON number as float64, so 13 and 13.0 compare equal.
func settingsNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// settingsSame is whether two settings values are the same value.
func settingsSame(a, b any) bool {
	if x, ok := settingsNum(a); ok {
		y, ok := settingsNum(b)
		return ok && x == y
	}
	return reflect.DeepEqual(a, b)
}

// themeOf is a.themeSetting as the theme picker shows it.
func themeOf(v string) string {
	if v != "light" && v != "dark" && v != themeSoftDark {
		return "system"
	}
	return v
}

// settingDefault is path's known default.
func settingDefault(path string) (any, bool) {
	d, ok := settingsDefaults[path]
	return d, ok
}

// isDefault is whether path holds its default, or has no known one.
func (a *App) isDefault(path string) bool {
	d, ok := settingDefault(path)
	if !ok {
		return true
	}
	if path == "general.theme" {
		return themeOf(a.themeSetting) == d
	}
	return a.sw.atDefault(path)
}

// atDefault is isDefault on the window's copy alone.
func (s *settingsWindow) atDefault(path string) bool {
	d, ok := settingDefault(path)
	return !ok || settingsSame(s.get(path), d)
}

// resetFor is the row's reset action: nil while path holds its default
// (or has none), else a func that puts the default back.
func (a *App) resetFor(path string) func() {
	if a.isDefault(path) {
		return nil
	}
	return func() { a.resetPath(path) }
}

// resetFor is App.resetFor for the rows drawn by the window's helpers.
func (s *settingsWindow) resetFor(path string) func() {
	if s.atDefault(path) {
		return nil
	}
	return func() { s.resetPath(path) }
}

// modelReset is the reset of a row that picks a model (X: @0x0000001b):
// nil while none is set by hand, else a func that clears it, as the first
// row of the model's list does.
func (a *App) modelReset(path string) func() {
	if a.sw.str(path) == "" {
		return nil
	}
	return func() {
		a.clearModel(path)
		if a.sw.win != nil {
			a.sw.win.Invalidate()
		}
	}
}

// clearModel takes the model set by hand off path. What was in effect as
// the tool model goes with it: a.toolModel is the server's answer, which
// still names the cleared model until the settings load that follows the
// save, and would be shown as the detected one.
func (a *App) clearModel(path string) {
	if path == toolModelPath && a.toolModel == a.sw.str(path) {
		a.toolModel, a.toolModelKnown = "", false
	}
	none := a2NoneValue(path)
	if path == toolModelPath || path == visionModelPath {
		none = a2NoneValue("") // these two are stored as null
	}
	a.sw.set(path, none)
}

// toolModelPath is Settings → General's Tool Model, the one the others
// fall back to.
const toolModelPath = "toolModel.model"

// visionModelPath is the model that reads pictures for models that can't.
const visionModelPath = "visionModel.model"

// resetPath writes path's default, and applies what the app reflects at
// once, as the control that sets it does.
func (a *App) resetPath(path string) {
	if path == "general.theme" {
		d, _ := settingDefault(path)
		v, _ := d.(string)
		a.themeSetting = v
		a.sw.set(path, v)
		a.a2PutTheme(v) // a2_settings.go: setTheme saves at once
	} else {
		a.sw.resetPath(path)
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// resetPath is App.resetPath for everything but the theme.
func (s *settingsWindow) resetPath(path string) {
	d, ok := settingDefault(path)
	if !ok {
		return
	}
	switch path {
	case "ui.haptics.enabled", "ui.haptics.style", "ui.haptics.strength":
		h := map[string]any{"enabled": s.on("ui.haptics.enabled"), "style": s.str("ui.haptics.style"), "strength": s.str("ui.haptics.strength")}
		h[path[len("ui.haptics."):]] = d
		s.set("ui.haptics", h)
	case "chat.soundEffects.enabled", "chat.soundEffects.volume", "chat.soundEffects.synthPreset":
		chatSetIn(s, "chat.soundEffects", chatSoundFields, path[len("chat.soundEffects."):], d) // the whole object
	case "chat.autoCompact.enabled", "chat.autoCompact.threshold", "chat.autoCompact.keepRecentMessages", "chat.autoCompact.summaryModel":
		chatSetIn(s, "chat.autoCompact", chatCompactFields, path[len("chat.autoCompact."):], d)
	case "chat.autoSuggestions.enabled":
		chatSetIn(s, "chat.autoSuggestions", []string{"enabled"}, "enabled", d)
	case "tts.autoReadReplies", "tts.readNotifications":
		a2TTSSet(s, path[len("tts."):], truthy(d)) // the whole tts object
	default:
		s.set(path, deepCopy(d))
		switch path {
		case "general.autoStart":
			setAutoStart(truthy(d))
		case "general.hideDockIcon":
			setDockVisible(!truthy(d))
			dockWindowsChanged() // dock_follow.go
		case "general.dockIconWithWindows":
			dockWindowsChanged()
		case "general.hideTrayIcon":
			setTrayVisible(!truthy(d))
		case "general.trayIconStyle":
			setTrayIconStyle(trayIconStyleOriginal)
		}
	}
}

// pageAtDefaults is whether every setting tab's Restore defaults would
// put back already holds its default.
func (a *App) pageAtDefaults(tab string) bool {
	if tab == "keybindings" {
		return len(kbSCustom(&a.sw)) == 0
	}
	for _, path := range settingsResetPaths[tab] {
		if !a.isDefault(path) {
			return false
		}
	}
	return true
}

// restoreDefaults puts back every setting of tab; autosave saves them.
func (a *App) restoreDefaults(tab string) {
	if tab == "keybindings" {
		a.kbSResetAll()
		return
	}
	for _, path := range settingsResetPaths[tab] {
		if (path == "general.hideDockIcon" || path == "general.dockIconWithWindows") && runtime.GOOS != "darwin" {
			continue
		}
		if path == "general.trayIconStyle" && runtime.GOOS != "windows" {
			continue
		}
		if !a.isDefault(path) {
			a.resetPath(path)
		}
	}
}

// hasRestoreDefaults is whether tab offers Restore defaults.
func hasRestoreDefaults(tab string) bool {
	return tab == "keybindings" || len(settingsResetPaths[tab]) > 0
}

// settingsRestoreDefaults is Restore defaults: a square ghost ↺ at the end
// of the active page's nav row, there only while the page has something
// to put back, that asks before it restores.
func (a *App) settingsRestoreDefaults(c *ui.Context, p *theme.Palette, tab string) {
	if !hasRestoreDefaults(tab) || a.pageAtDefaults(tab) {
		return
	}
	if a.swClientOnly() && (tab == "general" || tab == "network") {
		return // it would reset what these pages leave out there
	}
	label := i18n.T("settings.reset.restoreDefaults", "Restore defaults")
	b := ui.ButtonBase(c.Key("restore-defaults")).Size(22.75, 22.75).Shrink(0).Radius(radiusMd).
		Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
		b.Background(p.Foreground.Alpha(0.08))
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Icon(c, siKbRotateCcw).Size(13, 13).TextColor(fg)
	})
	if b.Clicked() {
		a.settingsConfirmRestore(tab)
	}
}

// settingsConfirmRestore asks before Restore defaults; tests answer it
// through settingsConfirmHook.
func (a *App) settingsConfirmRestore(tab string) {
	msg := i18n.T("settings.reset.confirm", "Restore every setting on this page to its default?")
	if settingsConfirmHook != nil {
		if settingsConfirmHook(msg) {
			a.restoreDefaults(tab)
		}
		return
	}
	a.g5Confirm(msg, func() { a.restoreDefaults(tab) })
}

// settingsConfirmHook stands in for the native confirm in tests.
var settingsConfirmHook func(msg string) bool

// sResetButton is a row's reset: a square ghost ↺, muted until hovered.
func sResetButton(c *ui.Context, p *theme.Palette) ui.Element {
	label := i18n.T("settings.reset.toDefault", "Reset to default")
	b := ui.ButtonBase(c).Size(22.75, 22.75).Shrink(0).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label)
	fg := p.MutedForeground // sIconButton's look, at a row's small size
	if b.Hovered() {
		fg = p.Foreground
		b.Background(p.Muted)
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Transition(colorFade(hoverDuration))
	fg = w3Button(b, btnOutline, b.Hovered(), b.Pressed(), fg) // w3_retro.go
	mgPress(b, .9, b.Pressed())
	return b.Children(func() { ui.Icon(c, siKbRotateCcw).Size(11.375, 11.375).TextColor(fg) })
}

// sBadge is a small muted pill after a row's title ("Custom", a size).
func sBadge(c *ui.Context, p *theme.Palette, text string, fg, bg ui.Color) {
	ui.Box(c).Padding(0, sgStep4).Radius(4).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(10.5).FontWeight(500).LineHeight(1.5).TextColor(fg).NoWrap()
	})
}

// sSegItemKey keys a segment's colour fade.
type sSegItemKey struct{}

// sSegmented is a compact segmented control for a few short choices:
// a muted track whose picked segment is a raised background chip. It
// returns the picked value and whether one was picked. icons, when set,
// leads each label with its icon.
func sSegmented(c *ui.Context, p *theme.Palette, id, value string, opts []selOpt, icons ...*ui.SVG) (string, bool) {
	return sSegmentedTips(c, p, id, value, opts, nil, icons...)
}

// sSegmentedTips is sSegmented with a tooltip on each segment, tips[i] for
// opts[i] ("" for none): what a choice does where its name alone can't say.
func sSegmentedTips(c *ui.Context, p *theme.Palette, id, value string, opts []selOpt, tips []string, icons ...*ui.SVG) (string, bool) {
	picked, ok := "", false
	track := p.Muted
	if p.Dark {
		track = p.Input.Alpha(0.5)
	}
	activeBg := p.Background
	if p.Dark {
		activeBg = p.Input
	}
	row := ui.Row(c.Key("seg-" + id)).Padding(sgStep2).Gap(sgStep2).Radius(radiusMd + 1).Background(track).Shrink(0)
	pill := mcBeginPill(row, radiusMd-1, activeBg, true)
	row.Children(func() {
		for i, o := range opts {
			on := o.value == value
			b := ui.ButtonBase(c.Key(o.value)).Height(swControlH-4.875).Padding(0, sgStep10).Radius(radiusMd - 1).Gap(sgStep4).
				Justify(ui.Center).AlignItems(ui.Center).Label(o.label).Selected(on)
			if i < len(tips) && tips[i] != "" {
				b.Tooltip(tips[i])
			}
			under := pill.item(b, on)
			fg := p.MutedForeground
			switch {
			case on:
				fg = p.Foreground
				if !under {
					b.Background(activeBg).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08))
				} else {
					// Selected paints the theme's accent, dark in light mode,
					// over the pill: the label went dark on dark (Discord:
					// Freedom). The pill beneath is the fill.
					b.Background(ui.Color{})
				}
			case b.Hovered():
				fg = p.Foreground
			}
			mgPress(b, .97, b.Pressed() && !on)
			fg = fadeColor(b, sSegItemKey{}, fg, hoverDuration)
			b.Transition(colorFade(hoverDuration)).Children(func() {
				if i < len(icons) && icons[i] != nil {
					ui.Icon(c, icons[i]).Size(13, 13).TextColor(fg)
				}
				ui.Text(c, o.label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).NoWrap()
			})
			if b.Clicked() && !on {
				picked, ok = o.value, true
			}
		}
	})
	pill.end(c, row)
	if sTakeEnter() && len(opts) > 0 { // Enter in the palette: the next one
		i := 0
		for j, o := range opts {
			if o.value == value {
				i = (j + 1) % len(opts)
			}
		}
		picked, ok = opts[i].value, true
	}
	return picked, ok
}
