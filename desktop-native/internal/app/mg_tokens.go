package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Magpie's geometry (magpie internal/gui/assets/app.css), the one design
// language Alma draws in: CSS px are DIPs.
const (
	mgText         = 13   // body, sidebar rows
	mgTextMenu     = 12.5 // .pop li, .seg button
	mgTextSub      = 11.5 // .row .sub, side-gw
	mgTextLabel    = 11   // .nav-gl group labels
	mgRowH         = 30   // .pop li, a sidebar row
	mgRowRadius    = 7
	mgNavSubH      = 28 // .nav-sub > button (26), and a line's air
	mgNavSubRadius = 6
	mgBadgeRadius  = 5
	mgPopRadius    = 11 // .pop
	mgCardRadius   = 12 // .list
	mgIconBtn      = 26 // .icon
)

// mgLabelText is the one small label over a group of things (a sidebar
// group, a settings card, a tool's result, a menu's part): Magpie's .nav-gl
// at 11px 500 in --muted, in the words' own case. Capitals spaced out were
// louder than the rows they name and slow to read (Discord: Lifesign).
func mgLabelText(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(mgTextLabel).LineHeight(1.43).FontWeight(500).TextColor(p.MutedForeground)
}

// mgBadge is a word that says what kind of thing its row is (Custom, a
// phase): a small rounded rectangle, corners as the controls beside it.
// strong is the one state worth a look; the rest are quiet.
func mgBadge(c *ui.Context, p *theme.Palette, s string, strong bool) ui.Element {
	return mgBadgeOf(c, p, mgB{label: s, strong: strong})
}

// mgB is a badge with more to it than a word: an icon in front, whose tint
// alone carries a status (the word stays grey), a spinner, an ID in mono.
type mgB struct {
	label  string
	icon   *ui.SVG
	tint   ui.Color // the icon's; zero: the word's
	strong bool
	bad    bool // something failed: the one badge whose ground is coloured
	spin   bool
	mono   bool
}

func mgBadgeOf(c *ui.Context, p *theme.Palette, o mgB) ui.Element {
	fg, bg := p.MutedForeground, p.Foreground.Alpha(0.05)
	switch {
	case o.bad:
		fg, bg = p.Destructive, p.Destructive.Alpha(0.1)
	case o.strong:
		fg, bg = p.Foreground, p.Foreground.Alpha(0.09)
	}
	b := ui.Row(c).Shrink(0).Padding(1, 6).Gap(4).AlignItems(ui.Center).Radius(mgBadgeRadius).Background(bg)
	return b.Children(func() {
		if o.icon != nil {
			col := fg
			if o.tint != (ui.Color{}) {
				col = o.tint
			}
			ic := ui.Icon(c, o.icon).Size(11, 11).Shrink(0).TextColor(col)
			if o.spin {
				g4Spin(b, ic)
			}
		}
		t := ui.Text(c, o.label).FontSize(mgTextLabel).LineHeight(1.43).FontWeight(500).TextColor(fg).MaxLines(1)
		if o.mono {
			t.Font(theme.FontMono)
		}
	})
}

// popAlpha is --pop-bg's opacity: frosted, over BackdropBlur(24).
func popAlpha(p *theme.Palette) float32 {
	if p.Dark {
		return 0.96
	}
	return 0.94
}

// lineSoft is --line-2: the rule between rows in a list.
func lineSoft(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#2c2c32")
	}
	return ui.Hex("#ececf0")
}

// sbOnLook is Magpie's open page in the sidebar: --card on the sidebar's
// --bg. Dark lifts it by --seg-edge (a top light and a 1px fall); light has
// no shadow at all, only a hairline ring round the white.
func sbOnLook(row ui.Element, p *theme.Palette) {
	row.Background(p.SidebarAccent)
	if p.Dark {
		row.InsetShadow(0, 0.5, 0, 0, ui.RGBA(255, 255, 255, 0.08)).FloatShadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.3))
		return
	}
	row.Shadow(0, 0, 0, 1, ui.RGBA(0, 0, 0, 0.07))
}

// sbSideOnLook marks the side chat row currently open in the right-dock Side
// chat tab while its parent stays active in the main pane (Discord: 南京最清纯).
// A monochrome tint plus hairline ring keeps it visibly selected and distinct
// from the parent row without competing for the list's single sliding pill.
func sbSideOnLook(row ui.Element, p *theme.Palette) {
	if p.Dark {
		row.Background(p.Foreground.Alpha(0.06)).Shadow(0, 0, 0, 1, p.Foreground.Alpha(0.14))
		return
	}
	row.Background(p.Foreground.Alpha(0.05)).Shadow(0, 0, 0, 1, p.Foreground.Alpha(0.11))
}

// sbHoverFill is a sidebar row under the pointer: --pill on --bg.
func sbHoverFill(p *theme.Palette) ui.Color { return p.Muted }

// sbRowWeight: the open page's name at 500, the rest at 400.
func sbRowWeight(active bool) int {
	if active {
		return 500
	}
	return 400
}

// mgCtlFg is --ctl-fg: a control's quiet words (a text button, the other
// views of a switch), darker than --muted.
func mgCtlFg(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#a1a1aa")
	}
	return ui.Hex("#63636b")
}
