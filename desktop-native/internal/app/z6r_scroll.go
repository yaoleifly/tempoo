package app

import (
	"runtime"

	"github.com/egoist/mygo/ui"
)

// z6rBar is a retro theme's scroll bar colours: win98.css, winxp.css and
// longhorn.css set --scrollbar-thumb and --scrollbar-track, which
// Chromium 151 paints as scrollbar-color (the ::-webkit-scrollbar rules
// under them no longer apply). hot is the thumb, or a live arrow, under
// the pointer or held, as Chromium shades the thumb colour (measured on
// windows-pc and ubuntu-wsl, z6-out/retro/r5/sb).
type z6rBar struct{ thumb, track, hot ui.Color }

var z6rBars = map[string]z6rBar{
	"win98":         {ui.Hex("#c0c0c0"), ui.Hex("#efefef"), ui.Hex("#89898a")},
	"winxp":         {ui.Hex("#c7d8f6"), ui.Hex("#f2f4f8"), ui.Hex("#838da1")},
	"longhorn":      {ui.Hex("#d3ddf0"), ui.Hex("#f5f8fd"), ui.Hex("#8a909d")},
	"longhorn-dark": {ui.Hex("#34343d"), ui.Hex("#1d1d21"), ui.Hex("#68686f")},
	"qq2006":        {ui.Hex("#8bb6e6"), ui.Hex("#eef6ff"), ui.Hex("#4d82be")},
}

// z6rScrollUI gives the retro theme name's window theme its scroll bars:
// on Windows and Linux classic ones, a 10px gutter the content wraps
// beside, filled with the track colour, an arrow at each end and a 6px
// thumb; on macOS overlay ones, a 6px thumb 1px from the edge that, with
// the pointer on the bar, grows to 9px 2px in over a 14px band of the
// track colour.
func z6rScrollUI(name string, t *ui.Theme) {
	c, ok := z6rBars[name]
	if !ok || t == nil {
		return
	}
	t.Scrollbar = c.thumb
	if z6Classic() {
		t.ScrollbarGutter = z6cbGutter
	}
	t.ScrollbarPainter = z6rPainters[name]
}

// z6rPainter paints a retro theme's bars, one per theme so that a theme
// built anew compares equal.
type z6rPainter struct{ c z6rBar }

var z6rPainters = func() map[string]*z6rPainter {
	m := map[string]*z6rPainter{}
	for name, c := range z6rBars {
		m[name] = &z6rPainter{c}
	}
	return m
}()

func (r *z6rPainter) PaintScrollbar(p *ui.Painter, b ui.ScrollbarParts) {
	if z6Classic() {
		z6rClassicBar(p, b, r.c)
		return
	}
	z6rOverlayBar(p, b, r.c)
}

// z6rClassicBar paints a classic bar's gutter, arrows and thumb.
func z6rClassicBar(p *ui.Painter, b ui.ScrollbarParts, c z6rBar) {
	p.Fill(b.Track, c.track, 0)
	thumb := c.thumb
	if b.ThumbHot {
		thumb = c.hot
	}
	p.Fill(b.Thumb, thumb, z6cbThumbW/2)
	apex := float32(2.5)
	if runtime.GOOS == "linux" {
		apex = 3.5
	}
	arrow := func(r ui.Rect, live, hot, down, otherDown bool, dir int) {
		col := c.thumb
		if live && (down || hot && !otherDown && !b.Dragging) {
			col = c.hot
		}
		if b.Horizontal {
			z6rTriangleH(p, r, apex, dir, col)
			return
		}
		z6cbTriangle(p, r.X+r.W/2, r.Y, r.H, apex, dir, col)
	}
	arrow(b.Back, b.BackLive, b.BackHot, b.BackDown, b.ForwardDown, -1)
	arrow(b.Forward, b.ForwardLive, b.ForwardHot, b.ForwardDown, b.BackDown, 1)
}

// z6rTriangleH is z6cbTriangle on its side: an arrow pointing left (dir
// −1, at the left of r) or right, one device column at a time.
func z6rTriangleH(p *ui.Painter, r ui.Rect, apex float32, dir int, c ui.Color) {
	const base, half = 7, z6cbThumbW / 2
	col := 1 / max(p.Scale(), 1)
	cy := r.Y + r.H/2
	for d := apex; d < base; d += col {
		w := half * (d + col/2 - apex) / (base - apex)
		x := r.X + d
		if dir > 0 {
			x = r.X + r.W - d - col
		}
		p.Fill(ui.Rect{X: x, Y: cy - w, W: col, H: 2 * w}, c, 0)
	}
}

// z6rOverlayBar paints a macOS overlay bar: the resting thumb, or with
// the pointer on the bar or the thumb dragged, the wide thumb over its
// band of track.
func z6rOverlayBar(p *ui.Painter, b ui.ScrollbarParts, c z6rBar) {
	w, in := float32(hdtBarW), float32(hdtBarInset)
	wide := b.Hovered || b.Dragging
	if wide {
		w, in = hdtBarWideW, hdtBarWideIn
	}
	thumb := c.thumb.Alpha(b.Alpha)
	if b.Horizontal {
		edge := b.Track.Y + b.Track.H
		if wide {
			p.Fill(ui.Rect{X: b.Track.X, Y: edge - 14, W: b.Track.W, H: 14}, c.track.Alpha(b.Alpha), 0)
		}
		p.Fill(ui.Rect{X: b.Thumb.X, Y: edge - in - w, W: b.Thumb.W, H: w}, thumb, w/2)
		return
	}
	edge := b.Track.X + b.Track.W
	if wide {
		p.Fill(ui.Rect{X: edge - 14, Y: b.Track.Y, W: 14, H: b.Track.H}, c.track.Alpha(b.Alpha), 0)
	}
	p.Fill(ui.Rect{X: edge - in - w, Y: b.Thumb.Y, W: w, H: b.Thumb.H}, thumb, w/2)
}
