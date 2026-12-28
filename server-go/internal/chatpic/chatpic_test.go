package chatpic

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// screen is a picture like a screenshot: flat ground, lines of "text", and a
// photo's noise in one corner, so that it weighs what a real one does.
func screen(w, h int, alpha uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	seed := uint32(7)
	for y := range h {
		for x := range w {
			c := color.NRGBA{250, 250, 252, alpha}
			seed = seed*1664525 + 1013904223
			switch {
			case x > w/2 && y > h/2:
				c = color.NRGBA{uint8(seed >> 24), uint8(x * 255 / w), uint8(y * 255 / h), alpha}
			case y%24 < 14 && seed>>30 == 0:
				c = color.NRGBA{40, 40, 46, alpha}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func pngOf(t testing.TB, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegOf(t testing.TB, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestLong(t *testing.T) {
	for _, c := range []struct{ w, h, tall, want int }{
		{2880, 1800, 780, 1248},  // a Mac's screen
		{1800, 2880, 780, 1200},  // taller than wide: the least
		{3000, 3000, 1600, 1600}, // square
		{9000, 1000, 780, 2800},  // a strip stops at the widest
		{1179, 9000, 780, 2381},  // a scrolled page, its top shown 0.4 wide
		{1000, 20000, 780, 4096}, // and a very long one
	} {
		if got := Long(c.w, c.h, c.tall); got != c.want {
			t.Errorf("Long(%d, %d, %d) = %d, want %d", c.w, c.h, c.tall, got, c.want)
		}
	}
}

func TestMakeScreenshot(t *testing.T) {
	raw := pngOf(t, screen(2880, 1800, 255))
	body, kind := Make(raw, 780)
	if kind != kindJPEG || len(body)*3 > len(raw)*2 {
		t.Fatalf("%s of %d bytes from %d", kind, len(body), len(raw))
	}
	img, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil || img.Bounds().Dx() != 1248 || img.Bounds().Dy() != 780 {
		t.Fatal(err, img.Bounds())
	}
	if r, g, b, _ := img.At(10, 7).RGBA(); r>>8 < 180 || g>>8 < 180 || b>>8 < 180 {
		t.Errorf("the ground came out as %d %d %d", r>>8, g>>8, b>>8)
	}
}

func TestMakeKeepsSeeThrough(t *testing.T) {
	body, kind := Make(pngOf(t, screen(2400, 2400, 128)), 780)
	if kind != kindPNG {
		t.Fatalf("a see-through picture became %q", kind)
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(600, 600).RGBA(); a>>8 != 128 {
		t.Errorf("alpha %d, want 128", a>>8)
	}
}

func TestMakeLeavesAlone(t *testing.T) {
	moving := pngOf(t, screen(2400, 1500, 255))
	chunk := append([]byte("acTL"), 0, 0, 0, 2, 0, 0, 0, 0)
	whole := binary.BigEndian.AppendUint32(nil, 8)
	whole = binary.BigEndian.AppendUint32(append(whole, chunk...), crc32.ChecksumIEEE(chunk))
	moving = slices.Insert(moving, 33, whole...)
	for name, raw := range map[string][]byte{
		"small on screen": pngOf(t, screen(1200, 700, 255)),
		"moving png":      moving,
		"gif":             append([]byte("GIF89a"), make([]byte, 200)...),
		"not a picture":   bytes.Repeat([]byte("text "), 100),
		"cut short":       pngOf(t, screen(2400, 1500, 255))[:9000],
		"empty":           nil,
	} {
		if body, kind := Make(raw, 780); body != nil || kind != "" {
			t.Errorf("%s: made %s of %d bytes", name, kind, len(body))
		}
	}
}

// A phone's photo lies on its side and says so: its copy stands.
func TestMakeTurns(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3200, 2400))
	for y := range 2400 {
		for x := range 3200 {
			c := color.RGBA{uint8(x * y), uint8(x ^ y), 30, 255}
			if x < 1600 {
				c = color.RGBA{230, uint8((x*7 + y*13) % 25), 20, 255} // its left half is red
			}
			img.SetRGBA(x, y, c)
		}
	}
	raw := jpegOf(t, img)
	exif := append([]byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01"), 0, 6, 0, 0, 0, 0, 0, 0)
	seg := append([]byte{0xff, 0xe1}, binary.BigEndian.AppendUint16(nil, uint16(len(exif)+2))...)
	raw = slices.Insert(raw, 2, append(seg, exif...)...)
	body, _ := Make(raw, 1300)
	if body == nil {
		t.Fatal("no copy")
	}
	got, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil || got.Bounds().Dx() >= got.Bounds().Dy() {
		t.Fatal("the copy still lies on its side", err)
	}
	// Turned a quarter to the right, the left half is the top one... of a
	// picture whose bottom was its left: orientation 6.
	if r, g, _, _ := got.At(got.Bounds().Dx()/2, 100).RGBA(); r>>8 < 200 || g>>8 > 60 {
		t.Errorf("the top is %d %d, want red", r>>8, g>>8)
	}
}

// The colours of a Mac's screenshot are its display's: the copy says so too.
func TestMakeKeepsColours(t *testing.T) {
	icc := make([]byte, 90000) // more than one part of a JPEG holds
	for i := range icc {
		icc[i] = byte(i * i >> 3)
	}
	copy(icc[16:], "RGB ")
	flat := pngOf(t, screen(2880, 1800, 255))
	raw := withProfile(slices.Clone(flat), kindPNG, icc)
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatal("the test's own picture:", err)
	}
	body, kind := Make(raw, 780)
	if kind != kindJPEG {
		t.Fatal(kind)
	}
	if got, _ := lookJPEG(body); !bytes.Equal(got, icc) {
		t.Errorf("profile of %d bytes, want %d", len(got), len(icc))
	}
	if _, err := jpeg.Decode(bytes.NewReader(body)); err != nil {
		t.Error(err)
	}
	copy(icc[16:], "GRAY")
	body, _ = Make(withProfile(slices.Clone(flat), kindPNG, icc), 780)
	if got, _ := lookJPEG(body); body == nil || got != nil {
		t.Error("a grey profile went along")
	}
}

// Every pixel of the copy is the mean of what it covers, and the whole
// picture's mean stays.
func TestShrinkMeans(t *testing.T) {
	src := image.NewRGBA(image.Rect(3, 5, 3+700, 5+500))
	seed := uint32(1)
	for i := range src.Pix {
		seed = seed*1664525 + 1013904223
		src.Pix[i] = uint8(seed >> 24)
		if i%4 == 3 {
			src.Pix[i] = 255
		}
	}
	mean := func(img *image.RGBA) float64 {
		var sum float64
		for i := 0; i < len(img.Pix); i += 4 {
			sum += float64(img.Pix[i])
		}
		return sum / float64(len(img.Pix)/4)
	}
	for _, to := range [][2]int{{350, 250}, {299, 213}, {699, 499}, {700, 500}, {1, 1}, {123, 500}} {
		got := shrink(src, to[0], to[1])
		if got.Rect.Dx() != to[0] || got.Rect.Dy() != to[1] || !got.Opaque() {
			t.Fatal(to, got.Rect, got.Opaque())
		}
		if a, b := mean(src), mean(got); a-b > 1 || b-a > 1 {
			t.Errorf("%v: mean %.2f, was %.2f", to, b, a)
		}
	}
	half := shrink(src, 350, 250)
	want := (int(src.Pix[0]) + int(src.Pix[4]) + int(src.Pix[src.Stride]) + int(src.Pix[src.Stride+4]) + 2) / 4
	if d := int(half.Pix[0]) - want; d < -1 || d > 1 {
		t.Errorf("first pixel %d, want %d", half.Pix[0], want)
	}
}

func TestServe(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(file, pngOf(t, screen(2880, 1800, 255)), 0o600); err != nil {
		t.Fatal(err)
	}
	ask := func(method, url string, head ...string) (*httptest.ResponseRecorder, bool) {
		r := httptest.NewRequest(method, url, nil)
		for i := 0; i+1 < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		w := httptest.NewRecorder()
		return w, Serve(w, r, file, "private, max-age=5")
	}
	w, ok := ask("GET", "/x.png?preview=780")
	if !ok || w.Code != http.StatusOK || w.Header().Get(Header) != HeaderSmall ||
		w.Header().Get("Content-Type") != kindJPEG || w.Header().Get("Cache-Control") != "private, max-age=5" {
		t.Fatal(ok, w.Code, w.Header())
	}
	for _, c := range [][]string{
		{"GET", "/x.png"}, {"GET", "/x.png?preview=0"}, {"GET", "/x.png?preview=99999"}, {"GET", "/x.png?preview=a"},
		{"HEAD", "/x.png?preview=780"},
		{"GET", "/x.png?preview=780", "Range", "bytes=0-1"},
		{"GET", "/x.png?preview=780", "If-None-Match", "x"},
	} {
		if w, ok := ask(c[0], c[1], c[2:]...); ok || len(w.Header()) > 0 || w.Body.Len() > 0 {
			t.Errorf("%v was answered with a copy", c)
		}
	}
}

func BenchmarkMake(b *testing.B) {
	raw := pngOf(b, screen(2880, 1800, 255))
	b.ReportAllocs()
	for b.Loop() {
		Make(raw, 780)
	}
}
