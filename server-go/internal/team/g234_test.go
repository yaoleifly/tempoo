package team

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
)

// TestG234SendConditional: SendFile, SendFileCC and SendStatic answer
// send's 304 in Go; what send answers otherwise stays Node's.
func TestG234SendConditional(t *testing.T) {
	// Linux keeps the data below a dot folder.
	dir := filepath.Join(t.TempDir(), ".local", "share")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(file, []byte("png!"), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(file, mt, mt)
	const etag, lm = `W/"4-19b7ca98c88"`, "Fri, 02 Jan 2026 03:04:05 GMT"
	sends := map[string]func(w http.ResponseWriter, r *http.Request) error{
		"SendFile": func(w http.ResponseWriter, r *http.Request) error { return SendFile(w, r, file, httpx.Common) },
		"SendFileCC": func(w http.ResponseWriter, r *http.Request) error {
			return SendFileCC(w, r, file, httpx.Common, "public, max-age=0")
		},
		"SendStatic": func(w http.ResponseWriter, r *http.Request) error {
			return SendStatic(w, r, dir, "pic.png", httpx.Common, "public, max-age=86400")
		},
	}
	run := func(send func(w http.ResponseWriter, r *http.Request) error, hdr ...string) (*httptest.ResponseRecorder, error) {
		r := httptest.NewRequest("GET", "/x", nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		return w, send(w, r)
	}
	for name, send := range sends {
		w, err := run(send)
		if err != nil || w.Code != 200 || w.Header().Get("ETag") != etag || w.Header().Get("Last-Modified") != lm {
			t.Fatalf("%s plain: %v %d %v", name, err, w.Code, w.Header())
		}
		for _, hdr := range [][]string{{"If-None-Match", etag}, {"If-Modified-Since", lm}} {
			w, err := run(send, hdr...)
			if err != nil || w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" || w.Header().Get("Content-Length") != "" || w.Header().Get("ETag") != etag {
				t.Fatalf("%s %v: %v %d %v", name, hdr, err, w.Code, w.Header())
			}
		}
		if w, err := run(send, "If-None-Match", `"other"`); err != nil || w.Code != 200 || w.Body.String() != "png!" {
			t.Fatalf("%s stale: %v %d", name, err, w.Code)
		}
		for _, hdr := range [][]string{{"If-Match", etag}, {"Range", "bytes=0-1"}, {"If-Modified-Since", "nope"}} {
			if w, err := run(send, hdr...); !errors.Is(err, httpx.ErrDefer) || len(w.Header()) != 0 {
				t.Fatalf("%s %v: %v %v", name, hdr, err, w.Header())
			}
		}
	}
	if FileDeferred(httptest.NewRequest("GET", "/x", nil)) {
		t.Fatal("FileDeferred plain")
	}
	t.Setenv("ALMA_NODE_FILE_CONDITIONAL", "1")
	for name, send := range sends {
		if _, err := run(send, "If-None-Match", etag); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s kill switch: %v", name, err)
		}
	}
	r := httptest.NewRequest("GET", "/x", nil)
	r.Header.Set("If-None-Match", etag)
	if !FileDeferred(r) {
		t.Fatal("FileDeferred kill switch")
	}
}
