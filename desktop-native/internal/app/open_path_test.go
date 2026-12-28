package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type openPathFakeServer struct {
	mu           sync.Mutex
	workspaces   []api.Workspace
	createdWS    []map[string]string
	createdTh    []map[string]any
	failThread   bool
	conflictOnce bool
	wsSeq        int
	thSeq        int
}

func (f *openPathFakeServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces":
			_ = json.NewEncoder(w).Encode(f.workspaces)
		case r.Method == http.MethodPost && r.URL.Path == "/api/workspaces":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.createdWS = append(f.createdWS, body)
			if f.conflictOnce {
				f.conflictOnce = false
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "Workspace with this path already exists"})
				return
			}
			f.wsSeq++
			ws := api.Workspace{
				ID:         fmt.Sprintf("ws-new-%d", f.wsSeq),
				Path:       body["path"],
				Name:       body["name"],
				ShowInList: true,
			}
			f.workspaces = append(f.workspaces, ws)
			_ = json.NewEncoder(w).Encode(ws)
		case r.Method == http.MethodPost && r.URL.Path == "/api/threads":
			if f.failThread {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "thread unavailable"})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.createdTh = append(f.createdTh, body)
			f.thSeq++
			id := fmt.Sprintf("th-%d", f.thSeq)
			wsID, _ := body["workspaceId"].(string)
			th := api.Thread{
				ID:          id,
				Title:       api.NewThreadTitle,
				WorkspaceID: &wsID,
			}
			_ = json.NewEncoder(w).Encode(th)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/threads/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/threads/")
			var found *api.Thread
			for i := range f.createdTh {
				tid := fmt.Sprintf("th-%d", i+1)
				if tid == id {
					wsID, _ := f.createdTh[i]["workspaceId"].(string)
					found = &api.Thread{ID: id, Title: api.NewThreadTitle, WorkspaceID: &wsID}
				}
			}
			if found == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ThreadWithMessages{Thread: *found})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/workspaces/"):
			rest := strings.TrimPrefix(r.URL.Path, "/api/workspaces/")
			wsID, _, _ := strings.Cut(rest, "/")
			for _, ws := range f.workspaces {
				if ws.ID == wsID {
					if strings.HasSuffix(rest, "/files") {
						_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
						return
					}
					_ = json.NewEncoder(w).Encode(ws)
					return
				}
			}
			http.NotFound(w, r)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	})
}

func openPathHarness(t *testing.T, f *openPathFakeServer) (*App, func(func() bool)) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)

	a := New()
	posted := make(chan func(), 128)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	drain := func(want func() bool) {
		t.Helper()
		end := time.Now().Add(3 * time.Second)
		for !want() && time.Now().Before(end) {
			select {
			case fn := <-posted:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	return a, drain
}

func TestOpenPathFolderReuseAndCreate(t *testing.T) {
	root := t.TempDir()
	existingDir := filepath.Join(root, "existing-proj")
	newDir := filepath.Join(root, "brand-new")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Also test symlink resolution matching the existing workspace.
	linkDir := filepath.Join(root, "existing-link")
	hasSymlink := os.Symlink(existingDir, linkDir) == nil

	f := &openPathFakeServer{
		workspaces: []api.Workspace{
			{ID: "ws-existing", Path: existingDir, Name: "existing-proj", ShowInList: true},
		},
	}
	a, drain := openPathHarness(t, f)
	a.sb.workspaces = append([]api.Workspace(nil), f.workspaces...)
	a.sb.wsLoaded = true

	// Start in Herdr view to verify switching back to Alma chat view.
	a.cv.page = "/agents/local"
	a.current = ""

	target := existingDir
	if hasSymlink {
		target = linkDir
	}
	a.openPathRequest(target)
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-1" })

	if a.current != "th-1" {
		t.Fatalf("current = %q, want th-1", a.current)
	}
	if a.cv.page != "" || a.hdsOn() {
		t.Fatalf("expected Alma chat view, cv.page=%q hdsOn=%v", a.cv.page, a.hdsOn())
	}
	f.mu.Lock()
	if len(f.createdWS) != 0 {
		t.Fatalf("reused existing workspace, should not create new one: %+v", f.createdWS)
	}
	if len(f.createdTh) != 1 || f.createdTh[0]["workspaceId"] != "ws-existing" {
		t.Fatalf("createdTh = %+v, want workspaceId=ws-existing", f.createdTh)
	}
	f.mu.Unlock()

	if s := a.artS(); !s.open || s.tab != artTabFiles || s.lastCurrent != "th-1" {
		t.Fatalf("folder mode dock = open:%v tab:%q lastCurrent:%q", s.open, s.tab, s.lastCurrent)
	}
	// artThreadSwitch on the next frame must keep the dock open.
	a.artThreadSwitch()
	if !a.artS().open {
		t.Fatal("artThreadSwitch closed the dock right after openPath")
	}

	// Opening a new folder creates a workspace and refreshes a.sb.workspaces.
	a.openPathRequest(newDir)
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-2" })
	if a.current != "th-2" {
		t.Fatalf("current = %q, want th-2", a.current)
	}
	f.mu.Lock()
	if len(f.createdWS) != 1 || f.createdWS[0]["path"] != newDir || f.createdWS[0]["name"] != "brand-new" {
		t.Fatalf("createdWS = %+v", f.createdWS)
	}
	if len(f.createdTh) != 2 || f.createdTh[1]["workspaceId"] != "ws-new-1" {
		t.Fatalf("createdTh[1] = %+v", f.createdTh[1])
	}
	f.mu.Unlock()

	foundNew := false
	for _, ws := range a.sb.workspaces {
		if ws.ID == "ws-new-1" && ws.Path == newDir {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("new workspace not reflected in a.sb.workspaces: %+v", a.sb.workspaces)
	}
}

func TestOpenPathFolderAlreadyExistsConflictFallback(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "raced-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Server already knows about dir, client's cache does not yet.
	f := &openPathFakeServer{
		workspaces:   []api.Workspace{{ID: "ws-server", Path: dir, Name: "raced-proj", ShowInList: true}},
		conflictOnce: true,
	}
	a, drain := openPathHarness(t, f)
	a.sb.workspaces = []api.Workspace{} // stale empty cache
	a.sb.wsLoaded = true

	a.openPathRequest(dir)
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-1" })
	if a.current != "th-1" {
		t.Fatalf("current = %q, want th-1", a.current)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.createdTh) != 1 || f.createdTh[0]["workspaceId"] != "ws-server" {
		t.Fatalf("expected conflict fallback to reuse ws-server, got %+v", f.createdTh)
	}
}

func TestOpenPathSingleFileDeepestWorkspaceAndComposerRef(t *testing.T) {
	root := t.TempDir()
	outer := filepath.Join(root, "foo")
	inner := filepath.Join(outer, "nested")
	sibling := filepath.Join(root, "foobar")
	nestedFile := filepath.Join(inner, "src", "main.go")
	siblingFile := filepath.Join(sibling, "notes.md")

	for _, p := range []string{filepath.Dir(nestedFile), sibling} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(nestedFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingFile, []byte("# notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	remoteHost := "ssh-box"
	archived := "2026-01-01T00:00:00Z"
	f := &openPathFakeServer{
		workspaces: []api.Workspace{
			{ID: "ws-outer", Path: outer, Name: "foo", ShowInList: true},
			{ID: "ws-inner", Path: inner, Name: "nested", ShowInList: true},
			// Same path as inner/src, but remote/archived: MUST be ignored!
			{ID: "ws-remote", Path: filepath.Dir(nestedFile), Name: "remote", RemoteHostID: &remoteHost, ShowInList: true},
			{ID: "ws-archived", Path: filepath.Dir(nestedFile), Name: "archived", ArchivedAt: &archived, ShowInList: true},
		},
	}
	a, drain := openPathHarness(t, f)
	a.sb.workspaces = append([]api.Workspace(nil), f.workspaces...)
	a.sb.wsLoaded = true

	// 1) Deepest active local workspace wins (ws-inner, not ws-outer, not ws-remote/archived).
	a.openPathRequest(nestedFile)
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-1" })

	if a.current != "th-1" {
		t.Fatalf("current = %q, want th-1", a.current)
	}
	f.mu.Lock()
	if len(f.createdWS) != 0 {
		t.Fatalf("should reuse ws-inner, createdWS=%+v", f.createdWS)
	}
	if len(f.createdTh) != 1 || f.createdTh[0]["workspaceId"] != "ws-inner" {
		t.Fatalf("createdTh = %+v, want ws-inner", f.createdTh)
	}
	f.mu.Unlock()

	wantURI := apFileURI("ws-inner", "src/main.go")
	if got := a.draft["th-1"]; !strings.Contains(got, "@main.go") {
		t.Fatalf("draft = %q, want @main.go chip", got)
	}
	if mat := a.cmpRefMaterialize("th-1", a.draft["th-1"]); !strings.Contains(mat, "@[main.go]("+wantURI+")") {
		t.Fatalf("materialized = %q, want %s", mat, wantURI)
	}
	if a.cmp.refFocus == nil || *a.cmp.refFocus != "th-1" {
		t.Fatalf("expected composer focused on th-1, got %v", a.cmp.refFocus)
	}
	if a.generating["th-1"] || a.cmp.submitting {
		t.Fatal("single-file open must never auto-send")
	}
	s := a.artS()
	if !s.open || s.tab != artTabFiles || s.files.pending != "src/main.go" {
		t.Fatalf("file preview dock = open:%v tab:%q pending:%q", s.open, s.tab, s.files.pending)
	}

	// 2) Boundary check: /tmp/.../foobar/notes.md must NOT match workspace /tmp/.../foo!
	a.openPathRequest(siblingFile)
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-2" })

	f.mu.Lock()
	if len(f.createdWS) != 1 || f.createdWS[0]["path"] != sibling || f.createdWS[0]["name"] != "foobar" {
		t.Fatalf("expected new workspace for sibling dir %s, got %+v", sibling, f.createdWS)
	}
	if len(f.createdTh) != 2 || f.createdTh[1]["workspaceId"] != "ws-new-1" {
		t.Fatalf("createdTh[1] = %+v", f.createdTh[1])
	}
	f.mu.Unlock()

	wantSiblingURI := apFileURI("ws-new-1", "notes.md")
	if mat := a.cmpRefMaterialize("th-2", a.draft["th-2"]); !strings.Contains(mat, "@[notes.md]("+wantSiblingURI+")") {
		t.Fatalf("sibling materialized = %q, want %s", mat, wantSiblingURI)
	}
	if s := a.artS(); !s.open || s.tab != artTabFiles || s.files.pending != "notes.md" {
		t.Fatalf("sibling preview dock = open:%v tab:%q pending:%q", s.open, s.tab, s.files.pending)
	}
}

func TestOpenPathFallbackToHomeDraftOnThreadError(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "readme.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &openPathFakeServer{
		workspaces: []api.Workspace{{ID: "ws-1", Path: dir, Name: "proj", ShowInList: true}},
		failThread: true,
	}
	a, drain := openPathHarness(t, f)
	a.sb.workspaces = append([]api.Workspace(nil), f.workspaces...)
	a.sb.wsLoaded = true
	a.current = "old-thread"

	a.openPathRequest(file)
	drain(func() bool { return !a.openPathHasPending() && a.current == "" })

	if a.current != "" {
		t.Fatalf("current = %q, want empty home draft on fallback", a.current)
	}
	if sel := a.cmpWsSelection(""); sel.id != "ws-1" {
		t.Fatalf("home workspace = %q, want ws-1", sel.id)
	}
	wantURI := apFileURI("ws-1", "readme.md")
	if mat := a.cmpRefMaterialize("", a.draft[""]); !strings.Contains(mat, "@[readme.md]("+wantURI+")") {
		t.Fatalf("home draft materialized = %q, want %s", mat, wantURI)
	}
}

func TestOpenPathColdStartQueueing(t *testing.T) {
	dir := t.TempDir()
	f := &openPathFakeServer{
		workspaces: []api.Workspace{{ID: "ws-cold", Path: dir, Name: filepath.Base(dir), ShowInList: true}},
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)

	a := New()
	posted := make(chan func(), 128)
	a.post = func(fn func()) { posted <- fn }
	drain := func(want func() bool) {
		end := time.Now().Add(3 * time.Second)
		for !want() && time.Now().Before(end) {
			select {
			case fn := <-posted:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}

	// Cold start: client is nil; StartMinimized should also be cleared.
	a.gd1.startMin = startMinHide
	a.menusDeliverLink("alma://open?path=" + url.QueryEscape(dir))

	if !a.openPathHasPending() {
		t.Fatal("expected request queued during cold start")
	}
	if a.gd1.startMin != "" {
		t.Fatalf("expected startMin cleared, got %q", a.gd1.startMin)
	}
	if a.current != "" {
		t.Fatalf("should not process before client & workspaces ready; current=%q", a.current)
	}

	// Attach client and trigger flush (simulates Connect -> sbFetchWorkspaces -> flush).
	a.client = api.NewClient(srv.URL)
	a.openPathFlush()
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-1" })

	if !a.sb.wsLoaded {
		t.Fatal("expected workspaces fetched during cold-start flush")
	}
	if a.current != "th-1" {
		t.Fatalf("current = %q, want th-1 after cold-start flush", a.current)
	}
	f.mu.Lock()
	if len(f.createdTh) != 1 || f.createdTh[0]["workspaceId"] != "ws-cold" {
		t.Fatalf("createdTh = %+v", f.createdTh)
	}
	f.mu.Unlock()
}

func TestOpenPathDeepLinkAndErrors(t *testing.T) {
	root := t.TempDir()
	spacedDir := filepath.Join(root, "my folder 中文")
	file := filepath.Join(spacedDir, "hello world.txt")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &openPathFakeServer{}
	a, drain := openPathHarness(t, f)
	a.sb.workspaces = []api.Workspace{}
	a.sb.wsLoaded = true

	// 1) alma://open?path=... with encoded spaces & CJK.
	a.menusDeliverLink("alma://open?path=" + url.QueryEscape(file))
	drain(func() bool { return !a.openPathHasPending() && a.current == "th-1" })
	if a.current != "th-1" {
		t.Fatalf("current = %q, want th-1", a.current)
	}
	if !strings.Contains(a.draft["th-1"], "@hello world.txt") {
		t.Fatalf("draft = %q, want @hello world.txt", a.draft["th-1"])
	}

	// 2) Missing path produces localized error toast across en/zh/ja/ru.
	missing := filepath.Join(root, "no-such-file.txt")
	for _, tc := range []struct {
		lang string
		want string
	}{
		{"en", "Path could not be found:"},
		{"zh", "找不到路径："},
		{"ja", "パスが見つかりません："},
		{"ru", "Путь не найден:"},
		{"ko", "경로를 찾을 수 없어요:"},
	} {
		i18n.SetLanguage(tc.lang)
		a.toasts = nil
		a.menusDeliverLink("alma://open?path=" + url.QueryEscape(missing))
		if len(a.toasts) == 0 || !strings.Contains(a.toasts[len(a.toasts)-1].title, tc.want) {
			t.Fatalf("lang=%s: toasts=%+v, want %q", tc.lang, a.toasts, tc.want)
		}
	}
	i18n.SetLanguage("en")

	// 3) Empty path in alma://open produces an error toast cleanly.
	a.toasts = nil
	a.menusDeliverLink("alma://open")
	if len(a.toasts) == 0 {
		t.Fatal("expected error toast for empty alma://open")
	}

	// 4) Unreadable file (skip on Windows or root where chmod 000 is still readable).
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		secret := filepath.Join(root, "unreadable.txt")
		if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(secret, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(secret, 0o600) })
		a.toasts = nil
		a.openPathRequest(secret)
		if len(a.toasts) == 0 || !strings.Contains(a.toasts[len(a.toasts)-1].title, "Cannot read path:") {
			t.Fatalf("unreadable toasts = %+v", a.toasts)
		}
	}
}

func TestOpenPathLinkStaysHere(t *testing.T) {
	if openPathIsAway("//server/share", "/", "darwin") {
		t.Error("only Windows reaches a server by its path")
	}
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths are cleaned by Windows")
	}
	for p, away := range map[string]bool{
		`file://server/share`:            true,
		`file://server/share/a.txt`:      true,
		`file:////server/share`:          true,
		`\\server\share`:                 true,
		`//server/share`:                 true,
		`/\server\share`:                 true,
		`\\?\UNC\server\share`:           true,
		`\\.\pipe\x`:                     true,
		`\\wsl.localhost.example.com\a`:  true,
		`C:\Users\me`:                    false,
		`C:/Users/me`:                    false,
		`file:///C:/Users/me`:            false,
		`file://localhost/C:/Users/me`:   false,
		`\\?\C:\Users\me`:                false,
		`\\wsl.localhost\Ubuntu\home\me`: false,
		`\\wsl$\Ubuntu\home\me`:          false,
	} {
		if got := openPathIsAway(p, `C:\Users\me`, "windows"); got != away {
			t.Errorf("%s: away = %v, want %v", p, got, away)
		}
	}
}

func TestOpenPathsFromArgs(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "proj")
	fileA := filepath.Join(subDir, "a b.md")
	dashFile := filepath.Join(root, "-dash.txt")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileA, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dashFile, []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}

	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(fileA)}).String()
	args := []string{
		"-psn_0_12345",
		"--client-only",
		"--updated",
		"alma://open?path=" + url.QueryEscape(subDir),
		"https://alma.now",
		"nonexistent-arg",
		"proj",      // relative to root
		subDir,      // duplicate of "proj" -> deduplicated
		fileURL,     // file:// URL with spaces
		"--",        // end of flags
		"-dash.txt", // accepted after "--"
	}
	got := openPathsFromArgs(args, root)
	want := []string{filepath.Clean(subDir), filepath.Clean(fileA), filepath.Clean(dashFile)}
	if len(got) != len(want) {
		t.Fatalf("openPathsFromArgs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	// Windows drive-root trailing quote quirk ("C:\"" -> "C:\") and file:///C:/...
	if p := openPathFixWinDriveQuote(`C:"`, "windows"); p != `C:\` {
		t.Errorf("openPathFixWinDriveQuote = %q, want C:\\", p)
	}
	if p, ok := openPathNormalizeForOS("file:///C:/Users/me/my%20file.txt", "", "windows"); !ok || !strings.HasPrefix(p, "C:") || !strings.Contains(p, "my file.txt") {
		t.Errorf("windows file URL = %q %v", p, ok)
	}
	if _, ok := openPathNormalizeForOS("alma://new?prompt=hi", "", "linux"); ok {
		t.Error("alma:// URL should be skipped")
	}
}
