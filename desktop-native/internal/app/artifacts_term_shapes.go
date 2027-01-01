package app

// Prompt separators (Powerline's arrows, half circles and slants, which
// starship, oh-my-posh and powerlevel10k put between two coloured
// segments) are shapes, not letters (X: @OipsAnthony):
//
//   - An arrow has the colour of the segment it ends. The contrast rule
//     (term_contrast.go) took it for text too close to its background and
//     moved its colour, so a pastel prompt's arrows came out muddy between
//     clean segments. As in xterm.js (excludeFromContrastRatioDemands),
//     the rule leaves separators, box drawing and blocks alone.
//   - A font draws the arrow at its own height and width, or, when it is
//     no Nerd Font, not at all. The ones between segments are drawn here
//     over the whole cell, as Ghostty, kitty and iTerm2 do, so they meet
//     the segments with no seam, in any font.

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// artTermIsShape: r is part of a drawing whose colour has to match its
// neighbours', not text to be read against its background.
func artTermIsShape(r rune) bool {
	return r >= 0x2500 && r <= 0x259F || // box drawing, block elements
		r >= 0xE0B0 && r <= 0xE0D7 || // Powerline's separators
		r >= 0x1FB00 && r <= 0x1FBAF // legacy computing's blocks
}

// artTermDrawsSep: r is one of the separators drawn by artTermSep.
func artTermDrawsSep(r rune) bool { return r >= 0xE0B0 && r <= 0xE0BF }

// artTermSep is one separator of a row.
type artTermSep struct {
	col int
	r   rune
	fg  ui.Color
}

// draw paints the separator over its cell, whose edges snap to the pixels
// the backgrounds beside it snap to (ui.Painter.Fill).
func (sp artTermSep) draw(p *ui.Painter, cell ui.Rect) {
	if s := p.Scale(); s > 0 {
		px := func(v float32) float32 { return float32(math.Floor(float64(v*s)+0.5)) / s }
		x0, y0, x1, y1 := px(cell.X), px(cell.Y), px(cell.X+cell.W), px(cell.Y+cell.H)
		cell = ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	l, t, r, b := cell.X, cell.Y, cell.X+cell.W, cell.Y+cell.H
	mid := (t + b) / 2
	// The half circles' cubics, across a width w from the flat side at x.
	arc := func(path *ui.Path, x, w float32) {
		const k = 0.5523 // a quarter circle's control length
		h := (b - t) / 2
		path.MoveTo(x, t).
			CubeTo(x+w*k, t, x+w, mid-h*k, x+w, mid).
			CubeTo(x+w, mid+h*k, x+w*k, b, x, b)
	}
	path := &ui.Path{}
	line := false
	switch sp.r {
	case 0xE0B0, 0xE0B1: // ▶, its outline
		path.MoveTo(l, t).LineTo(r, mid).LineTo(l, b)
		line = sp.r == 0xE0B1
	case 0xE0B2, 0xE0B3: // ◀
		path.MoveTo(r, t).LineTo(l, mid).LineTo(r, b)
		line = sp.r == 0xE0B3
	case 0xE0B4, 0xE0B5: // the right half circle
		arc(path, l, cell.W)
		line = sp.r == 0xE0B5
	case 0xE0B6, 0xE0B7: // the left one
		arc(path, r, -cell.W)
		line = sp.r == 0xE0B7
	case 0xE0B8: // ◣
		path.MoveTo(l, t).LineTo(r, b).LineTo(l, b)
	case 0xE0BA: // ◢
		path.MoveTo(r, t).LineTo(r, b).LineTo(l, b)
	case 0xE0BC: // ◤
		path.MoveTo(l, t).LineTo(r, t).LineTo(l, b)
	case 0xE0BE: // ◥
		path.MoveTo(l, t).LineTo(r, t).LineTo(r, b)
	case 0xE0B9, 0xE0BF: // ╲
		path.MoveTo(l, t).LineTo(r, b)
		line = true
	case 0xE0BB, 0xE0BD: // ╱
		path.MoveTo(r, t).LineTo(l, b)
		line = true
	default:
		return
	}
	if line {
		p.StrokePath(path, 1, sp.fg)
		return
	}
	p.FillPath(path.Close(), sp.fg)
}
