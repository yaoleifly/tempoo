package app

// poi_theme: the built-in POI schemes (pseudoyu/poi-theme, MIT; Discord:
// pseudoyu). POI is more than a palette: square corners, IBM Plex Sans,
// a black title band with yellow text, bevelled beige controls (Machine)
// or flat 1px lines (Samaritan), and a yellow (red) selection. So each
// scheme wears the Win98 chrome by default, with its controls drawn in
// POI's own colours instead of tinted from the palette.

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

// poiColors is each scheme's palette beyond what base_30 gives, in the
// names a plugin theme uses (the poi-light plugin's own table).
var poiColors = map[string]map[string]string{
	"poi-light": {
		"background": "#d4ccb8", "foreground": "#1d1b17",
		"card": "#f7f3e8", "cardForeground": "#1d1b17",
		"popover": "#f7f3e8", "popoverForeground": "#1d1b17",
		"primary": "#0e0e0d", "primaryForeground": "#f2e02a",
		"secondary": "#e4ddcb", "secondaryForeground": "#3f3a31",
		"muted": "#e4ddcb", "mutedForeground": "#5a5447",
		"accent": "#f2e02a", "accentForeground": "#0a0a0a",
		"destructive": "#a3261c", "border": "#8c8471", "input": "#8c8471", "ring": "#0e0e0d",
		"sidebar": "#c9c1ac", "sidebarForeground": "#1d1b17",
		"sidebarAccent": "#f2e02a", "sidebarAccentForeground": "#0a0a0a", "sidebarBorder": "#8c8471",
		"chatUserBg": "#0c1a3d", "chatUserForeground": "#ece4cf", "codeBlockBg": "#f7f3e8",
	},
	"poi-machine": {
		"background": "#0b0b0b", "foreground": "#e2e2df",
		"card": "#111110", "cardForeground": "#e2e2df",
		"popover": "#111110", "popoverForeground": "#e2e2df",
		"primary": "#f2e02a", "primaryForeground": "#0a0a0a",
		"secondary": "#181817", "secondaryForeground": "#c9c9c6",
		"muted": "#141414", "mutedForeground": "#8b8b88",
		"accent": "#262625", "accentForeground": "#e2e2df",
		"destructive": "#ff453a", "border": "#3c3c3a", "input": "#3c3c3a", "ring": "#f2e02a",
		"sidebar": "#101010", "sidebarForeground": "#e2e2df",
		"sidebarAccent": "#1c1c1b", "sidebarAccentForeground": "#e2e2df", "sidebarBorder": "#3c3c3a",
		"chatUserBg": "#1c1c1b", "chatUserForeground": "#e2e2df", "codeBlockBg": "#111110",
	},
	"poi-samaritan": {
		"background": "#0d0f0e", "foreground": "#dfe2dc",
		"card": "#171a19", "cardForeground": "#dfe2dc",
		"popover": "#171a19", "popoverForeground": "#dfe2dc",
		"primary": "#e3202b", "primaryForeground": "#ffffff",
		"secondary": "#212624", "secondaryForeground": "#bfc4be",
		"muted": "#171a19", "mutedForeground": "#858b85",
		"accent": "#212624", "accentForeground": "#eceeea",
		"destructive": "#ff4b4f", "border": "#3d423e", "input": "#3d423e", "ring": "#e3202b",
		"sidebar": "#0d0f0e", "sidebarForeground": "#dfe2dc",
		"sidebarAccent": "#212624", "sidebarAccentForeground": "#eceeea", "sidebarBorder": "#3d423e",
		"chatUserBg": "#171a19", "chatUserForeground": "#dfe2dc", "codeBlockBg": "#0d0f0e",
	},
}

// poiChrome is a POI scheme's Win98 chrome: the bevel tokens, the field
// ground, the title band and the selection, from poi.css.
type poiChrome struct {
	t              gwmRetroTokens
	field          ui.Color
	band, bandBlur ui.Color // the title band, focused and not
	bandFg         ui.Color
	sel, selFg     ui.Color // the selection: menus, the active row
	ink            ui.Color // a control's text
	flat           bool     // Samaritan: 1px lines, no bevels

	once sync.Once
	sk   w3Skin
}

var poiChromes = map[string]*poiChrome{
	// Machine: beige faces, --raise (edge-hi over edge-lo) inside edge-k.
	"poi-light": {
		t:     gwmRetroTokens{surface: ui.Hex("#d4ccb8"), highlight: ui.Hex("#f6f1e4"), face: ui.Hex("#dfd8c6"), shadow: ui.Hex("#8c8471"), frame: ui.Hex("#3b362d")},
		field: ui.Hex("#f7f3e8"), band: ui.Hex("#0e0e0d"), bandBlur: ui.Hex("#5a5447"), bandFg: ui.Hex("#f2e02a"),
		sel: ui.Hex("#f2e02a"), selFg: ui.Hex("#0a0a0a"), ink: ui.Hex("#1d1b17"),
	},
	"poi-machine": {
		t:     gwmRetroTokens{surface: ui.Hex("#1c1c1b"), highlight: ui.Hex("#3c3c3a"), face: ui.Hex("#262625"), shadow: ui.Hex("#000000"), frame: ui.Hex("#6e6e6b")},
		field: ui.Hex("#111110"), band: ui.Hex("#050505"), bandBlur: ui.Hex("#1c1c1b"), bandFg: ui.Hex("#f2e02a"),
		sel: ui.Hex("#f2e02a"), selFg: ui.Hex("#0a0a0a"), ink: ui.Hex("#e2e2df"),
	},
	// Samaritan: --raise and --well are none; every edge is one 1px line.
	"poi-samaritan": {
		t:     gwmRetroTokens{surface: ui.Hex("#171a19"), highlight: ui.Hex("#555b56"), face: ui.Hex("#171a19"), shadow: ui.Hex("#171a19"), frame: ui.Hex("#555b56")},
		field: ui.Hex("#0d0f0e"), band: ui.Hex("#eceeea"), bandBlur: ui.Hex("#858b85"), bandFg: ui.Hex("#0d0f0e"),
		sel: ui.Hex("#e3202b"), selFg: ui.Hex("#ffffff"), ink: ui.Hex("#dfe2dc"), flat: true,
	},
}

// skin is win98's skin with POI's band, selection and menu highlight.
func (o *poiChrome) skin() *w3Skin {
	o.once.Do(func() {
		o.sk = *w3Skins["win98"]
		o.sk.stops = []ui.GradientStop{{Color: o.band, At: 0}, {Color: o.band, At: 1}}
		o.sk.blur = []ui.GradientStop{{Color: o.bandBlur, At: 0}, {Color: o.bandBlur, At: 1}}
		o.sk.fg, o.sk.font = o.bandFg, poiFont()
		o.sk.sel, o.sk.selFg, o.sk.menuHi = o.sel, o.selFg, o.sel
		o.sk.bubbleBg = o.field
		if o.flat {
			o.sk.menuShadow = ui.Transparent
		}
	})
	return &o.sk
}

// button is a POI button's ground and ink: flat and square inside one 1px
// line, the accent filling it under the pointer (Discord: pseudoyu).
func (o *poiChrome) button(hovered, down bool) (bg, ink ui.Color) {
	switch {
	case down:
		return o.sel.Mix(o.ink, 0.18), o.selFg
	case hovered:
		return o.sel, o.selFg
	}
	return o.t.surface, o.ink
}

// poiFont is IBM Plex Sans when it is installed, else "" (the theme's
// own font stays).
var poiFont = sync.OnceValue(func() string {
	for _, f := range ui.FontFamilies() {
		if f.Name == "IBM Plex Sans" {
			return f.Name
		}
	}
	return ""
})

// poiStyle is a POI scheme's style when none is stored: the Win98
// chrome (in POI's colours), square corners, IBM Plex Sans.
func poiStyle(name string) (tcStyle, bool) {
	if poiChromes[name] == nil {
		return tcStyle{}, false
	}
	return tcStyle{chrome: "win98", square: true, font: poiFont(), poi: true}, true
}

// w3FieldBg is the ground of a field, check box or select under the
// Win98 chrome: the highlight, or a POI scheme's own field colour.
func w3FieldBg() ui.Color {
	if w3Cur.poi != nil {
		return w3Cur.poi.field
	}
	return w3Cur.t.highlight
}

// w3CtlInk is a control's text under the Win98 chrome: the frame's black,
// or a POI scheme's own text colour.
func w3CtlInk() ui.Color {
	if w3Cur.poi != nil {
		return w3Cur.poi.ink
	}
	return w3Cur.t.frame
}
