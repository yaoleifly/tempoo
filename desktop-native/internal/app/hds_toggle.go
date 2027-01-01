package app

// SidebarSideToggle: which sidebar the card shows, Alma's threads or the
// agents in herdr. The side follows the route (/agents… is herdr).

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const hdsThumbDur = 280 * time.Millisecond

var hdsThumbEase = ui.CubicBezier(.32, .72, 0, 1)

type (
	hdsSegScaleKey struct{}
	hdsSegIconKey  struct{}
	hdsBadgeKey    struct{}
)

// Sides of the toggle: Alma's chats, Herdr's agents, and Remote Desktop,
// a side of its own rather than a page inside Herdr's (Discord: Alex).
const (
	hdsSideAlma = iota
	hdsSideHerdr
	hdsSideScreen
	hdsSides
)

// hdsSideOf is the side a route shows.
func hdsSideOf(route string) int {
	if !herdr.IsAgentsPath(route) {
		return hdsSideAlma
	}
	if _, _, screen := hdsRouteOf(route); screen {
		return hdsSideScreen
	}
	return hdsSideHerdr
}

// hdsHasOtherComputer says whether a computer other than this one is
// remembered, whose screen the Remote Desktop side could show: not a
// server, which has none (hds_nodisplay.go).
func (a *App) hdsHasOtherComputer() bool {
	if a.hds.reg == nil {
		return false
	}
	for _, h := range a.hds.reg.State().Hosts {
		if h.Remote && !a.hdsNoDisplay(h.ID) {
			return true
		}
	}
	return false
}

// hdsThumbAt is where the thumb is now, 0 on the first tab (Alma) to the
// last (Remote Desktop); side is the tab's place.
// Kept on the app, not the element: each sidebar builds its own toggle,
// and the one a switch mounts slides on from where the last one was.
func (a *App) hdsThumbAt(c *ui.Context, side int) float32 {
	s := &a.hds
	target := float32(side)
	now := c.Now()
	if !s.thumbInit {
		s.thumbInit, s.thumbSide, s.thumbFrom = true, side, target
		return target
	}
	cur := func() float32 {
		end := float32(s.thumbSide)
		t := float32(now.Sub(s.thumbStart)) / float32(hdsThumbDur)
		if t >= 1 {
			return end
		}
		return s.thumbFrom + (end-s.thumbFrom)*hdsThumbEase(max(t, 0))
	}
	if side != s.thumbSide {
		s.thumbFrom = cur()
		s.thumbSide = side
		s.thumbStart = now
	}
	v := cur()
	if v != target {
		c.Invalidate()
	}
	return v
}

// hdsTrackDefault: no capsule track by default, on any system: two quiet
// tabs, the one shown on a soft fill, as Amp's sidebar tabs (the user,
// after Amp: the track and its raised thumb were one box too many).
// Settings > User Interface > Advanced brings the capsule back.
var hdsTrackDefault = false

// hdsTrackOn is ui.sidebarSwitcherTrack (Settings > User Interface >
// Advanced), whether the toggle draws its capsule background.
func (a *App) hdsTrackOn() bool {
	if v := a.settingAt("ui.sidebarSwitcherTrack"); v != nil {
		return truthy(v)
	}
	return hdsTrackDefault
}

// hdsToggle is the toggle under the drag strip; top is the extra top
// padding (the project sidebar's shorter strip).
func (a *App) hdsToggle(c *ui.Context, p *theme.Palette, top float32) {
	r := a.rcRoot() // a remote chat's toggle is this computer's (rc_host.go)
	if r.hds.reg == nil {
		return
	}
	hdsBitmaps()
	side := r.hdsShownSide() // an agent opened from Alma's sidebar keeps it (hds_merge.go)
	waiting := 0
	if side != hdsSideHerdr {
		if sel := r.hdsSelected(); sel.Store != nil {
			act := sel.Activity.State()
			waiting = herdr.AttentionCount(sel.State.Snapshot, &act)
		}
	}
	almaUnread := 0
	if side != hdsSideAlma {
		almaUnread = r.rcUnread(r.rc.sel)
	}
	// One side alone has nothing to switch to, and no capsule either: drawn
	// around no tabs, it was a bare line under the drag strip (Discord:
	// Wakkana). Herdr's row still holds its filter icon then.
	tabs := r.hdsTabsOn()
	if !tabs && side != hdsSideHerdr {
		ui.Box(c.Key("hds-toggle")).Shrink(0).Height(top + 4.875)
		return
	}
	// 8 + the group's 2 + a tab's 6 puts the first picture on the 16pt
	// line the rows' marks and the group labels start on.
	ui.Column(c.Key("hds-toggle")).Shrink(0).Padding(top, 8, 4.875, 8).Children(func() {
		ui.Row(c.Key("hds-tabs")).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
			var sel hdsSel
			if side == hdsSideHerdr {
				sel = r.hdsSelected()
			}
			switch ws := r.hdsOneSpace(sel); {
			case tabs:
				a.hdsTabs(c, p, r, side, waiting, almaUnread)
			case ws != nil:
				r.hdsHeaderName(c, p, sel, ws)
			default:
				ui.Box(c).Grow(1)
			}
			if side == hdsSideHerdr && sel.Reg != nil {
				r.hdsFilterButton(c, p, sel) // hds_filter.go
			} else if _, herdrOn := a.hdsShownUse(); herdrOn {
				// Its room is kept on the other sides: the tabs must not
				// move on a switch (Discord: sukkk).
				ui.Box(c.Key("filter-room")).Size(mgIconBtn, mgIconBtn).Shrink(0)
			}
		})
	})
}

// hdsTabsOn is whether there is more than one side to switch between.
func (a *App) hdsTabsOn() bool {
	r := a.rcRoot()
	if r.hds.reg == nil {
		return false
	}
	almaOn, herdrOn := a.hdsShownUse()
	n := 0
	for _, on := range []bool{almaOn, herdrOn, r.hdsShownSide() == hdsSideScreen || r.hdsHasOtherComputer()} {
		if on {
			n++
		}
	}
	return n > 1
}

// hdsTabs are the sides' tabs, with as much of the row as they are given.
func (a *App) hdsTabs(c *ui.Context, p *theme.Palette, r *App, side, waiting, almaUnread int) {
	group := ui.Row(c.Key("group")).Grow(1).Shrink(1).MinWidth(0).Padding(2).Radius(10).Label(i18n.T("herdr.toggle.label", "Sidebar"))
	track := a.hdsTrackOn()
	gw := group.LayoutBounds().W
	if gw > 0 {
		a.hds.togW = gw
	} else if a.hds.togW > 0 { // mounted this frame: as the last toggle was
		gw = a.hds.togW
	}
	segs := []hdsSegDef{ // hdsTabsOn counts them too
		{hdsSideAlma, "Tempoo", "Tempoo", hdsAlmaIcon(), nil, almaUnread},
		{hdsSideHerdr, "Herdr", "Herdr", hdsBitmapSource(hdsHerdrBM), nil, waiting},
		{hdsSideScreen, "Desktop", i18n.T("herdr.toggle.desktop", "Desktop"), nil, hdsIMonitor, 0},
	}
	if side != hdsSideScreen && !r.hdsHasOtherComputer() {
		// Only this computer: Remote Desktop would show the screen in
		// front of you, so its tab waits for a second computer
		// (Discord: Kayphoon). Kept while it is the side shown.
		segs = segs[:2]
	}
	// hds_off.go: Use Alma only drops Herdr's tab, Herdr only Alma's.
	almaOn, herdrOn := a.hdsShownUse()
	kept := segs[:0]
	for _, d := range segs {
		if (d.side == hdsSideAlma && !almaOn) || (d.side == hdsSideHerdr && !herdrOn) {
			continue
		}
		kept = append(kept, d)
	}
	segs = kept
	if track {
		group.Background(p.Foreground.Alpha(0.045)).InsetShadow(0, 0, 0, 1, p.Foreground.Alpha(0.04))
	}
	szTitleTip(c, p, group, a.hdsToggleTip()) // z6: title=, the system tooltip
	n := len(segs)
	pos := 0 // the shown side's place among the tabs
	for i, d := range segs {
		if d.side == side {
			pos = i
		}
	}
	thumbAt := r.hdsThumbAt(c, pos)
	// Without the capsule, the tabs hug their words from the left
	// edge, as the rows under them; the capsule (or a sidebar too
	// narrow for every word) shares the width out in thirds.
	hug := !track && gw > 0
	if hug {
		need := float32(hdsSegGap * (n - 1))
		for _, d := range segs {
			need += hdsSegNeed(d.label, d.iconW(), d.badge) + 4 // 6 a side, not hdsSegRoom's 8 in all
		}
		hug = need <= gw-4
	}
	// Shared out, the tabs are even thirds while every label fits its
	// third. When one does not, each tab takes the room its picture, label
	// and count need and the rest goes evenly (hdsSegFit).
	var bases [hdsSides]float32
	fit, tight := false, false
	if !hug && gw > 0 {
		bases, tight, fit = hdsSegFit(segs, gw-4)
	}
	rects := &a.hds.togRects
	group.Children(func() {
		// The segments sit over the thumb: absolute children paint
		// above the ones in flow, so they are a layer of their own
		// over a spacer that gives the group its height.
		ui.Box(c.Key("room")).FillWidth().Height(22.75)
		tw := max((gw-4)/float32(n), 0)
		tx, tW := thumbAt*tw, tw
		if hug || fit {
			tx, tW = hdsThumbSpan(rects, n, thumbAt)
		}
		thumb := ui.Box(c.Key("thumb")).Absolute().Left(2).Top(2).Bottom(2).Width(tW).Radius(8)
		switch {
		case !track: // a soft fill, flat
			if p.Dark {
				thumb.Background(ui.RGBA(255, 255, 255, 0.075))
			} else {
				thumb.Background(ui.RGBA(0, 0, 0, 0.055))
			}
		case p.Dark:
			thumb.Background(ui.RGBA(255, 255, 255, 0.09)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.3)).
				InsetShadow(0, 0.5, 0, 0, ui.RGBA(255, 255, 255, 0.06))
		default:
			thumb.Background(p.Background).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08)).
				Shadow(0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.06))
		}
		if (hug || fit) && tW <= 0 { // the first frame, before the tabs are measured
			thumb.Opacity(0)
		}
		thumb.Translate(tx, 0)
		row := ui.Row(c.Key("segs")).Absolute().Left(2).Top(2).Right(2).Bottom(2)
		if hug {
			row.Gap(hdsSegGap)
		}
		ox := row.LayoutBounds().X
		row.Children(func() {
			for i, d := range segs {
				w := tw
				if hug {
					w = 0
				} else if fit {
					w = bases[i]
				}
				b := a.hdsSegment(c, p, side, d.side, d.key, d.label, d.icon, d.glyph, d.badge, w, hug, tight)
				if fit {
					b.Grow(0).Shrink(0).Basis(w)
				}
				if hug && n == 2 {
					// Two tabs (no Desktop tab yet, or Herdr off) share the
					// row in halves, each from its left edge: hugging, they
					// left the room Desktop's tab had standing empty
					// (Discord: Alex).
					b.Grow(1).Basis(0).Justify(ui.Start)
				}
				lb := b.LayoutBounds()
				lb.X -= ox
				if lb.W > 0 && (rects[i].X != lb.X || rects[i].W != lb.W) { // not laid out yet: keep the last toggle's
					rects[i] = ui.Rect{X: lb.X, W: lb.W}
					c.Invalidate()
				}
			}
		})
	})
}

// hdsSegGap is the room between hugging tabs.
const hdsSegGap = 2

// hdsSegDef is one tab of the toggle.
type hdsSegDef struct {
	side       int
	key, label string
	icon       ui.ImageSource
	glyph      *ui.SVG
	badge      int
}

func (d hdsSegDef) iconW() float32 {
	if d.glyph != nil {
		return 14
	}
	return 18
}

// hdsSegFit shares avail out among the tabs by what each needs, when even
// parts would cost one its words: in thirds, a counted Alma and 远程桌面
// lost theirs in a sidebar with room for all three (Discord: Alex). Short
// of room beside the filter icon the tabs first sit closer (tight), then
// Desktop alone keeps just its monitor. Not ok: even parts, each tab with
// its words if they fit.
func hdsSegFit(segs []hdsSegDef, avail float32) (bases [hdsSides]float32, tight, ok bool) {
	part, short := avail/float32(len(segs)), false
	for _, d := range segs {
		short = short || hdsSegNeed(d.label, d.iconW(), d.badge) > part
	}
	if !short {
		return bases, false, false
	}
	for _, wordless := range []bool{false, true} {
		for _, tight := range []bool{false, true} {
			sum := float32(0)
			for i, d := range segs {
				bases[i] = hdsSegNeed(d.label, d.iconW(), d.badge)
				if tight {
					bases[i] -= hdsSegTight
				}
				if wordless && d.glyph != nil {
					bases[i] = d.iconW() + 12
				}
				sum += bases[i]
			}
			if sum > avail {
				continue
			}
			for i := range segs {
				bases[i] += (avail - sum) / float32(len(segs))
			}
			return bases, tight, true
		}
	}
	return bases, false, false
}

// hdsSegTight is what a tab gives up when they sit closer: 2 between its
// picture and its word, 1 either side.
const hdsSegTight = 4

// hdsThumbSpan is the thumb's x and width at at (0 on the first of the n
// tabs to n-1 on the last), between the measured tabs on either side.
func hdsThumbSpan(rects *[hdsSides]ui.Rect, n int, at float32) (x, w float32) {
	if n < 2 {
		return rects[0].X, rects[0].W
	}
	at = min(max(at, 0), float32(n-1))
	i := int(at)
	if i >= n-1 {
		i = n - 2
	}
	t := at - float32(i)
	a, b := rects[i], rects[i+1]
	if a.W <= 0 || b.W <= 0 {
		return 0, 0
	}
	return a.X + (b.X-a.X)*t, a.W + (b.W-a.W)*t
}

// hdsSegment is one side's tab; glyph is an icon drawn in the text color
// (Remote Desktop's monitor) where a side has no picture of its own. A
// segment too narrow for its label keeps the picture and any count, the
// label as its tooltip.
func (a *App) hdsSegment(c *ui.Context, p *theme.Palette, cur, side int, key, label string, icon ui.ImageSource, glyph *ui.SVG, badge int, w float32, hug, tight bool) ui.Element {
	on := cur == side
	gap := float32(6)
	if tight {
		gap = 4
	}
	b := ui.ButtonBase(c.Key(key)).Height(22.75).MinWidth(0).Justify(ui.Center).AlignItems(ui.Center).Gap(gap).
		Radius(8).Label(label)
	if hug {
		b.Shrink(0).Padding(0, 6)
	} else {
		b.Grow(1).Basis(0)
	}
	iw := float32(18)
	if glyph != nil {
		iw = 14
	}
	room := hdsSegNeed(label, iw, badge)
	if tight {
		room -= hdsSegTight
	}
	// Too narrow, the label goes (a count stays beside the picture).
	bare := w > 0 && w < room-0.01
	if bare {
		szTitleTip(c, p, b, label) // z6: title=, the system tooltip
	}
	hovered := b.Hovered()
	if b.Clicked() && !on {
		r := a.rcRoot()
		hold := r.hdsSideHold()
		switch {
		case side == hdsSideHerdr && (r.hdsMergeHeld() || hold == hdsHoldAlma):
			r.hds.mergeStay = false // its chat is shown: the sidebar turns to Herdr's (hds_merge.go)
			r.hds.sideHold = hdsHoldNone
		case side == hdsSideAlma && hold == hdsHoldHerdr:
			r.hds.sideHold = hdsHoldNone // its chat is shown: the sidebar turns to Alma's
		case side == hdsSideScreen:
			r.hds.sideHold = hdsHoldNone
			r.navigate(r.hdsScreenPath())
		default:
			r.hds.sideHold = hdsHoldNone
			r.navigate(r.hdsSidePath(side == hdsSideHerdr))
		}
	}
	sc := float32(1)
	if b.Pressed() {
		sc = .97
	}
	if sc = b.AnimateWith(hdsSegScaleKey{}, sc, 200*time.Millisecond, twDefault); sc != 1 {
		b.TransformOrigin(.5, .5).Scale(sc, sc)
	}
	fg := p.MutedForeground
	if on || hovered {
		fg = p.Foreground
	}
	fg = b.AnimateColor(fgKey{}, fg, ui.Animation{Duration: 200 * time.Millisecond, Ease: twDefault})
	io := float32(1)
	if !on {
		io = .6
		if hovered {
			io = .9
		}
	}
	io = b.AnimateWith(hdsSegIconKey{}, io, 200*time.Millisecond, twDefault)
	b.Children(func() {
		if icon != nil {
			// An app icon's art stops ~1.75pt inside its box: hugging, the
			// box steps back by that much so the art is on the 16pt line
			// and the pill's room either side looks even.
			ml := float32(0)
			if hug {
				ml = -1.5
			}
			img := ui.Image(c, icon).Size(18, 18).Fit(ui.Contain).Shrink(0).Margin(-3.25, 0, -3.25, ml)
			if io < 1 {
				img.Opacity(io)
			}
			if !on {
				img.Grayscale()
			}
		}
		if glyph != nil {
			ic := ui.Icon(c, glyph).Size(14, 14).Shrink(0).TextColor(fg)
			if io < 1 {
				ic.Opacity(io)
			}
		}
		if !bare {
			ui.Text(c, label).FontSize(12.5).FontWeight(500).LetterSpacing(-0.0625).LineHeight(1.4).TextColor(fg).NoWrap().
				MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1)
		}
		// The count follows the label in the row, so the tab centres (or
		// hugs) the two together and the count stays inside its own tab,
		// not on the next one's picture.
		bd := ui.Row(c.Key("badge"))
		shown := ui.Local(bd, hdsBadgeKey{}, func() int { return 0 })
		if badge > 0 {
			*shown = badge
		}
		v := float32(0)
		if badge > 0 {
			v = 1
		}
		v = bd.AnimateWith(hdsBadgeKey{}, v, 200*time.Millisecond, twDefault)
		if v <= 0 || *shown == 0 {
			// No count takes no gap either: the picture and the word stood
			// off the tab's middle by half of one, and Desktop's monitor
			// touched the tab beside it.
			bd.Margin(0, 0, 0, -gap)
			return
		}
		bd.Shrink(0).Height(13).Justify(ui.Center).AlignItems(ui.Center).
			TransformOrigin(.5, .5).Scale(.75+.25*v, .75+.25*v).Opacity(v)
		nc := p.MutedForeground // a count is bare --muted figures (Magpie has no count chips)
		if w3On() {
			bd.Margin(0, 0, 0, -1.125).MinWidth(13).Padding(0, 3.25).Radius(6.5).Background(p.Foreground.Alpha(0.08))
			nc = p.Foreground.Alpha(0.8)
		}
		bd.Children(func() {
			ui.Text(c, strconv.Itoa(*shown)).FontSize(10).FontWeight(600).LineHeight(1.3).
				TextColor(nc).FontFeatures("tnum").NoWrap()
		})
	})
	return b
}

// hdsSegNeed is hdsSegRoom with a count's room: a gap and its figures, on
// a chip in the retro themes.
func hdsSegNeed(label string, iconW float32, badge int) float32 {
	room := hdsSegRoom(label, iconW)
	if badge > 0 {
		room += 6 + 6.5*float32(len(strconv.Itoa(badge)))
		if w3On() {
			room += 5.375
		}
	}
	return room
}

// hdsSegRoom is about the width a segment needs for its picture and label:
// wide characters (CJK) count double.
func hdsSegRoom(label string, iconW float32) float32 {
	n := float32(0)
	for _, r := range label {
		if r > 0x2e80 {
			n += 12.5
		} else {
			n += 7
		}
	}
	return iconW + 6 + n + 8
}

// hdsToggleTip is the toggle's tooltip, with the keys Switch Sidebar is
// bound to in Settings → Keybindings, none when it is cleared.
func (a *App) hdsToggleTip() string {
	tip := i18n.T("herdr.toggle.shortcut", "Switch sidebar (⌘⇧A)")
	v, ok := a.palBinding("switchSidebar")
	if !ok {
		for _, keys := range []string{" (⌘⇧A)", "（⌘⇧A）", "(⌘⇧A)"} {
			tip = strings.Replace(tip, keys, "", 1)
		}
		return tip
	}
	return strings.Replace(tip, "⌘⇧A", kbLabel(v), 1)
}
