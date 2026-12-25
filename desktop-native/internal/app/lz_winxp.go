package app

import (
	"image"
	"image/color"
	"strconv"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// lzXPTiles are lzXPTileSrc drawn as Chrome draws them at 2x, and their
// blurred-window variants. The SVGs are rows of 1-unit strokes on a 21
// grid with shape-rendering: crispEdges, which mygo would antialias into
// seams; they are rasterized here instead, a cell per unit, to 36 pixels
// (18 DIPs at 2x) by nearest cell, as crisp edges snap. [data-win98-blurred]
// puts filter: saturate(0.35) brightness(1.12) on the tiles, which mygo
// has no filter for: the blurred variants filter the cells' colors.
var lzXPTiles = sync.OnceValue(func() map[[3]string]*ui.Bitmap {
	m := map[[3]string]*ui.Bitmap{}
	for k, src := range lzXPTileSrc {
		grid := lzXPGrid(src)
		m[[3]string{k[0], k[1], ""}] = lzXPBitmap(grid, false)
		m[[3]string{k[0], k[1], "blurred"}] = lzXPBitmap(grid, true)
	}
	return m
})

var (
	lzXPPathRe = lazyre.New(`<path stroke='(#[0-9a-fA-F]+)' d='([^']*)'`)
	lzXPCmdRe  = lazyre.New(`([MmHh])\s*(-?\d+)(?:\s+(-?\d+))?`)
)

// lzXPGrid paints an XP.css tile's strokes (M, m and h only) into its
// 21×21 cells.
func lzXPGrid(src string) *[21][21]ui.Color {
	var g [21][21]ui.Color
	for _, pm := range lzXPPathRe.FindAllStringSubmatch(src, -1) {
		col := ui.Hex(pm[1])
		x, y := 0, 0
		for _, cm := range lzXPCmdRe.FindAllStringSubmatch(pm[2], -1) {
			a, _ := strconv.Atoi(cm[2])
			b, _ := strconv.Atoi(cm[3])
			switch cm[1] {
			case "M":
				x, y = a, b
			case "m":
				x, y = x+a, y+b
			case "h", "H":
				to := x + a
				if cm[1] == "H" {
					to = a
				}
				for cx := min(x, to); cx < max(x, to); cx++ {
					if cx >= 0 && cx < 21 && y >= 0 && y < 21 {
						g[y][cx] = col
					}
				}
				x = to
			}
		}
	}
	return &g
}

// lzXPBitmap scales a grid to 36×36 by nearest cell.
func lzXPBitmap(g *[21][21]ui.Color, blurred bool) *ui.Bitmap {
	const n = 36
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for py := 0; py < n; py++ {
		for px := 0; px < n; px++ {
			c := g[(py*21)/n][(px*21)/n]
			if c.A == 0 {
				continue
			}
			if blurred {
				c = lzXPBlur(c)
			}
			img.SetNRGBA(px, py, color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
		}
	}
	return ui.NewBitmap(img)
}

// lzXPBlur is filter: saturate(0.35) brightness(1.12) on c.
func lzXPBlur(c ui.Color) ui.Color {
	c = wxSaturate(c, 0.35)
	br := func(v uint8) uint8 { return uint8(min(255, float32(v)*1.12+0.5)) }
	return ui.RGBA(br(c.R), br(c.G), br(c.B), float32(c.A)/255)
}

// lzXPButton skins b as the WinXP theme's .win98-window-controls button
// (winxp.css): an 18px tile that is XP.css's 21px SVG scaled down, its
// borders, gradient and glyph baked in, one per state; the close keeps
// background-color #0050ee under its tile. ok is false for the other
// retro themes. which is "min", "max" or "close".
func lzXPButton(c *ui.Context, b ui.Element, name, which string, hovered, down, blurred bool) (ok bool) {
	if name != "winxp" {
		return false
	}
	state := "normal"
	switch {
	case down:
		state = "down"
	case hovered:
		state = "hover"
	}
	variant := ""
	if blurred {
		variant = "blurred"
	}
	tile := lzXPTiles()[[3]string{which, state, variant}]
	b.Size(18, 18).Background(ui.Color{}).Margin(0, 0, 0, 2).Padding(0).ForceRadius(3) // z6: radius 3
	if which == "close" {
		bg := ui.Hex("#0050ee")
		if blurred {
			bg = lzXPBlur(bg)
		}
		b.Background(bg)
	}
	b.Children(func() { ui.Image(c, tile).Size(18, 18) })
	return true
}
