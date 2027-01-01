package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Herdr sidebar in Magpie's side-nav language (magpie
// internal/gui/assets/app.css .nav-gl, .nav-sub, .nav-hl): quiet 11px
// group labels, one-line rows in --ctl-fg with the open one at --fg 500 on
// .nav-hl's wash, a trailing time in --muted, and no filled chips. The
// retro looks keep their own (w3On).

// hdsSubFs is a row's trailing words and a group's count: .nav-sub em.
func hdsSubFs() float32 { return w3Num(mgTextLabel, 11.5) }

// hdsPick is modern under the modern looks, retro under a retro one.
func hdsPick(modern, retro ui.Color) ui.Color {
	if w3On() {
		return retro
	}
	return modern
}

// hdsGroupLabel is .nav-gl: 11px at 500, --muted. Hovered (a
// fold's header) it reads in --ctl-fg.
func hdsGroupLabel(c *ui.Context, p *theme.Palette, label string, col ui.Color) ui.Element {
	return mgLabelText(c, p, label).
		TextColor(col).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
}
