package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)
// The collapse motion is magpie's sidebar morph (--morph-t .32s,
// --morph-ease cubic-bezier(.42,0,.58,1)): the layer, the main pane's
// margin and the card's opacity move as one.
const (
	sbLayerDur = 320 * time.Millisecond
	sbMainDur  = 320 * time.Millisecond
	sbClipOut  = 60 // the layer's clip-path inset(0 -60px …): the card's shadow
)

type (
	sbMainKey  struct{}
	sbLayerKey struct{}
	sbOpKey    struct{}
)

var (
	sbSky     = ui.Hex("#88b1c8") // sky-400
	sbSkyDeep = ui.Hex("#4c7f9e") // sky-600, for a light page
	sbAmber   = ui.Hex("#c8a986") // amber-500

	// sbIStarFill is Lucide's Star filled (fill-current).
	sbIStarFill = lucide(`<path fill="currentColor" d="M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"/>`)
	sbIPinFill  = lucide(`<path fill="currentColor" d="M12 17v5"/><path fill="currentColor" d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
)

// sbFrameVals are this frame's animated values, read by the chrome
// cluster and the top bar.
type sbFrameVals struct {
	mainLeft float32 // the main pane's margin-left (0 ↔ width+10)
	layerW   float32 // the persistent layer's width (0 ↔ width)
	clusterX float32 // the toggle button's x
	// mainTarget is where mainLeft goes; pane_chrome.go combines it with
	// the right-hand panels to hold chat row widths during slide animations.
	mainTarget    float32
	mainAnimating bool
}

// sbClusterRest is the toggle's x at rest. On macOS: width-78 open,
// after the traffic lights closed. Elsewhere the window's top left is
// free, so the cluster stays there at 16, open or closed (Discord: Asty);
// a retro theme's title sits there, and its cluster keeps width-78.
// The cluster with back and forward in it (sbNavInCluster) stays after
// the traffic lights open too: one group at the window's top left, as
// Amp's title bar has it, rather than three buttons at the sidebar's
// right edge and two more past it (the user, after Amp).
func (a *App) sbClusterRest(open bool) float32 {
	if qq2006On() {
		if open {
			// Inside the independent left QQ 2006 window's glossy blue titlebar
			// (which starts at x=4 with width a.sb.width).
			return 4 + a.sb.width - 88
		}
		return 8
	}
	if open && w3On() {
		return a.sb.width - 78
	}
	rest := sbClusterRestClosed()
	if open && gwmGOOS == "darwin" {
		// Over an open sidebar the cluster ends where everything under it
		// ends — the Alma/Herdr switch, the host row's More, a selected
		// chat's fill, as far from the hairline as from the window's edge — rather than wherever
		// five buttons past the traffic lights happen to stop (the user:
		// "侧边栏的顶部按钮并没有靠右对齐"; lined up with the counts' text
		// it still sat 14pt short: "按钮仍然没有靠右边对齐"). A sidebar too
		// narrow for that keeps it past them. Only on macOS: there the
		// traffic lights hold the left end anyway; on Windows and Linux
		// nothing does, and a cluster pushed right left the corner empty,
		// as if kept for traffic lights (Discord: WuSix).
		return max(rest, a.sb.width-sbClusterEndPad-sbClusterW)
	}
	return rest
}

// sbClusterEndPad is the room between an open sidebar's cluster and its
// right edge.
const sbClusterEndPad = sidebarMargin - (10 - sidebarMargin)

// sbClusterRestClosed is the cluster's left end where nothing pushes it
// right: past the traffic lights on macOS.
func sbClusterRestClosed() float32 {
	if gwmGOOS == "darwin" {
		// As far past the traffic lights as from WindowControls.tsx's,
		// which ended at 58.5: macOS 26's larger ones end further right.
		return 82 + float32(tlGeometry().end()-tlClassic.end())
	}
	return 16
}

// sbLayer replaces the sidebar in the window's row: a box as wide as the
// main pane's animated margin, holding the clipped persistent layer with
// the card.
func (a *App) sbLayer(c *ui.Context, p *theme.Palette) {
	a.sbFrame()
	s := &a.sb
	open := a.sidebarShown
	w := s.width
	outer := ui.Box(c.Key("sbLayer")).Shrink(0)
	a.cgRevealFade(c, outer, cgRevSidebar) // cg_reveal.go
	anim := func(key any, target float32, d time.Duration) float32 {
		if s.resizing {
			return outer.Jump(key, target)
		}
		return outer.AnimateWith(key, target, d, mgMorphEase)
	}
	var mainT, layerT, opT float32
	if open {
		if qq2006On() {
			// Independent left QQ 2006 window at x=4..4+w plus a 4px metallic gap.
			mainT, layerT, opT = w+8, w, 1
		} else {
			mainT, layerT, opT = w3Num(w+10, w), w, 1 // w3: flush under retro themes
		}
	}
	s.fv.mainLeft = anim(sbMainKey{}, mainT, sbMainDur)
	s.fv.mainTarget = mainT
	s.fv.mainAnimating = !s.resizing && !outer.Settled(sbMainKey{})
	s.fv.layerW = anim(sbLayerKey{}, layerT, sbLayerDur)
	op := anim(sbOpKey{}, opT, sbMainDur)
	s.fv.clusterX = anim(sbClusterKey{}, a.sbClusterRest(open), sbLayerDur)
	outer.Width(s.fv.mainLeft)
	if !open && op < 0.004 {
		a.hdsDialogsAlone(c, p) // hds_dialogs.go
		return
	}
	outer.Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(s.fv.layerW + sbClipOut).Clip().Children(func() {
			a.rcSideSidebar(c, p, op) // rc_side.go
		})
		if !w3On() { // sbFlat's hairline, where the sidebar meets the chat
			// Flush with the pane's edge (mainLeft is w+10): one sidebarMargin
			// in left a 3px sliver of window grey between the hairline and
			// the light look's white canvas.
			ui.Box(c.Key("sbRule")).Absolute().Left(min(s.fv.layerW, w) + 10 - 1).Top(0).Bottom(0).Width(1).
				Background(p.SidebarBorder).Opacity(op).IgnoreInput(true)
		}
	})
}

type sbClusterKey struct{}

// sbAnimating reports whether the sidebar's main-pane offset is mid-slide
// (not user-dragged).
func (a *App) sbAnimating() bool { return a.sb.fv.mainAnimating }

// sbTopBarStart is the main top bar's leading padding: back sits 91 right
// of the toggle, whatever the margin under it — and no closer to the
// pane's edge than with the sidebar open on macOS (3), where a cluster
// held at the left would put it under the sidebar.
func (a *App) sbTopBarStart() float32 {
	if sbNavInCluster() {
		return max(a.sb.fv.clusterX+sbClusterW+10-a.sb.fv.mainLeft, 12)
	}
	return max(a.sb.fv.clusterX+91-a.sb.fv.mainLeft, 3)
}

// sbNavInCluster: back and forward sit in the cluster, between the
// toggle and search. A retro theme's title band keeps them in the top
// bar, its cluster at the sidebar's right edge.
func sbNavInCluster() bool { return !w3On() }

const (
	sbClusterGap = 3.25
	// sbClusterW is the cluster's width with back and forward in it:
	// five buttons on one even beat.
	sbClusterW = 5*iconBtn + 4*sbClusterGap
)

// sbChrome is the toggle, search and new-chat cluster over the window,
// moving with the layer: the toggle's PanelLeftDashed turns 180° as the
// sidebar closes, and carries a sky dot while chats are unread.
func (a *App) sbChrome(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	top := w3Num(chromeTop, 3.625)
	if qq2006On() {
		if a.sidebarShown {
			p = w3BandP(p) // white icons on the left QQ window's dark-blue glossy title bar
			top = 5        // centered inside the 28px bar at y=4..32
		} else {
			p = qq2006LightBarP(p) // dark navy icons on the light sky-blue top tab strip
			top = 2
		}
	} else {
		p = w3BandP(p) // w3_retro.go: on the title band
	}
	if !s.inited {
		return
	}
	rot := float32(0)
	if s.width > 0 {
		rot = 180 * (1 - min(max(s.fv.layerW/s.width, 0), 1))
	}
	split := a.sbClusterSplit()
	row := ui.Row(c).Absolute().Left(s.fv.clusterX).Top(top).Gap(sbClusterGap).AlignItems(ui.Center)
	if split > 0 {
		row.PassThrough() // the room between the halves is the window's, not the row's
	}
	a.cgRevealFade(c, row, cgRevButtons).Children(func() { // cg_reveal.go
		tog := a.sbIconButton(c, p, luPanelLeftDashed, "Toggle sidebar", rot)
		if !a.sidebarShown && a.hasAnyUnread() {
			tog.Children(func() {
				ui.Box(c).Absolute().Right(-1.625).Top(-1.625).Size(8, 8).Radius(4).Border(2, p.Background).Background(sbNewsInk(p)).PassThrough()
			})
		}
		if tog.Clicked() {
			a.sidebarShown = !a.sidebarShown
		}
		if sbNavInCluster() {
			if a.cvNavButton(c, p, luChevronLeft, true).Clicked() {
				a.goBack()
			}
			if a.cvNavButton(c, p, luChevronRight, false).Clicked() {
				a.goForward()
			}
		}
		search := a.sbIconButton(c, p, luSearch, "Search", 0)
		if split > 0 {
			search.MarginStart(split)
		}
		if search.Clicked() {
			a.openPalette() // both sides' chats, the settings and the actions
		}
		a.sbNewButton(c, p)
	})
}

// sbClusterSplit is the extra room before search on Windows and Linux,
// where the cluster stays at the window's top left: over an open
// sidebar the toggle, back and forward keep the corner, and search and
// new chat end where the sidebar's rows end, as the cluster does on
// macOS (Discord: Alex). It follows the layer as it closes, so the two
// halves meet again past forward.
func (a *App) sbClusterSplit() float32 {
	s := &a.sb
	if gwmGOOS == "darwin" || !sbNavInCluster() || s.width <= 0 {
		return 0
	}
	lead := s.fv.clusterX + 3*iconBtn + 3*sbClusterGap // where search sits, joined
	end := s.fv.layerW - sbClusterEndPad - 2*iconBtn - sbClusterGap
	return max(end-lead, 0)
}

// sbNewButton is the cluster's one new-chat button, for the side shown:
// Alma's starts a chat; Herdr's opens its new-tab menu (the agents in the
// workspace in view, or a new workspace); on a computer's Remote Desktop
// it starts a workspace there. Herdr's header had a pen of its own beside
// this one, which made two "new" buttons a few pixels apart (Discord:
// Alex).
func (a *App) sbNewButton(c *ui.Context, p *theme.Palette) {
	r := a.rcRoot()
	if r.hds.reg == nil || !r.hdsSidebarOn() {
		pen := a.sbPenButton(c, p, "New Chat", false, true)
		if k := a.rcSideKid(); k != nil {
			a = k // a chat on the computer whose sidebar this is (rc_side.go)
		}
		if pen.Clicked() {
			a.newChat()
		}
		a.leadNewMenu(c, p, pen) // lead_ui.go: right click, New chat / New lead
		return
	}
	s := &r.hds
	sel := r.hdsSelected()
	online := sel.Store != nil && sel.State.HerdrOnline
	_, _, screen := hdsRouteOf(r.cvRoute())
	defKind, hasDef := r.hdsDefaultAgent()
	label := i18n.T("herdr.sidebar.newTab", "New tab")
	if screen {
		label = i18n.T("herdr.newWorkspace.menu", "New workspace…")
	} else if hasDef {
		label = i18n.T("herdr.newTab.defaultTip", "New {{agent}} chat (right-click for menu)", "agent", hdsDefaultAgentTitle(defKind))
		if ws := r.hdsNewTabWs(sel); ws != nil {
			label = i18n.T("herdr.newTab.defaultTipIn", "New {{agent}} chat in {{name}} (right-click for menu)", "agent", hdsDefaultAgentTitle(defKind), "name", hdsWsTitle(sel.State.Snapshot, sel.Host, ws))
		}
	}
	b := a.sbPenButton(c, p, label, s.newTabMenu, online && !s.starting)
	if !screen && b.RightClicked() && online && !s.starting {
		s.newTabMenu = !s.newTabMenu
		s.newTabAsked = ""
	}
	if b.Clicked() && online && !s.starting {
		switch {
		case screen:
			r.hdsOpenNewWorkspace(sel)
		case hasDef:
			ws := r.hdsNewTabWs(sel)
			if ws != nil && hdsAgentUsable(sel.State.Installed, defKind) {
				s.newTabMenu = false
				r.hdsNewTab(sel, *ws, defKind)
			} else {
				s.newTabMenu = !s.newTabMenu
				s.newTabAsked = ""
			}
		default:
			s.newTabMenu = !s.newTabMenu
			s.newTabAsked = ""
		}
	}
	if !screen {
		r.hdsNewTabMenu(c, p, b, sel, false)
	}
}

// sbPenButton is the new-chat pen, a plain line icon like its
// neighbours in the cluster (toggle, back, forward, search): held open
// while its menu is up, dimmed while there is nothing to start. A
// filled disc here stood out as a misprint, not an accent (Discord:
// WuSix).
func (a *App) sbPenButton(c *ui.Context, p *theme.Palette, label string, open, enabled bool) ui.Element {
	b := a.sbIconButton(c, p, luSquarePen, label, 0)
	if !enabled {
		b.Disabled(true).Opacity(.35)
	} else if open {
		b.Background(p.Muted).Opacity(1)
	}
	return b
}

// sbIconBinding is the shortcut each header button's tip names: what the
// button does, so Search names the palette's keys (Find in a thread is
// the other binding's first job).
var sbIconBinding = map[string]string{
	"Toggle sidebar": "toggleSidebar",
	"Search":         "commandPalette",
	"New Chat":       "newChatThread",
}

// sbIconButton is headerButton with a turnable icon.
func (a *App) sbIconButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, rot float32) ui.Element {
	aria, tip := a.a1SbTip(label) // a1_main.go
	b := ui.ButtonBase(c.Key(label)).Size(iconBtn, iconBtn).Radius(radiusXl).Label(aria).Justify(ui.Center).AlignItems(ui.Center)
	if k, ok := a.palBinding(sbIconBinding[label]); ok {
		a1KbdTip(c, p, b, tip, k) // a1_main.go
	} else {
		b.Tooltip(tip)
	}
	hovered := b.Hovered()
	if hovered {
		b.Background(p.Muted)
	}
	mgPress(b, .9, b.Pressed())
	o := float32(0.6)
	if hovered {
		o = 1
	}
	// mp (d4): transition-opacity duration-200 replaces transition-all: the
	// opacity fades over 200ms and the hover background snaps.
	if o = fadeValue(b, dimKey{}, o, rowDuration); o < 1 {
		b.Opacity(o)
	}
	b.Children(func() {
		ic := ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(p.Foreground)
		if rot != 0 {
			ic.Rotate(rot)
		}
	})
	return b
}

// sbResizeHandle is the card's right edge: w-1, bg-border/50 on hover,
// /70 while dragging; a double click resets the width. Its cursor is
// the side panels' column resize, so every panel edge reads the same
// (after T3Code #33083).
func (a *App) sbResizeHandle(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	h := ui.Box(c.Key("sbResize")).Absolute().Right(0).Top(0).Bottom(0).Width(3.25).Cursor(ui.CursorResizeColumn)
	if !s.resizing {
		szTitleTip(c, p, h, sbDividerHint()) // title={t('layout.dividerHint')}
	}
	switch {
	case s.resizing:
		h.Background(p.Border.Alpha(0.7))
	case h.Hovered():
		h.Background(p.Border.Alpha(0.5))
	}
	if dx, _, ok := h.Dragged(); ok {
		if !s.resizing {
			s.resizing, s.resizeFrom, s.resizeMoved = true, s.width, 0
		}
		s.resizeMoved += dx
		s.width = sbClampW(s.resizeFrom + s.resizeMoved)
	} else if s.resizing {
		s.resizing = false
		if s.width != s.widthSaved {
			a.sbSaveWidth(s.width)
		}
	}
	if h.DoubleClicked() {
		a.sbSaveWidth(256)
	}
}

// sbSaveWidth keeps a sidebar width. The width is the window's: a remote
// computer's chat (rc_host.go) hands it to this computer's App, which
// saves it here and gives it back to every side on the next frame.
func (a *App) sbSaveWidth(w float32) {
	a.sb.width, a.sb.widthSaved = w, w
	if r := a.rcRoot(); r != a {
		r.sb.width, r.sb.widthSaved = w, w
		r.sbSaveUI(map[string]any{"sidebarWidth": w})
		return
	}
	a.sbSaveUI(map[string]any{"sidebarWidth": w})
}

// sbFlat lays the sidebar flat against the window's left edge in its own
// quiet tint: no floating card and no shadow, whose grey smudge read as
// dirt on a light window. A hairline (sbLayer's sbRule) parts it from the
// chat. Its content keeps its place: the margin the card floated in
// becomes padding, on both sides — with none at the right, every row sat
// 8pt nearer the hairline than the window's edge, and Alma's list and
// Herdr's met it at different distances (the user: "这两种Sidebar中的列表
// 与两侧的间距是不一致的").
func sbFlat(card ui.Element, p *theme.Palette, w float32) {
	if w3On() {
		return
	}
	// The hairline is at the main pane's edge, w+10, past the card's end:
	// the right padding leaves the same room before it as the left does
	// after the window's edge.
	card.Left(0).Top(0).Bottom(0).Width(w+sidebarMargin).
		Padding(sidebarMargin, sidebarMargin-(10-sidebarMargin), sidebarMargin, sidebarMargin).
		Radius(0).Border(0, ui.Transparent).NoShadow().Background(vbSidebarFill(p))
}
