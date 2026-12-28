package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

const remotePreviewTestUpload = "/Users/me/Library/Application Support/alma/herdr/uploads/20261228-102739-8b3a4215.png"

func remotePreviewTestPNG(t *testing.T) []byte {
	t.Helper()
	// Valid 1x1 PNG.
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRemoteHerdrLinkFilePaths(t *testing.T) {
	hdcResetLinkedCache()
	t.Cleanup(hdcResetLinkedCache)

	// Remote linking must never probe local disk.
	oldIsFile := hdcIsFile
	hdcIsFile = func(p string) bool {
		t.Fatalf("remote path linker must not probe local disk: %q", p)
		return false
	}
	t.Cleanup(func() { hdcIsFile = oldIsFile })

	in := "See \"" + remotePreviewTestUpload + "\" and `" + remotePreviewTestUpload + "` and `\"" + remotePreviewTestUpload + "\"`.\n" +
		remotePreviewTestUpload + "\n" +
		"Also `src/pages/Chat.tsx:42`, `README.md`, `~/notes.md`, not `isTurnTransition`, `course.educg.net`, `http://10.0.0.1:8788/`, `my.local:8788`, or \"/api/v1/users\".\n" +
		"```\n\"" + remotePreviewTestUpload + "\"\n`src/pages/Chat.tsx`\n```"

	out := hdcRemoteReplyLinked(in)
	escTarget := hdcFileScheme + url.PathEscape(remotePreviewTestUpload)
	for _, want := range []string{
		"\"[" + hdcMDEscape(remotePreviewTestUpload) + "](<" + escTarget + ">)\"",
		"[`" + remotePreviewTestUpload + "`](<" + escTarget + ">)",
		"[`\"" + remotePreviewTestUpload + "\"`](<" + escTarget + ">)",
		"\n[" + hdcMDEscape(remotePreviewTestUpload) + "](<" + escTarget + ">)\n",
		"[`src/pages/Chat.tsx:42`](<" + hdcFileScheme + url.PathEscape("src/pages/Chat.tsx:42") + ">)",
		"[`README.md`](<" + hdcFileScheme + "README.md>)",
		"[`~/notes.md`](<" + hdcFileScheme + url.PathEscape("~/notes.md") + ">)",
		"not `isTurnTransition`, `course.educg.net`, `http://10.0.0.1:8788/`, `my.local:8788`, or \"/api/v1/users\"",
		"```\n\"" + remotePreviewTestUpload + "\"\n`src/pages/Chat.tsx`\n```",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	// Local linking also links quoted paths with spaces when the file exists locally.
	hdcIsFile = func(p string) bool { return p == remotePreviewTestUpload }
	localOut, _ := hdcLinkFilePaths("Look at \""+remotePreviewTestUpload+"\" and `\""+remotePreviewTestUpload+"\"`.", "/w", "/h")
	if strings.Count(localOut, escTarget) != 2 {
		t.Fatalf("local quoted path with spaces not linked twice:\n%s", localOut)
	}

	// Herdr user bubble links quoted/bare absolute paths without affecting hdcLinkedMarkdown.
	userOut := hdcUserLinkedMarkdown("Please check \"" + remotePreviewTestUpload + "\" and https://alma.now")
	if !strings.Contains(userOut, "(<"+escTarget+">)") || !strings.Contains(userOut, "<https://alma.now>") {
		t.Fatalf("hdcUserLinkedMarkdown = %q", userOut)
	}
}

func remotePreviewPump(t *testing.T, a *App) func() {
	t.Helper()
	ch := make(chan func(), 256)
	a.post = func(fn func()) { ch <- fn }
	return func() {
		for {
			select {
			case fn := <-ch:
				fn()
			default:
				return
			}
		}
	}
}

func TestRemoteHerdrOpenFileLinkPreviewsInSidebar(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	pngBytes := remotePreviewTestPNG(t)
	var localFileHits atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/files") || strings.HasPrefix(r.URL.Path, "/api/workspaces") {
			localFileHits.Add(1)
			http.Error(w, "must not hit local server for remote herdr file: "+r.URL.Path, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(localSrv.Close)

	var remoteAbsPath atomic.Value
	var resolveStatus atomic.Int32
	resolveStatus.Store(http.StatusOK)
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/resolve-path":
			if st := resolveStatus.Load(); st != http.StatusOK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(int(st))
				_, _ = w.Write([]byte(`{"error":"Folder not found"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ws-remote","path":"/Users/me/workspace/projects/alma"}`))
		case "/api/workspaces/ws-remote/files":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[{"name":"main.go","path":"main.go","type":"file"}],"workspacePath":"/Users/me/workspace/projects/alma"}`))
		case "/api/workspaces/ws-remote/files/main.go":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":"package main\nfunc main() {}\n","language":"go","size":30,"path":"main.go"}`))
		case "/api/files-abs-binary":
			p := r.URL.Query().Get("path")
			remoteAbsPath.Store(p)
			if p == remotePreviewTestUpload {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(pngBytes)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(remoteSrv.Close)

	oldBase := bdRemoteBase
	bdRemoteBase = func(host string) string {
		if host == "mac2" {
			return remoteSrv.URL
		}
		return ""
	}
	t.Cleanup(func() { bdRemoteBase = oldBase })

	a := artConvApp(t)
	a.ctx = context.Background()
	pump := remotePreviewPump(t, a)
	a.client = api.NewClient(localSrv.URL)
	a.current, a.cv.page = "", "/agents"

	sel := &hdcSel{
		HostID:   "mac2",
		HostName: "Mac Studio",
		Remote:   true,
		Pane:     herdr.ChatPane{ID: "p1", Cwd: "/Users/me/workspace/projects/alma"},
	}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })

	tt := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Row(c).Fill().Children(func() { a.artDock(c, p) })
	}, 1280, 900)

	// Clicking the quoted / alma-file link on a remote Herdr chat opens the right
	// sidebar and loads the PNG from the remote server.
	link := hdcFileScheme + url.PathEscape(remotePreviewTestUpload)
	if !a.hdcOpenFileLink(link, 0) {
		t.Fatalf("hdcOpenFileLink returned false for remote Herdr link")
	}
	s := a.artS()
	if !s.open || s.tab != artTabFiles {
		t.Fatalf("dock after click: open=%v tab=%q", s.open, s.tab)
	}
	s.contentVisible = true

	artConvWait(t, "remote PNG preview loaded in dock", func() bool {
		pump()
		tt.Frame()
		pump()
		return s.files.view.path == remotePreviewTestUpload && !s.files.view.loading && s.files.view.img != nil
	})
	if got, _ := remoteAbsPath.Load().(string); got != remotePreviewTestUpload {
		t.Fatalf("remote /api/files-abs-binary path = %q, want %q", got, remotePreviewTestUpload)
	}
	if !s.explorerCollapsed {
		t.Fatalf("expected explorer collapsed when previewing chat file link")
	}
	if localFileHits.Load() != 0 {
		t.Fatalf("local server hit %d times for remote file", localFileHits.Load())
	}

	// Clicking a tilde path resolves via the remote pane's cwd home directory.
	if abs, _, _, ok := a.hdcRemoteFilePath("~/Library/Application Support/alma/herdr/uploads/20261228-102739-8b3a4215.png", sel); !ok || abs != remotePreviewTestUpload {
		t.Fatalf("remote tilde path = %q (%v), want %q", abs, ok, remotePreviewTestUpload)
	}

	// Clicking a relative code file with :line opens it in the dock at that line.
	if !a.hdcOpenFileLink(hdcFileScheme+"main.go:2", 0) {
		t.Fatalf("hdcOpenFileLink returned false for remote relative file")
	}
	artConvWait(t, "remote workspace file loaded in dock", func() bool {
		pump()
		tt.Frame()
		pump()
		return s.files.view.path == "main.go" && !s.files.view.loading && s.files.view.content != nil
	})
	if s.files.gotoLine != 2 && s.files.flashLine != 2 {
		t.Fatalf("expected goto/flash line 2, got goto=%d flash=%d", s.files.gotoLine, s.files.flashLine)
	}

	// Right-click menu on a remote Herdr file link offers Preview in sidebar + Copy path.
	items, ok := a.hdcFileLinkMenu(hdcMenuLink(remotePreviewTestUpload, 0, 0))
	if !ok || len(items) < 2 || items[0].Label != i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar") {
		t.Fatalf("remote hdcFileLinkMenu = %+v (ok=%v)", items, ok)
	}

	// Even if /api/workspaces/resolve-path fails (404), an external absolute file
	// on the remote computer still previews in the right sidebar.
	resolveStatus.Store(http.StatusNotFound)
	sel2 := &hdcSel{
		HostID:   "mac2",
		HostName: "Mac Studio",
		Remote:   true,
		Pane:     herdr.ChatPane{ID: "p2", Cwd: "/Users/me/deleted-folder"},
	}
	sel = sel2
	remoteAbsPath.Store("")
	if !a.hdcOpenFileLink("file://"+strings.ReplaceAll(remotePreviewTestUpload, " ", "%20"), 0) {
		t.Fatalf("hdcOpenFileLink returned false for file:// URL on 404-workspace pane")
	}
	s.contentVisible = true
	artConvWait(t, "remote PNG preview loaded without workspace", func() bool {
		pump()
		tt.Frame()
		pump()
		return s.hdErr != "" && s.files.view.path == remotePreviewTestUpload && !s.files.view.loading && s.files.view.img != nil
	})
	if localFileHits.Load() != 0 {
		t.Fatalf("local server hit %d times for remote file without workspace", localFileHits.Load())
	}
}

func TestRemoteHerdrMachinePaneOpenFileLink(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	pngBytes := remotePreviewTestPNG(t)
	var readPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/herdr/machine/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"entries":[]}`))
		case "/api/herdr/machine/read":
			readPath.Store(r.URL.Query().Get("path"))
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	a := artConvApp(t)
	a.ctx = context.Background()
	pump := remotePreviewPump(t, a)
	a.client = api.NewClient(srv.URL)
	a.current, a.cv.page = "", "/agents"

	sel := &hdcSel{
		HostID:  "local",
		Machine: "linux-box",
		Pane:    herdr.ChatPane{ID: "pm1", Cwd: "/home/me/proj"},
	}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })

	tt := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Row(c).Fill().Children(func() { a.artDock(c, p) })
	}, 1280, 900)

	if !a.hdcOpenFileLink(hdcFileScheme+url.PathEscape(remotePreviewTestUpload), 0) {
		t.Fatalf("hdcOpenFileLink returned false for hc machine pane")
	}
	s := a.artS()
	s.contentVisible = true
	artConvWait(t, "hc machine PNG preview loaded", func() bool {
		pump()
		tt.Frame()
		pump()
		return s.hdMach != nil && s.hdMach.view.path == remotePreviewTestUpload && !s.hdMach.view.loading && s.hdMach.view.img != nil
	})
	if got, _ := readPath.Load().(string); got != remotePreviewTestUpload {
		t.Fatalf("machine read path = %q, want %q", got, remotePreviewTestUpload)
	}
}

func TestRemoteAlmaChatOpenFileLinkPreviewsInSidebar(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	pngBytes := remotePreviewTestPNG(t)
	var localHits atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localHits.Add(1)
		http.Error(w, "must not hit local server for remote alma chat", http.StatusInternalServerError)
	}))
	t.Cleanup(localSrv.Close)

	var remoteAbsPath atomic.Value
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/threads/rt1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"rt1","title":"Remote Chat","messages":[]}`))
		case "/api/files-abs-binary":
			p := r.URL.Query().Get("path")
			remoteAbsPath.Store(p)
			if p == remotePreviewTestUpload {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(pngBytes)
				return
			}
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(remoteSrv.Close)

	root := artConvApp(t)
	root.ctx = context.Background()
	pump := remotePreviewPump(t, root)
	root.client = api.NewClient(localSrv.URL)
	k := root.rcMake("mac2")
	k.ctx = context.Background()
	k.post = root.post
	rc := api.NewClient(remoteSrv.URL)
	rc.Remote = true
	k.client = rc
	k.current = "rt1"
	root.rc.kids = map[string]*App{"mac2": k}
	root.rc.sel = "mac2"

	// 1. Markdown links with spaces (percent-encoded, raw, and file://) are accepted.
	for _, in := range []string{
		remotePreviewTestUpload,
		strings.ReplaceAll(remotePreviewTestUpload, " ", "%20"),
		"file://" + strings.ReplaceAll(remotePreviewTestUpload, " ", "%20"),
		"~/Library/Application Support/alma/herdr/uploads/20261228-102739-8b3a4215.png",
	} {
		if got := mxFileLinkPath(in); got == "" {
			t.Errorf("mxFileLinkPath(%q) = empty, want file path", in)
		}
	}

	// 2. User bubble quoted paths with spaces and backticked paths with spaces become links.
	quoted := `"` + remotePreviewTestUpload + `"`
	if rs := w4SplitPaths("看下 " + quoted + " 呢"); len(rs) != 1 || ("看下 "+quoted+" 呢")[rs[0][0]:rs[0][1]] != remotePreviewTestUpload {
		t.Fatalf("w4SplitPaths quoted = %v", rs)
	}
	var uo markdown.Options
	k.w4UserLinkOptions(paletteLight, &uo)
	if dest, _ := uo.CodeLink(remotePreviewTestUpload); !strings.HasPrefix(dest, w4CodeScheme) {
		t.Fatalf("user CodeLink(space path) = %q", dest)
	}
	if dest, _ := uo.CodeLink(quoted); !strings.HasPrefix(dest, w4CodeScheme) {
		t.Fatalf("user CodeLink(quoted space path) = %q", dest)
	}

	// 3. Clicking the link in a remote Alma chat with NO workspace previews the
	// remote file in the right sidebar instead of failing with "not in workspace".
	tt := ui.NewTester(func(c *ui.Context) {
		p := k.palette(c)
		ui.Row(c).Fill().Children(func() { k.artDock(c, p) })
	}, 1280, 900)

	k.tsOpenFileRef(quoted)
	s := k.artS()
	if !s.open || s.tab != artTabFiles {
		t.Fatalf("remote alma dock after tsOpenFileRef: open=%v tab=%q", s.open, s.tab)
	}
	if len(k.toasts) > 0 {
		t.Fatalf("unexpected error toast on remote alma file link: %+v", k.toasts)
	}
	s.contentVisible = true

	artConvWait(t, "remote Alma chat PNG preview loaded", func() bool {
		pump()
		tt.Frame()
		pump()
		return s.files.view.path == remotePreviewTestUpload && !s.files.view.loading && s.files.view.img != nil
	})
	if got, _ := remoteAbsPath.Load().(string); got != remotePreviewTestUpload {
		t.Fatalf("remote alma /api/files-abs-binary path = %q, want %q", got, remotePreviewTestUpload)
	}
	if !s.explorerCollapsed {
		t.Fatalf("expected explorer collapsed when previewing remote Alma file link")
	}
	if localHits.Load() != 0 {
		t.Fatalf("local server hit %d times for remote Alma chat", localHits.Load())
	}

	// 4. Right-click link menu targets the active remote Alma chat (rcFront), not local root.
	oldMenusApp := menusApp
	menusApp = root
	t.Cleanup(func() { menusApp = oldMenusApp })
	brLinkMenu()
	s.files.view = artFileView{}
	s.open = false
	menu := ui.LinkMenu(tsFileRefScheme + remotePreviewTestUpload)
	if len(menu) == 0 || menu[0].Label != i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar") {
		t.Fatalf("brLinkMenu on remote Alma chat = %+v", menu)
	}
	menu[0].Run()
	pump()
	if !k.artS().open || root.artS().open {
		t.Fatalf("brLinkMenu Preview in sidebar opened remote=%v local=%v, want remote=true local=false", k.artS().open, root.artS().open)
	}
	_ = bytes.Equal(pngBytes, pngBytes)
}
