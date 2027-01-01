package app

// z6r: the retro themes' slider (win98.css "Slider", winxp.css's
// override): 98.css's 2px etched line track, no range, and the 11×21
// thumb SVG, 98's pointed silver one or XP's green-edged one. Longhorn
// has no override, so it takes 98's.

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// z6rSlider is the shadcn Slider under a retro theme: the root takes the
// 2px track's height, the thumb centred on it as Radix's absolutely
// placed thumb is, kept in bounds (its centre from 5.5 to W−5.5). label
// names it for assistive technology when set. It reports the new value,
// rounded to the step's precision as Radix does, and whether it changed.
func z6rSlider(c *ui.Context, value, lo, hi, step float64, label string) (float64, bool) {
	v := value
	out, changed := value, false
	ui.Box(c).Height(2).FillWidth().Children(func() {
		s := ui.SliderBase(c, &v, lo, hi).Step(step).Absolute().Left(0).Right(0).Top(-9.5).Height(21)
		if label != "" {
			s.Label(label)
		}
		w := s.Bounds().W
		pct := float32(0)
		if hi > lo {
			pct = float32((min(hi, max(lo, v)) - lo) / (hi - lo))
		}
		cx := pct*w + 5.5*(1-2*pct)
		s.Draw(func(pt *ui.Painter, r ui.Rect) {
			z6rSliderTrack(pt, ui.Rect{X: r.X, Y: r.Y + 9.5, W: r.W, H: 2})
		})
		thumb := z6rThumb98
		if w3Cur.name == "winxp" {
			thumb = z6rThumbXP
		}
		s.Children(func() {
			ui.Icon(c, thumb).Absolute().Left(cx-5.5).Top(0).Size(11, 21)
		})
		if s.Changed() {
			if step > 0 {
				d := 0
				ss := strconv.FormatFloat(step, 'f', -1, 64)
				if i := strings.IndexByte(ss, '.'); i >= 0 {
					d = len(ss) - i - 1
				}
				m := math.Pow(10, float64(d))
				v = math.Round(lo*m+math.Round((v-lo)/step)*step*m) / m
			}
			if v != value {
				out, changed = v, true
			}
		}
	})
	return out, changed
}

// z6rSliderTrack paints [data-slot='slider-track'] in r (border-box, 2px
// tall): the fill over its bottom and right borders, and the box-shadow
// list, whose first shadow wins where they overlap: the top row and left
// column dark, the right column and bottom row white.
func z6rSliderTrack(pt *ui.Painter, r ui.Rect) {
	fill, edge, dark := ui.Hex("#000000"), ui.Hex("#808080"), ui.Hex("#a9a9a9")
	if w3Cur.name == "winxp" {
		fill, edge, dark = ui.Hex("#ecebe4"), ui.Hex("#f3f2ea"), ui.Hex("#9d9c99")
	} else if qq2006On() {
		fill, edge, dark = ui.Hex("#2874d4"), ui.Hex("#cde0f5"), ui.Hex("#5b89bf")
	}
	white := ui.Hex("#ffffff")
	pt.Fill(ui.Rect{X: r.X - 1, Y: r.Y - 1, W: r.W + 2, H: 1}, dark, 0)
	pt.Fill(ui.Rect{X: r.X - 1, Y: r.Y, W: 1, H: r.H}, dark, 0)
	pt.Fill(ui.Rect{X: r.X + r.W, Y: r.Y, W: 1, H: r.H}, white, 0)
	pt.Fill(ui.Rect{X: r.X - 1, Y: r.Y + r.H, W: r.W + 2, H: 1}, white, 0)
	pt.Fill(r, edge, 0)
	pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W - 1, H: r.H - 1}, fill, 0)
}
