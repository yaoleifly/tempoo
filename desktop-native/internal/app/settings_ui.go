package app

import (
	"runtime"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// UISettings.tsx as grouped rows (after T3Code's settings): Appearance,
// Sidebar (with the GTD label manager), Editor, Terminal and Trackpad
// Haptics (macOS), and the rarely changed ones under Advanced.

const (
	uiSFontSizeDefault  = 13 // UI_FONT_SIZE_DEFAULT
	uiSSidebarWDefault  = 256
	uiSArtifactWDefault = 420 // ARTIFACT_PANEL_DEFAULTS.defaultWidth
	uiSTermFontDefault  = `Menlo, Monaco, "Courier New", monospace`
)

func init() {
	settingsPages["ui"] = (*App).settingsUI
	for k, v := range map[string]any{
		"ui.fontSize":               float64(uiSFontSizeDefault),
		"ui.fontFamily":             "",
		"ui.codeFontFamily":         "",
		"ui.density":                "compact",
		"ui.sidebarWidth":           float64(uiSSidebarWDefault),
		"ui.artifactPanelWidth":     float64(uiSArtifactWDefault),
		"ui.showLineNumbers":        false,
		"ui.wordWrap":               true,
		"ui.showMinimap":            false,
		"ui.useSystemCaret":         false,
		"ui.showEditDiffPreview":    true,
		"ui.sidebarMode":            "simple",
		"ui.projectThreadSort":      z9SortRecent,
		leadUnreadPath:              false,
		"ui.projectRecentLimit":     float64(sbRecentLimit),
		"ui.toolCardDefaultExpand":  "auto",
		"ui.haptics.enabled":        true,
		"ui.haptics.style":          "edc",
		"ui.haptics.strength":       "strong",
		"terminal.fontFamily":       uiSTermFontDefault,
		"terminal.fontSize":         float64(13),
		"terminal.persistTerminals": true,
		"terminal.cursorBlink":      true,
		"terminal.confirmClose":     true,
		"terminal.shell":            "",
	} {
		settingsDefaults[k] = v
	}
	settingsDefaults["ui.sidebarSwitcherTrack"] = hdsTrackDefault
	settingsDefaults[hdsMergePath] = hdsMergeDefault
}

// uiSPage is the section's own state: the system font list, the two font
// comboboxes, the sidebar slider's value and the label manager.
type uiSPage struct {
	fontsAsked   bool
	fontsLoading bool
	fonts        []string
	widths       map[string]float32 // each font's name measured in itself

	global, code, term uiSCombo
	sidebarW           float64
	strongPick         tcEditor // Bold Text Color's picker (msg_strong_color.go)

	labels uiSLabels
}

func uiSState(s *settingsWindow) *uiSPage { return pageState[uiSPage](s, "ui") }

// loadFonts fetches the system font list once per window; the comboboxes
// are disabled while it loads.
func (a *App) uiSLoadFonts(st *uiSPage) {
	if st.fontsAsked || a.client == nil && !a.swClientOnly() {
		return
	}
	st.fontsAsked, st.fontsLoading = true, true
	client := a.client
	go func() {
		var fonts []string
		var err error
		if client != nil {
			fonts, err = client.UISSystemFonts(a.ctx)
		} else {
			for _, f := range ui.FontFamilies() {
				if !f.Registered {
					fonts = append(fonts, f.Name)
				}
			}
		}
		a.update(func() {
			st.fontsLoading = false
			if err == nil {
				st.fonts = fonts
			}
		})
	}()
}

// uiAdvancedAnchors are the rows inside User Interface's Advanced fold.
var uiAdvancedAnchors = map[string]bool{
	"settings-ui-sidebar-width":    true,
	"settings-ui-reset-layout":     true,
	"settings-ui-minimap":          true,
	"settings-ui-system-caret":     true,
	"settings-ui-persist-terminal": true,
	"settings-ui-cursor-blink":     true,
	"settings-ui-confirm-close":    true,
	"settings-ui-terminal-shell":   true,
	"settings-ui-switcher-track":   true,
	"settings-ui-merge-agents":     true,
	"settings-ui-fold-lead":        true,
	"settings-ui-project-recent":   true,
	"settings-ui-large-corners":    true,
	"settings-ui-strong-color":     true,
}

func (a *App) settingsUI(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := uiSState(s)
	a.uiSLoadFonts(st)
	T := i18n.T
	// seg is a row whose control is a segmented choice of opts.
	seg := func(anchor, path, title, desc string, opts []selOpt, icons ...*ui.SVG) {
		a2Mark(c, p, anchor, sRowOf(c.Key(anchor), p, sRowSpec{title: title, desc: desc, reset: s.resetFor(path), control: func() {
			if v, ok := sSegmented(c, p, path, s.str(path), opts, icons...); ok {
				s.set(path, v)
			}
		}}))
	}
	// switchRow is a toggle row bound to path.
	switchRow := func(anchor, path, title, desc string) {
		s.toggleRow(c, p, anchor, path, title, desc, false)
	}
	// px is a w-[78] number field with "px" after it.
	px := func(path, label string, lo, hi float64) func() {
		return func() {
			ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Width(78).Shrink(0).Children(func() {
					s.netSNumber(c, p, path, label, "", lo, hi, 1)
				})
				ui.Text(c, "px").FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
		}
	}
	sgStack(c, func() {
		sGroup(c.Key("appearance"), p, T("settings.groups.appearance", "Appearance"), func() {
			// The theme applies at once, as setTheme does.
			cur := themeOf(a.themeSetting)
			a2Mark(c, p, "settings-ui-theme", sRowOf(c.Key("theme"), p, sRowSpec{
				title: T("settings.theme", "Theme"), reset: a.resetFor("general.theme"),
				control: func() {
					opts := []selOpt{
						{"light", T("settings.appearance.light", "Light")},
						{themeSoftDark, T("settings.appearance.softDark", "Soft dark")},
						{"dark", T("settings.appearance.dark", "Dark")},
						{"system", T("settings.appearance.system", "System")},
					}
					if v, ok := sSegmented(c, p, "theme", cur, opts, siUiSun, siUiSunMoon, siUiMoon, siUiLaptopMinimal); ok {
						a.themeSetting = v
						s.set("general.theme", v)
						a.a2PutTheme(v) // a2_settings.go: setTheme saves at once
						if a.win != nil {
							a.win.Invalidate()
						}
					}
				}}))
			fam := s.str("ui.fontFamily")
			sysDef := T("settings.ui.systemDefault", "System default")
			shown := fam
			if shown == "" {
				shown = sysDef
			}
			a2Mark(c, p, "settings-ui-font", sRowOf(c.Key("font"), p, sRowSpec{
				title: T("settings.ui.fontFamily", "Font family"), reset: s.resetFor("ui.fontFamily"),
				control: func() {
					ui.Column(c).Width(200).Children(func() {
						a.uiSFontCombo(c.Key("global-font"), p, st, &st.global, shown, fam, fam, sysDef, "", nil, func(v string) { s.set("ui.fontFamily", v) })
					})
				}}))
			codeFam := s.str("ui.codeFontFamily")
			codeDef := T("settings.ui.codeFontDefault", "Default (Ioskeley Mono)")
			codeShown, codePreview := codeFam, codeFam
			if codeShown == "" {
				codeShown, codePreview = codeDef, theme.FontMono
			}
			a2Mark(c, p, "settings-ui-code-font", sRowOf(c.Key("code-font"), p, sRowSpec{
				title: T("settings.ui.codeFontFamily", "Code font"), reset: s.resetFor("ui.codeFontFamily"),
				control: func() {
					ui.Column(c).Width(200).Children(func() {
						a.uiSFontCombo(c.Key("code-font"), p, st, &st.code, codeShown, codePreview, codeFam, codeDef, theme.FontMono, theme.CodeFonts, func(v string) { s.set("ui.codeFontFamily", v) })
					})
				}}))
			a2Mark(c, p, "settings-ui-font-size", sRowOf(c.Key("font-size"), p, sRowSpec{
				title: T("settings.ui.fontSize", "Font size"), reset: s.resetFor("ui.fontSize"),
				control: px("ui.fontSize", T("settings.ui.fontSize", "Font size"), 10, 32)}))
			seg("settings-ui-density", "ui.density", T("settings.ui.interfaceDensity", "Interface density"), "", []selOpt{
				{"compact", T("settings.ui.compact", "Compact")},
				{"comfortable", T("settings.ui.comfortable", "Comfortable")},
				{"spacious", T("settings.ui.spacious", "Spacious")},
			})
			// Chat Width (ccw_chatwidth.go); no setting is standard
			a2Mark(c, p, "settings-ui-chat-width", sRowOf(c.Key("settings-ui-chat-width"), p, sRowSpec{
				title: T("settings.ui.chatWidth", "Chat width"), reset: s.resetFor("ui.chatWidth"),
				control: func() {
					cur := ccwChoice(s.str("ui.chatWidth"))
					if v, ok := sSegmented(c, p, "ui.chatWidth", cur, []selOpt{
						{"full", T("settings.ui.chatWidthFull", "Full")},
						{"wide", T("settings.ui.chatWidthWide", "Wide")},
						{"standard", T("settings.ui.chatWidthStandard", "Standard")},
						{"narrow", T("settings.ui.chatWidthNarrow", "Narrow")},
					}); ok {
						s.set("ui.chatWidth", v)
					}
				}}))
			// Reply Style (msg_classic_prose.go); no setting is reading
			a2Mark(c, p, "settings-ui-reply-style", sRowOf(c.Key("settings-ui-reply-style"), p, sRowSpec{
				title: T("settings.ui.replyStyle", "Reply style"), reset: s.resetFor("ui.replyStyle"),
				control: func() {
					cur := msgReplyStyle(s.str("ui.replyStyle"))
					if v, ok := sSegmented(c, p, "ui.replyStyle", cur, []selOpt{
						{"reading", T("settings.ui.replyStyleReading", "Reading")},
						{"classic", T("settings.ui.replyStyleClassic", "Classic")},
					}); ok {
						s.set("ui.replyStyle", v)
					}
				}}))
			if vbMac {
				glassOn := s.get(vbGlassPath) == true
				a2Mark(c, p, "settings-ui-translucent-glass", sRowOf(c.Key(vbGlassPath), p, sRowSpec{
					title: T("settings.ui.translucentGlass", "Translucent glass"),
					desc:  T("settings.ui.translucentGlassDesc", "Softly frost the sidebar behind the window while keeping the chat canvas solid"),
					reset: s.resetFor(vbGlassPath),
					control: func() {
						if sSwitch(c, p, T("settings.ui.translucentGlass", "Translucent glass"), glassOn) {
							s.set(vbGlassPath, !glassOn)
						}
					}}))
			}
		})

		sGroup(c.Key("sidebar"), p, T("settings.groups.sidebar", "Sidebar"), func() {
			mode := s.str("ui.sidebarMode")
			desc := map[string]string{
				"project": T("settings.ui.sidebarProjectDesc", ""),
				"simple":  T("settings.ui.sidebarSimpleDesc", ""),
				"gtd":     T("settings.ui.sidebarGtdDesc", ""),
				"smart":   T("settings.ui.sidebarSmartDesc", "AI-grouped by topic"),
			}[mode]
			seg("settings-ui-sidebar", "ui.sidebarMode", T("settings.ui.sidebarMode", "Sidebar mode"), desc, []selOpt{
				{"project", T("settings.ui.sidebarProject", "Projects")},
				{"simple", T("settings.ui.sidebarSimple", "Simple")},
				{"gtd", T("settings.ui.sidebarGtd", "GTD")},
				{"smart", T("settings.ui.sidebarSmart", "Smart")},
			}, siUiFolderKanban, siUiList, siUiLayoutGrid, ux23ISparkles)
			sortMode := z9NormalizeSort(s.str("ui.projectThreadSort"))
			sortDesc := T("settings.ui.projectThreadSortRecentDesc", "Active and newly updated chats move to the top")
			if sortMode == z9SortManual {
				sortDesc = T("settings.ui.projectThreadSortManualDesc", "Keep the order you dragged chats into within each project")
			}
			seg("settings-ui-project-thread-sort", "ui.projectThreadSort", T("settings.ui.projectThreadSort", "Project chat order"), sortDesc, []selOpt{
				{z9SortRecent, T("settings.ui.projectThreadSortRecent", "Recent activity")},
				{z9SortManual, T("settings.ui.projectThreadSortManual", "Manual order")},
			}, sbIClock, luGripVertical)
			// Manual order keeps the lists as they are now; the sidebar shows
			// another computer's when a remote chat is open.
			if sortMode != z9SortManual && z9NormalizeSort(s.str("ui.projectThreadSort")) == z9SortManual && !a.rcRemote() {
				if all := a.z9Frozen(); all != nil {
					s.set("ui."+z9OrderKey, all)
				}
			}
			switchRow("settings-ui-show-lead-unread", leadUnreadPath,
				T("settings.ui.showLeadChildrenInUnread", "Show lead child chats in Unread"),
				T("settings.ui.showLeadChildrenInUnreadDesc", "Include completed Lead child sessions in unread lists and badges; approval and question alerts always show"))
			if mode == "gtd" {
				ui.Column(c.Key("labels")).Padding(0, sgCardPadX, sgCardPadY, sgCardPadX).Children(func() {
					a.uiSLabelSection(c, p, st)
				})
			}
		})

		sGroup(c.Key("editor"), p, T("settings.groups.editor", "Editor"), func() {
			switchRow("settings-ui-line-numbers", "ui.showLineNumbers", T("settings.ui.showLineNumbers", "Show line numbers"),
				T("settings.ui.showLineNumbersDesc", ""))
			switchRow("settings-ui-word-wrap", "ui.wordWrap", T("settings.ui.wordWrap", "Word wrap"), T("settings.ui.wordWrapDesc", ""))
			switchRow("settings-ui-diff-preview", "ui.showEditDiffPreview", T("settings.ui.showEditDiffPreview", "Show edit diff preview"),
				T("settings.uiShort.diffPreview", "Edit and Write calls as full diffs; turn off on slow machines"))
		})

		sGroup(c.Key("terminal"), p, T("settings.groups.terminal", "Terminal"), func() {
			fam := s.str("terminal.fontFamily")
			shown := fam
			if shown == "" {
				shown = T("settings.ui.selectFont", "Select a font…")
			}
			a2Mark(c, p, "settings-ui-terminal", sRowOf(c.Key("term-font"), p, sRowSpec{
				title: T("settings.ui.terminalFontFamily", "Font family"), reset: s.resetFor("terminal.fontFamily"),
				control: func() {
					ui.Column(c).Width(200).Children(func() {
						a.uiSFontCombo(c.Key("term-font"), p, st, &st.term, shown, fam, fam, "", "", theme.TerminalFonts, func(v string) { s.set("terminal.fontFamily", v) })
					})
				}}))
			a2Mark(c, p, "settings-ui-terminal-font-size", sRowOf(c.Key("term-size"), p, sRowSpec{
				title: T("settings.ui.terminalFontSize", "Font size"), reset: s.resetFor("terminal.fontSize"),
				control: px("terminal.fontSize", T("settings.ui.terminalFontSize", "Font size"), 8, 24)}))
		})

		// Trackpad Haptics, macOS only.
		if runtime.GOOS == "darwin" {
			sGroup(c.Key("haptics"), p, T("settings.ui.haptics", "Trackpad haptics"), func() { a.uiSHaptics(c, p) })
		}

		sAdvanced(c, p, "ui", uiAdvancedAnchors, func() {
			st.sidebarW = s.num("ui.sidebarWidth")
			a2Mark(c, p, "settings-ui-sidebar-width", sRowOf(c.Key("sidebar-width"), p, sRowSpec{
				title: T("settings.ui.sidebarWidth", "Sidebar width"), reset: s.resetFor("ui.sidebarWidth"),
				control: func() {
					ui.Column(c).Width(140).Children(func() {
						if netSSlider(c, p, "sidebar-width", T("settings.ui.sidebarWidth", "Sidebar width"), &st.sidebarW, 200, 400, 10) {
							s.set("ui.sidebarWidth", st.sidebarW)
						}
					})
					ui.Text(c, strconv.FormatFloat(st.sidebarW, 'f', -1, 64)+"px").FontSize(textSm).LineHeight(lhSm).
						TextColor(p.MutedForeground).Width(42).TextAlign(ui.End)
				}}))
			// Reset Layout: both divider widths back to stock.
			atDefaults := s.num("ui.sidebarWidth") == uiSSidebarWDefault && s.num("ui.artifactPanelWidth") == uiSArtifactWDefault
			a2Mark(c, p, "settings-ui-reset-layout", sRowOf(c.Key("reset-layout"), p, sRowSpec{
				title: T("layout.reset", "Reset Layout"), desc: T("layout.resetDesc", ""),
				control: func() {
					if sButton(c, p, btnOutlineSm, T("layout.resetAction", "Reset"), atDefaults).Shrink(0).Clicked() && !atDefaults {
						s.set("ui.sidebarWidth", float64(uiSSidebarWDefault))
						s.set("ui.artifactPanelWidth", float64(uiSArtifactWDefault))
					}
				}}))
			a2Mark(c, p, "settings-ui-project-recent", sRowOf(c.Key("project-recent"), p, sRowSpec{
				title: T("settings.ui.projectRecentLimit", "Recent chats per project"), reset: s.resetFor("ui.projectRecentLimit"),
				control: func() {
					ui.Column(c).Width(78).Children(func() {
						s.netSNumber(c, p, "ui.projectRecentLimit", T("settings.ui.projectRecentLimit", "Recent chats per project"), "", 1, sbRecentMax, 1)
					})
				}}))
			// Bold Text Color: the ink of bold words in replies (Discord: WuSix).
			a2Mark(c, p, "settings-ui-strong-color", sRowOf(c.Key("strong-color"), p, sRowSpec{
				title: T("settings.ui.strongColor", "Bold text color"), reset: s.resetFor(msgStrongPath),
				control: func() {
					cur := s.str(msgStrongPath)
					if _, ok := msgStrongColor(cur); !ok {
						cur = msgHex(p.Foreground)
					}
					if st.strongPick.pickers == nil {
						st.strongPick.pickers = map[string]*tcPicker{}
					}
					if v, ok := st.strongPick.colorPicker(c, p, "strong", cur, 104); ok {
						s.set(msgStrongPath, v)
					}
				}}))
			switchRow("settings-ui-switcher-track", "ui.sidebarSwitcherTrack", T("settings.ui.sidebarSwitcherTrack", "Sidebar switcher background"), "")
			if a.hdsHerdrOn() && a.hdsAlmaOn() { // both sides in use (hds_merge.go)
				switchRow("settings-ui-merge-agents", hdsMergePath, T("settings.ui.sidebarMergeAgents", "Herdr agents in Alma's sidebar"), "")
			}
			switchRow("settings-ui-fold-lead", leadFoldPath, T("settings.ui.foldLeadThreads", "Fold a lead's chats under it"), "")
			switchRow("settings-ui-bot-dm-view", botDMChatViewPath, T("settings.ui.botDMChatView", "Bot DMs in the chat view"), "")
			if n1LargeCornersOffered() { // n1_wincorners.go
				switchRow("settings-ui-large-corners", "ui.largeWindowCorners", T("settings.ui.largeWindowCorners", "Large window corners (26px)"), "")
			}
			switchRow("settings-ui-minimap", "ui.showMinimap", T("settings.ui.showMinimap", "Show minimap"), T("settings.ui.showMinimapDesc", ""))
			switchRow("settings-ui-system-caret", "ui.useSystemCaret", T("settings.ui.useSystemCaret", "Use system caret"),
				T("settings.ui.useSystemCaretDesc", ""))
			switchRow("settings-ui-persist-terminal", "terminal.persistTerminals", T("settings.ui.persistTerminals", "Persist terminals"),
				T("settings.ui.persistTerminalsDesc", ""))
			switchRow("settings-ui-cursor-blink", "terminal.cursorBlink", T("settings.ui.terminalCursorBlink", "Blink cursor"), "")
			switchRow("settings-ui-confirm-close", "terminal.confirmClose", T("settings.ui.terminalConfirmClose", "Ask before closing a running terminal"), "")
			a.termShellRow(c, p) // settings_term_shell.go
		})
	})
	a.uiSLabelDialog(c, p, st)
	a.uiSDeleteDialog(c, p, st)
}

// uiSHaptics is the haptics group's rows: the switch and, while on, the
// ratchet style (its one-line description under it) and the strength.
// Each change plays a preview.
func (a *App) uiSHaptics(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	T := i18n.T
	enabled := s.on("ui.haptics.enabled")
	style, strength := s.str("ui.haptics.style"), s.str("ui.haptics.strength")
	update := func(e bool, st, sg string) {
		s.set("ui.haptics", map[string]any{"enabled": e, "style": st, "strength": sg})
		a.c4HapticPreview(e, st, sg) // c4_haptics.go: feel the pick
	}
	label := T("settings.ui.hapticsEnabled", "Enable haptic feedback")
	a2Mark(c, p, "settings-ui-haptics", sRowOf(c.Key("haptics-enabled"), p, sRowSpec{
		title: label, desc: T("settings.uiShort.haptics", "A tick for each marker you sweep across on the timeline rail"),
		reset: s.resetFor("ui.haptics.enabled"),
		control: func() {
			if sSwitch(c, p, label, enabled) {
				update(!enabled, style, strength)
			}
		}}))
	if !enabled {
		return
	}
	var styles []selOpt
	for _, v := range []string{"edc", "single", "double", "engage", "triple", "soft"} {
		styles = append(styles, selOpt{v, T("settings.ui.hapticStyle_"+v, v)})
	}
	a2Mark(c, p, "settings-ui-haptics-style", sRowOf(c.Key("haptics-style"), p, sRowSpec{
		title: T("settings.ui.hapticsStyle", "Ratchet style"), desc: T("settings.ui.hapticStyle_"+style+"_desc", ""),
		reset: s.resetFor("ui.haptics.style"),
		control: func() {
			if v, ok := s.rowSelect(c, p, "haptics-style", style, styles); ok {
				update(enabled, v, strength)
			}
		}}))
	a2Mark(c, p, "settings-ui-haptics-strength", sRowOf(c.Key("haptics-strength"), p, sRowSpec{
		title: T("settings.ui.hapticsStrength", "Strength"), reset: s.resetFor("ui.haptics.strength"),
		control: func() {
			opts := []selOpt{
				{"weak", T("settings.ui.hapticStrength_weak", "Light")},
				{"medium", T("settings.ui.hapticStrength_medium", "Medium")},
				{"strong", T("settings.ui.hapticStrength_strong", "Strong")},
			}
			if v, ok := sSegmented(c, p, "haptics-strength", strength, opts); ok {
				update(enabled, style, v)
			}
		}}))
}
