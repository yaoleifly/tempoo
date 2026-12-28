package workspaces

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestB73Inject(t *testing.T) {
	for in, want := range map[string]string{
		"<html><head></head><body></body></html>": "<html><head>" + antiScrollScript + "</head><body></body></html>",
		`<body class="x">hi</body>`:               `<body class="x">` + antiScrollScript + "hi</body>",
		"<bodyless":                               "<bodyless",
		"plain":                                   antiScrollScript + "plain",
		"</head></head>":                          antiScrollScript + "</head></head>",
	} {
		if got := injectAntiScrollScript(in); got != want {
			t.Errorf("%q:\n got %q", in, got)
		}
	}
}

func TestB73Helpers(t *testing.T) {
	for in, want := range map[string]string{"/a/b.HTML": ".HTML", "/a/.htaccess": "", "/a.b/c": "", "x.tar.gz": ".gz", "/a/b.": "."} {
		if got := jsExtname(in); got != want {
			t.Errorf("extname %q: %q", in, got)
		}
	}
	if got := entryURL(3000, "dir name/a&b.html"); got != "http://localhost:3000/dir%20name/a%26b.html" {
		t.Errorf("entry url %q", got)
	}
	if got := stripAnsi("\x1b[32mLocal:\x1b[0m  http://localhost:5173"); got != "Local:  http://localhost:5173" {
		t.Errorf("ansi %q", got)
	}
	big := strings.Repeat("a", 60) + "😀"
	if got := appendPreviewLog(big, "bc", 50); got != "[older preview output truncated]\n"+strings.Repeat("a", 13)+"😀bc" {
		t.Errorf("log %q", got)
	}
	if got := appendPreviewLog("x", "y", 50); got != "xy" {
		t.Errorf("short log %q", got)
	}
	if ok, p := matchPort(devReadyRE)("ready on http://0.0.0.0:4000"); !ok || p != "4000" {
		t.Errorf("dev ready %v %q", ok, p)
	}
	if ok, _ := matchPort(viteReadyRE)("Local: http://127.0.0.1:5173"); ok {
		t.Error("local vite wants localhost")
	}
	if _, err := (entryArg{float64(1)}).str(); err == nil || err.Error() != "entryFile.split is not a function" {
		t.Errorf("non-string entry %v", err)
	}
	if s, err := (entryArg{""}).str(); err != nil || s != "" {
		t.Errorf("empty entry %q %v", s, err)
	}
}

func TestB73InfoJSON(t *testing.T) {
	i := &previewInfo{workspaceID: "w", workspacePath: "/p", port: 3000, url: "u", projectType: "bun-dev", command: "c", status: "starting"}
	s := "Installing"
	i.setLog(&s)
	i.fail("boom")
	if got := jsonx.MarshalString(i.object(jsonx.NewObject())); got != `{"workspaceId":"w","workspacePath":"/p","port":3000,"url":"u","projectType":"bun-dev","command":"c","pid":null,"status":"error","logOutput":"Installing","lastError":"boom"}` {
		t.Errorf("info %s", got)
	}
	i.setLog(nil)
	i.pid = 7
	if got := jsonx.MarshalString(i.object(jsonx.NewObject())); !strings.HasSuffix(got, `"pid":7,"status":"error","lastError":"boom"}`) {
		t.Errorf("info %s", got)
	}
}

func TestB73RemoteProbe(t *testing.T) {
	pkg := func(s string) string { return "__ALMA_PKG__\n" + s + "\n__ALMA_PKG_END__\n" }
	for _, c := range []struct {
		out        string
		entry      any
		staticOnly bool
		typ, cmd   string
	}{
		{pkg(`{"devDependencies":{"vite":"5"}}`) + "__ALMA_PM_pnpm__\n__ALMA_PM_yarn__\n", nil, false, "bun-vite", "pnpm exec vite --port __PORT__ --host 127.0.0.1"},
		{pkg(`{"dependencies":{"vite":"5"},"devDependencies":{"vite":""}}`), nil, false, "unknown", ""},
		{pkg(`{"dependencies":{"vite":"5"}}`), nil, false, "bun-vite", "npx --no-install vite --port __PORT__ --host 127.0.0.1"},
		{pkg(`{"scripts":{"dev":"next"}}`) + "__ALMA_PM_yarn__\n", nil, false, "bun-dev", "yarn dev --port __PORT__"},
		{pkg(`{"scripts":{"dev":"next"}}`), nil, false, "bun-dev", "npm run dev -- --port __PORT__"},
		{pkg(`{"scripts":{"dev":"next"}}`) + "__ALMA_PY3__\n", "a.html", true, "static", "python3 -u -m http.server __PORT__ --bind 127.0.0.1"},
		{pkg(`not json`) + "__ALMA_INDEX__\n__ALMA_PY3__\n", nil, false, "static", "python3 -u -m http.server __PORT__ --bind 127.0.0.1"},
		{"__ALMA_INDEX__\n", nil, false, "unknown", ""},
		{"__ALMA_PY3__\n", "x.html", false, "static", "python3 -u -m http.server __PORT__ --bind 127.0.0.1"},
	} {
		got := parseRemoteProbe(c.out, entryArg{c.entry}, c.staticOnly)
		if got.typ != c.typ || c.cmd != "" && got.remoteCommand != c.cmd {
			t.Errorf("%q: %s %q", c.out, got.typ, got.remoteCommand)
		}
	}
}

func TestB73StaticHandler(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(root, "index.html"), []byte("<head></head>idx"), 0o644))
	must(os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	must(os.WriteFile(filepath.Join(root, "sub", "p.htm"), []byte("<body>p</body>"), 0o644))
	must(os.WriteFile(filepath.Join(root, "s.css"), []byte("a{}"), 0o644))
	must(os.WriteFile(filepath.Join(root, "blob.xyz"), []byte{0, 1}, 0o644))
	h := staticHandler(root, "")
	get := func(method, uri string) (int, http.Header, string) {
		req := httptest.NewRequest(method, "http://x/", nil)
		req.RequestURI = uri
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		b, _ := io.ReadAll(rec.Body)
		return rec.Code, rec.Header(), string(b)
	}
	code, hd, body := get("GET", "/?q=1")
	if code != 200 || hd.Get("Content-Type") != "text/html" || body != "<head>"+antiScrollScript+"</head>idx" || hd.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("index %d %v %q", code, hd, body)
	}
	if code, hd, body = get("GET", "/sub/p.htm"); code != 200 || body != "<body>"+antiScrollScript+"p</body>" {
		t.Errorf("htm %d %q", code, body)
	}
	if code, hd, body = get("GET", "/s.css"); code != 200 || hd.Get("Content-Type") != "text/css" || hd.Get("Cache-Control") != "no-cache" || body != "a{}" {
		t.Errorf("css %d %v %q", code, hd, body)
	}
	if code, hd, _ = get("GET", "/blob.xyz"); hd.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("blob %v", hd)
	}
	if code, hd, body = get("GET", "/missing/route"); code != 200 || hd.Get("Content-Type") != "text/html; charset=utf-8" || !strings.HasSuffix(body, "idx") {
		t.Errorf("spa fallback %d %v %q", code, hd, body)
	}
	if code, hd, body = get("GET", "/s.css/"); code != 200 || !strings.HasSuffix(body, "idx") {
		t.Errorf("trailing slash %d %q", code, body)
	}
	if code, hd, body = get("GET", "/%E0%A4%A"); code != 400 || body != "Bad Request" || len(hd["Content-Type"]) != 0 {
		t.Errorf("bad uri %d %v %q", code, hd, body)
	}
	if code, _, body = get("GET", "/a%00b"); code != 500 || body != "Internal Server Error" {
		t.Errorf("nul %d %q", code, body)
	}
	if code, hd, _ = get("OPTIONS", "/x"); code != 204 || len(hd["Content-Type"]) != 0 {
		t.Errorf("options %d %v", code, hd)
	}
	if code, _, _ = get("GET", "/../../etc/passwd"); code != 200 {
		t.Errorf("dot segments stay inside: %d", code)
	}
	must(os.Remove(filepath.Join(root, "index.html")))
	if code, hd, body = get("GET", "/nope"); code != 404 || body != "Not Found" || hd.Get("Content-Type") != "text/plain" {
		t.Errorf("no fallback %d %q", code, body)
	}
}

func TestB73PreviewBody(t *testing.T) {
	req := func(ct, enc string) *http.Request {
		r := httptest.NewRequest("POST", "/", nil)
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		if enc != "" {
			r.Header.Set("Content-Encoding", enc)
		}
		return r
	}
	for _, c := range []struct {
		ct, enc, body string
		over          bool
		want          string
	}{
		{"application/json", "", `{"entryFile":"a"}`, false, `{"entryFile":"a"}`},
		{"application/json", "", ``, false, `{}`},
		{"application/json", "", `[1]`, false, `{}`},
		{"text/plain", "", `{"x":1}`, false, `{}`},
		{"application/json; charset=latin1", "", `{}`, false, "DEFER"},
		{"application/json", "gzip", `{}`, false, "DEFER"},
		{"application/json", "", `{bad`, false, "DEFER"},
		{"application/json", "", `"str"`, false, "DEFER"},
		{"application/json", "", `{}`, true, "DEFER"},
	} {
		o, ok := previewBody(req(c.ct, c.enc), []byte(c.body), c.over)
		got := "DEFER"
		if ok {
			got = jsonx.MarshalString(o)
		}
		if got != c.want {
			t.Errorf("%s %s %q: %s", c.ct, c.enc, c.body, got)
		}
	}
}

// A fake bun: `install` prints and succeeds; `run dev --port N` announces
// localhost:N and stays up until stopped.
func TestB73LocalDevServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake bun is a shell script")
	}
	dir := t.TempDir()
	bun := filepath.Join(dir, "bun")
	script := "#!/bin/sh\nif [ \"$1\" = install ]; then echo installed; exit 0; fi\necho \"\x1b[1mready\x1b[0m on localhost:$4 port=$PORT ci=$CI\"\nexec sleep 30\n"
	if err := os.WriteFile(bun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(dir, "ws")
	_ = os.MkdirAll(ws, 0o755)
	_ = os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"scripts":{"dev":"x"}}`), 0o644)
	typ, _, port, ok := detectProjectType(ws)
	if !ok || typ != "bun-dev" {
		t.Fatalf("detect %s %v", typ, ok)
	}
	info, err := previews.startLocal("t-b73", ws, entryArg{}, false, typ, port+700, bun)
	if err != nil {
		t.Fatal(err)
	}
	if info.Val("status") != "running" || info.Has("logOutput") || !bytes.Contains([]byte(jsonx.MarshalString(info)), []byte(`"projectType":"bun-dev"`)) || info.Val("pid") == nil {
		t.Errorf("running info %s", jsonx.MarshalString(info))
	}
	if !previews.stop("t-b73") || previews.stop("t-b73") {
		t.Error("stop once")
	}
	// A server that exits before it is ready.
	if err := os.WriteFile(bun, []byte("#!/bin/sh\n[ \"$1\" = install ] && exit 0\necho nope; exit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := previews.startLocal("t-b73", ws, entryArg{}, false, typ, port+700, bun); err == nil || err.Error() != "Process exited with code 3" {
		t.Errorf("early exit %v", err)
	}
	// A failing install.
	if err := os.WriteFile(bun, []byte("#!/bin/sh\necho oops >&2; exit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := previews.startLocal("t-b73", ws, entryArg{}, false, typ, port+700, bun); err == nil || err.Error() != "bun install failed with code 2: oops\n" {
		t.Errorf("install failure %v", err)
	}
	if _, err := previews.startLocal("t-b73", ws, entryArg{}, false, typ, port+700, ""); err == nil || err.Error() != "Bundled Bun binary not found" {
		t.Errorf("no bun %v", err)
	}
	if _, err := previews.startLocal("t-b73", ws, entryArg{}, false, "unknown", 3000, bun); err == nil || !strings.HasPrefix(err.Error(), "Could not detect project type") {
		t.Errorf("unknown %v", err)
	}
}

// What the preview serves is its folder: a link in it that leads out is
// refused, whatever it leads to, and one that stays in still works.
func TestPreviewStaysInItsFolder(t *testing.T) {
	base := t.TempDir()
	root, out := filepath.Join(base, "site"), filepath.Join(base, "private")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, at string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, at); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	write(filepath.Join(root, "index.html"), "home")
	write(filepath.Join(root, "store/lib/a.js"), "lib")
	write(filepath.Join(out, "key.txt"), "secret")
	write(filepath.Join(out, "index.html"), "secret page")
	link(filepath.Join(out, "key.txt"), filepath.Join(root, "file.txt"))
	link(out, filepath.Join(root, "dir"))
	link("../../private/key.txt", filepath.Join(root, "sub/rel.txt"))
	link(filepath.Join(out, "index.html"), filepath.Join(root, "out.html"))
	link(filepath.Join(root, "store/lib"), filepath.Join(root, "node_modules/lib"))
	link("store/lib/a.js", filepath.Join(root, "a.js"))
	link(filepath.Join(root, "nowhere"), filepath.Join(root, "dangling.js"))

	get := func(entry, path string) (int, string) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "http://localhost:3000"+path, nil)
		r.RequestURI = path
		staticHandler(root, entry).ServeHTTP(rec, r)
		return rec.Code, strings.TrimPrefix(rec.Body.String(), antiScrollScript)
	}
	for _, c := range []struct {
		entry, path string
		code        int
		body        string
	}{
		{"", "/file.txt", 403, "Forbidden"},
		{"", "/dir/key.txt", 403, "Forbidden"},
		{"", "/dir/nothing.txt", 403, "Forbidden"}, // nor whether it is there
		{"", "/dir", 403, "Forbidden"},
		{"", "/sub/rel.txt", 403, "Forbidden"},
		{"out.html", "/", 403, "Forbidden"},
		{"out.html", "/some/route", 403, "Forbidden"},
		{"", "/a.js", 200, "lib"},
		{"", "/node_modules/lib/a.js", 200, "lib"},
	} {
		if code, body := get(c.entry, c.path); code != c.code || body != c.body {
			t.Errorf("%s (entry %q): %d %q, want %d %q", c.path, c.entry, code, body, c.code, c.body)
		}
	}
	for _, p := range []string{"/", "/some/route", "/dangling.js", "/store"} {
		if code, body := get("", p); code != 200 || !strings.Contains(body, "home") {
			t.Errorf("%s: %d %q, want the page", p, code, body)
		}
	}
	// The folder itself may be reached through a link.
	link(root, filepath.Join(base, "site-link"))
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://localhost:3000/a.js", nil)
	r.RequestURI = "/a.js"
	staticHandler(filepath.Join(base, "site-link"), "").ServeHTTP(rec, r)
	if rec.Code != 200 || rec.Body.String() != "lib" {
		t.Errorf("a linked folder: %d %q", rec.Code, rec.Body.String())
	}
}

// Only a page on this computer may read the answer.
func TestPreviewWhoMayRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		host, origin string
		code         int
		cors         string
	}{
		{"localhost:3000", "", 200, ""},
		{"127.0.0.1:3000", "http://localhost:5173", 200, "http://localhost:5173"},
		{"localhost:3000", "http://127.0.0.1:8080", 200, "http://127.0.0.1:8080"},
		{"localhost:3000", "https://evil.example", 200, ""},
		{"localhost:3000", "null", 200, ""},
		{"evil.example:3000", "", 403, ""},
	} {
		r := httptest.NewRequest("GET", "/a.txt", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		staticHandler(root, "").ServeHTTP(rec, r)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); rec.Code != c.code || got != c.cors {
			t.Errorf("%s from %q: %d %q, want %d %q", c.host, c.origin, rec.Code, got, c.code, c.cors)
		}
	}
}
