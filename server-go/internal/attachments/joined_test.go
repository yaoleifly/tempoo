package attachments

import (
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"math/rand"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Opening a picture that was sent in parts opens the whole one; parts that
// aren't there open nothing.
func TestResolvePathOfAJoinedPicture(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	os.MkdirAll(s.cacheDir(), 0o755)
	page := image.NewGray(image.Rect(0, 0, 120, 2900))
	rand.New(rand.NewSource(1)).Read(page.Pix)
	for i, name := range []string{"a.png", "b.png"} {
		part := image.NewGray(image.Rect(0, 0, 120, 1536))
		draw.Draw(part, part.Bounds(), page, image.Pt(0, i*(2900-1536)), draw.Src)
		f, err := os.Create(filepath.Join(s.cacheDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, part)
		f.Close()
	}
	ask := func(parts string) (int, string) {
		w := httptest.NewRecorder()
		u := "http://localhost:23001/api/gallery/cache/joined/" + parts
		if err := s.resolvePath(w, httptest.NewRequest("GET", "/api/attachments/resolve-path?url="+url.QueryEscape(u), nil), nil, false); err != nil {
			t.Fatal(err)
		}
		var out struct{ Path string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Path
	}
	code, path := ask("a.png,b.png")
	if code != 200 || !strings.HasPrefix(path, filepath.Join(s.cacheDir(), "joined")) {
		t.Fatalf("answered %d %q", code, path)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if whole, err := png.DecodeConfig(f); err != nil || whole.Width != 120 || whole.Height != 2900 {
		t.Fatalf("%+v %v", whole, err)
	}
	if code, _ := ask("a.png,gone.png"); code != 404 {
		t.Fatalf("a missing part answered %d", code)
	}
}
