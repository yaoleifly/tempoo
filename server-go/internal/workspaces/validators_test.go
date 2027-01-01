package workspaces

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
)

// electron/file-validators.test.ts has the same file: a client that moves from
// one server to the other keeps what it has.
func TestFileTagMirrorsNode(t *testing.T) {
	mod := time.Date(2026, 12, 30, 1, 2, 3, 456789012, time.UTC)
	if got, want := fileTag(10, mod), `"a-18f5e25ee850ba14"`; got != want {
		t.Fatalf("tag %s, want %s", got, want)
	}
}

// A phone that opens a finished download again is told "still the same" instead
// of being sent the whole file, and an edited file is always sent anew.
func TestFilesAbsBinaryValidators(t *testing.T) {
	reg := router.New("")
	RegisterAbs(reg)
	p := filepath.Join(t.TempDir(), "clip.mp4")
	write := func(text string, mod time.Time) {
		t.Helper()
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	for _, extra := range []string{"", "&download=1"} {
		target := "/api/files-abs-binary?path=" + url.QueryEscape(p) + extra
		get := func(headers ...string) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequest("GET", target, nil)
			for i := 0; i < len(headers); i += 2 {
				r.Header.Set(headers[i], headers[i+1])
			}
			w := httptest.NewRecorder()
			if err := reg.Lookup(r).Handler(w, r, nil, false); err != nil {
				t.Fatal(err)
			}
			return w
		}
		at := time.Date(2026, 12, 30, 1, 2, 3, 0, time.UTC)
		write("0123456789", at)

		first := get()
		tag, mod := first.Header().Get("ETag"), first.Header().Get("Last-Modified")
		if first.Code != 200 || first.Body.String() != "0123456789" || tag == "" || mod != at.Format(http.TimeFormat) || first.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatalf("first: %d %q %v", first.Code, first.Body, first.Header())
		}
		for _, h := range [][]string{{"If-None-Match", tag}, {"If-None-Match", `"x", W/` + tag}, {"If-Modified-Since", mod}} {
			if w := get(h...); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
				t.Fatalf("%v: %d %q %v", h, w.Code, w.Body, w.Header())
			}
		}
		for _, stamp := range []string{tag, mod} {
			if w := get("Range", "bytes=4-", "If-Range", stamp); w.Code != 206 || w.Body.String() != "456789" || w.Header().Get("ETag") != tag {
				t.Fatalf("rest (%s): %d %q %v", stamp, w.Code, w.Body, w.Header())
			}
		}

		// Written again with as many bytes: what the phone has is another file.
		write("abcdefghij", at.Add(time.Minute))
		for _, h := range [][]string{{"If-None-Match", tag}, {"If-Modified-Since", mod}, {"Range", "bytes=4-", "If-Range", tag}, {"Range", "bytes=4-", "If-Range", mod}} {
			if w := get(h...); w.Code != 200 || w.Body.String() != "abcdefghij" || w.Header().Get("ETag") == tag {
				t.Fatalf("changed, %v: %d %q %v", h, w.Code, w.Body, w.Header())
			}
		}
		if w := get("Range", "bytes=4-5"); w.Code != 206 || w.Body.String() != "ef" {
			t.Fatalf("a plain part: %d %q", w.Code, w.Body)
		}
	}
}
