package app

// z6r: the retro themes' remaining chrome (win98.css, winxp.css,
// longhorn.css, longhorn-dark.css), beside w3_retro.go.

import (
	"image"
	"image/color"
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// z6rCrumbFg is the breadcrumb's faded text: under the retro themes the
// crumb and everything in it is #fff (win98.css "[data-thread-breadcrumb]
// .mx-auto *"), unfaded.
func z6rCrumbFg(fg ui.Color, alpha float32) ui.Color {
	if qq2006On() {
		return w3Re(qqC.text) // dark navy on the light metallic QQ tab strip
	}
	if w3On() {
		return w3Cur.sk.fg // #fff, or a worn chrome's band text
	}
	return fg.Alpha(alpha)
}

// z6rRounded is whether the theme rounds the window's top corners 8 and
// its sanctioned controls 3 (winxp.css, longhorn.css: everything else is
// squared by win98.css's family-wide radius kill).
func z6rRounded() bool { return w3On() && w3Cur.name != "win98" }

// z6rLonghorn is whether a Longhorn theme draws the window.
func z6rLonghorn() bool {
	return w3On() && (w3Cur.name == "longhorn" || w3Cur.name == "longhorn-dark")
}

// z6rControl rounds a sanctioned control (buttons, window controls, the
// submit and scroll-to-bottom buttons) 3 under XP and Longhorn.
func z6rControl(e ui.Element) {
	if z6rRounded() {
		e.ForceRadius(3)
	}
}

// z6rField rounds an input, textarea or select trigger 3 under Longhorn
// only (longhorn.css's [data-slot='input'|'textarea'|'select-trigger']).
func z6rField(e ui.Element) {
	if z6rLonghorn() {
		e.ForceRadius(3)
	}
}

// z6rCorners paints what shows outside the window's 8px top round: the
// html ground (white, #121212 under longhorn-dark) the body's
// clip-path: inset(0 round 8px 8px 0 0) uncovers. Each corner is the
// inside of a ring whose inner edge is the 8px arc, clipped to 8×8.
func z6rCorners(c *ui.Context) {
	if !z6rRounded() {
		return
	}
	ground := colorWhite
	if w3Cur.name == "longhorn-dark" {
		ground = ui.Hex("#121212")
	}
	for _, right := range [2]bool{false, true} {
		key, side := "z6r-corner-l", func(e ui.Element, v float32) { e.Left(v) }
		if right {
			key, side = "z6r-corner-r", func(e ui.Element, v float32) { e.Right(v) }
		}
		box := ui.Box(c.Key(key)).Absolute().Top(0).Size(8, 8).Clip().IgnoreInput(true)
		side(box, 0)
		box.Children(func() {
			side(ui.Box(c).Absolute().Top(-8).Size(32, 32).ForceRadius(16).Border(8, w3Re(ground)).PassThrough(), -8)
		})
	}
}

// z6rArtRail is the floating artifact rail under the retro themes: win98's
// raised silver toolbar with the hard offset shadow, XP's Luna toolbar
// card, Longhorn's frosted (graphite) card; no glass behind any of them.
func z6rArtRail(rail ui.Element) {
	if !w3On() {
		return
	}
	rail.NoShadow().BackdropBlur(0)
	switch w3Cur.name {
	case "win98":
		t := w3Cur.t
		rail.Background(t.surface).Border(0, ui.Transparent)
		gwmRaised(rail, t, false).Shadow(4, 4, 0, 0, ui.RGBA(0, 0, 0, 0.25))
	case "winxp":
		rail.Background(w3Re(ui.Hex("#f7f6ef"))).Border(1, w3Re(ui.Hex("#aca899"))).Shadow(2, 2, 3, 0, ui.RGBA(0, 24, 84, 0.18))
	case "longhorn":
		rail.Background(w3Re(colorWhite)).Border(1, w3Re(ui.Hex("#c9d4ea"))).Shadow(2, 3, 6, 0, ui.RGBA(60, 80, 120, 0.2))
	case "longhorn-dark":
		rail.Background(w3Re(ui.Hex("#1d1d22"))).Border(1, w3Re(ui.Hex("#33333c"))).Shadow(2, 3, 8, 0, ui.RGBA(0, 0, 0, 0.5))
	case "qq2006":
		rail.Background(w3Re(ui.Hex("#e4f0fc"))).Border(1, w3Re(qqC.drawerBorder)).ForceRadius(2).Shadow(2, 2, 4, 0, ui.RGBA(12, 36, 74, 0.22))
	}
}

// z6rTitleBlur is the title's text-shadow blur as a sigma: Longhorn's
// "0 1px 1px" (half the CSS blur radius); XP's 1px 1px shadow is hard.
func z6rTitleBlur() float32 {
	if z6rLonghorn() {
		return 0.5
	}
	return 0
}

// z6rComposerDrag keeps the composer's drop tint under the retro themes:
// their "form { border: none !important }" drops the dashed ring but not
// the bg-primary/5 ground.
func z6rComposerDrag(form ui.Element, p *theme.Palette, dragOver bool) {
	if w3On() && dragOver {
		form.Background(p.Primary.Alpha(0.05))
	}
}

// z6rDither is 98.css's toggled-on face inside a sunken 2px bevel: the
// surface under a 2px repeating-conic-gradient checker of the button
// highlight, one DIP a cell. It paints on the row itself (Draw: after its
// background and bevel, before its children), so the row's text stays on
// top; an absolute layer would paint over the in-flow text.
func z6rDither(row ui.Element) {
	t := w3Cur.t
	// The 2px conic tile: surface top-left, highlight top-right.
	bm := z6rCheckerBitmap(t.highlight, t.surface)
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		// Chromium lays the tile from the row's origin snapped to a whole
		// CSS px; the face shows 2px in, inside the sunken bevel.
		x, y := float32(math.Round(float64(r.X)))+2, float32(math.Round(float64(r.Y)))+2
		in := ui.Rect{X: x, Y: y, W: r.X + r.W - 2 - x, H: r.Y + r.H - 2 - y}
		if in.W <= 0 || in.H <= 0 {
			return
		}
		bw, bh := bm.Size()
		src := ui.Rect{W: min(in.W, float32(bw)), H: min(in.H, float32(bh))}
		dst := ui.Rect{X: in.X, Y: in.Y, W: src.W, H: src.H}
		p.ImageRegion(bm, src, dst, ui.ImageOptions{})
	})
}

// z6rChecker caches the checker bitmap per colour pair: one pixel a cell,
// drawn pixelated at one DIP a pixel.
var z6rChecker struct {
	a, b ui.Color
	bm   *ui.Bitmap
}

func z6rCheckerBitmap(a, b ui.Color) *ui.Bitmap {
	if z6rChecker.bm != nil && z6rChecker.a == a && z6rChecker.b == b {
		return z6rChecker.bm
	}
	const w, h = 1024, 128
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	ca, cb := z6rNRGBA(a), z6rNRGBA(b)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := ca
			if (x+y)%2 == 0 {
				c = cb
			}
			img.SetNRGBA(x, y, c)
		}
	}
	z6rChecker.a, z6rChecker.b, z6rChecker.bm = a, b, ui.NewBitmap(img).Pixelated()
	return z6rChecker.bm
}

func z6rNRGBA(c ui.Color) color.NRGBA { return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A} }

// z6rTabStrip draws a settings sub-page tab list ([role=tablist],
// horizontal) under the retro themes, in place of the modern segmented
// control: a flat strip sized to its tabs, 3px in, 2px over what follows;
// each tab the 98 tab bevel (--w98-border-tab) on the surface, 3 3 0 0,
// the active one taller and pulled up-left. It reports whether it drew,
// and the id clicked.
func z6rTabStrip(c *ui.Context, ids, labels []string, cur string) (drawn bool, clicked string) {
	if !w3On() {
		return false, ""
	}
	t := w3Cur.t
	ui.Row(c.Key("z6r-tabs")).AlignSelf(ui.Start).AlignItems(ui.End).Padding(0, 0, 0, 3).Margin(0, 0, -2, 0).Children(func() {
		for i, id := range ids {
			active := id == cur
			if qq2006On() {
				top, bot, edge, fg := w3Re(qqC.drawerTop), w3Re(qqC.drawerBot), w3Re(qqC.drawerBorder), w3Re(qqC.text)
				if active {
					top, bot, edge, fg = qqC.white, w3Re(ui.Hex("#e8f3ff")), w3Re(qqC.frameOuter), w3Re(qqC.frameOuter)
				}
				b := ui.ButtonBase(c.Key("z6r-tab-"+id)).Padding(4, 12, 3, 12).ForceRadius(4, 4, 0, 0).
					LinearGradient(ui.LinearGradient{Angle: 180, From: top, To: bot}).
					BorderWidth(1, 1, 0, 1).BorderColor(edge).Margin(0, 2, 0, 0).
					Label(labels[i]).Role(ui.RoleTab)
				if active {
					b.Padding(5, 12, 5, 12)
				}
				b.Children(func() {
					ui.Text(c, labels[i]).FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
				})
				if b.Clicked() {
					clicked = id
				}
				continue
			}
			b := ui.ButtonBase(c.Key("z6r-tab-"+id)).Padding(4, 12, 3, 12).Background(t.surface).ForceRadius(3, 3, 0, 0).
				InsetShadow(-1, 0, 0, 0, t.frame).InsetShadow(1, 1, 0, 0, t.face).
				InsetShadow(-2, 0, 0, 0, t.shadow).InsetShadow(2, 2, 0, 0, t.highlight).
				Label(labels[i]).Role(ui.RoleTab)
			if active {
				b.Padding(4, 12, 5, 12).Margin(-2, 0, 0, -3)
			}
			b.Children(func() {
				ui.Text(c, labels[i]).FontSize(textSm).LineHeight(lhSm).TextColor(w3CtlInk()).NoWrap()
			})
			if b.Clicked() {
				clicked = id
			}
		}
	})
	return true, clicked
}

// z6rChTabs is Channels' tab list as the retro tab strip.
func z6rChTabs(c *ui.Context, st *chState, tabs []chTab) bool {
	ids, labels := make([]string, len(tabs)), make([]string, len(tabs))
	for i, t := range tabs {
		ids[i], labels[i] = t.id, t.label
	}
	drawn, clicked := z6rTabStrip(c, ids, labels, st.tab)
	if clicked != "" {
		st.tab = clicked
	}
	return drawn
}

// z6rRail draws a tree rail or stub (vertical: the rail) 1 on, 2 off
// under every retro theme (win98.css's repeating-linear-gradient 0 1px,
// transparent 1px 3px), where the dotted border's 1-on-1-off is too dense.
func z6rRail(e ui.Element, col ui.Color, vertical bool) {
	if !w3On() {
		return
	}
	angle := float32(0)
	if vertical {
		angle = 90
	}
	e.BorderWidth(0).Stripes(col, 1, 2, angle)
}

// z6rChip is a project-sidebar count chip's tint: plain text on the
// silver under the retro themes (win98.css "Project-sidebar count chips").
func z6rChip(bg ui.Color) ui.Color {
	if w3On() {
		return ui.Transparent
	}
	return bg
}

// z6rActiveWeight is a project row's sub-line weight: win98.css sets the
// active row font-weight 700, which the sub text inherits under retro.
func z6rActiveWeight(active bool) int {
	if active && w3On() {
		return 700
	}
	return 500
}

// z6rStripDrop moves the retro sidebar pane down so its switcher sits 3px
// under the theme's title band, as in the refs (31 under win98's and
// Longhorn's 28px band, 32 under XP's 29px one); w3Card alone left it at 30.
func z6rStripDrop() float32 {
	sk := w3Cur.sk
	if sk == nil {
		return 0
	}
	return sk.top + sk.h + 3 - 30
}
