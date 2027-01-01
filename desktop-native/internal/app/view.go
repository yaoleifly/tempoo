package app

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Geometry is Magpie's (magpie internal/gui/assets/app.css), in CSS px =
// DIPs: 13px body at line-height 1.4, 12.5px controls, 11px fine print,
// 26px icon buttons and 7px row corners (mg_tokens.go has the rest).
const (
	textSm   = 12.5 // .pop li, .seg button, a control's words
	textXs   = 11   // .row .sub, group labels
	textBody = 13   // body, message text
	lhSm     = 1.4
	lhXs     = 15.5 / textXs

	radiusXl = 12 // .list, a card
	radiusMd = 7  // a row, an icon button
	radiusSm = 6
	radiusXs = 4

	iconBtn  = 26 // .icon
	iconSize = 15

	sidebarW      = 256
	sidebarMargin = 8.125 // m-2.5
	topBarH       = 47
	// chromeMid is the title strip's one line: the traffic lights'
	// middle (tlStripTop + tlStripH/2), which the sidebar cluster, the
	// chat's title and its buttons, and Herdr's chat header all centre on.
	// The cluster and Alma's title sat 2.35 under the lights and Herdr's
	// header 3.25 over them ("这里竟然没有对齐，而且上下竟然不是垂直居中的").
	chromeMid = tlStripTop + tlStripH/2
	// chromeTop is a 26-high button's top on that line.
	chromeTop = chromeMid - iconBtn/2
)

var (
	paletteLight = theme.Light()
	uiLight      = paletteLight.UI()

	// paletteDark is the dark look in use: Dark, or Soft Dark while the
	// theme setting is soft-dark (themeSetDarkBase). The dark fallbacks
	// across the views (code blocks, diagrams, infographics) read it.
	paletteDark = paletteHardDark
	uiDark      = uiHardDark

	paletteHardDark = theme.Dark()
	uiHardDark      = paletteHardDark.UI()
	paletteSoftDark = theme.SoftDark()
	uiSoftDark      = paletteSoftDark.UI()

	// paletteLightCanvas is the light palette over the conversation pane: as
	// the ADEs of the day draw it (T3 Code, Orca, Paseo), the work sits on a
	// white canvas beside a pale grey sidebar, parted by one hairline, with
	// no shadow anywhere. Everything the pane lays on its own surface (the
	// fades over the scroll, the composer, a code block's backing) reads
	// Background, so it follows; the user's turn is the --pill grey, as
	// white on white would vanish.
	paletteLightCanvas = func() *theme.Palette {
		q := *paletteLight
		q.Background = ui.Hex("#ffffff")
		q.ChatUserBg = ui.Hex("#f1f1f4") // --pill
		return &q
	}()
)

// canvasPalette is the palette the conversation pane draws in: the light
// look's white canvas, any other palette (dark, a custom theme) as is.
func canvasPalette(p *theme.Palette) *theme.Palette {
	if p == paletteLight {
		return paletteLightCanvas
	}
	return p
}

// palette resolves the theme setting against the system appearance.
func (a *App) palette(c *ui.Context) *theme.Palette {
	a.fa6SyncThemeSource() // fa6_theme.go: nativeTheme.themeSource
	dark := c.Theme().Dark
	if d, forced := themeForced(a.themeSetting); forced {
		dark = d
	}
	themeSetDarkBase(a.themeSetting == themeSoftDark)
	ui.FlatShadows = !dark // light: hairlines and fills part the surfaces, no shadows
	if tp, tu := a.tcPalette(dark); tp != nil {
		c.SetTheme(a.uiSTheme(tu))
		a.applyMarkdownTheme(tp)
		return tp
	}
	if dark {
		c.SetTheme(a.uiSTheme(uiDark))
		a.applyMarkdownTheme(paletteDark)
		return paletteDark
	}
	c.SetTheme(a.uiSTheme(uiLight))
	a.applyMarkdownTheme(paletteLight)
	return paletteLight
}

// View builds the main window.
func (a *App) View(c *ui.Context) {
	a.looksBuilt(c) // idle_looks.go
	c.CopyOnSelect(a.copiesOnSelect())
	// The portrait theme.AlmaIcon draws follows Settings → App Icon however
	// the setting arrived: this window, another, or another device.
	if k, _ := a.settingAt("general.appIcon").(string); k != "" && k != theme.AppIconKey() {
		theme.SetAppIcon(k)
	}
	a.apPrevSweep() // ap_preview.go: a file preview the last frame left out
	a.cvVidSweep()  // cv_video.go: an inline video the last frame left out
	if a.rc.parent == nil {
		a.updRestoreFrame() // upd_restore.go: post-update view/route restore
	}
	a.hdcLeaveAway()    // hdc_state.go: an agent's chat is read only on its page
	a.ux34DocksFrame(c) // ux34_side_home.go
	if a.rcView(c) {    // another computer's chat shows (rc_host.go)
		return
	}
	a.picFrame.Add(1)
	a.launchMarkChats() // launch_trace.go: ALMA_LAUNCH_TRACE only
	a.msgTrimIdlePics()
	n4Ctx.main = true
	defer func() { n4Ctx.main = false }()
	p := a.palette(c)
	a.w8Tick(c, p)                   // w8_shell.go
	a.w3Begin(p, a.win)              // w3_retro.go
	vbMica = c.Vibrancy() && !w3On() // vb_window.go: Mica behind the sidebar on Windows 11
	// x2_codetheme.go: base46 code colours
	a.x2ThemeSync(p)
	a.uiSApply(c)
	a.mpFrame(c) // mp_messages.go: the thread panes' fades
	a.ltFrame()  // lt_live.go: live translation's queue
	// lead.go: lead links' polls, the list of leads
	a.leadFrame()
	a.polDenSync()
	if a.hdtFullFrame(c, p) { // another computer's screen, full screen (hdt_remote_full.go)
		a.menusSync()
		a.hdsBadgeSync()
		a.ux22SyncTitle()
		return
	}
	a.shortcuts(c)
	a.sbShortcuts(c)
	a.rcSideFrame(c, p)   // another computer's sidebar beside an agent (rc_side.go)
	a.sbNarrowCollapse(c) // sidebar_narrow.go
	a.hdsBadgeSync()      // hds_state.go: the Dock badge counts threads that need you
	a.qwNtRouteSync()     // nt_route.go: the thread on screen puts its notification away
	a.bpS().shown = false // bp_view.go sets it while the browser shows

	uiFont, _ := a.uiSSetting("fontFamily").(string)
	cgDocRootFont(ui.Box(c).Fill().Background(vbMicaFill(p.Background, 0)), uiSFontName(uiFont)).Children(func() { // cg_align.go
		a.w3Root(c, p) // w3_retro.go: retro sidebar pane + title band
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
			a.sbLayer(c, p)
			a.paneChromeBegin(c)
			a.main(c, canvasPalette(p))
			// lead_ui.go: the Lead panel
			a.leadPanel(c, canvasPalette(p))
			a.apPanel(c, p) // ap_panel.go
			a.artDock(c, p)
		})
		a.sbChrome(c, p)
		// The dock's rail, on a herdr chat too (hd_art.go): its one way in.
		if (a.current != "" || a.artOwner() != "") && a.backendErr == "" {
			a.toolRail(c, p)
		}
		// src_overlays.go: citation popover, reference HoverCard, message jump
		a.srcOverlays(c, p)
		a.bpFloating(c, p) // bp_focus.go
		a.bpOverlays(c, p) // bp_iab.go, bp_pip.go
		a.gwcOverlay(c, p) // window capture, under its own toasts (gwcap_view.go)
		a.apFullscreen(c, p)
		a.cvVidFullscreen(c) // cv_vidfull.go
		if !a.gwcHideChrome() {
			a.toastReminderCards(c, p)
			if a.rc.parent != nil {
				a.rc.parent.toastReminderCards(c, p)
			}
			a.gwmChrome(c, p) // window controls + Win98 trail (gwmine_controls.go)
			w3Frame(c)        // w3_retro.go
		}
	})
	a.threadMenu(c, p)
	a.trashDialog(c, p) // Recently Deleted (trash.go)
	a.commandPalette(c, p)
	a.hdncPicker(c, p)    // ⌘N on the herdr side (hdnc_picker.go)
	a.projectSearch(c, p) // ux18_search.go
	a.themePicker(c, p)   // ux19_theme.go
	a.cvAppOverlays(c, p)
	a.pjOverlays(c, p)
	a.leadHandoffDialog(c, p)
	a.azIgOverlay(c, p)  // infographic fullscreen (az_infographic.go)
	a.qwPlOverlays(c, p) // plugin input box, quick pick, confirm (qw_pl_dialogs.go)
	a.qwPaOverlays(c, p) // prompt apps manager, editor, history (qw_pa_hooks.go)
	a.rcSideOverlays(c, p)
	a.ux34DockOverlays(c, p) // ux34_side_home.go
	a.rcOverlays(c, p)       // this computer's dialogs over the Alma side (rc_host.go)
	if !a.gwcHideChrome() {
		// Sonner toasts paint last, above every modal dialog (Crystal, Settings, Capture, etc.).
		a.toaster(c, p)
		if a.rc.parent != nil {
			a.rc.parent.toaster(c, p)
		}
	}
	a.hdSeenFrame()    // a herdr pane left is marked read (hdc_seen.go)
	a.hdcFindFrame()   // ⌘F finds in the agent chat built (hdc_find.go)
	a.ux22SyncTitle()  // the window title: the open thread's state and name (ux22_title.go)
	a.w8DragLayer(c)   // a dragged reference chip's copy (w8_dnd.go)
	a.hdsSplitGhost(c) // a herdr row dragged out to split (hdc_split_drag.go)
}

func (a *App) shortcuts(c *ui.Context) {
	a.palShortcuts(c)      // every settings.keybindings action (palette_keys.go)
	if !a.lgShortcuts(c) { // in an operation ⌘0–9 open its chats (lg_battle.go)
		a.ux3Shortcuts(c) // ⌘1–9 open the sidebar's threads (ux3_jump.go)
	}
	a.ux15Shortcuts(c) // ⌘K, ⌘⇧[ ⌘⇧], ⌘⇧M, ⌘Z after a delete (ux15_keys.go)
	a.menusSync()      // global shortcuts, tray, Dock (menus_sys.go)
	a.cvShortcuts(c)   // mouse back/forward (chatview_route.go)
	a.hdsShortcuts(c)  // ⌘⇧A Alma/Herdr, side paths (hds_state.go)
	a.gb1Frame()       // $pageview on a route change, loading watchdog (gb1_analytics.go)
	if c.Shortcut(0, ui.KeyEscape) {
		switch {
		case azIgFS != nil: // the infographic fullscreen preview (az_infographic.go)
			azIgFS = nil
		case a.pmwEscape(): // the macOS more-menu window (pmw_popup.go)
		case a.pal.open:
			a.closePalette()
		case a.cmp.editID != "": // a queued message's edit (composer_queue.go)
			a.cmp.editID, a.cmp.editText = "", ""
		case a.armedDelete != "":
			a.armedDelete = ""
		case a.menu != nil:
			a.menu = nil
		case a.apLeaveFull(): // an artifact or a diagram full screen (ap_panel.go)
		case a.selectMode:
			a.sbLeaveSelect()
		case a.c1ArtPptEscape(c): // pptx design mode (c1_art_ppt.go)
		case a.cmpExpandEscape(): // the focused composer's opened box (composer_expand.go)
		case a.ux34DockEscape(): // the side chat's composer (ux34_side_home.go)
		case a.hdcEditEscape(): // the focused herdr composer's edit (hdc_resend.go)
		case a.bpFocusActive(): // bp_focus.go
			a.bpFocusEsc()
		case a.n3aReplyEscape(): // the focused composer's reply (n3a_reply.go)
		case a.ux1EscStop(): // last: Esc stops the open thread's turn (ux1_stop.go)
		}
	}
	a.cmp.expand.focus, a.cmp.hdcEdit = "", nil // the composer built next says so again
	a.ux34DocksComposer()
}

// ghostIcon is Button variant="ghost" size="icon-*": a fixed square (or
// w×h pill) whose hover is bg-muted, holding a Lucide icon.
type ghostIcon struct {
	w, h, radius, icon float32
	fg                 ui.Color
	hoverFg            ui.Color
	hoverBg            ui.Color // the hover background; zero = bg-muted
	disabled           bool
	dim                float32       // resting opacity (hover:opacity-100); 0 = none
	dur                time.Duration // transition duration; 0 = Button's 150ms
	scale              float32       // transform scale; 0 = 1
	noTip              bool          // the label names it, with no tooltip
}

func (g ghostIcon) build(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	h := g.h
	if h == 0 {
		h = g.w
	}
	b := ui.ButtonBase(c).Size(g.w, h).Radius(g.radius).Label(label).Disabled(g.disabled).Justify(ui.Center).AlignItems(ui.Center)
	if !g.noTip {
		b.Tooltip(label)
	}
	fg := g.fg
	hovered := b.Hovered() && !g.disabled
	if hovered {
		bg := p.Muted
		if g.hoverBg != (ui.Color{}) {
			bg = g.hoverBg
		}
		b.Background(bg)
		if g.hoverFg != (ui.Color{}) {
			fg = g.hoverFg
		}
	}
	// Button's transition-all: the hover background, color, opacity and
	// scale.
	d := g.dur
	if d == 0 {
		d = hoverDuration
	}
	b.Transition(colorFade(d))
	fg = fadeColor(b, fgKey{}, fg, d)
	if g.dim > 0 {
		o := float32(1)
		if !hovered {
			o = g.dim
		}
		if g.disabled {
			o = g.dim // m3: times Disabled's own half alpha (mygo ownAlpha)
		}
		if o = fadeValue(b, dimKey{}, o, d); o < 1 {
			b.Opacity(o)
		}
	}
	// Button's disabled:opacity-50 is Disabled's own half alpha (mygo
	// ownAlpha); m3: an Opacity(0.5) here dimmed it twice.
	if g.scale != 0 {
		if sc := fadeValue(b, scaleKey{}, g.scale, d); sc != 1 {
			b.TransformOrigin(0.5, 0.5).Scale(sc, sc)
		}
	} else {
		mgPress(b, .92, b.Pressed() && !g.disabled)
	}
	return b.Children(func() {
		mcIconSwap(c, "mc-ic", icon, g.icon, fg, 0, 0, 0)
	})
}

// ---- data helpers ----

func (a *App) visibleThreads() []api.Thread {
	out := make([]api.Thread, 0, len(a.threads))
	for _, t := range a.threads {
		if hiddenFromThreadList(t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func messageText(m *api.Message) string {
	var b strings.Builder
	for _, pt := range m.Message.Parts {
		if pt.Type == "text" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(pt.Text)
		}
	}
	return b.String()
}

func prettyJSON(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// clockTime formats a message time as the Electron footer does ("12:09 PM").
func clockTime(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	return czTimeHM(t.Local()) // hour: 2-digit, in getCurrentLanguage (cz_dates.go)
}

var colorWhite = ui.Hex("#ffffff")
