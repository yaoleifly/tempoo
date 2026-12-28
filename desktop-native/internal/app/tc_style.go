package app

// tc_style: a colour scheme's style beyond its colours — the retro
// window chrome (win98, winxp, longhorn), square corners and the font —
// kept in themeConfig.styles[<scheme name>], so a custom theme can wear
// what the built-in Win98 family wears (pseudoyu: "主要只能改配色").

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// tcStyle is one scheme's style.
type tcStyle struct {
	chrome string // "" or a palRetroThemes name
	square bool
	font   string
	bg     string // a background image in tcBgDir (tc_bg.go), or ""
	poi    bool   // a POI scheme's own style (poi_theme.go): no Tahoma
}

func tcStyleFrom(v any) tcStyle {
	m, _ := v.(map[string]any)
	var s tcStyle
	if c, _ := m["chrome"].(string); palRetroThemes[c] {
		s.chrome = c
	}
	s.square, _ = m["square"].(bool)
	s.font, _ = m["font"].(string)
	s.bg, _ = m["background"].(string)
	return s
}

func (s tcStyle) value() map[string]any {
	return map[string]any{"chrome": s.chrome, "square": s.square, "font": s.font, "background": s.bg}
}

// tcSchemeName is the scheme picked for the mode (themeConfig.darkTheme
// in dark mode, else lightTheme), or "" when it is one of the other mode.
func (a *App) tcSchemeName(dark bool) string {
	path := "themeConfig.lightTheme"
	if dark {
		path = "themeConfig.darkTheme"
	}
	name, _ := a.settingAt(path).(string)
	if t := tcThemes[name]; t != nil && !tcTypeMatchesMode(t.Type, dark) {
		return "" // its colours are not worn, so its style is not either
	}
	if id, ok := strings.CutPrefix(name, "custom:"); ok {
		for _, t := range a.tcStore().customs {
			if t.Name == id && !tcTypeMatchesMode(t.Type, dark) {
				return ""
			}
		}
	}
	return name
}

// tcStyleOf is the style of scheme name. A built-in retro scheme wears its
// own chrome whatever is stored.
func (a *App) tcStyleOf(name string) tcStyle {
	var s tcStyle
	stored := false
	if name != "" {
		if m, ok := a.settingAt("themeConfig.styles").(map[string]any); ok {
			var v any
			if v, stored = m[name]; stored {
				s = tcStyleFrom(v)
			}
		}
	}
	if ps, ok := poiStyle(name); ok && !stored {
		s = ps // poi_theme.go: POI's chrome until a style is saved
	}
	if palRetroThemes[name] {
		s.chrome = name
	}
	return s
}

// retroName is the retro chrome drawing the windows in this mode, or "":
// a built-in retro scheme, or a scheme whose style picked one.
func (a *App) retroName(dark bool) string {
	return a.tcStyleOf(a.tcSchemeName(dark)).chrome
}

// retroCustom is whether the retro chrome is worn by a scheme that is not
// the chrome's own, so its bevels and band take the scheme's colours.
func (a *App) retroCustom(dark bool) bool {
	name := a.tcSchemeName(dark)
	return !palRetroThemes[name] && a.tcStyleOf(name).chrome != ""
}

// tcStyleUI applies the style to the scheme's UI theme.
func tcStyleUI(s tcStyle, t *ui.Theme) {
	if t == nil {
		return
	}
	font := t.Font
	if s.chrome != "" {
		// win98.css's family-wide `* { border-radius: 0 !important }`.
		t.SquareCorners, t.Radius = true, 0
		w3ThemeUI(s.chrome, t) // w3_retro.go: Tahoma, the 98 scrollbar
	}
	if s.poi {
		t.Font = font // the system's, when IBM Plex Sans is missing
	}
	if s.square {
		t.SquareCorners, t.Radius = true, 0
	}
	if s.font != "" {
		t.Font = s.font
	}
}

// retroTint is the chrome's bevels, band and selection in palette p's
// colours, for a scheme that wears another scheme's chrome.
type retroTint struct {
	src  *theme.Palette
	name string
	t    gwmRetroTokens
	sk   w3Skin
	re   func(ui.Color) ui.Color
	tab  *w3TabSkin
}

// w3Re is a colour the chrome's sheet spells out, in the scheme's colours
// when the scheme wears another's chrome; as is otherwise.
func w3Re(c ui.Color) ui.Color {
	if w3Cur.re == nil {
		return c
	}
	return w3Cur.re(c)
}

var retroTintCache retroTint

func retroTinted(name string, p *theme.Palette) (gwmRetroTokens, *w3Skin) {
	base := w3Skins[name]
	if base == nil {
		return gwmRetroSets[name], nil
	}
	c := &retroTintCache
	if c.src == p && c.name == name {
		return c.t, &c.sk
	}
	orig := gwmRetroSets[name]
	white, black := ui.RGBA(255, 255, 255, 1), ui.RGBA(0, 0, 0, 1)
	bg, fg, pr := p.Background, p.Foreground, p.Primary
	luma := func(c ui.Color) float32 {
		return (0.2126*float32(c.R) + 0.7152*float32(c.G) + 0.0722*float32(c.B)) / 255
	}
	sat := func(c ui.Color) bool {
		return max(c.R, c.G, c.B)-min(c.R, c.G, c.B) > 40
	}
	// A neutral keeps where it sat between the chrome's surface and its
	// frame, now between the scheme's background and text; a coloured one
	// keeps its lightness against the chrome's accent, on the primary.
	lb, lf := luma(orig.surface), luma(orig.frame)
	away := white
	if luma(bg) < luma(fg) {
		away = black
	}
	la := luma(base.menuHi)
	re := func(c ui.Color) ui.Color {
		if c.A == 0 {
			return c
		}
		var out ui.Color
		if sat(c) {
			k := (luma(c) - la) * 1.3
			switch {
			case k > 0:
				out = pr.Mix(white, min(k, 0.85))
			case k < 0:
				out = pr.Mix(black, min(-k, 0.85))
			default:
				out = pr
			}
		} else if t := (luma(c) - lb) / (lf - lb); t >= 0 {
			out = bg.Mix(fg, t)
		} else {
			out = bg.Mix(away, min(-t*1.5, 1))
		}
		out.A = c.A
		return out
	}
	reAll := func(cs []ui.Color) []ui.Color {
		out := make([]ui.Color, len(cs))
		for i, c := range cs {
			out[i] = re(c)
		}
		return out
	}
	reStops := func(ss []ui.GradientStop) []ui.GradientStop {
		out := make([]ui.GradientStop, len(ss))
		for i, s := range ss {
			out[i] = ui.GradientStop{Color: re(s.Color), At: s.At}
		}
		return out
	}
	t := gwmRetroTokens{surface: re(orig.surface), highlight: re(orig.highlight), face: re(orig.face),
		shadow: re(orig.shadow), frame: re(orig.frame)}
	sk := *base
	sk.stops, sk.blur = reStops(base.stops), reStops(base.blur)
	sk.frame, sk.frameBlur = reAll(base.frame), reAll(base.frameBlur)
	sk.ring, sk.fieldBorder = re(base.ring), re(base.fieldBorder)
	sk.bubbleBg, sk.bubbleBorder = re(base.bubbleBg), re(base.bubbleBorder)
	sk.sel, sk.selBorder, sk.selFg = re(base.sel), re(base.selBorder), re(base.selFg)
	if sat(base.sel) {
		sk.selFg = p.PrimaryForeground
	}
	sk.menuHi, sk.menuBorder = re(base.menuHi), re(base.menuBorder)
	sk.btnStops = reStops(base.btnStops)
	sk.btnBorder, sk.btnFg, sk.btnHover = re(base.btnBorder), re(base.btnFg), re(base.btnHover)
	sk.fg = p.PrimaryForeground
	if sk.shadow.A > 0 {
		sk.shadow = pr.Mix(black, 0.6).Alpha(float32(base.shadow.A) / 255)
	}
	var tab *w3TabSkin
	if b := w3TabSkins[name]; b != nil {
		tb := *b
		tb.stops, tb.activeStops = reStops(b.stops), reStops(b.activeStops)
		tb.active, tb.border, tb.activeEdge = re(b.active), re(b.border), re(b.activeEdge)
		tb.accent, tb.accentIn, tb.fg = re(b.accent), re(b.accentIn), re(b.fg)
		tab = &tb
	}
	*c = retroTint{src: p, name: name, t: t, sk: sk, re: re, tab: tab}
	return t, &c.sk
}
