package app

import (
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The sidebar's "more" menu: MoreMenuContent.tsx in the in-window bubble
// InAppMoreMenu.tsx draws (the host Electron uses on Windows and Linux, and
// the look of the macOS popover window: the same bubble, arrow and timing).
// The ··· button opens it on hover and on click; leaving the button or the
// bubble closes it 300ms later (MORE_MENU_CLOSE_DELAY_MS) unless the
// pointer comes back; Escape or a press elsewhere closes it at once.

const (
	pmCloseDelay = 300 * time.Millisecond
	pmGap        = 6  // GAP: the arrow's tip above the button
	pmEdge       = 8  // EDGE_PAD
	pmArrowW     = 16 // ARROW_WIDTH
	pmArrowH     = 8  // ARROW_HEIGHT
	pmMinW       = 200
	pmMaxW       = 304
	pmPad        = 3.25 // p-1, and gap-1 between the rows
	pmItemH      = 26   // Button size="sm"
	pmItemPadX   = 9.75 // px-2 under the density CSS
	pmItemGap    = 6.5  // gap-2
	pmIcon       = 13   // size={14} under the density CSS
	pmAppsMaxH   = 240  // appsListMaxHeight
)

// menusState is the menus area's state (the more menu, the tray, global
// shortcuts, the app menu): one App field, so the shared struct grows by
// a line.
type menusState struct {
	// more menu
	open      bool
	mounted   bool      // the bubble has been shown once (InAppMoreMenu's anchor)
	closeAt   time.Time // a scheduled close; zero = none
	btnHover  bool      // the ··· button's hover last frame (mouseenter/leave)
	bubHover  bool      // the bubble's
	pres      presence
	w         float32 // the bubble's width (max-content, 200..260)
	wKey      string
	cogUntil  time.Time // Settings' Cog turns 90° for 300ms after a click
	external  bool      // showExternalThreads (localStorage alma-show-external-threads)
	extLoaded bool
	pmw       pmwState // the macOS popup window (pmw_popup.go)

	// prompt apps (usePromptApps), for the menu and their global shortcuts
	apps        []api.PalPromptApp
	appsLoaded  bool
	appsLoading bool
	appsAt      time.Time

	// the rest of the area (menus_*.go)
	sys menusSys
}

// pmArrow is the bubble's 16×8 arrow, pointing down at the button.
var pmArrow = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="8" viewBox="0 0 16 8"><path d="M0 0 L8 8 L16 0 Z" fill="currentColor"/></svg>`)

// palMoreButton is Sidebar's ··· trigger: Button variant="ghost"
// size="icon" rounded-lg, on the ground of the foot's other icons (footIcon)
// while the menu is open. Hovering it opens the menu; leaving it schedules the close.
func (a *App) palMoreButton(c *ui.Context, p *theme.Palette) ui.Element {
	if b, ok := a.qq2006MoreButton(c, p); ok {
		return b
	}
	m := &a.menus
	label := "More"
	b := ui.ButtonBase(c).Size(iconBtn, iconBtn).Radius(8.125).Label(label).Justify(ui.Center).AlignItems(ui.Center)
	hovered := b.Hovered()
	var bg ui.Color
	switch {
	case m.open:
		bg = p.Foreground.Alpha(0.065)
	case hovered:
		bg = p.Muted.Alpha(0.5)
	}
	if bg != (ui.Color{}) {
		b.Background(bg)
	}
	b.Transition(colorFade(hoverDuration))
	switch {
	case hovered && !m.btnHover:
		a.pmOpen() // onMouseEnter={openMoreMenu}
	case !hovered && m.btnHover:
		a.pmScheduleClose(c) // onMouseLeave={() => window.moreMenu?.scheduleClose()}
	}
	m.btnHover = hovered
	if b.Clicked() {
		a.pmOpen() // onClick={openMoreMenu}
	}
	// Muted at rest like the footer's other icons (the scope picker, the
	// gem); the full foreground only under the pointer or while open — a
	// bright dot row stood out of the quiet footer (Discord: WuSix).
	fg := p.MutedForeground
	if hovered || m.open {
		fg = p.Foreground
	}
	return b.Children(func() {
		ui.Icon(c, luEllipsis).Size(iconSize, iconSize).TextColor(fg)
	})
}

func (a *App) pmOpen() {
	m := &a.menus
	m.closeAt = time.Time{}
	if !m.open {
		m.open = true
		a.pmLoadApps(false)
	}
}

func (a *App) pmClose() {
	m := &a.menus
	m.closeAt = time.Time{}
	m.open = false
}

func (a *App) pmScheduleClose(c *ui.Context) {
	if !a.menus.open {
		return
	}
	a.menus.closeAt = c.Now().Add(pmCloseDelay)
	c.After(pmCloseDelay)
}

// palMoreMenu draws the bubble above anchor (the ··· button).
func (a *App) palMoreMenu(c *ui.Context, p *theme.Palette, anchor ui.Element) {
	m := &a.menus
	a.palExternal()
	a.pmwTick(c)
	if a.pmwHost() != nil {
		a.pmwMain(c, p, anchor) // macOS: its own window (pmw_popup.go)
		return
	}
	open := m.open
	shown := m.pres.shown(open)
	if !shown {
		m.bubHover = false
		return
	}
	first := !m.mounted
	retro := a.palRetro(p.Dark)
	w := a.pmWidth(c, retro)
	keep := true
	ui.PopoverBase(c, anchor, &keep, func(panel ui.Element) {
		// left: the trigger's center, clamped EDGE_PAD into the window;
		// top: GAP + ARROW_HEIGHT-1 above the trigger.
		ab := anchor.Bounds()
		ww, _ := c.Size()
		left := max(pmEdge, min(ab.X+ab.W/2-w/2, ww-w-pmEdge))
		panel.AttachTo(anchor, ui.AnchorTopLeft, ui.AnchorBottomLeft).Left(left-ab.X).Margin(0, 0, pmGap+pmArrowH-1, 0)
		// transition-all duration-150 ease-out between opacity-0
		// -translate-y-1 and opacity-100 translate-y-0. The first show
		// mounts the host already visible, so it does not fade.
		v := m.pres.progress(panel, open, radixDuration, twEaseOut)
		if first && open {
			panel.Jump(presenceKey{}, 1)
			v = 1
		}
		if v < 1 {
			panel.Opacity(v).Translate(0, -3.25*(1-v))
		}
		if !open {
			panel.IgnoreInput(true) // pointer-events-none while it hides
		}
		hovered := panel.Hovered()
		switch {
		case hovered && !m.bubHover && open:
			m.closeAt = time.Time{} // onMouseEnter: cancelClose
		case !hovered && m.bubHover && open:
			a.pmScheduleClose(c) // onMouseLeave: scheduleClose
		}
		m.bubHover = hovered
		// No shadow: its border edges it. Over the sidebar's foot, a
		// bubble 4 from the window's edge, the 44-blur shade spilled past
		// that edge and lay on the desktop as a hard grey band, and smeared
		// the footer black under the bubble ("这个菜单栏的阴影看起来好怪，
		// 可以去掉吗？").
		panel.Width(w).Padding(pmPad, pmPad, 6.5, pmPad).Gap(pmPad).Radius(mgPopRadius).
			Background(p.Popover.Alpha(popAlpha(p))).BackdropBlur(24).Border(1, p.Border)
		if qq2006On() {
			panel.Width(w + 22).Padding(0).Gap(0).Background(w3Re(ui.Hex("#f2f8ff"))).Border(1, w3Re(qqC.frameOuter))
		}
		panel.Children(func() {
			qq2006MoreMenuWrap(c, func() {
				a.pmContent(c, p, open, retro)
			})
			// The arrow: left clamped EDGE_PAD inside the bubble, bottom
			// -(ARROW_HEIGHT-1), drop-shadow(0 1px 0 var(--border)).
			al := max(pmEdge, min(ab.X+ab.W/2-left-pmArrowW/2, w-pmArrowW-pmEdge))
			// Relative to the padding box: inside the 1px border.
			al--
			ui.Icon(c, pmArrow).Size(pmArrowW, pmArrowH).TextColor(p.Border).Absolute().Left(al).Bottom(-pmArrowH)
			ui.Icon(c, pmArrow).Size(pmArrowW, pmArrowH).TextColor(p.Popover).Absolute().Left(al).Bottom(-pmArrowH + 1)
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			a.pmClose()
		}
	})
	if open {
		m.mounted = true
	}
}

// pmContent is MoreMenuContent.
func (a *App) pmContent(c *ui.Context, p *theme.Palette, open, retro bool) {
	m := &a.menus
	done := func() { a.pmClose() }
	sep := func() { ui.Box(c).Height(1).Margin(pmPad, 0).Background(p.Border) }
	item := func(icon *ui.SVG, label string) bool {
		return pmItem(c, p, icon, label).Clicked() && open
	}
	a.pmModeSwitch(c, p)
	sep()
	// hasLocalWindows: the desktop app always has them.
	if m.appsLoaded && a.featOn(featPromptApps) {
		apps := pmEnabledApps(m.apps)
		if len(apps) > 0 {
			ui.Column(c).Gap(pmPad).Children(func() {
				ui.Text(c, i18n.T("promptApps.title", "Prompt Apps")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).
					TextColor(p.MutedForeground).Padding(3.25, 6.5).MaxLines(1)
				list := ui.Scroll(c).MaxHeight(pmAppsMaxH)
				list.Children(func() {
					for i := range apps {
						app := apps[i]
						if pmAppItem(c, p, app).Clicked() && open {
							a.palRunPromptApp(app)
							done()
						}
					}
				})
			})
		}
		if item(pmSettings2, i18n.T("promptApps.manage", "Manage Prompt Apps")) {
			a.palRun("open-prompt-apps-manager", i18n.T("promptApps.manage", "Manage Prompt Apps"))
			done()
		}
		sep() // while the apps load, one rule rather than two together
	}
	for _, it := range []struct {
		icon       *ui.SVG
		key, label string
		hook, feat string
	}{
		{luImage, "gallery.title", "Gallery", "open-gallery", featGallery},
		{luMusic, "liveCoding.title", "Live Coding", "open-live-coding", featLiveCoding},
		{luCamera, "capture.title", "Capture Window", "open-window-capture", featCapture},
		{luUsers, "team.title", "Team", "open-team", featTeam},
		{pmCalendarClock, "timeClues.title", "Time clues", "open-time-clues", featTimeClues},
		{luPaperclip, "references.scratch.title", "References", "open-references", featReferences},
	} {
		if !a.featOn(it.feat) { // features_shown.go
			continue
		}
		label := it.label
		if it.key != "" {
			label = i18n.T(it.key, it.label)
		}
		if item(it.icon, label) {
			done()
			a.palRun(it.hook, label)
		}
	}
	// Settings: its Cog turns 90° (transition-transform duration-300
	// ease-out) for the 300ms after the click.
	now := c.Now()
	sb := ui.ButtonBase(c).Height(pmItemH).Radius(12.125).Padding(0, pmItemPadX).Gap(pmItemGap).AlignItems(ui.Center).Label(i18n.T("settings.title", "Settings"))
	pmItemLook(sb, p)
	turned := now.Before(m.cogUntil)
	if turned {
		c.After(m.cogUntil.Sub(now))
	}
	sb.Children(func() {
		deg := float32(0)
		if turned {
			deg = 90
		}
		ic := ui.Icon(c, luCog).Size(pmIcon, pmIcon).TextColor(p.Foreground)
		if r := ic.AnimateWith(pmCogKey{}, deg, 300*time.Millisecond, twEaseOut); r != 0 {
			ic.TransformOrigin(0.5, 0.5).Rotate(r)
		}
		pmLabel(c, p, i18n.T("settings.title", "Settings"))
	})
	if sb.Clicked() && open {
		m.cogUntil = now.Add(300 * time.Millisecond)
		c.After(300 * time.Millisecond)
		done()
		a.showSettings("", "")
	}
	if retro {
		sep()
		if item(pmBomb, i18n.T("minesweeper.title", "Minesweeper")) {
			done()
			a.palRun("open-minesweeper", i18n.T("minesweeper.title", "Minesweeper"))
		}
	}
	sep()
	if a.client != nil {
		if label := i18n.T("sidebar.trash.title", "Recently Deleted"); item(luTrash2, label) {
			done()
			a.palRun("action:recently-deleted", label)
		}
	}
	ext := i18n.T("sidebar.showExternalChats", "Show External Chats")
	if m.external {
		ext = i18n.T("sidebar.hideExternalChats", "Hide External Chats")
	}
	if item(luMessageSquare, ext) {
		a.palSetExternal(!m.external)
		done()
	}
}

type pmCogKey struct{}

// palExternal is showExternalThreads, read from localStorage the first
// time it is asked for.
func (a *App) palExternal() bool {
	m := &a.menus
	if !m.extLoaded {
		m.extLoaded = true
		m.external = pmLocalBool("alma-show-external-threads")
		a.showExternal = m.external
	}
	return m.external
}

// palSetExternal is the 'toggle-external-threads' action: the sidebar's
// showExternalThreads, kept in localStorage alma-show-external-threads.
func (a *App) palSetExternal(on bool) {
	a.menus.extLoaded = true
	a.menus.external = on
	a.showExternal = on
	pmLocalSet("alma-show-external-threads", on)
}

// pmItemLook is a menu row: Magpie's .row-menu .rm-item, whose hover is the
// neutral --pill (--sel's accent wash is a picker's chosen row), fading in.
func pmItemLook(b ui.Element, p *theme.Palette) {
	if b.Hovered() {
		b.Background(rowMenuHover(p))
	}
	b.Transition(colorFade(hoverDuration))
}

func pmLabel(c *ui.Context, p *theme.Palette, label string) {
	ui.Text(c, label).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).FontWeight(500).
		TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
}

// pmItem is a menu row: Button variant="ghost" size="sm"
// className="justify-start gap-2 px-2", a 14px icon and a text-sm span.
func pmItem(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Height(pmItemH).Radius(12.125).Padding(0, pmItemPadX).Gap(pmItemGap).AlignItems(ui.Center).Label(label)
	pmItemLook(b, p)
	return b.Children(func() {
		ui.Icon(c, icon).Size(pmIcon, pmIcon).TextColor(p.Foreground)
		pmLabel(c, p, label)
	})
}

// pmAppItem is a prompt app's row: its emoji (TwemojiIcon, text-base) and
// name. The emoji draws as Twemoji's SVG (pol_twemoji.go).
func pmAppItem(c *ui.Context, p *theme.Palette, app api.PalPromptApp) ui.Element {
	icon := "📝"
	if app.Icon != nil && *app.Icon != "" {
		icon = *app.Icon
	}
	b := ui.ButtonBase(c).Height(pmItemH).Radius(12.125).Padding(0, pmItemPadX).Gap(pmItemGap).AlignItems(ui.Center).Label(app.Name)
	pmItemLook(b, p)
	return b.Children(func() {
		polTwemoji(c, icon, 13) // Twemoji (pol_twemoji.go)
		pmLabel(c, p, app.Name)
	})
}

// pmModeSwitch is SidebarModeSwitcher: a caption over the Simple /
// Projects / GTD segmented control (settings.ui.sidebarMode).
func (a *App) pmModeSwitch(c *ui.Context, p *theme.Palette) {
	ui.Column(c).Padding(1.625, 3.25, 3.25, 3.25).Children(func() {
		mgLabelText(c, p, i18n.T("settings.ui.sidebarMode", "Sidebar mode")).Padding(0, 3.25, 3.25, 3.25).MaxLines(1)
		track := p.Muted.Alpha(0.6)
		if p.Dark {
			track = ui.RGBA(255, 255, 255, 0.04)
		}
		ui.Row(c).Gap(1.625).Padding(1.625).Radius(radiusMd).Background(track).AlignItems(ui.Center).Children(func() {
			for _, md := range pmModes {
				on := a.sidebarMode == md.value || a.sidebarMode == "" && md.value == "simple"
				label := i18n.T(md.labelKey, md.label)
				b := ui.ButtonBase(c).Grow(1).Basis(0).MinWidth(0).Padding(3.25, 4.875).Radius(4).Gap(3.25).
					Justify(ui.Center).AlignItems(ui.Center).Label(label).
					Tooltip(label + " — " + i18n.T(md.descKey, md.desc))
				fg := p.MutedForeground
				switch {
				case on:
					ring := p.Foreground.Alpha(0.09) // a hairline: no shadow to lift it
					if p.Dark {
						ring = ui.RGBA(255, 255, 255, 0.06)
					}
					// bg-background shadow-sm ring-1
					b.Background(p.Background).Shadow(0, 0, 0, 1, ring).
						Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
					fg = p.Foreground
				case b.Hovered():
					fg = p.Foreground
				}
				// transition-all duration-200 ease-out
				b.Transition(ui.ElementTransition{Duration: 200 * time.Millisecond, Ease: twEaseOut, Colors: true})
				fg = b.AnimateColor(fgKey{}, fg, ui.Animation{Duration: 200 * time.Millisecond, Ease: twEaseOut})
				b.Children(func() {
					ui.Icon(c, md.icon).Size(12, 12).Shrink(0).TextColor(fg)
					ui.Text(c, label).FontSize(11).LineHeight(1.4).FontWeight(500).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				})
				if b.Clicked() && !on {
					a.setSidebarMode(md.value)
				}
			}
		})
	})
}

var pmModes = []struct {
	value, labelKey, label, descKey, desc string
	icon                                  *ui.SVG
}{
	{"simple", "settings.ui.sidebarSimple", "Simple", "settings.ui.sidebarSimpleDesc", "Clean chronological list", luList},
	{"project", "settings.ui.sidebarProject", "Projects", "settings.ui.sidebarProjectDesc", "Grouped by workspace", luFolderKanban},
	{"gtd", "settings.ui.sidebarGtd", "GTD", "settings.ui.sidebarGtdDesc", "Status, labels & favorites", luLayoutGrid},
	{"smart", "settings.ui.sidebarSmart", "Smart", "settings.ui.sidebarSmartDesc", "AI-grouped by topic", ux23ISparkles},
}

// pmFeats are the menu's features in its order, as features_shown.go
// names them.
var pmFeats = []string{featGallery, featLiveCoding, featCapture, featTeam, featTimeClues, featReferences}

// pmWidth is the bubble's width: its max-content, between minWidth 200
// and maxWidth 260. Measured again only when a label can have changed.
func (a *App) pmWidth(c *ui.Context, retro bool) float32 {
	m := &a.menus
	apps := pmEnabledApps(m.apps)
	var key strings.Builder
	key.WriteString(i18n.Catalog())
	if m.external {
		key.WriteString("\x00e")
	}
	if retro {
		key.WriteString("\x00r")
	}
	if m.appsLoaded && a.featOn(featPromptApps) {
		key.WriteString("\x00l")
	}
	for _, f := range pmFeats {
		if a.featOn(f) { // features_shown.go
			key.WriteString("\x00" + f)
		}
	}
	for _, ap := range apps {
		key.WriteString("\x00" + ap.Name)
	}
	k := key.String()
	if k == m.wKey && m.w > 0 {
		return m.w
	}
	text := func(s string, size float32) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: s, Size: size, Weight: 500})
		return w
	}
	item := func(label string) float32 { return 2*pmItemPadX + pmIcon + pmItemGap + text(label, textSm) }
	inner := float32(0)
	labels := []string{i18n.T("settings.title", "Settings"), i18n.T("sidebar.showExternalChats", "Show External Chats")}
	if m.external {
		labels[len(labels)-1] = i18n.T("sidebar.hideExternalChats", "Hide External Chats")
	}
	for i, l := range []string{
		i18n.T("gallery.title", "Gallery"), i18n.T("liveCoding.title", "Live Coding"),
		i18n.T("capture.title", "Capture Window"), i18n.T("team.title", "Team"), i18n.T("timeClues.title", "Time clues"),
		i18n.T("references.scratch.title", "References"),
	} {
		if a.featOn(pmFeats[i]) {
			labels = append(labels, l)
		}
	}
	if m.appsLoaded && a.featOn(featPromptApps) {
		labels = append(labels, i18n.T("promptApps.manage", "Manage Prompt Apps"))
		for _, ap := range apps {
			labels = append(labels, ap.Name)
		}
	}
	if retro {
		labels = append(labels, i18n.T("minesweeper.title", "Minesweeper"))
	}
	for _, l := range labels {
		inner = max(inner, item(l))
	}
	// Each mode segment takes an equal share (flex-1): wide enough for the
	// widest label, so none truncates.
	seg := float32(0)
	for _, md := range pmModes {
		seg = max(seg, 2*4.875+12+3.25+text(i18n.T(md.labelKey, md.label), 11))
	}
	nModes := float32(len(pmModes))
	inner = max(inner, nModes*seg+(nModes-1)*1.625+2*1.625+2*3.25+2)
	w := min(max(inner+2*pmPad+2, pmMinW), pmMaxW)
	m.w, m.wKey = w, k
	return w
}

// pmEnabledApps is usePromptApps' enabledPromptApps: enabled, by
// sortOrder.
func pmEnabledApps(all []api.PalPromptApp) []api.PalPromptApp {
	out := make([]api.PalPromptApp, 0, len(all))
	for _, ap := range all {
		if ap.Enabled {
			out = append(out, ap)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SortOrder < out[j].SortOrder })
	return out
}

// pmLoadApps fetches the prompt apps (GET /api/prompt-apps), as
// usePromptApps' SWR does: on first use, and again on open once the last
// answer is 5s old (dedupingInterval).
func (a *App) pmLoadApps(force bool) {
	m := &a.menus
	cl := a.client
	if cl == nil || m.appsLoading || !force && m.appsLoaded && time.Since(m.appsAt) < 5*time.Second {
		return
	}
	m.appsLoading = true
	go func() {
		apps, err := cl.PalPromptApps(a.ctx)
		a.update(func() {
			m.appsLoading = false
			if err != nil {
				// usePromptApps: an error leaves the list empty, loaded.
				m.appsLoaded = true
				return
			}
			m.apps, m.appsLoaded, m.appsAt = apps, true, time.Now()
			a.menusAppsChanged()
		})
	}()
}

// palRunPromptApp opens a prompt app's runner window
// (window.promptAppRunner.open(app)); the prompt-apps area registers it.
func (a *App) palRunPromptApp(app api.PalPromptApp) {
	if fn := palPromptAppRunner; fn != nil {
		fn(a, app)
		return
	}
	// Stub: the Prompt App runner window is not ported yet.
	a.showToast(app.Name + " opens in the Electron build for now")
}

// palPromptAppRunner opens the runner window for app (PromptAppRunner).
var palPromptAppRunner func(a *App, app api.PalPromptApp)
