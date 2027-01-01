package app

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Tab through the composer's toolbar: every control it lands on shows its
// whole focus ring, all four sides, none cut off by the tools row that
// clips (Discord DM: Been — "選中的按鍵形態各異").
func TestComposerToolbarFocusRingsWhole(t *testing.T) {
	_, tt := narrowApp(t, 1180, false)
	narrowSettle(tt)
	tt.Move(1, 1)
	narrowSettle(tt)
	before := cloneRGBA(tt.Image())
	want := []string{"Add files and more", "Model: " + narrowModel}
	seen := map[string]bool{}
	for i := 0; i < 40 && len(seen) < len(want); i++ {
		tt.Key(0, ui.KeyTab)
		narrowSettle(tt)
		for _, l := range want {
			if seen[l] || !tt.Focused(l) {
				continue
			}
			seen[l] = true
			r, ok := tt.Find(l)
			if !ok {
				t.Fatalf("%q not found", l)
			}
			img := tt.Image()
			sc := float32(img.Bounds().Dx()) / 1180
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			for _, s := range []struct {
				side string
				x, y float32
			}{
				{"top", cx, r.Y - 2},
				{"bottom", cx, r.Y + r.H + 2},
				{"left", r.X - 2, cy},
				{"right", r.X + r.W + 2, cy},
			} {
				px, py := int(s.x*sc), int(s.y*sc)
				if !pixelDiffers(before, img, px, py) {
					t.Errorf("%q (%+v): no focus ring on its %s side at %d,%d", l, r, s.side, px, py)
				}
			}
		}
	}
	for _, l := range want {
		if !seen[l] {
			t.Errorf("Tab never reached %q", l)
		}
	}
}

func cloneRGBA(m *image.RGBA) *image.RGBA {
	c := image.NewRGBA(m.Bounds())
	copy(c.Pix, m.Pix)
	return c
}

func pixelDiffers(a, b *image.RGBA, x, y int) bool {
	ca, cb := a.RGBAAt(x, y), b.RGBAAt(x, y)
	d := func(u, v uint8) int {
		if u > v {
			return int(u - v)
		}
		return int(v - u)
	}
	return d(ca.R, cb.R)+d(ca.G, cb.G)+d(ca.B, cb.B) > 30
}
