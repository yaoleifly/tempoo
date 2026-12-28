package app

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The composer's resize handle, hovered, is tinted inside the card's
// rounded corners: it was a square bar that stuck out of both of them.
func TestComposerGripKeepsToTheCorners(t *testing.T) {
	const width = 1180
	for _, dark := range []bool{false, true} {
		a, tt := narrowApp(t, width, false)
		tt.SetDark(dark)
		tt.SetScale(2)
		narrowSettle(tt)
		tt.Move(1, 1)
		narrowSettle(tt)
		before := cloneRGBA(tt.Image())
		g := w4Grips[a].rect
		if g.W < 100 || g.H < 4 {
			t.Fatalf("grip box %+v", g)
		}
		tt.Move(g.X+g.W/2, g.Y+g.H/2)
		tt.Advance(300 * time.Millisecond)
		narrowSettle(tt)
		img := tt.Image()
		if dir := os.Getenv("ALMA_GRIP_SHOTS"); dir != "" {
			name := "grip-light.png"
			if dark {
				name = "grip-dark.png"
			}
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		sc := float32(img.Bounds().Dx()) / width
		tinted := func(x, y float32) bool { // a tenth of a grey: fainter than pixelDiffers asks for
			b, n := before.RGBAAt(int(x*sc), int(y*sc)), img.RGBAAt(int(x*sc), int(y*sc))
			return max(b.R, n.R)-min(b.R, n.R) > 3
		}

		if !tinted(g.X+g.W/2, g.Y+g.H/2) {
			t.Fatalf("dark %v: the hovered handle has no tint", dark)
		}
		const r = 18.875 - 1 // the card's radius inside its border
		for d := float32(.25); d < g.H; d += .5 {
			// How far in the card's edge is, d below its top: outside, the
			// row's lower edge counts, and a pixel or two of antialiasing.
			edge := func(d float32) float32 { return float32(r - math.Sqrt(r*r-math.Pow(float64(r-d), 2))) }
			for x := float32(.25); x < edge(d+.5)-1.5; x += .5 {
				if tinted(g.X+x, g.Y+d) || tinted(g.X+g.W-x, g.Y+d) {
					t.Fatalf("dark %v: tint outside the corner, %.2f in and %.2f down (the edge is %.2f in)", dark, x, d, edge(d))
				}
			}
			if x := edge(d) + 3; !tinted(g.X+x, g.Y+d) || !tinted(g.X+g.W-x, g.Y+d) {
				t.Errorf("dark %v: no tint inside the corner, %.2f in and %.2f down", dark, x, d)
			}
		}
	}
}

// Below attachments the card's sides are straight, and the handle's tint
// reaches both of them.
func TestComposerGripBelowAttachmentsIsFullWidth(t *testing.T) {
	const width = 1180
	a, tt := narrowApp(t, width, false)
	a.cmp.atts = map[string][]*cmpAtt{"t1": {{name: "notes.txt"}}}
	tt.SetScale(2)
	narrowSettle(tt)
	tt.Move(1, 1)
	narrowSettle(tt)
	if !tt.HasText("notes.txt") {
		t.Fatalf("no attachment in %q", tt.Texts())
	}
	before := cloneRGBA(tt.Image())
	g := w4Grips[a].rect
	tt.Move(g.X+g.W/2, g.Y+g.H/2)
	narrowSettle(tt)
	img := tt.Image()
	sc := float32(img.Bounds().Dx()) / width
	for _, x := range []float32{g.X + 1, g.X + g.W/2, g.X + g.W - 1} {
		px, py := int(x*sc), int((g.Y+g.H/2)*sc)
		if before.RGBAAt(px, py) == img.RGBAAt(px, py) {
			t.Errorf("no tint at x %.1f of the handle %+v", x, g)
		}
	}
}
