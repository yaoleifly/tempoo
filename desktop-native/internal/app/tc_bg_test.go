package app

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A theme's background image (T3Code #36680): picked into Alma's data
// folder, kept in themeConfig.styles, and worn by the conversation pane
// under a veil of the scheme's background.
func TestThemeBackgroundImage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALMA_DATA_DIR", filepath.Join(dir, "data"))

	src := filepath.Join(dir, "red.png")
	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	for i := range img.Pix {
		img.Pix[i] = [4]uint8{230, 20, 20, 255}[i%4]
	}
	f, _ := os.Create(src)
	png.Encode(f, img)
	f.Close()

	if _, err := tcBgImport(filepath.Join(dir, "notes.txt")); err == nil {
		t.Fatal("a text file was taken as a background")
	}
	bad := filepath.Join(dir, "bad.png")
	os.WriteFile(bad, []byte("not a png"), 0o644)
	if _, err := tcBgImport(bad); err == nil {
		t.Fatal("an undecodable image was taken")
	}
	dst, err := tcBgImport(src)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := tcBgImport(src); again != dst {
		t.Fatalf("same picture copied twice: %s, %s", dst, again)
	}
	os.Remove(src) // the theme keeps its own copy
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}

	s := tcStyleFrom(tcStyle{bg: dst, font: "Menlo"}.value())
	if s.bg != dst || s.font != "Menlo" {
		t.Fatalf("round trip: %+v", s)
	}

	center := func(a *App) color.RGBA {
		tt := ui.NewTester(a.View, 1200, 800)
		for i := 0; i < 50; i++ {
			tt.Frame()
			if bg := a.tcStyleOf("paper").bg; bg == "" || tcBgBitmap(bg, nil) != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		tt.Frame()
		im := tt.Image()
		if out := os.Getenv("ALMA_E2E_SHOTS"); out != "" {
			name := "tcbg-plain.png"
			if a.tcStyleOf("paper").bg != "" {
				name = "tcbg-worn.png"
			}
			if f, err := os.Create(filepath.Join(out, name)); err == nil {
				png.Encode(f, im)
				f.Close()
			}
		}
		return im.RGBAAt(900, 400)
	}
	plain, _ := liveApp()
	plain.settingsTree = map[string]any{"themeConfig": map[string]any{"lightTheme": "paper", "darkTheme": "nord"}}
	worn, _ := liveApp()
	worn.settingsTree = map[string]any{"themeConfig": map[string]any{"lightTheme": "paper", "darkTheme": "nord",
		"styles": map[string]any{"paper": tcStyle{bg: dst}.value(), "nord": tcStyle{bg: dst}.value()}}}
	p0, p1 := center(plain), center(worn)
	if !(int(p1.R)-int(p1.G) > int(p0.R)-int(p0.G)+15) {
		t.Fatalf("pane does not wear the image: plain %v, with background %v", p0, p1)
	}
	// The veil keeps it a background: near the scheme's own colour.
	if d := int(p0.G) - int(p1.G); d > 80 {
		t.Fatalf("image too strong under text: plain %v, with background %v", p0, p1)
	}
}
