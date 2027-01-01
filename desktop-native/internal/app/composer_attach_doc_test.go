package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A file named like a picture that can't be drawn goes as a document: one
// chip with its path, and a send held for it goes out. A pasted one, which
// has no file, is refused as before.
func TestUndrawablePictureGoesAsDocument(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	a, _ := liveApp()
	a.cmpInit()
	a.client = api.NewClient(srv.URL)
	q := make(chan func(), 64)
	a.post = func(f func()) { q <- f }
	drainUntil := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !ok() {
			select {
			case f := <-q:
				f()
			case <-deadline:
				t.Fatalf("timed out: %s", what)
			}
		}
	}
	const key = "t1"
	path := filepath.Join(t.TempDir(), "layers.png")
	if err := os.WriteFile(path, []byte("8BPS not a picture here"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.cmpAddPath(key, path)
	drainUntil("the document's chip", func() bool {
		l := a.cmp.atts[key]
		return len(l) == 1 && !l[0].uploading
	})
	if at := a.cmp.atts[key][0]; at.failed || at.filePath != path || at.name != "layers.png" || at.mediaType != "application/octet-stream" {
		t.Fatalf("chip %+v", at)
	}
	if n := len(a.cmpTakeReadyAtts(key, false)); n != 1 {
		t.Fatalf("%d ready attachments, want 1", n)
	}

	a.cmpAddImage("t2", "pasted.png", []byte("nothing"), "image/png", 7)
	drainUntil("the paste refused", func() bool { return a.toasts != nil && len(a.cmp.atts["t2"]) == 0 })
}
