package gallery

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// A phone's chat asks for the height it draws; everybody else gets the file.
func TestCachePreview(t *testing.T) {
	data := t.TempDir()
	pic := routetest.Screenshot(t)
	os.MkdirAll(filepath.Join(data, "gallery_cache"), 0o755)
	if err := os.WriteFile(filepath.Join(data, "gallery_cache", "a.png"), pic, 0o644); err != nil {
		t.Fatal(err)
	}
	reg := router.New("")
	RegisterCache(reg, data)

	w, err := routetest.Do(t, reg, "GET", "/api/gallery/cache/a.png?preview=600", "")
	if err != nil || w.Code != 200 || w.Header().Get("X-Alma-Preview") != "small" || w.Header().Get("Cache-Control") != "public, max-age=86400" || w.Body.Len() == 0 || w.Body.Len() > len(pic)/2 {
		t.Fatal(err, w.Code, w.Header(), w.Body.Len(), len(pic))
	}
	w, err = routetest.Do(t, reg, "GET", "/api/gallery/cache/a.png", "")
	if err != nil || w.Header().Get("X-Alma-Preview") != "" || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(err, w.Header(), w.Body.Len())
	}
	// Nothing outside the folder, whatever is asked for.
	os.WriteFile(filepath.Join(data, "b.png"), pic, 0o644)
	for _, p := range []string{"../b.png", "%2e%2e/b.png", "missing.png"} {
		if w, err := routetest.Do(t, reg, "GET", "/api/gallery/cache/"+p+"?preview=600", ""); err == nil && w.Code == 200 {
			t.Errorf("%s was answered", p)
		}
	}
}
