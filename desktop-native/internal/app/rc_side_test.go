package app

import (
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// rcSideWindow is a window on another computer, mac-mini: this computer's
// App with one chat, the mac-mini's with two (the first one open), and the
// mac-mini's herdr running one agent, listed in Alma's sidebar.
func rcSideWindow(t *testing.T) (r, k *App, tt *ui.Tester, frames func(int)) {
	t.Helper()
	dir, _ := os.MkdirTemp("", "rcside")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "prefs.json"))
	f := &hdsAgentsFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if at := strings.TrimPrefix(q.URL.Path, "/api/herdr-remote/t/pc"); at != q.URL.Path {
			q.URL.Path = at
			if f.serve(w, q) {
				return
			}
		}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	ch := make(chan func(), 1024)
	post := func(fn func()) { ch <- fn }
	on := map[string]any{"ui": map[string]any{"sidebarMergeAgents": true}}
	r, _ = liveApp()
	r.post, r.settingsTree = post, on
	r.threads[0].Title = "On this computer"
	r.hds.reg = herdr.NewRegistry(srv.URL, rcFakeRemote{[]herdr.RemoteHost{{ID: "pc", Label: "mac-mini"}}}, hdsPrefs{})
	r.hds.watched = map[string]bool{}
	t.Cleanup(r.hds.reg.Close)
	r.hds.reg.Refresh()
	r.rc.loaded, r.rc.aligned = true, true

	k, _ = liveApp()
	k.post, k.settingsTree = post, on
	k.rc.parent, k.rc.host = r, "pc"
	k.connected = true
	now := time.Now().UTC().Format(time.RFC3339)
	k.threads = []api.Thread{{ID: "k1", Title: "Plan the spring trip", UpdatedAt: now}, {ID: "k2", Title: "Notes on the garden", UpdatedAt: now}}
	k.current = "k1"
	for i := range k.threads {
		k.state(k.threads[i].ID).data = &api.ThreadWithMessages{Thread: k.threads[i]}
	}
	r.rc.kids = map[string]*App{"pc": k}
	r.rcSelect("pc")

	tt = ui.NewTester(r.View, 1200, 760)
	frames = func(n int) {
		for range n {
			for drained := false; !drained; {
				select {
				case fn := <-ch:
					fn()
				default:
					drained = true
				}
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames(2)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !r.hdsMergeShows(); {
		frames(2)
		time.Sleep(10 * time.Millisecond)
	}
	if !r.hdsMergeShows() {
		t.Fatal("the mac-mini's agent never came")
	}
	frames(40)
	return r, k, tt, frames
}

const rcSideAgent = "Refactor the hosts list"

func rcSideShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_SIDEBAR_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestRcSideMergedAgentsByMode(t *testing.T) {
	r, k, tt, frames := rcSideWindow(t)
	for _, mode := range []string{"project", "gtd"} {
		r.sidebarMode = mode
		k.sbTouch()
		frames(40)
		if k.sidebarMode != mode || !tt.HasText(rcSideAgent) {
			t.Errorf("%s sidebar missing agent: %v", mode, tt.Texts())
		}
	}
	r.settingsTree = nil
	frames(40)
	if tt.HasText(rcSideAgent) {
		t.Error("agent still visible with merging off")
	}
}

// Discord: Kayphoon. With another computer picked, "Show Herdr agents in
// Alma's sidebar" lists that computer's agents over its chats; an agent
// opened from there keeps that computer's sidebar beside it, and each of
// its chats opens from it, the one open before too.
func TestRcSideListsAgentsOnAnotherComputer(t *testing.T) {
	r, k, tt, frames := rcSideWindow(t)
	has := func(when string, want bool, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if tt.HasText(s) != want {
				t.Fatalf("%s: %q shown %v, want %v\n%v", when, s, !want, want, tt.Texts())
			}
		}
	}
	if r.rcFront() != k {
		t.Fatal("the mac-mini's chat is not the window's")
	}
	has("at rest", true, rcSideAgent, "Plan the spring trip", "Notes on the garden")
	has("at rest", false, "On this computer")
	if o := k.ux3.order; len(o) != 3 || o[0].Pane != "p1" || !o[0].Merged || o[1].Thread == "" {
		t.Fatalf("⌘1–9: %+v", o)
	}
	rcSideShot(t, tt, "rc-side-1-rest")

	open := func(how string) {
		t.Helper()
		frames(30)
		if got, want := r.cvRoute(), herdr.PaneRoute("pc", "p1"); got != want {
			t.Fatalf("%s: route %q, want %q", how, got, want)
		}
		if r.hdsSidebarOn() || r.rcSideKid() != k || k.current != "k1" {
			t.Fatalf("%s: herdr's sidebar %v, side %v, its chat %q", how, r.hdsSidebarOn(), r.rcSideKid() == k, k.current)
		}
		has(how, true, "Plan the spring trip", "Notes on the garden", rcSideAgent)
		has(how, false, "On this computer", "Back to “On this computer”")
	}
	left := func(how, id string) {
		t.Helper()
		frames(30)
		if r.hdsOn() || r.rcFront() != k || k.current != id || k.rc.side.held {
			t.Fatalf("%s: agent still shown %v, chat %q, want %q", how, r.hdsOn(), k.current, id)
		}
		if r.hds.mergeStay {
			t.Fatalf("%s: the sidebar is still held", how)
		}
		for _, h := range k.navBack {
			if herdr.IsAgentsPath(h) {
				t.Fatalf("%s: the agent is in the mac-mini's history %q", how, k.navBack)
			}
		}
	}

	tt.Click(rcSideAgent)
	open("clicked")
	rcSideShot(t, tt, "rc-side-2-agent")
	tt.Click("Notes on the garden")
	left("another chat", "k2")
	k.navigate("k1")
	frames(10)

	// ⌘1 opens the agent, and the chat that was open opens again.
	tt.Key(ui.Cmd, ui.Key1)
	open("⌘1")
	tt.Click("Plan the spring trip")
	left("the chat open before", "k1")

	// The same from the keys, and a new chat is the mac-mini's.
	k.ux3Open(ux3Target{Host: "pc", Pane: "p1", Merged: true})
	open("opened again")
	k.ux3Open(ux3Target{Thread: "k1"})
	left("⌘2", "k1")
	k.ux3Open(ux3Target{Host: "pc", Pane: "p1", Merged: true})
	open("and again")
	r.goBack()
	left("back", "k1")
	k.ux3Open(ux3Target{Host: "pc", Pane: "p1", Merged: true})
	open("and once more")
	k.newChat()
	left("new chat", "")
}

// Off, or with herdr's own sidebar beside the agent, nothing changes.
func TestRcSideOnlyWhereAlmasSidebarStays(t *testing.T) {
	r, k, tt, frames := rcSideWindow(t)
	r.hdsOpenPane("pc", "p1") // from herdr's side
	frames(30)
	if !r.hdsSidebarOn() || r.rcSideKid() != nil {
		t.Fatal("herdr's own sidebar gave way")
	}
	if tt.HasText("Notes on the garden") {
		t.Fatal("the mac-mini's chats on herdr's side")
	}
	r.navigate("")
	off := map[string]any{"ui": map[string]any{"sidebarMergeAgents": false}}
	r.settingsTree, k.settingsTree = off, off
	frames(30)
	if tt.HasText(rcSideAgent) || !tt.HasText("Notes on the garden") {
		t.Fatalf("off: %v", tt.Texts())
	}
}
