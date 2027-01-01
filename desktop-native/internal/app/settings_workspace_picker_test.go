package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// X: @4swYgvF1v935664: Remote folder… listed only the hosts Alma's own chats
// know and ~/.ssh/config's, not the computers added on the agents page. They
// are among the hosts, each once, and a click registers one under its name
// and opens its folders. Shots go to $HDS_SHOTS.
func TestRemoteFolderListsAddedComputers(t *testing.T) {
	var mu sync.Mutex
	var created []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		out := any(map[string]any{})
		switch r.Method + " " + r.URL.Path {
		case "GET /api/remote-hosts":
			out = []map[string]any{{"id": "h1", "name": "studio", "sshTarget": "me@studio.local", "source": "manual"}}
		case "GET /api/remote-hosts/ssh-config":
			out = []map[string]any{{"alias": "vps"}, {"alias": "box"}}
		case "GET /api/herdr/machines":
			out = map[string]any{"available": true, "machines": []map[string]any{
				{"name": "studio", "target": "ssh://me@studio.local"}, // a host already
				{"name": "build", "target": "ssh://me@10.0.0.7:2222"},
				{"name": "box", "target": "ssh://box"}, // ~/.ssh/config's alias
			}}
		case "POST /api/remote-hosts":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			created = append(created, body)
			out = map[string]any{"id": "h2", "name": body["name"], "sshTarget": body["sshTarget"], "source": "manual"}
		case "GET /api/remote-hosts/h2/browse":
			out = map[string]any{"path": "/home/me", "parent": "/home", "entries": []map[string]any{{"name": "api", "isDirectory": true}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	a := New()
	t.Cleanup(a.Close)
	updates := make(chan func(), 64)
	a.post = func(fn func()) { updates <- fn }
	a.client = api.NewClient(srv.URL)
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(p.Background)
		a.tkRemoteDialog(c, p)
	}, 720, 560)
	step := func() {
		for len(updates) > 0 {
			(<-updates)()
		}
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
			if step(); ok() {
				return
			}
		}
		t.Fatalf("timed out waiting for %s; texts=%v", what, tt.Texts())
	}
	shot := func(name string) {
		dir := os.Getenv("HDS_SHOTS")
		if dir == "" {
			return
		}
		for _, dark := range []bool{true, false} {
			n := name + "-light.png"
			if p = theme.Light(); dark {
				p, n = theme.Dark(), name+"-dark.png"
			}
			for range 30 {
				step()
			}
			var buf bytes.Buffer
			_ = png.Encode(&buf, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, n), buf.Bytes(), 0o644)
		}
	}
	count := func(s string) (n int) {
		for _, x := range tt.Texts() {
			if x == s {
				n++
			}
		}
		return n
	}

	a.tkOpenRemotePicker("")
	waitFor("the hosts", func() bool { return tt.HasText("studio") && tt.HasText("vps") })
	for range 30 {
		step()
	}
	shot("remote-folder-hosts")
	if !tt.HasText("me@10.0.0.7:2222") {
		t.Fatalf("the added computer isn't listed; texts=%v", tt.Texts())
	}
	if n := count("me@studio.local"); n != 1 {
		t.Errorf("a host that is an added computer too is listed %d times", n)
	}
	if l := a.tk.ws.picker.cfgHosts; len(l) != 1 || l[0].Alias != "vps" {
		t.Errorf("box is listed as a computer and as an alias: %+v", l)
	}
	if err := tt.Click("build"); err != nil {
		t.Fatal(err)
	}
	waitFor("its folders", func() bool { return a.tk.ws.picker.browse != nil && tt.HasText("api") })
	shot("remote-folder-browse")
	mu.Lock()
	defer mu.Unlock()
	if len(created) != 1 || created[0]["name"] != "build" || created[0]["sshTarget"] != "me@10.0.0.7:2222" {
		t.Fatalf("registered %v", created)
	}
	for _, m := range a.tk.ws.picker.computers {
		if m.Name == "build" {
			t.Error("a registered computer is still among the ones to add")
		}
	}
}
