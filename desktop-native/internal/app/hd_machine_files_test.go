package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A pane on another of hc's machines gets that machine's folder in the
// dock, listed and read through the server's machine routes, never this
// computer's folder of the same path (Discord: yuan2514).
func TestHdMachineFilesListedThere(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		asked = append(asked, r.URL.Path+" "+q.Get("machine")+" "+q.Get("dir")+q.Get("path"))
		mu.Unlock()
		switch r.URL.Path {
		case "/api/herdr/machine/list":
			if q.Get("dir") == "/srv/app/src" {
				w.Write([]byte(`{"entries":[{"name":"main.go","dir":false}]}`))
				return
			}
			w.Write([]byte(`{"entries":[{"name":"src","dir":true},{"name":"README.md","dir":false}]}`))
		case "/api/herdr/machine/read":
			if q.Get("path") == "/srv/app/big.bin" {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.Write([]byte("# on mac2\n"))
		case "/api/herdr/upload":
			mu.Lock()
			asked[len(asked)-1] = r.URL.Path + " " + q.Get("machine")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"path":"/Users/me/Library/Application Support/alma/herdr/uploads/20261228-shot.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := artConvApp(t)
	a.client = api.NewClient(srv.URL)
	a.current, a.cv.page = "", "/agents"
	sel := &hdcSel{HostID: "local", Pane: herdr.ChatPane{ID: "p1", Cwd: "/srv/app"}, Machine: "mac2"}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })
	artStatesMu.Lock()
	artHdStates[a] = &artState{hd: true, open: true, tab: artTabFiles}
	artStatesMu.Unlock()
	t.Cleanup(func() { artStatesMu.Lock(); delete(artHdStates, a); artStatesMu.Unlock() })

	a.artHdBind(artHdOwnerOf(sel))
	s := a.artS()
	m := s.hdMach
	if m == nil || m.machine != "mac2" || m.root != "/srv/app" || s.wsID != "" {
		t.Fatalf("not bound to mac2's folder: %+v ws=%q", m, s.wsID)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			done := ok()
			mu.Unlock()
			if done {
				return
			}
		}
		t.Fatalf("timed out: %s", what)
	}
	wait("root listed", func() bool { d := m.dirs["/srv/app"]; return d != nil && !d.loading && len(d.entries) == 2 })
	if e := m.dirs["/srv/app"].entries; !e[0].Dir || e[0].Name != "src" || e[1].Name != "README.md" {
		t.Fatalf("entries: %+v", e)
	}
	a.hdMachLoad(m, "/srv/app/src")
	wait("folder listed", func() bool { d := m.dirs["/srv/app/src"]; return d != nil && !d.loading && len(d.entries) == 1 })

	a.hdMachOpen(m, "/srv/app/README.md")
	wait("file read", func() bool { return !m.view.loading })
	if m.view.kind != outViewMarkdown || m.view.text != "# on mac2\n" || m.view.msg != "" {
		t.Fatalf("view: %+v", m.view)
	}
	a.hdMachOpen(m, "/srv/app/big.bin")
	wait("big file", func() bool { return !m.view.loading })
	if m.view.msg == "" || m.view.text != "" {
		t.Fatalf("too large a file shown: %+v", m.view)
	}

	// Videos and PDFs open via streaming apBinaryPreview without buffering into
	// RAM or hitting the old 8 MB limit.
	beforeCount := len(asked)
	a.hdMachOpen(m, "/srv/app/promo.mp4")
	if m.view.loading || m.view.artKind != artKindVideo || m.view.msg != "" {
		t.Fatalf("video view: %+v", m.view)
	}
	if len(asked) != beforeCount {
		t.Fatalf("video should stream via apServer, not buffer via HerdrMachineRead")
	}
	if u := hdMachFileURL(a.client, "mac2", "/srv/app/promo.mp4"); u != srv.URL+"/api/herdr/machine/read?machine=mac2&path=%2Fsrv%2Fapp%2Fpromo.mp4" {
		t.Fatalf("hdMachFileURL = %q", u)
	}

	// Machine chat image URLs read from /api/herdr/machine/read rather than local disk.
	sel.Backend = herdr.NewChatBackend("local", srv.URL)
	if u := hdcImageURLFor(sel, "/Users/me/Library/Application Support/alma/herdr/uploads/shot.png"); u != srv.URL+"/api/herdr/machine/read?machine=mac2&path=%2FUsers%2Fme%2FLibrary%2FApplication+Support%2Falma%2Fherdr%2Fuploads%2Fshot.png" {
		t.Fatalf("hdcImageURLFor machine = %q", u)
	}
	if up, err := sel.Backend.UploadTo(context.Background(), []byte("PNG"), "image/png", "", "mac2"); err != nil || up != "/Users/me/Library/Application Support/alma/herdr/uploads/20261228-shot.png" {
		t.Fatalf("UploadTo machine = %q, err=%v", up, err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, q := range asked {
		if q[len(q)-1] == ' ' {
			t.Fatalf("asked without a path: %q", q)
		}
	}
	if len(asked) == 0 || asked[0] != "/api/herdr/machine/list mac2 /srv/app" {
		t.Fatalf("asked: %q", asked)
	}

	// Back on this computer's pane: the machine's folder is let go.
	sel.Machine, sel.Pane.Cwd = "", t.TempDir()
	a.artHdBind(artHdOwnerOf(sel))
	if s.hdMach != nil {
		t.Fatal("a pane here kept another machine's folder")
	}
}
