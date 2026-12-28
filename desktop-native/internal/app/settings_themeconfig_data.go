package app

import (
	_ "embed"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Base46 color schemes the Color Scheme section offers, as
// shared/themes/base46: themes.json (NvChad's base_30 / base_16 tables) and
// THEME_LIST's order, names and types.

//go:embed settings_themeconfig_themes.json
var tcThemesJSON []byte

type tcBase46 struct {
	Name   string            `json:"name"`
	Type   string            `json:"type"`
	Base30 map[string]string `json:"base_30"`
	Base16 map[string]string `json:"base_16"`
}

type tcThemeInfo struct {
	name, displayName, typ string
}

var tcThemeList = []tcThemeInfo{
	{"aquarium", "Aquarium", "dark"},
	{"ashes", "Ashes", "dark"},
	{"ayu_dark", "Ayu Dark", "dark"},
	{"ayu_light", "Ayu Light", "light"},
	{"bearded-arc", "Bearded Arc", "dark"},
	{"blossom_light", "Blossom Light", "light"},
	{"catppuccin", "Catppuccin", "dark"},
	{"chadracula-evondev", "Chadracula Evondev", "dark"},
	{"chadracula", "Chadracula", "dark"},
	{"chadtain", "Chadtain", "dark"},
	{"chocolate", "Chocolate", "dark"},
	{"dark_horizon", "Dark Horizon", "dark"},
	{"decay", "Decay", "dark"},
	{"doomchad", "Doom Chad", "dark"},
	{"everblush", "Everblush", "dark"},
	{"everforest", "Everforest", "dark"},
	{"everforest_light", "Everforest Light", "light"},
	{"falcon", "Falcon", "dark"},
	{"flex-light", "Flex Light", "light"},
	{"flexoki-light", "Flexoki Light", "light"},
	{"flexoki", "Flexoki", "dark"},
	{"gatekeeper", "Gatekeeper", "dark"},
	{"github_dark", "GitHub Dark", "dark"},
	{"github_light", "GitHub Light", "light"},
	{"gruvbox", "Gruvbox", "dark"},
	{"gruvbox_light", "Gruvbox Light", "light"},
	{"gruvchad", "Gruvchad", "dark"},
	{"jabuti", "Jabuti", "dark"},
	{"jellybeans", "Jellybeans", "dark"},
	{"kanagawa", "Kanagawa", "dark"},
	{"material-darker", "Material Darker", "dark"},
	{"material-lighter", "Material Lighter", "light"},
	{"melange", "Melange", "dark"},
	{"mito-laser", "Mito Laser", "dark"},
	{"monekai", "Monekai", "dark"},
	{"monochrome", "Monochrome", "dark"},
	{"mountain", "Mountain", "dark"},
	{"nano-light", "Nano Light", "light"},
	{"nightfox", "Nightfox", "dark"},
	{"nightlamp", "Nightlamp", "dark"},
	{"nightowl", "Night Owl", "dark"},
	{"nord", "Nord", "dark"},
	{"oceanic-light", "Oceanic Light", "light"},
	{"oceanic-next", "Oceanic Next", "dark"},
	{"one_light", "One Light", "light"},
	{"onedark", "One Dark", "dark"},
	{"onenord", "One Nord", "dark"},
	{"onenord_light", "One Nord Light", "light"},
	{"oxocarbon", "Oxocarbon", "dark"},
	{"palenight", "Palenight", "dark"},
	{"paper", "Paper", "light"},
	{"pastelDark", "Pastel Dark", "dark"},
	{"pastelbeans", "Pastel Beans", "dark"},
	{"penumbra_dark", "Penumbra Dark", "dark"},
	{"penumbra_light", "Penumbra Light", "light"},
	{"poi-light", "POI Machine", "light"},
	{"poi-machine", "POI Machine Dark", "dark"},
	{"poi-samaritan", "POI Samaritan", "dark"},
	{"poimandres", "Poimandres", "dark"},
	{"radium", "Radium", "dark"},
	{"rosepine-dawn", "Rose Pine Dawn", "light"},
	{"rosepine", "Rose Pine", "dark"},
	{"rxyhn", "Rxyhn", "dark"},
	{"solarized_dark", "Solarized Dark", "dark"},
	{"solarized_osaka", "Solarized Osaka", "dark"},
	{"sweetpastel", "Sweet Pastel", "dark"},
	{"tokyodark", "Tokyo Dark", "dark"},
	{"tokyonight", "Tokyo Night", "dark"},
	{"tomorrow_night", "Tomorrow Night", "dark"},
	{"tundra", "Tundra", "dark"},
	{"vscode_dark", "VS Code Dark", "dark"},
	{"win98", "Windows 98", "light"},
	{"winxp", "Windows XP", "light"},
	{"longhorn", "Windows Longhorn", "light"},
	{"longhorn-dark", "Windows Longhorn Dark", "dark"},
	{"wombat", "Wombat", "dark"},
	{"yoru", "Yoru", "dark"},
}

var tcThemes = func() map[string]*tcBase46 {
	m := map[string]*tcBase46{}
	_ = json.Unmarshal(tcThemesJSON, &m)
	return m
}()

func tcThemesOf(typ string) []tcThemeInfo {
	var out []tcThemeInfo
	for _, t := range tcThemeList {
		if t.typ == typ {
			out = append(out, t)
		}
	}
	return out
}

// tcPreviewColors is getThemePreviewColors: background, primary, accent,
// destructive, purple and foreground.
func tcPreviewColors(typ string, b30 map[string]string) []string {
	bg := b30["one_bg"]
	if typ == "light" {
		bg = b30["black"]
	}
	return []string{bg, b30["blue"], b30["green"], b30["red"], b30["purple"], b30["white"]}
}

// tcColor parses a CSS hex color (#rgb, #rrggbb, #rrggbbaa) without
// panicking, as ui.Hex would on bad input; ok is false for anything else.
func tcColor(s string) (ui.Color, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 || len(s) == 4 {
		var b strings.Builder
		for _, r := range s {
			b.WriteRune(r)
			b.WriteRune(r)
		}
		s = b.String()
	}
	if len(s) != 6 && len(s) != 8 {
		return ui.Color{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return ui.Color{}, false
	}
	if len(s) == 6 {
		return ui.Color{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
	}
	return ui.Color{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}, true
}

// tcC is tcColor with black for a bad value, as the browser drops an
// invalid background and the swatch shows what is behind it.
func tcC(s string) ui.Color {
	c, _ := tcColor(s)
	return c
}

// tcCSSVars is mapBase46ToCSS, as colors.
type tcCSSVars struct {
	background, foreground, card, cardFg, popover, popoverFg   ui.Color
	primary, primaryFg, secondary, secondaryFg, muted, mutedFg ui.Color
	accent, accentFg, destructive, border, input, ring         ui.Color
	sidebar, sidebarFg, sidebarAccent, sidebarAccFg            ui.Color
	sidebarBorder, chatUserBg, chatUserFg                      ui.Color
	// hex of the solid ones, for isLightColor.
	primaryHex, secondaryHex, destructiveHex string
}

func tcMap(typ string, b map[string]string) tcCSSVars {
	if typ == "light" {
		return tcCSSVars{
			background: tcC(b["black"]), foreground: tcC(b["white"]),
			card: tcC(b["black"]), cardFg: tcC(b["white"]),
			popover: tcC(b["black"]), popoverFg: tcC(b["white"]),
			primary: tcC(b["blue"]), primaryFg: tcC(b["black"]),
			secondary: tcC(b["darker_black"]), secondaryFg: tcC(b["white"]),
			muted: tcC(b["darker_black"]), mutedFg: tcC(b["grey_fg2"]),
			accent: tcC(b["black2"]), accentFg: tcC(b["white"]),
			destructive: tcC(b["red"]),
			border:      tcC(b["white"] + "20"), input: tcC(b["darker_black"]), ring: tcC(b["blue"] + "40"),
			sidebar: tcC(b["black"]), sidebarFg: tcC(b["white"]),
			sidebarAccent: tcC(b["black2"]), sidebarAccFg: tcC(b["white"]),
			sidebarBorder: tcC(b["white"] + "20"),
			chatUserBg:    tcBubble(b, "chat_bubble_bg", "darker_black"), chatUserFg: tcBubble(b, "chat_bubble_fg", "white"),
			primaryHex: b["blue"], secondaryHex: b["darker_black"], destructiveHex: b["red"],
		}
	}
	return tcCSSVars{
		background: tcC(b["one_bg"]), foreground: tcC(b["white"]),
		card: tcC(b["black2"]), cardFg: tcC(b["white"]),
		popover: tcC(b["black2"]), popoverFg: tcC(b["white"]),
		primary: tcC(b["blue"]), primaryFg: tcC(b["black"]),
		secondary: tcC(b["one_bg2"]), secondaryFg: tcC(b["white"]),
		muted: tcC(b["one_bg3"]), mutedFg: tcC(b["white"] + "99"),
		accent: tcC(b["green"]), accentFg: tcC(b["black"]),
		destructive: tcC(b["red"]),
		border:      tcC(b["grey"]), input: tcC(b["one_bg2"]), ring: tcC(b["blue"] + "40"),
		sidebar: tcC(b["darker_black"]), sidebarFg: tcC(b["white"]),
		sidebarAccent: tcC(b["one_bg"]), sidebarAccFg: tcC(b["white"]),
		sidebarBorder: tcC(b["grey"]),
		chatUserBg:    tcBubble(b, "chat_bubble_bg", "one_bg2"), chatUserFg: tcBubble(b, "chat_bubble_fg", "white"),
		primaryHex: b["blue"], secondaryHex: b["one_bg2"], destructiveHex: b["red"],
	}
}

// tcPaletteFrom is the app palette with a scheme's CSS variables laid
// over it, as applyThemeCSSVariables overrides :root's. The colors Alma
// derives from those variables follow them.
func tcPaletteFrom(dark bool, v tcCSSVars) *theme.Palette {
	p := theme.For(dark)
	p.Background, p.Foreground = v.background, v.foreground
	p.Card, p.CardForeground = v.card, v.cardFg
	p.Popover, p.PopoverForeground = v.popover, v.popoverFg
	p.Primary, p.PrimaryForeground = v.primary, v.primaryFg
	p.Secondary, p.SecondaryFg = v.secondary, v.secondaryFg
	p.Muted, p.MutedForeground = v.muted, v.mutedFg
	p.Accent, p.AccentForeground = v.accent, v.accentFg
	p.Destructive = v.destructive
	p.Border, p.Input, p.Ring = v.border, v.input, v.ring
	p.Sidebar, p.SidebarForeground = v.sidebar, v.sidebarFg
	p.SidebarAccent, p.SidebarAccFg = v.sidebarAccent, v.sidebarAccFg
	p.SidebarBorder = v.sidebarBorder
	p.ChatUserBg, p.ChatUserFg = v.chatUserBg, v.chatUserFg
	p.Scrollbar = v.foreground.Alpha(0.18)
	if dark {
		p.Scrollbar = v.foreground.Alpha(0.35)
		p.RowFg = v.foreground.Alpha(0.8)
		p.CodeBlockBg = v.card
	} else {
		p.CardEdge = v.border.Alpha(0.4)
		p.RowFg = v.sidebarFg
	}
	p.CodeBlockEdge = v.border.Alpha(0.6)
	p.ComposerBg = v.muted.Alpha(0.4)
	return p
}

// tcPluginPalette lays a plugin theme's colors (CSS variable names
// without the dashes) over the app palette.
func tcPluginPalette(dark bool, colors map[string]string) *theme.Palette {
	p := theme.For(dark)
	tcLayColors(p, colors)
	return p
}

// tcLayColors sets the palette's colors a plugin theme (or a built-in
// scheme's own table, poi_theme.go) names, leaving the rest.
func tcLayColors(p *theme.Palette, colors map[string]string) {
	set := func(dst *ui.Color, key string) {
		if c, ok := tcColor(colors[key]); ok {
			*dst = c
		}
	}
	set(&p.Background, "background")
	set(&p.Foreground, "foreground")
	set(&p.Card, "card")
	set(&p.CardForeground, "cardForeground")
	set(&p.Popover, "popover")
	set(&p.PopoverForeground, "popoverForeground")
	set(&p.Primary, "primary")
	set(&p.PrimaryForeground, "primaryForeground")
	set(&p.Secondary, "secondary")
	set(&p.SecondaryFg, "secondaryForeground")
	set(&p.Muted, "muted")
	set(&p.MutedForeground, "mutedForeground")
	set(&p.Accent, "accent")
	set(&p.AccentForeground, "accentForeground")
	set(&p.Destructive, "destructive")
	set(&p.Border, "border")
	set(&p.Input, "input")
	set(&p.Ring, "ring")
	set(&p.Sidebar, "sidebar")
	set(&p.SidebarForeground, "sidebarForeground")
	set(&p.SidebarAccent, "sidebarAccent")
	set(&p.SidebarAccFg, "sidebarAccentForeground")
	set(&p.SidebarBorder, "sidebarBorder")
	set(&p.ChatUserBg, "chatUserBg")
	set(&p.ChatUserFg, "chatUserForeground")
	set(&p.CodeBlockBg, "codeBlockBg")
	tcSetInlineCode(&p.InlineCodeBg, colors["inlineCodeBg"])
	tcSetInlineCode(&p.InlineCodeFg, colors["inlineCodeFg"])
}

// tcBubbleKeys are the base30 keys a theme sets the user's messages'
// bubble and its text with; left out, they are those of the small labels
// and the text.
var tcBubbleKeys = []string{"chat_bubble_bg", "chat_bubble_fg"}

// tcBubble is the color of a tcBubbleKeys key, or the one it follows.
func tcBubble(b map[string]string, key, follows string) ui.Color {
	if c, ok := tcColor(b[key]); ok {
		return c
	}
	return tcC(b[follows])
}

// tcInlineCodeKeys are the base30 keys a theme sets inline code's
// fill and ink with; left out, they follow the text color.
var tcInlineCodeKeys = []string{"inline_code_bg", "inline_code_fg"}

// tcLayInlineCode gives p a base30 table's inline code colors.
func tcLayInlineCode(p *theme.Palette, base30 map[string]string) {
	tcSetInlineCode(&p.InlineCodeBg, base30["inline_code_bg"])
	tcSetInlineCode(&p.InlineCodeFg, base30["inline_code_fg"])
}

// tcSetInlineCode sets *dst to s's color. "none" or "transparent" (or a
// fully clear #rrggbb00) is a clear color that still counts as set, so
// inline code can have no fill at all.
func tcSetInlineCode(dst *ui.Color, s string) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "none" || s == "transparent" {
		*dst = ui.Color{R: 1}
		return
	}
	if c, ok := tcColor(s); ok {
		if c == (ui.Color{}) {
			c.R = 1
		}
		*dst = c
	}
}

// ---- color-generator.ts ----

type tcRGB struct{ r, g, b float64 }

var tcHexRe = lazyre.New(`(?i)^#?([a-f\d]{2})([a-f\d]{2})([a-f\d]{2})$`)

func tcHexToRGB(hex string) tcRGB {
	m := tcHexRe.FindStringSubmatch(hex)
	if m == nil {
		return tcRGB{}
	}
	p := func(s string) float64 { v, _ := strconv.ParseUint(s, 16, 8); return float64(v) }
	return tcRGB{p(m[1]), p(m[2]), p(m[3])}
}

func tcRGBToHex(c tcRGB) string {
	h := func(n float64) string {
		v := int(math.Round(math.Max(0, math.Min(255, n))))
		return strconv.FormatInt(int64(v)+0x100, 16)[1:]
	}
	return "#" + h(c.r) + h(c.g) + h(c.b)
}

func tcRGBToHSL(c tcRGB) (h, s, l float64) {
	r, g, b := c.r/255, c.g/255, c.b/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (hi + lo) / 2
	if hi != lo {
		d := hi - lo
		if l > 0.5 {
			s = d / (2 - hi - lo)
		} else {
			s = d / (hi + lo)
		}
		switch hi {
		case r:
			add := 0.0
			if g < b {
				add = 6
			}
			h = ((g-b)/d + add) / 6
		case g:
			h = ((b-r)/d + 2) / 6
		default:
			h = ((r-g)/d + 4) / 6
		}
	}
	return h * 360, s * 100, l * 100
}

func tcHSLToRGB(h, s, l float64) tcRGB {
	h, s, l = h/360, s/100, l/100
	if s == 0 {
		return tcRGB{l * 255, l * 255, l * 255}
	}
	hue := func(p, q, t float64) float64 {
		if t < 0 {
			t++
		}
		if t > 1 {
			t--
		}
		switch {
		case t < 1.0/6:
			return p + (q-p)*6*t
		case t < 1.0/2:
			return q
		case t < 2.0/3:
			return p + (q-p)*(2.0/3-t)*6
		}
		return p
	}
	q := l + s - l*s
	if l < 0.5 {
		q = l * (1 + s)
	}
	p := 2*l - q
	return tcRGB{hue(p, q, h+1.0/3) * 255, hue(p, q, h) * 255, hue(p, q, h-1.0/3) * 255}
}

func tcAdjust(hex string, fn func(h, s, l float64) (float64, float64, float64)) string {
	h, s, l := tcRGBToHSL(tcHexToRGB(hex))
	return tcRGBToHex(tcHSLToRGB(fn(h, s, l)))
}

func tcLighten(hex string, pct float64) string {
	return tcAdjust(hex, func(h, s, l float64) (float64, float64, float64) { return h, s, math.Min(100, l+pct) })
}

func tcDarken(hex string, pct float64) string {
	return tcAdjust(hex, func(h, s, l float64) (float64, float64, float64) { return h, s, math.Max(0, l-pct) })
}

func tcSaturate(hex string, pct float64) string {
	return tcAdjust(hex, func(h, s, l float64) (float64, float64, float64) { return h, math.Min(100, math.Max(0, s+pct)), l })
}

func tcShiftHue(hex string, deg float64) string {
	return tcAdjust(hex, func(h, s, l float64) (float64, float64, float64) { return math.Mod(h+deg+360, 360), s, l })
}

func tcMix(a, b string, weight float64) string {
	x, y := tcHexToRGB(a), tcHexToRGB(b)
	w := weight / 100
	return tcRGBToHex(tcRGB{x.r*w + y.r*(1-w), x.g*w + y.g*(1-w), x.b*w + y.b*(1-w)})
}

func tcLuminance(hex string) float64 {
	c := tcHexToRGB(hex)
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

func tcIsLight(hex string) bool { return tcLuminance(hex) > 0.5 }

// tcSimple is SimpleThemeColors.
type tcSimple struct{ background, foreground, accent, secondary string }

// tcGenerate is generateBase46FromSimple.
func tcGenerate(c tcSimple, typ string) (b30, b16 map[string]string) {
	dark := typ == "dark"
	ld := func(hex string, pct float64) string {
		if dark {
			return tcLighten(hex, pct)
		}
		return tcDarken(hex, pct)
	}
	dl := func(hex string, pct float64) string {
		if dark {
			return tcDarken(hex, pct)
		}
		return tcLighten(hex, pct)
	}
	bg, fg, ac, sec := c.background, c.foreground, c.accent, c.secondary
	red := tcShiftHue(ac, -30)
	pink := tcSaturate(tcShiftHue(ac, -60), 20)
	yellow := tcShiftHue(sec, 30)
	cyan := tcShiftHue(ac, 180)
	purple := tcShiftHue(ac, -90)
	oneBg, oneBg2, grey, greyFg := ld(bg, 5), ld(bg, 10), tcMix(bg, fg, 70), tcMix(bg, fg, 55)
	orange := tcShiftHue(ac, 30)
	b30 = map[string]string{
		"white": fg, "darker_black": dl(bg, 3), "black": bg, "black2": ld(bg, 3),
		"one_bg": oneBg, "one_bg2": oneBg2, "one_bg3": ld(bg, 12),
		"grey": grey, "grey_fg": greyFg, "grey_fg2": tcMix(bg, fg, 45), "light_grey": tcMix(bg, fg, 40),
		"red": red, "baby_pink": tcLighten(pink, 15), "pink": pink, "line": ld(bg, 7),
		"green": sec, "vibrant_green": tcSaturate(tcLighten(sec, 10), 20),
		"nord_blue": tcMix(ac, "#81A1C1", 50), "blue": ac,
		"yellow": yellow, "sun": tcLighten(yellow, 10),
		"purple": purple, "dark_purple": tcDarken(purple, 10),
		"teal": tcMix(cyan, sec, 50), "orange": orange, "cyan": cyan,
		"statusline_bg": ld(bg, 2), "lightbg": ld(bg, 8),
		"pmenu_bg": ac, "folder_bg": ac,
	}
	b16 = map[string]string{
		"base00": bg, "base01": oneBg, "base02": oneBg2, "base03": grey,
		"base04": greyFg, "base05": fg, "base06": ld(fg, 5), "base07": ld(fg, 10),
		"base08": red, "base09": orange, "base0A": yellow, "base0B": sec,
		"base0C": cyan, "base0D": ac, "base0E": purple, "base0F": tcDarken(red, 10),
	}
	return b30, b16
}

type tcPreset struct {
	key, name   string
	dark, light tcSimple
}

var tcPresets = []tcPreset{
	{"ocean", "Ocean", tcSimple{"#1a1b26", "#c0caf5", "#7aa2f7", "#9ece6a"}, tcSimple{"#f5f5f5", "#343b58", "#2e7de9", "#587539"}},
	{"forest", "Forest", tcSimple{"#1e2326", "#d3c6aa", "#a7c080", "#83c092"}, tcSimple{"#fdf6e3", "#5c6a72", "#8da101", "#35a77c"}},
	{"sunset", "Sunset", tcSimple{"#1f1d2e", "#e0def4", "#eb6f92", "#f6c177"}, tcSimple{"#faf4ed", "#575279", "#b4637a", "#ea9d34"}},
	{"nord", "Nord", tcSimple{"#2e3440", "#eceff4", "#88c0d0", "#a3be8c"}, tcSimple{"#eceff4", "#2e3440", "#5e81ac", "#a3be8c"}},
	{"monokai", "Monokai", tcSimple{"#272822", "#f8f8f2", "#66d9ef", "#a6e22e"}, tcSimple{"#fafafa", "#272822", "#0095d8", "#7eb105"}},
}

var tcDefaultSimple = tcSimple{"#1e222a", "#abb2bf", "#61afef", "#98c379"}

// tcSimpleOf reads a saved theme's four simple colours back from the keys
// tcGenerate writes them to (base_30 black, white, blue, green; base_16
// base00, base05, base0D, base0B when base_30 lacks one).
func tcSimpleOf(b30, b16 map[string]string) (tcSimple, bool) {
	pick := func(k30, k16 string) string {
		if v := b30[k30]; v != "" {
			return v
		}
		return b16[k16]
	}
	s := tcSimple{pick("black", "base00"), pick("white", "base05"), pick("blue", "base0D"), pick("green", "base0B")}
	return s, s.background != "" && s.foreground != "" && s.accent != "" && s.secondary != ""
}

// tcGeneratesTheme reports whether Simple mode with s makes exactly the
// saved scheme, i.e. the theme was made in Simple mode and not tuned since.
func tcGeneratesTheme(s tcSimple, typ string, b30, b16 map[string]string) bool {
	g30, g16 := tcGenerate(s, typ)
	same := func(gen, saved map[string]string) bool {
		for k, v := range gen {
			if !strings.EqualFold(v, saved[k]) {
				return false
			}
		}
		return true
	}
	return same(g30, b30) && same(g16, b16)
}

func tcDefaultBase30() map[string]string {
	return map[string]string{
		"white": "#abb2bf", "darker_black": "#1b1f27", "black": "#1e222a", "black2": "#252931",
		"one_bg": "#282c34", "one_bg2": "#353b45", "one_bg3": "#373b43", "grey": "#42464e",
		"grey_fg": "#565c64", "grey_fg2": "#6f737b", "light_grey": "#6f737b", "red": "#e06c75",
		"baby_pink": "#DE8C92", "pink": "#ff75a0", "line": "#31353d", "green": "#98c379",
		"vibrant_green": "#7eca9c", "nord_blue": "#81A1C1", "blue": "#61afef", "yellow": "#e7c787",
		"sun": "#EBCB8B", "purple": "#de98fd", "dark_purple": "#c882e7", "teal": "#519ABA",
		"orange": "#fca2aa", "cyan": "#a3b8ef", "statusline_bg": "#22262e", "lightbg": "#2d3139",
		"pmenu_bg": "#61afef", "folder_bg": "#61afef",
	}
}

func tcDefaultBase16() map[string]string {
	return map[string]string{
		"base00": "#1e222a", "base01": "#353b45", "base02": "#3e4451", "base03": "#545862",
		"base04": "#565c64", "base05": "#abb2bf", "base06": "#b6bdca", "base07": "#c8ccd4",
		"base08": "#e06c75", "base09": "#d19a66", "base0A": "#e5c07b", "base0B": "#98c379",
		"base0C": "#56b6c2", "base0D": "#61afef", "base0E": "#c678dd", "base0F": "#be5046",
	}
}

// ---- color-groups-config.ts ----

type tcColorGroup struct {
	title, desc string
	keys        []string
	// optional keys may be left unset: the card starts folded, an unset
	// key shows the color it follows, and a set one can be cleared.
	optional bool
}

var tcBase30Groups = []tcColorGroup{
	{"Background Colors", "Main UI background colors", []string{"white", "darker_black", "black", "black2", "one_bg", "one_bg2", "one_bg3", "statusline_bg", "lightbg"}, false},
	{"Gray & Text Colors", "Text and border colors", []string{"grey", "grey_fg", "grey_fg2", "light_grey", "line"}, false},
	{"Primary Colors", "Main accent and theme colors", []string{"red", "baby_pink", "pink", "green", "vibrant_green", "blue", "nord_blue", "cyan", "teal", "yellow", "sun", "orange", "purple", "dark_purple"}, false},
	{"UI Element Colors", "Specific UI component colors", []string{"pmenu_bg", "folder_bg"}, false},
	{title: "Chat Bubble", desc: "Your messages in chat; unset follows the theme", keys: tcBubbleKeys, optional: true},
	{title: "Inline Code", desc: "Inline code in chat; unset follows the text color", keys: tcInlineCodeKeys, optional: true},
}

var tcBase16Groups = []tcColorGroup{
	{"Background Shades", "Background and selection colors (base00-base03)", []string{"base00", "base01", "base02", "base03"}, false},
	{"Foreground Shades", "Text and foreground colors (base04-base07)", []string{"base04", "base05", "base06", "base07"}, false},
	{"Syntax Colors", "Syntax highlighting colors (base08-base0F)", []string{"base08", "base09", "base0A", "base0B", "base0C", "base0D", "base0E", "base0F"}, false},
}

// ---- parser.ts ----

var (
	tcLuaPair = lazyre.New(`(\w+)\s*=\s*["']([^"']+)["']`)
	tcLuaType = lazyre.New(`(?:M\.)?type\s*=\s*["'](\w+)["']`)
)

func tcLuaTable(content, name string) (string, bool) {
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?s)M\.` + name + `\s*=\s*\{([^}]+)\}`),
		regexp.MustCompile(`(?s)` + name + `\s*=\s*\{([^}]+)\}`),
	} {
		if m := re.FindStringSubmatch(content); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// tcParseLua is parseLuaTheme: an NvChad theme file's base_30, base_16
// and type.
func tcParseLua(content string) (b30, b16 map[string]string, typ string, ok bool) {
	s30, ok30 := tcLuaTable(content, "base_30")
	s16, ok16 := tcLuaTable(content, "base_16")
	if !ok30 || !ok16 {
		return nil, nil, "", false
	}
	parse := func(s string) map[string]string {
		m := map[string]string{}
		for _, x := range tcLuaPair.FindAllStringSubmatch(s, -1) {
			m[x[1]] = x[2]
		}
		return m
	}
	typ = "dark"
	if m := tcLuaType.FindStringSubmatch(content); m != nil && m[1] == "light" {
		typ = "light"
	}
	return parse(s30), parse(s16), typ, true
}

var (
	tcNameStrip = lazyre.New(`[^a-z0-9\s-]`)
	tcNameSpace = lazyre.New(`\s+`)
	tcNameDash  = lazyre.New(`-+`)
)

// tcInternalName is generateInternalName.
func tcInternalName(display string) string {
	s := tcNameStrip.ReplaceAllString(strings.ToLower(display), "")
	s = tcNameSpace.ReplaceAllString(s, "-")
	s = tcNameDash.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}
