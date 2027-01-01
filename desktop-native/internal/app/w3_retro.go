package app

// w3: the retro themes' window chrome (win98.css, winxp.css, longhorn.css,
// longhorn-dark.css): the title band, the window frame, the inactive
// window's dimmed band, and the bevelled controls those sheets restyle.
// Every hook here is a no-op under the modern themes.

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w3Skin is one retro theme's title band and frame.
type w3Skin struct {
	top, inset, h float32 // the band's top, side inset and height
	angle         float32
	stops, blur   []ui.GradientStop // focused, inactive
	fg            ui.Color          // the band's text and icons
	font          string            // the window title's family
	shadow        ui.Color          // the title's text-shadow (zero: none)
	sx, sy        float32
	// The frame below the band: inset rings outermost first, focused and
	// inactive; ring is the 1px line around the band itself.
	frame, frameBlur []ui.Color
	ring             ui.Color
	// Controls.
	fieldBorder, bubbleBg, bubbleBorder ui.Color
	sel, selBorder, selFg               ui.Color // the active sidebar row
	menuHi, menuBorder                  ui.Color
	menuShadow                          ui.Color
	msx, msy, mblur                     float32
	btnStops                            []ui.GradientStop
	btnBorder, btnFg, btnHover          ui.Color
}

func w3Stops(kv ...any) []ui.GradientStop {
	out := make([]ui.GradientStop, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, ui.GradientStop{Color: ui.Hex(kv[i].(string)), At: float32(kv[i+1].(float64))})
	}
	return out
}

func w3Hexes(s ...string) []ui.Color {
	out := make([]ui.Color, len(s))
	for i, h := range s {
		out[i] = ui.Hex(h)
	}
	return out
}

var w3Skins = map[string]*w3Skin{
	"win98": {
		top: 2, inset: 2, h: 26, angle: 90,
		stops: w3Stops("#000080", 0.0, "#1084d0", 1.0), blur: w3Stops("#808080", 0.0, "#b5b5b5", 1.0),
		fg: colorWhite, font: gwmTahoma,
		sel: ui.Hex("#dfdfdf"), selFg: ui.Hex("#0a0a0a"),
		menuHi: ui.Hex("#000080"), menuShadow: ui.RGBA(0, 0, 0, 0.25), msx: 4, msy: 4,
		bubbleBg: colorWhite,
	},
	"winxp": {
		h: 29, angle: 180,
		stops: w3Stops("#0997ff", 0.0, "#0053ee", 0.08, "#0050ee", 0.40, "#0066ff", 0.88, "#0066ff", 0.93, "#005bff", 0.95, "#003dd7", 0.96, "#003dd7", 1.0),
		blur:  w3Stops("#7697e7", 0.0, "#7e9ee3", 0.08, "#94afe8", 0.40, "#97b4e9", 0.88, "#82a5e4", 0.93, "#7087d6", 0.95, "#5872cb", 0.96, "#5872cb", 1.0),
		fg:    colorWhite, font: "Trebuchet MS", shadow: ui.Hex("#0f1089"), sx: 1, sy: 1,
		frame:       w3Hexes("#00138c", "#0831d9", "#001ea0", "#166aee", "#003bda", "#0855dd"),
		frameBlur:   w3Hexes("#4a56a5", "#6579c8", "#5464b0", "#8b9fd9", "#5e70bd", "#7387cf"),
		ring:        ui.Hex("#0831d9"),
		fieldBorder: ui.Hex("#7f9db9"), bubbleBg: colorWhite, bubbleBorder: ui.Hex("#7f9db9"),
		sel: ui.Hex("#316ac5"), selBorder: ui.Hex("#2a5bb4"), selFg: colorWhite,
		menuHi: ui.Hex("#316ac5"), menuBorder: ui.Hex("#aca899"), menuShadow: ui.RGBA(0, 24, 84, 0.25), msx: 2, msy: 2, mblur: 3,
		btnStops:  w3Stops("#ffffff", 0.0, "#ecebe5", 0.86, "#d8d0c4", 1.0),
		btnBorder: ui.Hex("#003c74"), btnFg: ui.Hex("#1a1815"), btnHover: ui.Hex("#fbc761"),
	},
	"longhorn": {
		h: 28, angle: 90,
		stops: w3Stops("#4f88d6", 0.02, "#64a1e8", 0.138, "#70b0f3", 0.27, "#70b0f3", 0.73, "#64a1e8", 0.862, "#4f88d6", 0.98),
		blur:  w3Stops("#93a9cd", 0.02, "#a7bcdd", 0.27, "#b3c7e6", 0.50, "#a7bcdd", 0.73, "#93a9cd", 0.98),
		fg:    colorWhite, font: gwmTahoma, shadow: ui.RGBA(31, 60, 110, 0.55), sy: 1,
		frame: w3Hexes("#3b6db8", "#a9c6ef"), frameBlur: w3Hexes("#3b6db8", "#a9c6ef"), ring: ui.Hex("#3b6db8"),
		fieldBorder: ui.Hex("#a5b2cf"), bubbleBg: colorWhite, bubbleBorder: ui.Hex("#a9c6ef"),
		sel: ui.Hex("#86b2e3"), selBorder: ui.Hex("#6b9cd6"), selFg: colorWhite,
		menuHi: ui.Hex("#86b2e3"), menuBorder: ui.Hex("#c9d4ea"), menuShadow: ui.RGBA(60, 80, 120, 0.25), msx: 2, msy: 3, mblur: 6,
		btnStops:  w3Stops("#f4fcfc", 0.20, "#d7e4fb", 0.35),
		btnBorder: ui.Hex("#9aa5c0"), btnFg: ui.Hex("#3a3f4a"), btnHover: ui.Hex("#d0e2ff"),
	},
	"longhorn-dark": {
		h: 28, angle: 90,
		stops: w3Stops("#0a0a0d", 0.02, "#15151b", 0.138, "#1e1e26", 0.27, "#1e1e26", 0.73, "#15151b", 0.862, "#0a0a0d", 0.98),
		blur:  w3Stops("#232329", 0.02, "#2b2b33", 0.27, "#30303a", 0.50, "#2b2b33", 0.73, "#232329", 0.98),
		fg:    ui.Hex("#e8e8ee"), font: gwmTahoma,
		frame: w3Hexes("#3c3c46", "#101014"), frameBlur: w3Hexes("#3c3c46", "#101014"), ring: ui.Hex("#3c3c46"),
		fieldBorder: ui.Hex("#3c3c46"), bubbleBg: ui.Hex("#1f1f26"), bubbleBorder: ui.Hex("#3b3b52"),
		sel: ui.Hex("#8578c7"), selBorder: ui.Hex("#6f63ad"), selFg: colorWhite,
		menuHi: ui.Hex("#8578c7"), menuBorder: ui.Hex("#33333c"), menuShadow: ui.RGBA(0, 0, 0, 0.55), msx: 2, msy: 3, mblur: 8,
		btnStops:  w3Stops("#2e2e36", 0.20, "#232329", 0.35),
		btnBorder: ui.Hex("#45454f"), btnFg: ui.Hex("#e4e4ea"), btnHover: ui.Hex("#4a4160"),
	},
	"qq2006": {
		h: 28, angle: 180,
		stops: w3Stops("#6ab5ff", 0.0, "#318be8", 0.45, "#1e6dd0", 0.55, "#0f4da3", 1.0),
		blur:  w3Stops("#9ab7d9", 0.0, "#7c9fc7", 0.5, "#6b8db8", 1.0),
		fg:    colorWhite, font: gwmTahoma, shadow: ui.Hex("#0d356b"), sx: 1, sy: 1,
		frame:       w3Hexes("#1c4a82", "#1c4a82", "#4d82be", "#4d82be", "#cde0f5", "#cde0f5"),
		frameBlur:   w3Hexes("#5c7fa6", "#5c7fa6", "#89a9cc", "#89a9cc", "#d5e4f5", "#d5e4f5"),
		ring:        ui.Hex("#1c4a82"),
		fieldBorder: ui.Hex("#3a6ca8"), bubbleBg: ui.Hex("#e8f7e4"), bubbleBorder: ui.Hex("#8ec290"),
		sel: ui.Hex("#2874d4"), selBorder: ui.Hex("#1c4a82"), selFg: colorWhite,
		menuHi: ui.Hex("#2874d4"), menuBorder: ui.Hex("#5b89bf"), menuShadow: ui.RGBA(12, 36, 74, 0.28), msx: 2, msy: 3, mblur: 5,
		btnStops:  w3Stops("#eff7ff", 0.0, "#c2dbf5", 1.0),
		btnBorder: ui.Hex("#5b89bf"), btnFg: ui.Hex("#0b2545"), btnHover: ui.Hex("#ffe49e"),
	},
}

// w3State is the frame's retro look, set by w3Begin at the top of each
// window's view (the views run one after another on the UI goroutine).
type w3State struct {
	name    string
	sk      *w3Skin
	t       gwmRetroTokens
	blurred bool
	src     *theme.Palette // the palette band was derived from
	srcName string
	re      func(ui.Color) ui.Color // tc_style.go: a worn chrome's colours
	tab     *w3TabSkin
	poi     *poiChrome    // poi_theme.go: a POI scheme's own chrome
	band    theme.Palette // p with the band's white text and hovers
	winW    float32
	isMain  bool // true during main window View (w3Root); false in Settings window
}

var w3Cur w3State

// w3Begin reads the active retro theme for the window w being drawn.
func (a *App) w3Begin(p *theme.Palette, w *mygo.Window) {
	name := a.gwmRetroName(p.Dark)
	w3Cur.name, w3Cur.sk, w3Cur.isMain = name, w3Skins[name], false
	if w3Cur.sk == nil {
		return
	}
	w3Cur.t = gwmRetroSets[name]
	w3Cur.re, w3Cur.tab = nil, nil
	if a.retroCustom(p.Dark) {
		w3Cur.t, w3Cur.sk = retroTinted(name, p) // tc_style.go
		w3Cur.re, w3Cur.tab = retroTintCache.re, retroTintCache.tab
	}
	w3Cur.poi = nil
	if o := poiChromes[a.tcSchemeName(p.Dark)]; o != nil && name == "win98" {
		w3Cur.t, w3Cur.sk, w3Cur.poi = o.t, o.skin(), o
	}
	w3Cur.blurred = gwmTrack(w).blurred
	if w3Cur.src != p || w3Cur.srcName != name {
		w3Cur.src, w3Cur.srcName = p, name
		w3Cur.band = *p
		fg := w3Cur.sk.fg
		w3Cur.band.Foreground, w3Cur.band.MutedForeground = fg, fg
		w3Cur.band.Muted = ui.RGBA(255, 255, 255, 0.18)
	}
}

// w3On is whether a retro theme draws the window.
func w3On() bool { return w3Cur.sk != nil }

// w3Num is modern under the modern themes and retro under a retro one.
func w3Num(modern, retro float32) float32 {
	if w3On() {
		return retro
	}
	return modern
}

// w3BandP is the palette for what sits on the title band: white text and
// icons, a white/18 hover.
func w3BandP(p *theme.Palette) *theme.Palette {
	if !w3On() || w3Cur.src != p {
		return p
	}
	return &w3Cur.band
}

// w3Root draws the main window's retro ground under everything: the
// Explorer-grey sidebar pane with its groove, and the title band. mygo
// paints a parent's absolute children over its in-flow ones, so the
// ground hangs off a zero-height in-flow box that comes first: painted
// before the main Row, it stays under the sidebar and the top bar.
func (a *App) w3Root(c *ui.Context, p *theme.Palette) {
	if !w3On() {
		return
	}
	w3Cur.isMain = true
	t := w3Cur.t
	probe := ui.Box(c.Key("w3-probe")).Absolute().Left(0).Right(0).Top(0).Bottom(0).PassThrough()
	b := probe.LayoutBounds()
	w3Cur.winW = b.W
	if qq2006On() {
		// QQ 2006 renders each pane (left buddy list, center chat window(s),
		// right dock/tool window) as its own independent floating window on a
		// classic metallic sky-blue desktop mat — not one merged Explorer bar.
		ui.Box(c.Key("w3-ground")).Height(0).Shrink(0).IgnoreInput(true).Children(func() {
			qq2006DesktopMat(c, b.H)
		})
		return
	}
	ui.Box(c.Key("w3-ground")).Height(0).Shrink(0).IgnoreInput(true).Children(func() {
		if lw := a.sb.fv.layerW; lw > 0.5 && b.H > 0 {
			// .sidebar card: flush, the surface, inset -1 0 highlight, -2 0 shadow.
			ui.Box(c.Key("w3-side")).Absolute().Left(0).Top(0).Height(b.H).Width(lw).Background(t.surface).
				InsetShadow(-1, 0, 0, 0, t.highlight).InsetShadow(-2, 0, 0, 0, t.shadow).PassThrough()
		}
		w3Band(c, "Tempoo")
	})
}

// w3Band is .desktop-title-bar + .sidebar-titlebar-strip joined into one
// band across the window, and .win98-window-title on it.
func w3Band(c *ui.Context, title string) {
	sk := w3Cur.sk
	stops := sk.stops
	if w3Cur.blurred {
		stops = sk.blur
	}
	ui.Box(c.Key("w3-band")).Absolute().Left(sk.inset).Right(sk.inset).Top(sk.top).Height(sk.h).
		LinearGradient(ui.LinearGradient{Angle: sk.angle, Stops: stops}).PassThrough()
	ui.Row(c.Key("w3-title")).Absolute().Left(8).Top(2).Height(26).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
		if qq2006On() {
			ui.Image(c, qqSprites().buddy).Size(16, 16).Margin(0, 5, 0, 0).Shrink(0)
			if title == "Alma" {
				title = "Alma · QQ 2006"
			}
		} else {
			ui.Image(c, theme.AlmaIcon()).Size(16, 16).Margin(0, 5, 0, 0).Shrink(0)
		}
		ui.Box(c).Children(func() {
			if sk.shadow.A != 0 { // in-flow holder: painted before the title, not over it
				ui.Box(c).Height(0).Children(func() {
					ui.Text(c, title).Absolute().Left(sk.sx).Top(sk.sy).Font(sk.font).FontSize(12).FontWeight(700).LineHeight(1.25).TextColor(sk.shadow).NoWrap().Blur(z6rTitleBlur()) // z6: blur
				})
			}
			ui.Text(c, title).Font(sk.font).FontSize(12).FontWeight(700).LineHeight(1.25).TextColor(sk.fg).NoWrap().MaxWidth(200)
		})
	})
}

// w3Frame is the window's own frame over everything: win98's raised
// window bevel, XP's blue Luna border, Longhorn's hairlines; each band
// part carries a 1px ring above it (body::before, masked to the band).
func w3Frame(c *ui.Context) {
	if !w3On() {
		return
	}
	if qq2006On() && w3Cur.isMain {
		// Main QQ 2006 window: crisp 1px outer frame around the metallic mat;
		// each inner pane (left sidebar, center chat, right dock) draws its
		// own full 4-sided QQ 2006 window border and glossy title bar.
		rim := w3Re(qqC.frameOuter)
		if w3Cur.blurred {
			rim = w3Re(qqC.frameShadow)
		}
		ui.Box(c.Key("w3-frame")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Border(1, rim).PassThrough()
		return
	}
	sk, t := w3Cur.sk, w3Cur.t
	if w3Cur.name == "win98" {
		ui.Box(c.Key("w3-frame")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().
			InsetShadow(-1, -1, 0, 0, t.frame).InsetShadow(1, 1, 0, 0, t.face).
			InsetShadow(-2, -2, 0, 0, t.shadow).InsetShadow(2, 2, 0, 0, t.highlight)
		return
	}
	cols := sk.frame
	if w3Cur.blurred {
		cols = sk.frameBlur
	}
	mask := sk.h
	if w3Cur.name != "winxp" {
		mask = 30
	}
	z6rCorners(c) // z6: the 8px top round's corners (z6r_chrome.go)
	ui.Box(c.Key("w3-ring")).Absolute().Left(0).Top(0).Right(0).Height(mask).Clip().IgnoreInput(true).Children(func() {
		ui.Box(c).Absolute().Left(0).Top(0).Right(0).Height(mask+8).Border(1, sk.ring).ForceRadius(8, 8, 0, 0).PassThrough() // z6: radius
	})
	ui.Box(c.Key("w3-frame")).Absolute().Left(0).Top(mask).Right(0).Bottom(0).Clip().IgnoreInput(true).Children(func() {
		f := ui.Box(c).Absolute().Left(0).Top(-8).Right(0).Bottom(0).PassThrough()
		if len(cols) == 6 { // XP: three bevelled pixel rings
			for i := 0; i < 3; i++ {
				d := float32(i + 1)
				f.InsetShadow(-d, -d, 0, 0, cols[2*i]).InsetShadow(d, d, 0, 0, cols[2*i+1])
			}
			return
		}
		f.InsetShadow(0, 0, 0, 1, cols[0]).InsetShadow(0, 0, 0, 2, cols[1])
	})
}

// w3Card makes a sidebar card the flush Explorer pane under retro themes:
// no inset, corners, border or shadow; the pane under it is w3Root's.
// Under QQ 2006 it instead frames the sidebar as its own independent floating
// QQ 2006 Main Buddy Window with a 4-sided #1c4a82 border, 3D bevel, and shadow.
func w3Card(card ui.Element) {
	if !w3On() {
		return
	}
	if qq2006On() {
		card.Left(4).Top(4).Bottom(4).
			Background(w3Re(qqC.frameFace)).
			Border(1, w3Re(qqC.frameOuter)).ForceRadius(3).
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).
			InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameShadow)).
			Shadow(1, 2, 5, 0, ui.RGBA(12, 36, 74, 0.28))
		return
	}
	card.Left(0).Top(-9+z6rStripDrop()).Bottom(0).Background(ui.Transparent).Border(0, ui.Transparent).NoShadow()
}

// w3ProjCard is w3Card for the project sidebar, whose switcher sits 9.3
// lower under the retro themes (40.3 against simple mode's 31).
func w3ProjCard(card ui.Element) {
	if qq2006On() {
		w3Card(card)
		return
	}
	if w3Card(card); w3On() {
		card.Top(0.3 + z6rStripDrop())
	}
}

// w3Field is a text field's well: win98's sunken white field, a 1px
// hairline on a white (or graphite) ground elsewhere.
func w3Field(e ui.Element) {
	if !w3On() {
		return
	}
	sk, t := w3Cur.sk, w3Cur.t
	if w3Cur.poi != nil && w3Cur.poi.flat {
		e.Background(w3FieldBg()).Border(1, t.frame)
		return
	}
	if w3Cur.name == "win98" {
		e.Background(w3FieldBg()).InsetShadow(-1, -1, 0, 0, t.highlight).InsetShadow(1, 1, 0, 0, t.shadow).
			InsetShadow(-2, -2, 0, 0, t.face).InsetShadow(2, 2, 0, 0, t.frame)
		return
	}
	bg := colorWhite
	if w3Cur.name == "longhorn-dark" {
		bg = ui.Hex("#101014")
	}
	e.Background(w3Re(bg)).Border(1, sk.fieldBorder)
	if qq2006On() {
		e.ForceRadius(2).InsetShadow(0, 1, 0, 0, w3Re(ui.Hex("#e4f0fc")))
	}
	z6rField(e) // z6: radius 3 under Longhorn
}

// w3Composer drops the composer form's card: the textarea is the field.
func w3Composer(form ui.Element) {
	if !w3On() {
		return
	}
	form.Background(ui.Transparent).Border(0, ui.Transparent).NoShadow()
	// The square sheets keep the form square too: the hero's tint
	// (fa7RetroHeroForm) was a rounded frame round the square field
	// (Discord: pseudoyu).
	if w3Cur.poi != nil || w3Cur.name == "win98" {
		form.ForceRadius(0)
	}
}

// w3UserFg is the user bubble's text: p.ChatUserFg, but the retro bubbles
// are light fields (win98's ink, the theme's text elsewhere).
func w3UserFg(p *theme.Palette) ui.Color {
	switch {
	case !w3On():
		return p.ChatUserFg
	case w3Cur.poi != nil:
		return p.Foreground
	case w3Cur.name == "win98":
		return w3Cur.t.frame
	}
	return p.Foreground
}

// w3Bubble is the user bubble: a white field (win98) or a hairlined card.
func w3Bubble(b ui.Element, p *theme.Palette) {
	if !w3On() {
		return
	}
	sk := w3Cur.sk
	if w3Cur.name == "win98" {
		w3Field(b)
		b.TextColor(w3UserFg(p))
		return
	}
	b.Background(sk.bubbleBg).Border(1, sk.bubbleBorder).TextColor(p.Foreground)
}

// w3Etched is a settings card under retro themes: the surface inside an
// etched groove (98.css fieldset).
func w3Etched(e ui.Element) ui.Element {
	if !w3On() {
		return e
	}
	if qq2006On() {
		return e.Background(w3Re(qqC.listBg)).Border(1, w3Re(qqC.drawerBorder)).ForceRadius(2).NoShadow().
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameFace))
	}
	t := w3Cur.t
	return e.Background(t.surface).Border(0, ui.Transparent).NoShadow().
		InsetShadow(1, 1, 0, 0, t.shadow).InsetShadow(-1, -1, 0, 0, t.highlight).
		InsetShadow(2, 2, 0, 0, t.highlight).InsetShadow(-2, -2, 0, 0, t.shadow)
}

// w3Menu is a dropdown/context menu panel: win98's raised sheet with a
// hard 4px shadow, a hairlined sheet with a soft one elsewhere.
func w3Menu(panel ui.Element) ui.Element {
	if !w3On() {
		return panel
	}
	sk, t := w3Cur.sk, w3Cur.t
	panel.NoShadow()
	if w3Cur.name == "win98" {
		panel.Background(t.surface).Border(0, ui.Transparent)
		gwmRaised(panel, t, false)
	} else if qq2006On() {
		panel.Background(w3Re(ui.Hex("#f2f8ff"))).Border(1, w3Re(qqC.frameOuter)).
			InsetShadow(1, 1, 0, 0, w3Re(qqC.frameHi)).InsetShadow(-1, -1, 0, 0, w3Re(qqC.frameShadow))
	} else {
		bg := colorWhite
		if w3Cur.name == "longhorn-dark" {
			bg = ui.Hex("#1d1d22")
		}
		panel.Background(w3Re(bg)).Border(1, sk.menuBorder)
	}
	return panel.Shadow(sk.msx, sk.msy, sk.mblur, 0, sk.menuShadow)
}

// w3MenuHover is a hovered menu item: the selection colour, white text.
func w3MenuHover(b ui.Element, fg ui.Color) ui.Color {
	if !w3On() {
		return fg
	}
	b.Background(w3Cur.sk.menuHi)
	if w3Cur.poi != nil {
		return w3Cur.poi.selFg
	}
	if w3Cur.re != nil {
		return w3Cur.sk.fg // the scheme's text on its primary
	}
	return colorWhite
}

// w3SideRow is the active sidebar thread under retro themes: win98's
// sunken face with the dotted focus marquee, the selection colour
// elsewhere. It returns the row's text colour.
func w3SideRow(c *ui.Context, row ui.Element, active bool, fg ui.Color) ui.Color {
	if !w3On() || !active {
		return fg
	}
	sk, t := w3Cur.sk, w3Cur.t
	row.NoShadow().Background(sk.sel)
	if w3Cur.poi != nil {
		return sk.selFg // POI's flat yellow (red) selection
	}
	if w3Cur.name == "win98" {
		row.InsetShadow(-1, -1, 0, 0, t.highlight).InsetShadow(1, 1, 0, 0, t.shadow).
			InsetShadow(-2, -2, 0, 0, t.face).InsetShadow(2, 2, 0, 0, t.frame)
		row.Background(t.surface) // z6: the dither's ground
		z6rDither(row)            // z6: 98.css's pressed-in checker (z6r_chrome.go)
		row.Children(func() {
			ui.Box(c.Key("w3-marquee")).Absolute().Left(3).Top(3).Right(3).Bottom(3).
				Border(1, t.frame).BorderStyle(ui.BorderDotted).PassThrough()
		})
	} else {
		row.Border(1, sk.selBorder)
	}
	return sk.selFg
}

// w3Button restyles a settings button (primary and outline) under retro
// themes; it returns the label colour.
func w3Button(b ui.Element, v btnVariant, hovered, down bool, fg ui.Color) ui.Color {
	if !w3On() || v == btnGhost {
		return fg
	}
	sk, t := w3Cur.sk, w3Cur.t
	b.NoShadow()
	z6rControl(b) // z6: radius 3 under XP and Longhorn
	if o := w3Cur.poi; o != nil {
		bg, ink := o.button(hovered, down)
		b.Background(bg).Border(1, t.frame).ForceRadius(0)
		return ink
	}
	if w3Cur.name == "win98" {
		b.Background(t.surface).Border(0, ui.Transparent)
		gwmRaised(b, t, down)
		return w3CtlInk()
	}
	if qq2006On() {
		return qq2006ButtonStyle(b, hovered, down)
	}
	b.Background(ui.Transparent).Border(1, sk.btnBorder)
	if down {
		b.Background(sk.btnHover.Alpha(0.35))
	} else {
		b.LinearGradient(ui.LinearGradient{Angle: 180, Stops: sk.btnStops})
	}
	if hovered && !down {
		if w3Cur.name == "winxp" {
			b.InsetShadow(-1, 1, 0, 0, ui.Hex("#fff0cf")).InsetShadow(1, 2, 0, 0, ui.Hex("#fdd889")).
				InsetShadow(-2, 2, 0, 0, ui.Hex("#fbc761")).InsetShadow(2, -2, 0, 0, ui.Hex("#e5a01a"))
		} else {
			b.InsetShadow(0, 0, 3, 4, sk.btnHover)
		}
	}
	return sk.btnFg
}

// w3ThemeUI is the retro family's fonts and scrollbars on the window
// theme: Tahoma (Segoe UI falls back to it on macOS), and the theme's
// scroll bars (z6r_scroll.go).
func w3ThemeUI(name string, t *ui.Theme) {
	if t == nil || w3Skins[name] == nil {
		return
	}
	t.Font = gwmTahoma
	z6rScrollUI(name, t) // z6: origin's --scrollbar-thumb/track, classic bars off macOS
}

// w3TitleCenter centres the breadcrumb on the window, in the band, as
// .desktop-title-bar's fixed meta does under the retro themes.
func w3TitleCenter(col ui.Element) {
	if !w3On() {
		return
	}
	col.Height(w3Cur.sk.top+w3Cur.sk.h).Justify(ui.Start).Padding(8, 0, 0, 0) // z6: fixed at top 8
	if b := col.LayoutBounds(); w3Cur.winW > 0 && b.W > 0 {
		col.Translate(w3Cur.winW/2-(b.X+b.W/2), 0)
	}
}
