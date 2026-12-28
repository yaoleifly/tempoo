package gallery

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// page is a long screenshot of w×h: lines of text at one pitch, each its
// own, with an empty stretch from blank[0] to blank[1].
func page(w, h int, blank [2]int) *image.RGBA {
	small := image.NewRGBA(image.Rect(0, 0, w/2, h/2))
	draw.Draw(small, small.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: small, Src: image.NewUniform(color.RGBA{30, 30, 40, 255}), Face: basicfont.Face7x13}
	for y, i := 20, 0; y < h/2; y, i = y+22, i+1 {
		if 2*y > blank[0]-30 && 2*y < blank[1]+30 {
			continue
		}
		d.Dot = fixed.P(16, y)
		text := ""
		for k := 0; len(text)*7 < w/2; k++ {
			text += fmt.Sprintf("%d ", (i*7919+k*104729+i*k*31)%99991)
		}
		d.DrawString(text)
	}
	big := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(big, big.Bounds(), small, small.Bounds(), draw.Src, nil)
	return big
}

// cut is what the desktop uploads for a long picture: d1PlanImageSlices'
// arithmetic, each part scaled on its own.
func cut(t *testing.T, src *image.RGBA, asPNG bool) (parts [][]byte, drawn, over int) {
	t.Helper()
	w, h := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	long, short := math.Max(w, h), math.Min(w, h)
	scale := math.Min(1, 1024/short)
	if most := float64(1536 + 1472*7); long*scale > most {
		scale = most / long
	}
	dl := long * scale
	n := int(math.Ceil((dl - 64) / 1472))
	across := int(math.Floor(short*scale + .5))
	for i := range n {
		start := float64(i) * (dl - 1536) / float64(n-1)
		from, span := int(math.Floor(start/scale+.5)), int(math.Floor(1536/scale+.5))
		r := image.Rect(0, from, int(w), min(int(h), from+span))
		dst := image.NewRGBA(image.Rect(0, 0, across, 1536))
		if w > h {
			r = image.Rect(from, 0, min(int(w), from+span), int(h))
			dst = image.NewRGBA(image.Rect(0, 0, 1536, across))
		}
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, r, draw.Src, nil)
		var b bytes.Buffer
		if asPNG {
			png.Encode(&b, dst)
		} else {
			jpeg.Encode(&b, dst, &jpeg.Options{Quality: 90})
		}
		parts = append(parts, b.Bytes())
	}
	return parts, int(dl + .5), 1536 - int((dl-1536)/float64(n-1)+.5)
}

func TestJoinedPictureIsTheOneThatWasCut(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w, h  int
		blank [2]int
		png   bool
	}{
		{name: "a phone's scrolled screenshot", w: 1170, h: 10000},
		{name: "two parts that share a lot", w: 1000, h: 2600},
		{name: "two parts that share a little", w: 1000, h: 2980},
		{name: "the longest", w: 1080, h: 30000},
		{name: "a wide one", w: 5200, h: 900},
		{name: "transparent", w: 900, h: 4000, png: true},
		{name: "an empty seam", w: 1000, h: 2900, blank: [2]int{1200, 1700}},
		{name: "half empty seam", w: 1000, h: 2400, blank: [2]int{900, 1150}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := page(tc.w, tc.h, tc.blank)
			raw, drawn, over := cut(t, src, tc.png)
			data := t.TempDir()
			dir := filepath.Join(data, "gallery_cache")
			os.MkdirAll(dir, 0o755)
			ext, target := "jpg", "/api/gallery/cache/joined/"
			if tc.png {
				ext = "png"
			}
			for i, b := range raw {
				name := fmt.Sprintf("part%d.%s", i, ext)
				os.WriteFile(filepath.Join(dir, name), b, 0o644)
				if i > 0 {
					target += ","
				}
				target += name
			}
			reg := router.New("")
			RegisterCache(reg, data)
			rec, err := routetest.Do(t, reg, "GET", target, "")
			if err != nil || rec.Code != 200 {
				t.Fatal(err, rec.Code)
			}
			got, _, err := image.Decode(rec.Body)
			if err != nil {
				t.Fatal(err)
			}
			size := got.Bounds().Size()
			long, across := size.Y, size.X
			if tc.w > tc.h {
				long, across = across, long
			}
			t.Logf("%d parts sharing %d: %d long, drawn %d", len(raw), over, long, drawn)
			if tc.name == "an empty seam" {
				// Where the emptiness is cut can't be seen: it may come out
				// longer, never shorter than what was on the picture.
				if long < drawn-4 || long > drawn+over {
					t.Fatalf("the picture is %d long, it was %d", long, drawn)
				}
				return
			}
			if d := long - drawn; d < -len(raw)*2 || d > len(raw)*2 {
				t.Fatalf("the picture is %d long, it was %d", long, drawn)
			}
			// And it shows what the picture showed.
			want := image.NewRGBA(got.Bounds())
			xdraw.CatmullRom.Scale(want, want.Bounds(), src, src.Bounds(), draw.Src, nil)
			sum, n := 0, 0
			for y := 0; y < size.Y; y += 3 {
				for x := 0; x < size.X; x += 3 {
					a, b := color.GrayModel.Convert(got.At(x, y)).(color.Gray).Y, color.GrayModel.Convert(want.At(x, y)).(color.Gray).Y
					sum += max(int(a)-int(b), int(b)-int(a))
					n++
				}
			}
			if mean := float64(sum) / float64(n); mean > 14 {
				t.Fatalf("it differs from the picture by %.1f a pixel", mean)
			} else {
				t.Logf("differs by %.1f a pixel", mean)
			}
		})
	}
}

func TestJoinedAsksForPartsAlone(t *testing.T) {
	for _, rel := range []string{"a.jpg", "a.jpg,b.jpg", "joined/", "joined/a.jpg", "joined/a.jpg,", "joined/a.jpg,../b.jpg",
		"joined/a.jpg,.b.jpg", "joined/a.jpg,c/b.jpg", `joined/a.jpg,c\b.jpg`, "joined/1,2,3,4,5,6,7,8,9"} {
		if got := joinedNames(rel); got != nil {
			t.Errorf("%q names %q", rel, got)
		}
	}
	// Parts that are not one picture, or are gone, are a missing file.
	data := t.TempDir()
	dir := filepath.Join(data, "gallery_cache")
	os.MkdirAll(dir, 0o755)
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	os.WriteFile(filepath.Join(dir, "a.png"), b.Bytes(), 0o644)
	os.WriteFile(filepath.Join(dir, "b.png"), b.Bytes(), 0o644)
	reg := router.New("")
	RegisterCache(reg, data)
	for _, names := range []string{"a.png,b.png", "a.png,gone.png"} {
		if err := serve(reg, "/api/gallery/cache/joined/"+names, ""); !errors.Is(err, httpx.ErrDefer) {
			t.Fatal(names, err)
		}
	}
}
