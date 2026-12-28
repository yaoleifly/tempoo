package routetest

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// Screenshot is a PNG the size and weight of a computer's screenshot, for
// routes that answer `preview` with a small copy of a picture (package
// chatpic).
func Screenshot(t testing.TB) []byte {
	t.Helper()
	const w, h = 1600, 1000
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	seed := uint32(7)
	for y := range h {
		for x := range w {
			seed = seed*1664525 + 1013904223
			c := color.NRGBA{250, 250, 252, 255}
			if x > w/2 {
				c = color.NRGBA{uint8(seed >> 24), uint8(x * 255 / w), uint8(y * 255 / h), 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
