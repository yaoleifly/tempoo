package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ncDock is the herdr page with its dock, taken through a new chat's first
// message by the code that does it (hdsCreate): what each frame does to the
// route and the dock, without drawing.
type ncDock struct {
	t  *testing.T
	a  *App
	s  *artState
	ch chan func()
}

// The folders' workspaces are named after them: /repo/alma is ws-alma.
func newNcDock(t *testing.T) *ncDock {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/workspaces/resolve-path" {
			var body struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ws-" + filepath.Base(body.Path), "path": body.Path})
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	a := New()
	t.Cleanup(a.Close)
	d := &ncDock{t: t, a: a, ch: make(chan func(), 256)}
	a.post = func(fn func()) { d.ch <- fn }
	a.client = api.NewClient(srv.URL)
	a.settingsTree = map[string]any{}
	reg := herdr.NewRegistry("http://127.0.0.1:1", nil, nil)
	reg.Refresh()
	t.Cleanup(reg.Close)
	a.hds.reg, a.hds.watched = reg, map[string]bool{}
	a.current, a.cv.page = "", "/agents"
	d.s = a.artSFor(true)
	t.Cleanup(func() { artStatesMu.Lock(); delete(artHdStates, a); artStatesMu.Unlock() })
	return d
}

// frame is a frame of the page and its dock, then the answers it asked for.
func (d *ncDock) frame() {
	d.t.Helper()
	step := func() {
		d.a.hdsFollowRoute()
		d.a.artThreadSwitch()
	}
	step()
	quiet := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		select {
		case fn := <-d.ch:
			fn()
			step()
			quiet = 0
		case <-time.After(5 * time.Millisecond):
			if quiet++; !d.s.binding && quiet > 4 {
				return
			}
		}
	}
	d.t.Fatal("the dock never settled")
}

// chat goes to a chat already open, in a folder.
func (d *ncDock) chat(id, cwd string) {
	d.t.Helper()
	h := &d.a.hds
	h.fresh, h.freshHost, h.freshUntil = herdr.Pane{ID: id, Cwd: cwd}, herdr.LocalHostID, time.Now().Add(time.Minute)
	d.a.navigate(herdr.PaneRoute(herdr.LocalHostID, id))
	d.frame()
	if got := d.a.artOwner(); got != "hd:"+herdr.LocalHostID+":"+id {
		d.t.Fatalf("on %q, want chat %s", got, id)
	}
}

// newChat goes to the new-chat page of a folder: no pane, so no dock.
func (d *ncDock) newChat(cwd, pane string) *hdsCreating {
	d.t.Helper()
	cr := &hdsCreating{id: hdsCreatingID(), host: herdr.LocalHostID, store: d.a.hds.reg.Store(herdr.LocalHostID),
		ws: herdr.Workspace{ID: "w1"}, cwd: cwd, lazy: true, pane: pane}
	d.a.hds.creating = cr
	d.a.navigate(herdr.PaneRoute(cr.host, cr.id))
	d.frame()
	if got := d.a.artOwner(); got != "" {
		d.t.Fatalf("the new-chat page's dock belongs to %q", got)
	}
	return cr
}

// started waits until the first message is through and the chat is there.
func (d *ncDock) started(cr *hdsCreating) {
	d.t.Helper()
	for end := time.Now().Add(5 * time.Second); cr.busy; {
		select {
		case fn := <-d.ch:
			fn()
		case <-time.After(5 * time.Millisecond):
			if time.Now().After(end) {
				d.t.Fatal("the chat never started")
			}
		}
	}
	d.frame()
}

func (d *ncDock) want(what string, open bool, tab string) {
	d.t.Helper()
	if d.s.open != open || open && d.s.tab != tab {
		d.t.Fatalf("%s: dock open=%v on %q, want open=%v on %q", what, d.s.open, d.s.tab, open, tab)
	}
}

// left is the page with chat "old" in alma, its dock left open on tab.
func (d *ncDock) left(tab string) *ncDock {
	d.t.Helper()
	d.chat("old", ncAlma)
	d.a.artOpen(tab)
	d.frame()
	d.want("the chat before", true, tab)
	return d
}

const ncAlma, ncMagpie = "/repo/alma", "/repo/magpie"

// A new chat has no dock until one is opened in it, whatever the chat before
// was showing and whatever its folder was last on.
func TestNewChatStartsWithItsDockClosed(t *testing.T) {
	for _, tab := range []string{artTabTerminal, artTabFiles} {
		t.Run("left on "+tab, func(t *testing.T) {
			d := newNcDock(t).left(tab)
			cr := d.newChat(ncAlma, "new")
			d.want("the new-chat page", false, "")
			d.a.hdsCreate(cr, false)
			d.started(cr)
			d.want("the new chat", false, "")
			d.chat("old", ncAlma)
			d.want("back in the chat before", true, tab)
		})
	}

	// 2026-12-27: sent, a look at another project's chat while the agent
	// started, and back.
	t.Run("another chat looked at meanwhile", func(t *testing.T) {
		d := newNcDock(t).left(artTabTerminal)
		d.chat("other", ncMagpie)
		d.a.artOpen(artTabTerminal)
		cr := d.newChat(ncAlma, "new")
		d.chat("other", ncMagpie)
		d.a.hdsCreate(cr, false)
		d.started(cr)
		d.chat("other", ncMagpie) // no snapshot lists it here: only one is held as just made
		d.want("the other chat, still on screen", true, artTabTerminal)
		d.a.hds.fresh = herdr.Pane{ID: "new", Cwd: ncAlma}
		d.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "new"))
		d.frame()
		d.want("the new chat", false, "")
	})

	// An Alma chat has a dock of its own, which this is none of.
	t.Run("an Alma chat looked at meanwhile", func(t *testing.T) {
		d := newNcDock(t).left(artTabTerminal)
		cr := d.newChat(ncAlma, "new")
		d.a.current = "t1"
		own := d.a.artS()
		own.open, own.tab, own.lastCurrent = true, artTabTerminal, "t1"
		t.Cleanup(func() { artStatesMu.Lock(); delete(artStates, d.a); artStatesMu.Unlock() })
		d.a.hdsCreate(cr, false)
		for end := time.Now().Add(5 * time.Second); cr.busy && time.Now().Before(end); {
			select {
			case fn := <-d.ch:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
		if !own.open {
			t.Fatal("the Alma chat's dock closed")
		}
		d.a.current = ""
		d.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "new"))
		d.frame()
		d.want("the new chat", false, "")
	})

	// herdr gives a new pane the id a closed one had.
	t.Run("an id used before", func(t *testing.T) {
		d := newNcDock(t).left(artTabTerminal)
		d.chat("other", ncMagpie)
		cr := d.newChat(ncAlma, "old")
		d.a.hdsCreate(cr, false)
		d.started(cr)
		d.want("the new chat", false, "")
	})
}

// Every chat's dock is found as it was left there.
func TestEachChatKeepsItsDock(t *testing.T) {
	d := newNcDock(t).left(artTabTerminal)
	// The same project, on another tab.
	d.chat("second", ncAlma)
	d.want("a chat not opened before", false, "")
	d.a.artOpen(artTabCommit)
	d.frame()
	d.chat("other", ncMagpie)
	d.want("another project's", false, "")
	d.chat("old", ncAlma)
	d.want("the first", true, artTabTerminal)
	d.chat("second", ncAlma)
	d.want("the second", true, artTabCommit)
	d.a.artSetOpen(false)
	d.frame()
	d.chat("old", ncAlma)
	d.want("the first, the second closed", true, artTabTerminal)
	d.chat("second", ncAlma)
	d.want("the second, closed", false, "")
	d.a.artSetOpen(true)
	d.frame()
	d.want("the second, opened again", true, artTabCommit)

	// Away on an Alma chat and back.
	d.a.current = "t1"
	d.a.artS().lastCurrent = "t1"
	t.Cleanup(func() { artStatesMu.Lock(); delete(artStates, d.a); artStatesMu.Unlock() })
	d.a.artThreadSwitch()
	d.a.current = ""
	d.chat("second", ncAlma)
	d.want("back from an Alma chat", true, artTabCommit)

	// And the next time Alma runs.
	artStatesMu.Lock()
	delete(artHdStates, d.a)
	artStatesMu.Unlock()
	d.s = d.a.artSFor(true)
	d.chat("old", ncAlma)
	d.want("the first, after a relaunch", true, artTabTerminal)
	d.chat("other", ncMagpie)
	d.want("another project's, after a relaunch", false, "")
}

// The project's last tab is where a chat's dock first opens; a tab picked is
// the chat's from then on.
func TestChatDockTab(t *testing.T) {
	t.Run("opened with no tab named", func(t *testing.T) {
		d := newNcDock(t)
		artSaveTab("ws-magpie", artTabCommit)
		d.chat("one", ncMagpie)
		d.a.artSetOpen(true)
		d.frame()
		d.want("on the project's last", true, artTabCommit)
		artSaveTab("ws-magpie", artTabTerminal)
		d.chat("two", ncAlma)
		d.chat("one", ncMagpie)
		d.want("on its own since", true, artTabCommit)
	})

	// Picked before the answer about the folder is in: it stays, and is that
	// project's last, not the one's whose chat was on screen before.
	t.Run("picked at once", func(t *testing.T) {
		d := newNcDock(t).left(artTabFiles)
		artSaveTab("ws-magpie", artTabTerminal)
		d.chat("new", ncMagpie)
		d.a.artOpen(artTabCommit)
		d.frame()
		if d.s.wsID != "ws-magpie" {
			t.Fatalf("bound to %q, want ws-magpie", d.s.wsID)
		}
		d.want("the chat", true, artTabCommit)
		if a, m := artSavedTab("ws-alma"), artSavedTab("ws-magpie"); a != artTabFiles || m != artTabCommit {
			t.Fatalf("saved %q for alma and %q for magpie", a, m)
		}
	})

	// The agent goes on in another folder (a worktree): the tab being read
	// stays, whatever that folder was last on.
	t.Run("its folder moves", func(t *testing.T) {
		d := newNcDock(t).left(artTabFiles)
		artSaveTab("ws-tree", artTabTerminal)
		owner := d.a.artOwner()
		d.s.hdWantOwner, d.s.hdWant = owner, "/repo/tree"
		d.a.artHdBind(owner)
		d.frame()
		if d.s.wsID != "ws-tree" {
			t.Fatalf("bound to %q, want ws-tree", d.s.wsID)
		}
		d.want("gone on in a worktree", true, artTabFiles)
	})
}

// A dock opened in the same breath as going to a chat is that chat's: the
// page follows the route only on its next frame.
func TestDockOpenedOnTheWayToAChat(t *testing.T) {
	d := newNcDock(t).left(artTabTerminal)
	h := &d.a.hds
	h.fresh, h.freshHost, h.freshUntil = herdr.Pane{ID: "new", Cwd: ncMagpie}, herdr.LocalHostID, time.Now().Add(time.Minute)
	d.a.navigate(herdr.PaneRoute(herdr.LocalHostID, "new"))
	d.a.artOpen(artTabDiff)
	d.want("still on the chat before", true, artTabTerminal)
	d.frame()
	d.want("the chat gone to", true, artTabDiff)
	d.chat("old", ncAlma)
	d.want("the chat before", true, artTabTerminal)

	// The new-chat page has no dock, and opening one there opens none later.
	cr := d.newChat(ncAlma, "newer")
	d.a.artOpen(artTabTerminal)
	d.a.hdsCreate(cr, false)
	d.started(cr)
	d.want("the newer chat", false, "")
}

// In a split the dock is the routed chat's, also when what opens it is in
// the other one.
func TestDockOpenedFromASplitsOtherChat(t *testing.T) {
	d := newNcDock(t)
	d.chat("routed", ncAlma)
	g := d.a.hdg()
	g.over = &hdcSel{HostID: herdr.LocalHostID, Pane: herdr.ChatPane{ID: "beside", Cwd: ncAlma}}
	d.a.artOpen(artTabDiff)
	g.over = nil
	d.frame()
	d.want("the routed chat", true, artTabDiff)
	d.chat("beside", ncAlma)
	d.want("the other one", false, "")
}

// Going to another chat puts its dock in place in the frame that shows the
// chat. Only a dock the person opens or closes slides.
func TestChatDockSlidesOnlyWhenToggled(t *testing.T) {
	d := newNcDock(t).left(artTabFiles)
	tt := ui.NewTester(func(c *ui.Context) {
		d.a.hdsFollowRoute()
		ui.Row(c).Fill().Children(func() {
			ui.Box(c.Key("main")).Grow(1).FillHeight()
			d.a.artDock(c, theme.Light())
		})
	}, 1500, 800)
	drain := func() {
		for {
			select {
			case fn := <-d.ch:
				fn()
			case <-time.After(20 * time.Millisecond):
				return
			}
		}
	}
	settle := func() {
		for range 5 {
			drain()
			tt.Advance(200 * time.Millisecond)
			tt.Frame()
		}
	}
	goTo := func(id string) {
		d.a.hds.fresh = herdr.Pane{ID: id, Cwd: ncAlma}
		d.a.navigate(herdr.PaneRoute(herdr.LocalHostID, id))
		tt.Frame()
	}
	settle()
	full := d.a.artEffectiveWidth(1500)
	if d.s.curW != full {
		t.Fatalf("the open dock is %v wide, want %v", d.s.curW, full)
	}
	for range 2 {
		goTo("closed")
		if d.s.curW != 0 || d.s.animating || d.s.contentVisible {
			t.Fatalf("a chat with no dock came up beside one %v wide (animating %v)", d.s.curW, d.s.animating)
		}
		settle()
		goTo("old")
		if d.s.curW != full || d.s.animating || !d.s.contentVisible {
			t.Fatalf("back in the chat its dock is %v wide (animating %v), want %v at once", d.s.curW, d.s.animating, full)
		}
		settle()
	}
	for _, open := range []bool{false, true} {
		d.a.artSetOpen(open)
		tt.Frame()
		tt.Advance(time.Second / 20)
		if w := d.s.curW; w <= 0 || w >= full {
			t.Fatalf("open=%v by hand: %v wide after 50 ms, want it on its way", open, w)
		}
		settle()
	}
}

// Records of chats that are gone do not pile up.
func TestChatDocksAreForgotten(t *testing.T) {
	d := newNcDock(t)
	for i := range artHdDocksMax + 3 {
		d.a.artHdDockKeep("hd:gone:"+strconv.Itoa(i), artHdDock{Open: true})
	}
	m := artHdDocks()
	if len(m) != artHdDocksMax {
		t.Fatalf("%d docks kept, want %d", len(m), artHdDocksMax)
	}
	if last := "hd:gone:" + strconv.Itoa(artHdDocksMax+2); !m[last].Open {
		t.Fatal("the newest was dropped")
	}
	artHdDockDrop("gone", strconv.Itoa(artHdDocksMax+2))
	if len(artHdDocks()) != artHdDocksMax-1 {
		t.Fatal("a pane made just now kept the dock of the id's last one")
	}
}
