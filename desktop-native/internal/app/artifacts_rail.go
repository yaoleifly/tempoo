package app

// The floating icon rail beside the closed dock and, unpinned, the edge
// handle it folds into (ArtifactSidebar.tsx's motion.div rail and
// artifact-rail-handle).

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type (
	artRailXKey    struct{}
	artRailOpKey   struct{}
	artRailBlurKey struct{}
	artHandleKey   struct{}
)

// framer-motion's curves for the rail's glide.
var (
	artEaseQuartOut = ui.CubicBezier(0.22, 1, 0.36, 1)
	artEaseExpoOut  = ui.CubicBezier(0.16, 1, 0.3, 1)
	artEaseIn       = ui.CubicBezier(0.4, 0, 1, 1)
)

// artPanelW is the legacy artifact panel's rendered width (0 while it is
// closed); the rail sits just left of it.
func (a *App) artPanelW() float32 { return a.apPanelW() }

// artRail builds the rail and the handle. It replaces the old static
// toolRail.
func (a *App) artRail(c *ui.Context, p *theme.Palette) {
	s := a.artS()
	if !s.hd && a.tbStripOn() || s.hd && s.stripAt.Equal(c.Now()) {
		return // a conversation's title strip, or a herdr chat's header, holds the tools (tb_strip.go)
	}
	artBadgeSeen(s)
	now := c.Now()
	winW, _ := c.Size()
	panelW := a.artPanelW()
	collapsed := !a.sidebarShown
	blocked := float32(artCollapsedReserve)
	if !collapsed {
		blocked = a.artSidebarOccupied()
	}
	squished := panelW > 0 && winW-panelW-12-40 < blocked
	if !s.railPeekOff.IsZero() {
		if now.Before(s.railPeekOff) {
			c.After(s.railPeekOff.Sub(now))
		} else {
			s.railPeek, s.railPeekOff = false, time.Time{}
		}
	}
	dockOpen := s.open
	folded := !s.railPinned && !s.railPeek
	hidden := dockOpen || squished || folded

	// Unmount 340ms after hiding; remounting replays the entrance from the
	// hidden pose (initial="hidden").
	if hidden {
		if !s.railWasHidden {
			s.railHiddenAt = now
		}
		if s.railMounted && now.Sub(s.railHiddenAt) >= artRailUnmountDelay {
			s.railMounted = false
		} else if s.railMounted {
			c.After(artRailUnmountDelay - now.Sub(s.railHiddenAt))
		}
	} else if !s.railMounted {
		s.railMounted = true
		s.railInit = true
	}
	s.railWasHidden = hidden

	if !s.railPinned && !dockOpen && !squished {
		a.artRailHandle(c, p, s, panelW, folded)
	}
	if !s.railMounted {
		return
	}
	rail := ui.Column(c.Key("art-rail"))
	if s.railInit {
		s.railInit = false
		rail.Jump(artRailXKey{}, 88)
		rail.Jump(artRailOpKey{}, 0)
		rail.Jump(artRailBlurKey{}, 5)
	}
	var x, op, blur float32
	switch {
	case hidden:
		x = rail.AnimateWith(artRailXKey{}, 88, 300*time.Millisecond, artEaseIn)
		op = rail.AnimateWith(artRailOpKey{}, 0, 220*time.Millisecond, artEaseIn)
		blur = rail.AnimateWith(artRailBlurKey{}, 5, 220*time.Millisecond, artEaseIn)
	case s.railPinned:
		x = rail.AnimateWith(artRailXKey{}, 0, 780*time.Millisecond, artEaseQuartOut)
		op = rail.AnimateWith(artRailOpKey{}, 1, 360*time.Millisecond, artEaseExpoOut)
		blur = rail.AnimateWith(artRailBlurKey{}, 0, 520*time.Millisecond, artEaseExpoOut)
	default:
		x = rail.AnimateWith(artRailXKey{}, 0, 300*time.Millisecond, artEaseQuartOut)
		op = rail.AnimateWith(artRailOpKey{}, 1, 160*time.Millisecond, artEaseExpoOut)
		blur = rail.AnimateWith(artRailBlurKey{}, 0, 220*time.Millisecond, artEaseExpoOut)
	}
	// transitionEnd: visibility hidden.
	if hidden && rail.Settled(artRailOpKey{}) {
		rail.Invisible()
	}
	if hidden {
		rail.IgnoreInput(true)
	}
	rail.Absolute().Right(panelW+12).Top(45.5).AlignItems(ui.Center).
		Padding(4.875, 3.25).Gap(1.625).
		Background(p.Background.Alpha(0.95)).Border(1, p.Border).Radius(radiusXl) // a hairline, no shadow
	if x != 0 {
		rail.Translate(x, 0)
	}
	if op < 1 {
		rail.Opacity(op)
	}
	if blur > 0.01 {
		rail.Blur(blur)
	}
	z6rArtRail(rail) // z6: retro rail (z6r_chrome.go)
	if !s.railPinned && !hidden {
		a.artPeekHover(c, s, rail.Hovered(), "rail")
	} else if s.railHover["rail"] {
		s.railHover["rail"] = false
	}
	rail.Children(func() {
		for _, t := range s.tabs() {
			a.artRailButton(c, p, s, t)
		}
		ui.Box(c).Size(13, 1).Margin(1.625, 0).Background(p.Border.Alpha(0.7))
		fg := p.MutedForeground
		icon, label := artIPin, i18n.T("artifactsUi.railPin", "Pin the panel bar")
		if s.railPinned {
			fg = p.MutedForeground.Alpha(0.6)
			icon, label = artIPinOff, i18n.T("artifactsUi.railUnpin", "Auto-hide the panel bar")
		}
		if a.artRailIcon(c.Key("art-rail-pin"), p, icon, 11.375, fg, label, nil).Clicked() {
			s.railPinned = !s.railPinned
			artPrefSet("alma:artifact-rail-pinned", s.railPinned)
			if !s.railPinned {
				// The pointer is on the rail as it unpins: it stays peeked
				// until the pointer leaves.
				s.railPeek = true
			}
		}
	})
}

// artPeekHover is peekRail / unpeekRail driven by hover edges of the rail
// and the handle.
func (a *App) artPeekHover(c *ui.Context, s *artState, hovered bool, who string) {
	was := s.railHover[who]
	if hovered == was {
		return
	}
	if s.railHover == nil {
		s.railHover = map[string]bool{}
	}
	s.railHover[who] = hovered
	if hovered {
		s.railPeek, s.railPeekOff = true, time.Time{}
		return
	}
	s.railPeekOff = c.Now().Add(artRailPeekLinger)
	c.After(artRailPeekLinger)
}

// artRailButton is one tab's rail button, with its badge.
func (a *App) artRailButton(c *ui.Context, p *theme.Palette, s *artState, t artTab) {
	a.artRailButtonIn(c, p, s, t, false)
}

// artRailButtonIn is artRailButton on the rail, or in the title strip
// (strip: tbToolW buttons, the tip below).
func (a *App) artRailButtonIn(c *ui.Context, p *theme.Palette, s *artState, t artTab, strip bool) ui.Element {
	n := artTabCount(s, t.id)
	label := t.title()
	if n > 0 {
		label += " (" + itoa(n) + ")"
	}
	size := float32(13)
	if strip {
		size = tbToolIcon
	}
	b := a.artRailIconKeys(c.Key("art-rail-"+t.id), p, t.icon, size, p.MutedForeground, label, a.kbTipKeys(artTabBinding[t.id]), strip, func() {
		running := t.id == artTabPreview && !(s.hd && s.threadID != s.lastCurrent) && s.preview != nil && s.preview.Status == "running"
		if running {
			ui.Box(c).Absolute().Top(3.25).Right(3.25).Size(6.5, 6.5).Radius(3.25).
				Background(ui.RGB(0x10, 0xb9, 0x81)).Shadow(0, 0, 6, 0, ui.RGBA(123, 167, 145, 0.6))
		}
		// A dot, not the count: a "99+" pill covered the 23px icon, and
		// stayed on for good (Discord: sukkk). It shows what changed since
		// the tab was last looked at; the count is in the tooltip.
		if !running && artBadgeFresh(s, t.id, n) {
			bg := p.Primary
			if t.id == artTabDiff {
				bg = p.MutedForeground.Alpha(0.8)
			}
			ui.Box(c).Absolute().Top(2.5).Right(2.5).Size(6.5, 6.5).Radius(3.25).Background(bg).PassThrough()
		}
	})
	if b.Clicked() {
		if t.id == artTabSideChat {
			s.keepTab = true
		}
		if _, plug := plpTabPanel(t.id); plug {
			a.plpKeepTab(s)
		}
		a.artSetTab(t.id)
		a.artUnfoldOnFiles(s, t.id)
		a.artSetOpen(true)
	}
	a.plpTabMenu(b, t.id)
	return b
}

// artRailIcon is the rail's p-1.5 rounded-md button: transition-all
// duration-200, hover text-foreground bg-muted/70, active:scale-95.
func (a *App) artRailIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, size float32, fg ui.Color, label string, extra func()) ui.Element {
	return a.artRailIconIn(c, p, icon, size, fg, label, false, extra)
}

// artRailIconIn is artRailIcon, or (strip) the title strip's tbToolW
// button with its tip below.
func (a *App) artRailIconIn(c *ui.Context, p *theme.Palette, icon *ui.SVG, size float32, fg ui.Color, label string, strip bool, extra func()) ui.Element {
	return a.artRailIconKeys(c, p, icon, size, fg, label, "", strip, extra)
}

// artRailIconKeys is artRailIconIn with keys, the shortcut its tip names.
func (a *App) artRailIconKeys(c *ui.Context, p *theme.Palette, icon *ui.SVG, size float32, fg ui.Color, label, keys string, strip bool, extra func()) ui.Element {
	w := size + 9.75
	if strip {
		w = tbToolW
	}
	b := ui.ButtonBase(c).Size(w, w).Radius(radiusMd).Label(label).Description(label).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	if strip {
		tbTip(c.Key("tip"), p, b, label, keys)
	} else {
		artTip(c.Key("tip"), p, b, label, keys)
	}
	d := 200 * time.Millisecond
	if b.Hovered() {
		fg = p.Foreground
		b.Background(p.Muted.Alpha(0.7))
	}
	b.Transition(colorFade(d))
	fg = fadeColor(b, fgKey{}, fg, d)
	sc := float32(1)
	if b.Pressed() {
		sc = 0.95
	}
	if sc = fadeValue(b, scaleKey{}, sc, d); sc != 1 {
		b.TransformOrigin(0.5, 0.5).Scale(sc, sc)
	}
	return b.Children(func() {
		ui.Icon(c, icon).Size(size, size).TextColor(fg)
		if extra != nil {
			extra()
		}
	})
}

// artRailHandle is the unpinned rail's edge handle: h-12 w-3 at top-14,
// a 3px sliver showing while the rail is folded.
func (a *App) artRailHandle(c *ui.Context, p *theme.Palette, s *artState, panelW float32, folded bool) {
	h := ui.Row(c.Key("art-rail-handle")).Absolute().Right(panelW).Top(45.5).Size(9.75, 39).
		AlignItems(ui.Center).Justify(ui.End).Cursor(ui.CursorPointer).
		Label(i18n.T("artifactsUi.railShow", "Show the panel bar"))
	a.artPeekHover(c, s, h.Hovered(), "handle")
	if h.Clicked() {
		s.railPeek, s.railPeekOff = true, time.Time{}
	}
	h.Children(func() {
		bar := ui.Box(c.Key("art-rail-sliver")).Size(3, 22.75).Radius(11.375, 0, 0, 11.375).Background(p.MutedForeground.Alpha(0.35))
		o := float32(0)
		if folded {
			o = 1
		}
		if o = bar.AnimateWith(artHandleKey{}, o, 200*time.Millisecond, twDefault); o < 1 {
			bar.Opacity(o)
		}
	})
}

// artTipShown keeps when each rail tip (by its anchor's label) last
// showed: one that did not show in the frame before enters anew.
var artTipShown = map[string]time.Time{}

type artTipKey struct{}

// artTip is the rail's Radix tooltip (side="left"): bg-popover with a
// border, px-3 py-1.5 text-xs, rounded-md shadow-md, 6.2 DIPs off the
// button, fading and zooming in from 95% over 150ms, sliding in from the
// right by 2 units. The tip is built in an overlay after the view, so
// its entrance is told by time rather than by a flag set this frame.
func artTip(c *ui.Context, p *theme.Palette, anchor ui.Element, label, keys string) {
	mrTipBase(c, anchor, "art:"+label, 1, 0.5, slide, 0, func(tip ui.Element) { // mr_tips.go: enter and exit
		tipShadow(tip.AttachTo(anchor, ui.AnchorLeft, ui.AnchorRight).MarginEnd(6.2).
			Padding(4.875, 9.75).Radius(6.125).Background(p.Popover).Border(1, p.Border), p)
		tip.Children(func() { tipText(c, p, label, keys) }) // ux20_keylabel.go
	})
}

// artTabBinding is the shortcut that opens each tab, for its tips.
var artTabBinding = map[string]string{
	artTabTerminal: "toggleTerminal",
	artTabDiff:     "toggleDiff",
	artTabPreview:  "togglePreview",
	artTabFiles:    "filePicker",
	artTabSideChat: "sideChat",
}

// artBadgeSeen marks the open tab's count as seen.
func artBadgeSeen(s *artState) {
	if !s.open || s.tab == "" {
		return
	}
	if s.badgeSeen == nil {
		s.badgeSeen = map[string]int{}
	}
	s.badgeSeen[s.tab] = artTabCount(s, s.tab)
}

// artBadgeFresh: tab id's count n is one not yet seen in the dock.
func artBadgeFresh(s *artState, id string, n int) bool {
	return n > 0 && n != s.badgeSeen[id]
}
