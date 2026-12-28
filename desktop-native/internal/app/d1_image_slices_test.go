package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

// image-slices.test.ts (ecab774a).
func TestD1PlanImageSlices(t *testing.T) {
	eq := func(got []d1ImageSlice, want ...d1ImageSlice) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		}
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.01 }
	eq(d1PlanImageSlices(4032, 3024), d1ImageSlice{SW: 4032, SH: 3024, Width: 2000, Height: 1500})
	// A phone's screenshot stays readable: at 1024 it was 473 wide.
	eq(d1PlanImageSlices(1170, 2532), d1ImageSlice{SW: 1170, SH: 2532, Width: 924, Height: 2000})
	eq(d1PlanImageSlices(800, 600), d1ImageSlice{SW: 800, SH: 600, Width: 800, Height: 600})

	s := d1PlanImageSlices(1170, 10000)
	if len(s) < 2 || s[0].SY != 0 || !near(s[len(s)-1].SY+s[len(s)-1].SH, 10000) {
		t.Fatalf("long screenshot: %+v", s)
	}
	for i, x := range s {
		if x.Width != 1024 || x.Height != 1536 || x.SX != 0 || x.SW != 1170 {
			t.Fatalf("slice %d: %+v", i, x)
		}
		if i > 0 && !(x.SY < s[i-1].SY+s[i-1].SH) {
			t.Fatalf("slices %d/%d do not overlap", i-1, i)
		}
	}

	s = d1PlanImageSlices(9000, 800)
	if len(s) < 2 || !near(s[len(s)-1].SX+s[len(s)-1].SW, 9000) {
		t.Fatalf("panorama: %+v", s)
	}
	for _, x := range s {
		if x.Height != 800 || x.Width != 1536 || x.SY != 0 {
			t.Fatalf("panorama slice %+v", x)
		}
	}

	s = d1PlanImageSlices(1080, 60000)
	if len(s) != 8 || !near(s[7].SY+s[7].SH, 60000) || s[0].Width >= 1024 {
		t.Fatalf("very long: %+v", s)
	}

	if len(d1PlanImageSlices(1000, 1400)) != 1 {
		t.Fatal("moderately tall image sliced")
	}
	eq(d1PlanImageSlices(600, 1400), d1ImageSlice{SW: 600, SH: 1400, Width: 600, Height: 1400})
	// A wide strip no longer than 2048 (a screenshot of the composer) goes
	// whole: its two slices were nearly the same picture (Discord: humorce).
	eq(d1PlanImageSlices(1600, 200), d1ImageSlice{SW: 1600, SH: 200, Width: 1600, Height: 200})
	eq(d1PlanImageSlices(400, 2000), d1ImageSlice{SW: 400, SH: 2000, Width: 400, Height: 2000})
	// So does a strip of a window on a 2x screen: cut, its left and right
	// halves went out as two pictures (Discord: xiaoyumuxi).
	eq(d1PlanImageSlices(2880, 300), d1ImageSlice{SW: 2880, SH: 300, Width: 2000, Height: 208})
	eq(d1PlanImageSlices(4000, 1000), d1ImageSlice{SW: 4000, SH: 1000, Width: 2000, Height: 500})
	// Whole, these would keep less than half their size: still cut.
	for _, size := range [][2]int{{4001, 1000}, {5120, 1440}, {300, 4000}, {1170, 3000}} {
		if s := d1PlanImageSlices(size[0], size[1]); len(s) < 2 {
			t.Fatalf("%v goes whole: %+v", size, s)
		}
	}
	if d1SliceName("shot.png", 1, 3, "image/jpeg") != "shot (2 of 3).jpg" || d1SliceName(".png", 0, 2, "") != "image (1 of 2).jpg" || d1SliceName("logo.png", 0, 2, "image/png") != "logo (1 of 2).png" {
		t.Fatal("slice names")
	}
}

func TestD1CompressSlices(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 4000))
	for y := 0; y < 4000; y++ {
		for x := 0; x < 300; x++ {
			img.Set(x, y, color.RGBA{uint8(y / 16), 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	parts, err := d1CompressSlices(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := d1PlanImageSlices(300, 4000)
	if len(parts) != len(want) || len(parts) < 2 {
		t.Fatalf("%d parts, plan %d", len(parts), len(want))
	}
	for i, p := range parts {
		got, _, err := image.Decode(bytes.NewReader(p.Data))
		if err != nil {
			t.Fatal(err)
		}
		if b := got.Bounds(); b.Dx() != want[i].Width || b.Dy() != want[i].Height {
			t.Fatalf("part %d is %v, want %dx%d", i, b, want[i].Width, want[i].Height)
		}
		if p.Thumb == nil {
			t.Fatalf("part %d has no thumb", i)
		}
	}
}

// A transparent PNG keeps its alpha (Discord: Percy: it came back a JPEG,
// black where it was clear); an opaque one is still a JPEG.
func TestD1CompressSlicesKeepsTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1995, 849))
	for y := 300; y < 500; y++ {
		for x := 800; x < 1200; x++ {
			img.Set(x, y, color.NRGBA{200, 30, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	parts, err := d1CompressSlices(buf.Bytes())
	if err != nil || len(parts) != 1 {
		t.Fatalf("%d parts, %v", len(parts), err)
	}
	if parts[0].MediaType != "image/png" {
		t.Fatalf("transparent image sent as %s", parts[0].MediaType)
	}
	got, format, err := image.Decode(bytes.NewReader(parts[0].Data))
	if err != nil || format != "png" {
		t.Fatalf("decoded %q, %v", format, err)
	}
	if b := got.Bounds(); b.Dx() != 1995 {
		t.Fatalf("size %v, want all 1995 of it", b)
	}
	if _, _, _, a := got.At(5, 5).RGBA(); a != 0 {
		t.Fatalf("corner alpha %d, want clear", a)
	}
	if r, _, _, a := got.At(1000, 400).RGBA(); a != 0xffff || r>>8 < 190 {
		t.Fatalf("middle r=%d a=%d, want opaque red", r>>8, a)
	}

	opaque := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 0xff
	}
	buf.Reset()
	if err := png.Encode(&buf, opaque); err != nil {
		t.Fatal(err)
	}
	parts, err = d1CompressSlices(buf.Bytes())
	if err != nil || parts[0].MediaType != "image/jpeg" {
		t.Fatalf("opaque image: %v %v", parts, err)
	}
}

// A part a provider would refuse for its weight is drawn smaller: noise
// with a clear corner is a PNG no compression helps.
func TestD1CompressSlicesKeepsUnderTheByteLimit(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1500, 1200))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = byte(seed >> 24)
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	parts, err := d1CompressSlices(buf.Bytes())
	if err != nil || len(parts) != 1 || parts[0].MediaType != "image/png" {
		t.Fatalf("%d parts, %v", len(parts), err)
	}
	if n := len(parts[0].Data); n > d1ImageBytes || n < d1ImageBytes/4 {
		t.Fatalf("%d bytes", n)
	}
}
