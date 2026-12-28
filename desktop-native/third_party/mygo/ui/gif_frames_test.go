package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"io"
	"testing"
	"time"
)

// movingGIF is a GIF of n frames of w×h, whose later frames cover only a
// part of it, have colors of their own and go by every disposal.
func movingGIF(t *testing.T, n, w, h int) (*gif.GIF, []byte) {
	t.Helper()
	g := &gif.GIF{Config: image.Config{Width: w, Height: h}}
	for i := range n {
		pal := color.Palette{color.Transparent, color.RGBA{uint8(40 * i), 0, 200, 255}, color.RGBA{250, uint8(30 * i), 0, 255}}
		r := image.Rect(0, 0, w, h)
		if i > 0 {
			r = image.Rect(i, i, w/2+i, h/2+i)
		}
		m := image.NewPaletted(r, pal)
		for j := range m.Pix {
			m.Pix[j] = uint8((j + i) % 3)
		}
		if i == 0 {
			for j := range m.Pix {
				m.Pix[j] = uint8(1 + j%2)
			}
		}
		g.Image = append(g.Image, m)
		g.Delay = append(g.Delay, 5*i)
		g.Disposal = append(g.Disposal, []byte{gif.DisposalNone, gif.DisposalBackground, gif.DisposalPrevious}[i%3])
	}
	g.Config.ColorModel = g.Image[0].Palette
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return g, b.Bytes()
}

// The frames unpacked one at a time are those the whole GIF unpacks to.
func TestGIFFramesOneAtATime(t *testing.T) {
	const w, h = 24, 18
	_, b := movingGIF(t, 7, w, h)
	whole, err := gif.DecodeAll(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if n := GIFFrames(b); n != 7 {
		t.Fatalf("%d frames, want 7", n)
	}
	v, err := NewGIFDecoder(b)
	if err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		pic, before := image.NewRGBA(image.Rect(0, 0, w, h)), []byte(nil)
		for i, m := range whole.Image {
			if i > 0 {
				switch last := whole.Image[i-1].Rect; whole.Disposal[i-1] {
				case gif.DisposalBackground:
					for y := last.Min.Y; y < last.Max.Y; y++ {
						for x := last.Min.X; x < last.Max.X; x++ {
							pic.Set(x, y, color.Transparent)
						}
					}
				case gif.DisposalPrevious:
					copy(pic.Pix, before)
				}
			}
			before = bytes.Clone(pic.Pix)
			for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
				for x := m.Rect.Min.X; x < m.Rect.Max.X; x++ {
					if _, _, _, a := m.At(x, y).RGBA(); a != 0 {
						pic.Set(x, y, m.At(x, y))
					}
				}
			}
			f, err := v.Next()
			if err != nil {
				t.Fatalf("round %d, frame %d: %v", round, i, err)
			}
			if !bytes.Equal(f.Image.(*image.RGBA).Pix, pic.Pix) {
				t.Fatalf("round %d: frame %d is not the one the whole GIF gives", round, i)
			}
			want := time.Duration(whole.Delay[i]) * 10 * time.Millisecond
			if whole.Delay[i] <= 1 {
				want = 100 * time.Millisecond
			}
			if f.Duration != want {
				t.Fatalf("frame %d shows for %v, want %v", i, f.Duration, want)
			}
		}
		if _, err := v.Next(); err != io.EOF {
			t.Fatalf("after the last frame: %v", err)
		}
		if err := v.Rewind(); err != nil {
			t.Fatal(err)
		}
	}
}

// A GIF cut short plays what came before the cut; what is none is none.
func TestGIFFramesCutShort(t *testing.T) {
	_, b := movingGIF(t, 6, 40, 30)
	last := 7
	for cut := len(b); cut >= 0; cut-- {
		n := GIFFrames(b[:cut])
		if n > last {
			t.Fatalf("%d bytes have %d frames, one more byte %d", cut, n, last)
		}
		last = n
		if n == 0 {
			if _, err := NewGIFDecoder(b[:cut]); err == nil {
				t.Fatalf("%d bytes made a decoder of no frames", cut)
			}
			continue
		}
		v, err := NewGIFDecoder(b[:cut])
		if err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if _, err := v.Next(); err != nil {
				t.Fatalf("%d bytes: frame %d of %d: %v", cut, i, n, err)
			}
		}
	}
	for _, s := range []string{"", "GIF89a", "\x89PNG\r\n\x1a\n0000000000000000", "GIF89a\x01\x00\x01\x00\x00\x00\x00;"} {
		if n := GIFFrames([]byte(s)); n != 0 {
			t.Fatalf("%q has %d frames", s, n)
		}
	}
}

// A GIF whose screen has no size has its frames' size.
func TestGIFFramesNoScreen(t *testing.T) {
	_, b := movingGIF(t, 3, 24, 18)
	copy(b[6:10], []byte{0, 0, 0, 0})
	v, err := NewGIFDecoder(b)
	if err != nil {
		t.Fatal(err)
	}
	f, err := v.Next()
	if err != nil {
		t.Fatal(err)
	}
	if s := f.Image.Bounds().Size(); s != (image.Point{24, 18}) {
		t.Fatalf("size %v", s)
	}
}
