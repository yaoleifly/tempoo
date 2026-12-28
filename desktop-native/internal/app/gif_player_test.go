package app

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// blinkGIF is red for 100 ms, then blue for as long.
func blinkGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	g := &gif.GIF{}
	for _, col := range []color.Color{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}} {
		g.Image = append(g.Image, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{col}))
		g.Delay = append(g.Delay, 10)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sawBoth reports whether the middle of the window shows red and, later,
// blue and red again: the GIF plays, over and over.
func sawBoth(t *testing.T, tt *ui.Tester, x, y int) {
	t.Helper()
	var seen []string
	for range 200 {
		tt.Frame()
		c := tt.Image().RGBAAt(x, y)
		now := "other"
		switch {
		case c.R > 200 && c.B < 60:
			now = "red"
		case c.B > 200 && c.R < 60:
			now = "blue"
		}
		if len(seen) == 0 || seen[len(seen)-1] != now {
			seen = append(seen, now)
		}
		if len(seen) >= 3 && seen[len(seen)-3] == "red" && seen[len(seen)-2] == "blue" && now == "red" {
			return
		}
		tt.Advance(20 * time.Millisecond)
		time.Sleep(time.Millisecond) // the frames are unpacked on a goroutine
	}
	t.Fatalf("the GIF doesn't play over and over: %q", seen)
}

// TestGIFPlaysInTheFileViewer: a .gif opened from the files is a moving
// picture, not its first frame (Discord: yimadong).
func TestGIFPlaysInTheFileViewer(t *testing.T) {
	b := blinkGIF(t, 80, 60)
	src, err := ui.DecodeImage(b)
	if err != nil {
		t.Fatal(err)
	}
	a := New()
	s := &artState{}
	s.files.view = artFileView{path: "blink.gif", kind: artKindImage, img: src, imgPlay: gifPlayer(b), imgW: 80, imgH: 60}
	tt := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Column(c).Fill().Children(func() { a.artImageView(c, p, s) })
	}, 400, 300)
	tt.Frame()
	m := tt.Image().Bounds()
	sawBoth(t, tt, m.Dx()/2, m.Dy()*6/10)
}

// TestGIFPlaysInThePictureViewer: and so is one opened on its own.
func TestGIFPlaysInThePictureViewer(t *testing.T) {
	b := blinkGIF(t, 400, 300)
	src, err := ui.DecodeImage(b)
	if err != nil {
		t.Fatal(err)
	}
	a := New()
	u := "https://example.invalid/blink.gif"
	a.gw().full[u] = &gwPic{src: src, play: gifPlayer(b), data: b, w: 400, h: 300}
	lb := &a.gw().lb
	lb.images = []api.GwImage{{ID: "img1", ThreadID: "t1", URL: u, MediaType: "image/gif"}}
	lb.scale = 1
	tt := ui.NewTester(a.gwLightboxView, 1000, 700)
	tt.Frame()
	m := tt.Image().Bounds()
	sawBoth(t, tt, m.Dx()/2, m.Dy()*38/70)
}

// TestGIFPlayerOnlyForMovingOnes: a still GIF, another picture and one too
// large to unpack over and over have no player.
func TestGIFPlayerOnlyForMovingOnes(t *testing.T) {
	var still, other bytes.Buffer
	one := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.White})
	if err := gif.Encode(&still, one, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&other, one); err != nil {
		t.Fatal(err)
	}
	huge := blinkGIF(t, 8, 8)
	copy(huge[6:10], []byte{0, 0x20, 0, 0x20}) // 8192×8192
	for name, b := range map[string][]byte{"a still GIF": still.Bytes(), "a PNG": other.Bytes(), "a huge GIF": huge, "nothing": nil} {
		if gifPlayer(b) != nil {
			t.Errorf("%s plays", name)
		}
	}
	if gifPlayer(blinkGIF(t, 8, 8)) == nil {
		t.Error("a moving GIF does not play")
	}
}
