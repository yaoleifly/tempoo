// Package theme carries Alma's design tokens (src/index.css :root and
// .dark) into MyGo themes, so the native app looks like the Electron one.
package theme

import "github.com/egoist/mygo/ui"

// Palette is the set of Alma tokens the views use beyond ui.Theme's.
type Palette struct {
	Dark bool

	tip *ui.TooltipLook

	Background, Foreground      ui.Color
	Card, CardForeground        ui.Color
	Popover, PopoverForeground  ui.Color
	Primary, PrimaryForeground  ui.Color
	Secondary, SecondaryFg      ui.Color
	Muted, MutedForeground      ui.Color
	Accent, AccentForeground    ui.Color
	Destructive                 ui.Color
	Border, Input, Ring         ui.Color
	Sidebar, SidebarForeground  ui.Color
	SidebarAccent, SidebarAccFg ui.Color
	SidebarBorder               ui.Color
	ChatUserBg, ChatUserFg      ui.Color
	Scrollbar                   ui.Color
	Sel                         ui.Color // a picked list row's wash (menus, pickers); zero: derived from Primary

	// Measured from the Electron renderer (scripts/reference.mjs).
	CardEdge      ui.Color // the floating sidebar's and rail's 1px edge
	CardShadow    ui.Color // a floating pill's shadow (the sidebar card: sbCardShadow)
	RowFg         ui.Color // an unselected sidebar row's title
	CodeBlockBg   ui.Color
	CodeBlockEdge ui.Color
	ComposerBg    ui.Color // the home composer's muted wash

	// InlineCodeBg and InlineCodeFg are a theme's own fill and ink for
	// inline code in chat (base30 inline_code_bg / inline_code_fg); zero:
	// derived from Foreground (fb1_markdown.go fb1InlineCode).
	InlineCodeBg, InlineCodeFg ui.Color

	Radius   float32
	FontSize float32
}

// Light is Tempoo's Monk Paper light look: warm alabaster paper (#FAF8F4)
// with crisp white cards, warm stone ink, subtle hairlines, and restrained
// Monk burnt-orange (#EA580C) strictly for primary actions and focus rings.
func Light() *Palette {
	return &Palette{
		Background: ui.Hex("#faf8f4"), Foreground: ui.Hex("#1c1917"),
		Card: ui.Hex("#ffffff"), CardForeground: ui.Hex("#1c1917"),
		Popover: ui.Hex("#ffffff"), PopoverForeground: ui.Hex("#1c1917"),
		Primary: ui.Hex("#ea580c"), PrimaryForeground: ui.Hex("#ffffff"),
		Secondary: ui.Hex("#f2efe9"), SecondaryFg: ui.Hex("#44403c"),
		Muted: ui.Hex("#f2efe9"), MutedForeground: ui.Hex("#78716c"),
		Accent: ui.Hex("#ebe6dd"), AccentForeground: ui.Hex("#1c1917"),
		Destructive: ui.Hex("#d64545"),
		Border:      ui.Hex("#e7e2d8"), Input: ui.Hex("#e7e2d8"), Ring: ui.Hex("#ea580c"),
		Sidebar: ui.Hex("#faf8f4"), SidebarForeground: ui.Hex("#44403c"),
		SidebarAccent: ui.Hex("#ffffff"), SidebarAccFg: ui.Hex("#1c1917"),
		SidebarBorder: ui.Hex("#e7e2d8"),
		ChatUserBg:    ui.Hex("#ffffff"), ChatUserFg: ui.Hex("#1c1917"),
		Scrollbar: ui.Hex("#c4bdb2"),
		Sel:       ui.Hex("#ede8df"),
		CardEdge:  ui.Hex("#e7e2d8"), CardShadow: ui.RGBA(28, 25, 23, 0.14),
		RowFg:       ui.Hex("#44403c"),
		CodeBlockBg: ui.Hex("#f7f4ee"), CodeBlockEdge: ui.Hex("#eae5dc"),
		ComposerBg: ui.Hex("#ffffff"),
		Radius:     10, FontSize: 13,
	}
}

// Dark is Tempoo's warm obsidian dark look: deep charcoal surfaces lifted
// slightly above pure #07080B to prevent CJK haloing, warm ivory ink, and
// Monk orange (#F97316) reserved for primary actions, rings, and glow.
func Dark() *Palette {
	return &Palette{
		Dark:       true,
		Background: ui.Hex("#141519"), Foreground: ui.Hex("#edeae4"),
		Card: ui.Hex("#1c1d22"), CardForeground: ui.Hex("#edeae4"),
		Popover: ui.Hex("#212228"), PopoverForeground: ui.Hex("#edeae4"),
		Primary: ui.Hex("#f97316"), PrimaryForeground: ui.Hex("#141210"),
		Secondary: ui.Hex("#25272e"), SecondaryFg: ui.Hex("#b8b4ac"),
		Muted: ui.Hex("#25272e"), MutedForeground: ui.Hex("#8d8a84"),
		Accent: ui.Hex("#2e3038"), AccentForeground: ui.Hex("#edeae4"),
		Destructive: ui.Hex("#f28b82"),
		Border:      ui.Hex("#2d2f36"), Input: ui.Hex("#2d2f36"), Ring: ui.Hex("#f97316"),
		Sidebar: ui.Hex("#141519"), SidebarForeground: ui.Hex("#b8b4ac"),
		SidebarAccent: ui.Hex("#1c1d22"), SidebarAccFg: ui.Hex("#edeae4"),
		SidebarBorder: ui.Hex("#2d2f36"),
		ChatUserBg:    ui.Hex("#1c1d22"), ChatUserFg: ui.Hex("#edeae4"),
		Scrollbar: ui.Hex("#56555c"),
		Sel:       ui.Hex("#282a31"),
		CardEdge:  ui.Hex("#2d2f36"), CardShadow: ui.RGBA(0, 0, 0, 0.55),
		RowFg:       ui.Hex("#b8b4ac"),
		CodeBlockBg: ui.Hex("#18191e"), CodeBlockEdge: ui.Hex("#272930"),
		ComposerBg: ui.Hex("#1c1d22"),
		Radius:     10, FontSize: 13,
	}
}

// SoftDark is Dark lifted a step for long reading (Settings → Theme → Soft
// Dark), keeping the same warm obsidian hue and restrained Monk orange accent.
func SoftDark() *Palette {
	return &Palette{
		Dark:       true,
		Background: ui.Hex("#1c1d22"), Foreground: ui.Hex("#e5e1d9"),
		Card: ui.Hex("#24252b"), CardForeground: ui.Hex("#e5e1d9"),
		Popover: ui.Hex("#282a31"), PopoverForeground: ui.Hex("#e5e1d9"),
		Primary: ui.Hex("#f97316"), PrimaryForeground: ui.Hex("#141210"),
		Secondary: ui.Hex("#2e3038"), SecondaryFg: ui.Hex("#b8b4ac"),
		Muted: ui.Hex("#2e3038"), MutedForeground: ui.Hex("#97938c"),
		Accent: ui.Hex("#363841"), AccentForeground: ui.Hex("#e5e1d9"),
		Destructive: ui.Hex("#f28b82"),
		Border:      ui.Hex("#34363f"), Input: ui.Hex("#34363f"), Ring: ui.Hex("#f97316"),
		Sidebar: ui.Hex("#1c1d22"), SidebarForeground: ui.Hex("#b8b4ac"),
		SidebarAccent: ui.Hex("#24252b"), SidebarAccFg: ui.Hex("#e5e1d9"),
		SidebarBorder: ui.Hex("#34363f"),
		ChatUserBg:    ui.Hex("#24252b"), ChatUserFg: ui.Hex("#e5e1d9"),
		Scrollbar: ui.Hex("#5d5c64"),
		Sel:       ui.Hex("#31333b"),
		CardEdge:  ui.Hex("#34363f"), CardShadow: ui.RGBA(0, 0, 0, 0.55),
		RowFg:       ui.Hex("#b8b4ac"),
		CodeBlockBg: ui.Hex("#202127"), CodeBlockEdge: ui.Hex("#2e3038"),
		ComposerBg: ui.Hex("#24252b"),
		Radius:     10, FontSize: 13,
	}
}

// For returns the palette for an appearance.
func For(dark bool) *Palette {
	if dark {
		return Dark()
	}
	return Light()
}

// UI builds the MyGo theme from a palette. Menu/dropdown hovers use Muted,
// never Accent (CLAUDE.md: the dark accent is a bright green).
func (p *Palette) UI() *ui.Theme {
	var t *ui.Theme
	if p.Dark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	t.Background = p.Background
	t.Surface = p.Card
	t.SurfaceHover = p.Muted
	t.SurfacePressed = p.Secondary
	t.Border = p.Border
	t.Text = p.Foreground
	t.TextMuted = p.MutedForeground
	t.Accent = p.Primary
	t.AccentHover = p.Primary.Mix(p.Foreground, 0.08)
	t.AccentPressed = p.Primary.Mix(p.Foreground, 0.16)
	t.AccentText = p.PrimaryForeground
	t.Danger = p.Destructive
	t.Selection = r3Selection(p)
	t.SelectionText = s1SelectionText(p)
	t.Focus = p.Ring
	t.Scrollbar = p.Scrollbar
	// --scrollbar-size is 8px, but its thumb has a 2px transparent border
	// (background-clip: padding-box): what shows is 4px wide.
	t.ScrollbarWidth = 4
	t.Radius = 6
	t.Spacing = 4
	t.FontSize = p.FontSize
	t.Tooltip = p.tipLook()
	return t
}

// Tooltip draws Element.Tooltip's tip in the app's look, set by package
// app; until then the same box without its motion. mygo's own is the
// inverse box, light in a dark theme, unlike every TooltipContent origin
// draws.
var Tooltip func(c *ui.Context, p *Palette, anchor ui.Element, text string)

// tipLook is the palette's Element.Tooltip look, made once so the themes
// UI builds from one palette stay equal.
func (p *Palette) tipLook() *ui.TooltipLook {
	if p.tip == nil {
		p.tip = &ui.TooltipLook{Show: func(c *ui.Context, anchor ui.Element, text string) {
			if Tooltip != nil { // read late: package vars build themes before init runs
				Tooltip(c, p, anchor, text)
				return
			}
			ui.TooltipBase(c, anchor, func(tip ui.Element) {
				tip.Margin(0, 0, 6, 0).MaxWidth(320).Padding(4.875, 9.75).Radius(6.5).
					Background(p.Popover).Border(1, p.Border).Shadow(0, 4, 6, -1, ui.RGBA(0, 0, 0, 0.1))
				tip.Children(func() { ui.Text(c, text).FontSize(p.FontSize * 0.75).TextColor(p.PopoverForeground) })
			})
		}}
	}
	return p.tip
}
