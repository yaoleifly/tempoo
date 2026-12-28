package herdr

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func do(t *testing.T, reg *router.Registry, method, target, ctype, body string, hdr ...string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rt := reg.Lookup(req)
	if rt == nil {
		t.Fatalf("no route for %s %s", method, target)
	}
	b, over, err := httpx.ReadBody(req, httpx.BodyLimit)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	return w, rt.Handler(w, req, b, over)
}

func want(t *testing.T, reg *router.Registry, method, target, ctype, body string, status int, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	w, err := do(t, reg, method, target, ctype, body, hdr...)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	if w.Code != status {
		t.Fatalf("%s %s: %d %s, want %d", method, target, w.Code, w.Body, status)
	}
	return w
}

func setup(t *testing.T) (*router.Registry, *Service) {
	s := &Service{DataDir: t.TempDir(), now: func() time.Time { return time.Date(2026, 11, 8, 12, 34, 56, 789e6, time.UTC) }}
	reg := router.New("")
	s.Register(reg)
	return reg, s
}

func pathOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	v, err := jsonx.Parse(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	p, _ := o.Val("path").(string)
	return p
}

func TestUploadWhole(t *testing.T) {
	reg, s := setup(t)
	w := want(t, reg, "POST", "/api/herdr/upload", "image/png; x=1", "PNG", 200)
	p := pathOf(t, w)
	dir := filepath.Join(s.DataDir, "herdr", "uploads")
	if filepath.Dir(p) != dir || !strings.HasPrefix(filepath.Base(p), "20261108-123456-") || !strings.HasSuffix(p, ".png") || len(filepath.Base(p)) != len("20261108-123456-")+8+4 {
		t.Fatal(p)
	}
	if b, _ := os.ReadFile(p); string(b) != "PNG" {
		t.Fatal(string(b))
	}
	if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}

	w = want(t, reg, "POST", "/api/herdr/upload?name="+`..%2Fa%5Cb%3C%3E.txt%20`, "application/json", `{"a":1}`, 200)
	p = pathOf(t, w)
	if filepath.Base(p) != "b__.txt" || filepath.Dir(filepath.Dir(p)) != dir {
		t.Fatal(p)
	}
	if b, _ := os.ReadFile(p); string(b) != `{"a":1}` {
		t.Fatal(string(b))
	}

	w = want(t, reg, "POST", "/api/herdr/upload", "text/plain", "x", 415)
	if w.Body.String() != "unsupported image type" || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal(w.Body.String(), w.Header())
	}
	want(t, reg, "POST", "/api/herdr/upload?name=...", "text/plain", "x", 415)
	w = want(t, reg, "POST", "/api/herdr/upload", "image/gif", "", 400)
	if w.Body.String() != "empty upload" {
		t.Fatal(w.Body.String())
	}
	for _, target := range []string{"/api/herdr/upload?name=a&name=b", "/api/herdr/upload?name=%zz", "/api/herdr/upload?name=%ff"} {
		if _, err := do(t, reg, "POST", target, "image/png", "x"); err != httpx.ErrDefer {
			t.Fatal(target, err)
		}
	}
	if _, err := do(t, reg, "POST", "/api/herdr/upload", "image/png", "x", "Content-Encoding", "gzip"); err != httpx.ErrDefer {
		t.Fatal(err)
	}
}

func TestUploadParts(t *testing.T) {
	reg, s := setup(t)
	partial := filepath.Join(s.DataDir, "herdr", "uploads", ".partial")
	os.MkdirAll(filepath.Join(partial, "olddir"), 0o700)
	stale := filepath.Join(partial, "stale-upload")
	os.WriteFile(stale, []byte("x"), 0o600)
	old := s.now().Add(-48 * time.Hour)
	os.Chtimes(stale, old, old)
	os.Chtimes(filepath.Join(partial, "olddir"), old, old)

	w := want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234", "", "x", 400)
	if w.Body.String() != "a file in parts needs a name" {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=short&name=v.mov&offset=0", "", "x", 400)
	if w.Body.String() != `{"error":"bad upload id"}` {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov", "", "x", 400)
	if w.Body.String() != `{"error":"bad offset"}` {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=3", "", "x", 409)
	if w.Body.String() != `{"error":"unknown upload"}` {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=", "", "abc", 200)
	if w.Body.String() != `{"received":3}` {
		t.Fatal(w.Body.String())
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale part kept")
	}
	if _, err := os.Stat(filepath.Join(partial, "olddir")); err != nil {
		t.Fatal("a folder is not removed")
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=2", "", "de", 409)
	if w.Body.String() != `{"error":"expected offset 3"}` {
		t.Fatal(w.Body.String())
	}
	// No body: req.body is no Buffer (G313); an empty one is a part.
	if w := want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=3", "", "", 400); w.Body.String() != "empty upload" {
		t.Fatal(w.Body.String())
	}
	if w := want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=3", "", "", 200, "Content-Length", "0"); w.Body.String() != `{"received":3}` {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "POST", "/api/herdr/upload?upload=abcd-1234&name=v.mov&offset=0x3&done=1", "", "de", 200)
	p := pathOf(t, w)
	if filepath.Base(p) != "v.mov" || !strings.HasPrefix(filepath.Base(filepath.Dir(p)), "20261108-123456-") {
		t.Fatal(p)
	}
	if b, _ := os.ReadFile(p); string(b) != "abcde" {
		t.Fatal(string(b))
	}
	if _, err := os.Stat(filepath.Join(partial, "abcd-1234")); !os.IsNotExist(err) {
		t.Fatal("part kept")
	}
}

func TestUploadName(t *testing.T) {
	long := strings.Repeat("a", 119) + "😀"
	for in, want := range map[string]string{
		"a/b/c.png":              "c.png",
		`a\b`:                    "b",
		"dir/":                   "dir",
		"/":                      "",
		"..":                     "",
		"...x":                   "x",
		" .x":                    ".x",
		"a\x01b|c?.png":          "a_b_c_.png",
		strings.Repeat("é", 130): strings.Repeat("é", 120),
	} {
		if got := uploadNameFor(in, true, false); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := uploadNameFor(long, true, false); got != strings.Repeat("a", 119)+string(rune(0xfffd)) {
		t.Errorf("a split surrogate pair: %q", got)
	}
	// G313: path.win32.basename drops a drive prefix; posix keeps it.
	for in, want := range map[string][2]string{
		`C:\Users\me\a.pdf`: {"a.pdf", "a.pdf"},
		"C:a.pdf":           {"a.pdf", "C_a.pdf"},
		"c:":                {"", "c_"},
		"1:a":               {"1_a", "1_a"},
		"x/y:z.txt":         {"y_z.txt", "y_z.txt"},
	} {
		if got := uploadNameFor(in, true, true); got != want[0] {
			t.Errorf("win %q: %q, want %q", in, got, want[0])
		}
		if got := uploadNameFor(in, true, false); got != want[1] {
			t.Errorf("posix %q: %q, want %q", in, got, want[1])
		}
	}
	if uploadNameFor("", false, true) != "" {
		t.Error("absent")
	}
}

func TestExtname(t *testing.T) {
	for in, want := range map[string]string{"/a/b.png": ".png", "/a/.png": "", "/a/..png": ".png", "/a/b": "", "/a/b.": ".", "/a.b/c": "", "/": ""} {
		if got := extname(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths (Windows: g310_test.go)")
	}
	reg, _ := setup(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	os.WriteFile(filepath.Join(home, "shot.PNG"), []byte("img"), 0o644)
	os.MkdirAll(filepath.Join(home, "Library"), 0o755)
	os.WriteFile(filepath.Join(home, "Library", "x.png"), []byte("no"), 0o644)
	os.WriteFile(filepath.Join(home, "notes.txt"), []byte("no"), 0o644)

	w := want(t, reg, "GET", "/api/herdr/file?path=~/shot.PNG", "", "", 200)
	if w.Body.String() != "img" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, max-age=60" || w.Header().Get("ETag") != "" {
		t.Fatal(w.Body.String(), w.Header())
	}
	want(t, reg, "GET", "/api/herdr/file?path="+filepath.Join(home, "a", "..", "shot.PNG"), "", "", 200)
	w = want(t, reg, "GET", "/api/herdr/file?path=rel.png", "", "", 400)
	if w.Body.String() != "absolute path required" {
		t.Fatal(w.Body.String())
	}
	want(t, reg, "GET", "/api/herdr/file", "", "", 400)
	w = want(t, reg, "GET", "/api/herdr/file?path=~/notes.txt", "", "", 403)
	if w.Body.String() != "only images are served" {
		t.Fatal(w.Body.String())
	}
	w = want(t, reg, "GET", "/api/herdr/file?path=~/Library/x.png", "", "", 403)
	if w.Body.String() != "not a place agents keep images" {
		t.Fatal(w.Body.String())
	}
	// Alma's own herdr/uploads directory lives under ~/Library/Application Support/alma on macOS.
	libUploads := filepath.Join(home, "Library", "Application Support", "alma", "herdr", "uploads")
	if !imagePathAllowed(filepath.Join(libUploads, "shot.jpg"), home, "/tmp", libUploads) {
		t.Fatal("expected herdr/uploads inside ~/Library to be allowed")
	}
	if imagePathAllowed(filepath.Join(libUploads+"-other", "shot.jpg"), home, "/tmp", libUploads) {
		t.Fatal("expected sibling Library folder to remain blocked")
	}
	if imagePathAllowed(filepath.Join(home, "Library", "Messages", "x.jpg"), home, "/tmp", libUploads) {
		t.Fatal("expected ~/Library/Messages to remain blocked")
	}
	w = want(t, reg, "GET", "/api/herdr/file?path=~/missing.png", "", "", 404)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	os.MkdirAll(filepath.Join(home, "dir.png"), 0o755)
	want(t, reg, "GET", "/api/herdr/file?path=~/dir.png", "", "", 404)
	for _, target := range []string{"/api/herdr/file?path=~/shot.PNG/", "/api/herdr/file?path=a&path=b"} {
		if _, err := do(t, reg, "GET", target, "", ""); err != httpx.ErrDefer {
			t.Fatal(target, err)
		}
	}
	w, err := do(t, reg, "GET", "/api/herdr/file?path=~/shot.PNG", "", "", "If-None-Match", "x")
	if err != nil || w.Code != 200 || w.Body.String() != "img" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	w, err = do(t, reg, "HEAD", "/api/herdr/file?path=~/shot.PNG", "", "")
	if err != nil || w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(w.Code, w.Body.Len(), w.Header(), err)
	}
}

func TestImage(t *testing.T) {
	reg, s := setup(t)
	// Linux keeps the data below a dot folder (Discord: yyyyyvcd).
	s.DataDir = filepath.Join(t.TempDir(), ".local", "share", "alma")
	name := strings.Repeat("ab", 16) + ".webp"
	dir := filepath.Join(s.DataDir, "herdr", "images")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, name), []byte("webpdata"), 0o644)
	mt := time.Date(2026, 1, 2, 3, 4, 5, 6e6, time.UTC)
	os.Chtimes(filepath.Join(dir, name), mt, mt)

	w := want(t, reg, "GET", "/api/herdr/image/"+name, "", "", 200)
	h := w.Header()
	if w.Body.String() != "webpdata" || h.Get("Content-Type") != "image/webp" || h.Get("Content-Length") != "8" ||
		h.Get("Cache-Control") != "private, max-age=31536000, immutable" || h.Get("Accept-Ranges") != "bytes" ||
		h.Get("Last-Modified") != "Fri, 02 Jan 2026 03:04:05 GMT" || h.Get("ETag") != `W/"8-19b7ca98c8e"` {
		t.Fatal(h)
	}
	w = want(t, reg, "GET", "/api/herdr/image/"+strings.Repeat("ab", 16)+".png", "", "", 404)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	want(t, reg, "GET", "/api/herdr/image/x.png", "", "", 404)
	const etag = `W/"8-19b7ca98c8e"`
	const lastMod = "Fri, 02 Jan 2026 03:04:05 GMT"
	w, err := do(t, reg, "GET", "/api/herdr/image/"+name, "", "", "If-None-Match", etag)
	if err != nil || w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != etag ||
		w.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(w.Code, w.Body.Len(), w.Header(), err)
	}
	w, err = do(t, reg, "GET", "/api/herdr/image/"+name, "", "", "If-None-Match", `"other"`)
	if err != nil || w.Code != 200 || w.Body.String() != "webpdata" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	w, err = do(t, reg, "GET", "/api/herdr/image/"+name, "", "", "If-None-Match", etag, "Cache-Control", "no-cache")
	if err != nil || w.Code != 200 || w.Body.String() != "webpdata" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	w, err = do(t, reg, "GET", "/api/herdr/image/"+name, "", "", "If-Modified-Since", lastMod)
	if err != nil || w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.Len(), w.Header(), err)
	}
	w, err = do(t, reg, "GET", "/api/herdr/image/"+name, "", "", "Range", "bytes=1-3")
	if err != nil || w.Code != 206 || w.Body.String() != "ebp" || w.Header().Get("Content-Range") != "bytes 1-3/8" {
		t.Fatal(w.Code, w.Body.String(), w.Header(), err)
	}
	w, err = do(t, reg, "HEAD", "/api/herdr/image/"+name, "", "")
	if err != nil || w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "8" || w.Header().Get("ETag") != etag {
		t.Fatal(w.Code, w.Body.Len(), w.Header(), err)
	}
}

func TestStatMs(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		ns   int
		want int64
	}{{6_000_000, 6}, {6_400_000, 6}, {6_500_000, 7}, {6_999_999, 7}, {999_600_000, 1000}} {
		if got := statMs(base.Add(time.Duration(c.ns))) - base.UnixMilli(); got != c.want {
			t.Errorf("%dns: %d, want %d", c.ns, got, c.want)
		}
	}
}

// pruneUploads: the phone's files go two weeks on (Discord: yukiho).
func TestPruneUploads(t *testing.T) {
	data := t.TempDir()
	up := filepath.Join(data, "uploads")
	now := time.Now()
	old := now.Add(-uploadKeep - time.Minute)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(up, "20261101-000000-aaaaaaaa"), 0o700))
	must(os.WriteFile(filepath.Join(up, "20261101-000000-aaaaaaaa", "a.pdf"), []byte("x"), 0o600))
	must(os.Chtimes(filepath.Join(up, "20261101-000000-aaaaaaaa"), old, old))
	must(os.WriteFile(filepath.Join(up, "20261101-000000-bbbbbbbb.png"), []byte("x"), 0o600))
	must(os.Chtimes(filepath.Join(up, "20261101-000000-bbbbbbbb.png"), old, old))
	must(os.WriteFile(filepath.Join(up, "20261205-000000-cccccccc.png"), []byte("x"), 0o600))
	must(os.Mkdir(filepath.Join(up, ".partial"), 0o700))
	must(os.Chtimes(filepath.Join(up, ".partial"), old, old))
	if n := pruneUploads(data, now); n != 2 {
		t.Fatal(n)
	}
	es, _ := os.ReadDir(up)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != ".partial,20261205-000000-cccccccc.png" {
		t.Fatal(names)
	}
	if n := pruneUploads(filepath.Join(data, "none"), now); n != 0 {
		t.Fatal(n)
	}
}
