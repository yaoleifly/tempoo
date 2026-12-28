package workspaces

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestFilesAbsBinaryPreview(t *testing.T) {
	reg := router.New("")
	RegisterAbs(reg)
	pic := routetest.Screenshot(t)
	p := filepath.Join(t.TempDir(), "屏幕截图 1.png")
	if err := os.WriteFile(p, pic, 0o644); err != nil {
		t.Fatal(err)
	}
	q := "/api/files-abs-binary?path=" + url.QueryEscape(p)
	w, err := routetest.Do(t, reg, "GET", q+"&preview=600", "")
	if err != nil || w.Code != 200 || w.Header().Get("X-Alma-Preview") != "small" || w.Body.Len() == 0 || w.Body.Len() > len(pic)/2 {
		t.Fatal(err, w.Code, w.Header(), w.Body.Len(), len(pic))
	}
	w, err = routetest.Do(t, reg, "GET", q, "")
	if err != nil || w.Header().Get("X-Alma-Preview") != "" || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(err, w.Header(), w.Body.Len())
	}
	// Saved under its name, it is the file.
	w, err = routetest.Do(t, reg, "GET", q+"&preview=600&download=1", "")
	if err != nil || !bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatal(err, w.Header(), w.Body.Len())
	}
}
