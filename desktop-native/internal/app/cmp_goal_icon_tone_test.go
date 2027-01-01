package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The composer's Target (keep working) drew in the body colour beside the
// muted paperclip and folder, so it read as the one dark circle in the
// row. It now lives in the More menu, whose trigger shares their muted
// tone (measured against the title bar's muted "0 messages", whose stems
// reach full ink as the dots do; the paperclip's thin diagonals never do).
func TestCmpGoalIconTone(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a, _ := liveApp()
		tt := ui.NewTester(a.View, 1200, 700)
		tt.SetDark(dark)
		for i := 0; i < 4; i++ {
			tt.Frame()
			tt.Advance(500e6)
		}
		tt.Frame()
		goal, ok1 := tt.Find("Add files and more")
		clip, ok2 := tt.Find("0 messages")
		if !ok1 || !ok2 {
			t.Fatalf("buttons %v %v; texts: %q", ok1, ok2, tt.Texts())
		}
		img := tt.Image()
		// The most-inked pixel of each icon: the farthest from the backdrop.
		ink := func(r ui.Rect) float64 {
			bg := lum(img, int(r.X)+1, int(r.Y)+1)
			best := 0.0
			for y := int(r.Y); y < int(r.Y+r.H); y++ {
				for x := int(r.X); x < int(r.X+r.W); x++ {
					if d := abs64(lum(img, x, y) - bg); d > best {
						best = d
					}
				}
			}
			return best
		}
		g, cl := ink(goal), ink(clip)
		if abs64(g-cl) > 0.08 {
			t.Errorf("dark=%v: More ink %.2f vs muted text %.2f", dark, g, cl)
		}
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, img)
			_ = os.WriteFile(dir+map[bool]string{false: "/goal-light.png", true: "/goal-dark.png"}[dark], b.Bytes(), 0o644)
		}
	}
}

func lum(img image.Image, x, y int) float64 {
	r, g, b, _ := img.At(x, y).RGBA()
	return (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 65535
}

func abs64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
