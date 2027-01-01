package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsMoveRig is the Agents list, with its dialogs, over a host whose Alma
// keeps what it is asked to move.
type hdsMoveRig struct {
	*hdsTreeRig
	mu    sync.Mutex
	asked []string
}

func newHdsMoveRig(t *testing.T, dark bool, m herdr.Migration) *hdsMoveRig {
	t.Helper()
	r := &hdsMoveRig{hdsTreeRig: newHdsTreeRig(t, dark)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodPost {
			http.NotFound(w, q)
			return
		}
		var b map[string]any
		_ = json.NewDecoder(q.Body).Decode(&b)
		body, _ := json.Marshal(b)
		r.mu.Lock()
		r.asked = append(r.asked, q.URL.Path+" "+string(body))
		r.mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	r.sel.Store = herdr.NewStore(herdr.BackendFor(herdr.LocalHostID, srv.URL, ""))
	r.sel.State.Migration = m
	p := theme.Light()
	if dark {
		p = theme.Dark()
	}
	r.tt = ui.NewTester(func(c *ui.Context) {
		r.a.ux3Begin()
		ui.Row(c).Size(900, 640).Background(p.Background).Children(func() {
			ui.Column(c).Size(280, 640).Background(p.Sidebar).Children(func() {
				hdsTestHead(r.a, c, p, r.sel)
				ui.Column(c).Grow(1).MinHeight(0).Children(func() { r.a.hdsNav(c, p, r.sel) })
			})
		})
		r.a.hdsDialogs(c, p, r.sel)
	}, 900, 640)
	r.tt.SetDark(dark)
	r.settle()
	return r
}

func (r *hdsMoveRig) click(t *testing.T, text string) {
	t.Helper()
	if err := r.tt.Click(text); err != nil {
		t.Fatalf("%v in %q", err, r.tt.Texts())
	}
	r.settle()
}

func (r *hdsMoveRig) more(t *testing.T) {
	t.Helper()
	r.click(t, i18n.T("herdr.sidebar.filter", "Filter"))
}

// posts is what the host was asked, once n requests came.
func (r *hdsMoveRig) posts(t *testing.T, n int) []string {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		got := slices.Clone(r.asked)
		r.mu.Unlock()
		if len(got) >= n || time.Now().After(end) {
			return got
		}
	}
}

func (r *hdsMoveRig) shot(t *testing.T, name string) {
	t.Helper()
	r.tt.SetScale(2)
	r.tt.Frame()
	artThumbShot(t, r.tt, name)
	r.tt.SetScale(1)
}

// The note's button used to move every chat at once: it asks first, says
// what it means for the herdr TUI, and Cancel moves nothing (X: @darkodeve).
func TestHdsMoveToCoreAsksFirst(t *testing.T) {
	r := newHdsMoveRig(t, false, herdr.Migration{Known: true, Core: "running", Legacy: 12})
	if !r.tt.HasText("12 chats are in the herdr TUI") {
		t.Fatalf("no note: %q", r.tt.Texts())
	}
	r.click(t, "Move to Herdr Core…")
	if !r.tt.HasText("Move 12 chats to Herdr Core?") || !r.tt.HasText("They leave the herdr TUI") {
		t.Fatalf("not asked: %q", r.tt.Texts())
	}
	r.shot(t, "move-ask-core")
	r.click(t, "Cancel")
	if r.a.hds.pending != nil || r.tt.HasText("Move 12 chats to Herdr Core?") {
		t.Fatal("Cancel left the dialog open")
	}
	r.click(t, "Move to Herdr Core…")
	r.tt.KeyDown(ui.KeyEscape)
	r.settle()
	if r.a.hds.pending != nil {
		t.Fatal("Esc left the dialog open")
	}
	if got := r.posts(t, 0); len(got) != 0 {
		t.Fatalf("moved without a yes: %q", got)
	}
	r.click(t, "Move to Herdr Core…")
	r.click(t, "Move")
	if got := r.posts(t, 1); len(got) != 1 || got[0] != "/api/herdr/migrate {}" {
		t.Fatalf("asked %q", got)
	}
}

// Every chat goes back from the More menu, asked first.
func TestHdsMoveAllBackFromTheMenu(t *testing.T) {
	r := newHdsMoveRig(t, true, herdr.Migration{Known: true, Core: "running", OnCore: 6})
	if r.tt.HasText("Move back…") {
		t.Fatal("a note though nothing moved")
	}
	r.a.hds.migrateClosed = map[string]bool{herdr.LocalHostID: true}
	r.more(t)
	if r.tt.HasText("Move all to Herdr Core…") {
		t.Fatal("offers Herdr Core with no chat in the TUI")
	}
	r.shot(t, "move-menu-back")
	r.click(t, "Move all to herdr TUI…")
	if r.a.hds.moreMenu || !r.tt.HasText("Move 6 chats to the herdr TUI?") {
		t.Fatalf("not asked: %q", r.tt.Texts())
	}
	r.shot(t, "move-ask-tui")
	r.click(t, "Move")
	if got := r.posts(t, 1); len(got) != 1 || got[0] != `/api/herdr/move-to-tui {"all":true}` {
		t.Fatalf("asked %q", got)
	}
	if r.a.hds.hdsMigrateClosed(herdr.LocalHostID) {
		t.Fatal("the note that says how it goes is still closed")
	}
}

// Into Herdr Core from the menu: only while the note doesn't offer it.
func TestHdsMoveAllMenuItems(t *testing.T) {
	core, tui := "Move all to Herdr Core…", "Move all to herdr TUI…"
	for name, c := range map[string]struct {
		m         herdr.Migration
		closed    bool
		core, tui bool
	}{
		"the note offers it":  {herdr.Migration{Known: true, Core: "running", Legacy: 3}, false, false, false},
		"the note was closed": {herdr.Migration{Known: true, Core: "running", Legacy: 3}, true, true, false},
		"kept in the TUI":     {herdr.Migration{Known: true, Core: "running", Legacy: 3, Stay: true}, false, true, false},
		"some on each":        {herdr.Migration{Known: true, Core: "running", Legacy: 3, OnCore: 2, Stay: true}, false, true, true},
		"on their way":        {herdr.Migration{Known: true, Core: "running", Legacy: 3, OnCore: 2, Back: herdr.MoveBack{Started: true, Running: true}}, true, false, false},
		"an older Alma":       {herdr.Migration{}, false, false, false},
	} {
		r := newHdsMoveRig(t, false, c.m)
		r.a.hds.migrateClosed = map[string]bool{herdr.LocalHostID: c.closed}
		r.more(t)
		if got := r.tt.HasText(core); got != c.core {
			t.Errorf("%s: into Herdr Core %v, want %v", name, got, c.core)
		}
		if got := r.tt.HasText(tui); got != c.tui {
			t.Errorf("%s: into the TUI %v, want %v", name, got, c.tui)
		}
	}
}

func TestHdsMoveNoteOf(t *testing.T) {
	busy := []herdr.MigrateSkipped{{PaneID: "hc:p1", Title: "Port the server", Reason: "busy"}}
	k := func(m herdr.Migration) herdr.Migration { m.Known, m.Core = true, "running"; return m }
	for name, c := range map[string]struct {
		m                          herdr.Migration
		onTui                      bool
		title, detail, button, ask string
		left                       int
	}{
		"offered":       {k(herdr.Migration{Legacy: 1}), false, "1 chat is in the herdr TUI", "Herdr Core fits", "Move to Herdr Core…", "moveAllCore", 0},
		"moved":         {k(herdr.Migration{Started: true, Finished: true, Moved: 4, OnCore: 4}), false, "Every chat is on Herdr Core", "", "Move back…", "moveAllTui", 0},
		"moved, no TUI": {k(herdr.Migration{Started: true, Finished: true, Moved: 4}), false, "Every chat is on Herdr Core", "", "", "", 0},
		"some to come":  {k(herdr.Migration{Started: true, Finished: true, Auto: true, Legacy: 2, OnCore: 4}), false, "2 chats will move", "Each moves once", "Move back…", "moveAllTui", 0},
		"some stayed":   {k(herdr.Migration{Started: true, Finished: true, Legacy: 1, Moved: 4, OnCore: 4, Skipped: busy}), false, "Moved 4 to Herdr Core", "1 stayed", "Move the rest", "", 1},
		"going back":    {k(herdr.Migration{Back: herdr.MoveBack{Started: true, Running: true, Total: 5, Done: 2, Current: "Fix it"}}), false, "Moving to the herdr TUI… 2/5", "Fix it", "", "", 0},
		"back":          {k(herdr.Migration{Stay: true, Legacy: 5, Back: herdr.MoveBack{Started: true, Finished: true, Moved: 5}}), false, "Moved 5 to the herdr TUI", "New workspaces still open", "", "", 0},
		"back for good": {k(herdr.Migration{Stay: true, Legacy: 5, Back: herdr.MoveBack{Started: true, Finished: true, Moved: 5}}), true, "Moved 5 to the herdr TUI", "", "", "", 0},
		"not all back":  {k(herdr.Migration{Stay: true, Legacy: 4, OnCore: 1, Back: herdr.MoveBack{Started: true, Finished: true, Moved: 4, Skipped: busy}}), false, "Moved 4 to the herdr TUI", "1 stayed on Herdr Core", "Move the rest", "", 1},
		"back, failed":  {k(herdr.Migration{Stay: true, OnCore: 4, Back: herdr.MoveBack{Started: true, Finished: true, Error: "herdr is not running"}}), false, "Couldn't move to the herdr TUI", "herdr is not running", "Move the rest", "", 0},
	} {
		n := hdsMoveNoteOf(c.m, c.onTui)
		if !strings.HasPrefix(n.title, c.title) || !strings.HasPrefix(n.detail, c.detail) || c.detail == "" && n.detail != "" ||
			n.button != c.button || n.ask != c.ask || len(n.left) != c.left || n.tui != c.m.Back.Started || n.busy != c.m.Busy() {
			t.Errorf("%s: %+v", name, n)
		}
	}
}

// "Move the rest" goes the way the move before it went.
func TestHdsMoveTheRest(t *testing.T) {
	r := newHdsMoveRig(t, false, herdr.Migration{Known: true, Core: "running", Legacy: 4, OnCore: 1, Stay: true,
		Back: herdr.MoveBack{Started: true, Finished: true, Total: 5, Done: 5, Moved: 4,
			Skipped: []herdr.MigrateSkipped{{PaneID: "hc:t2", Title: "Move the queue to SQLite", Reason: "busy"}}}})
	r.shot(t, "move-back-left")
	r.click(t, "Move the rest")
	if got := r.posts(t, 1); len(got) != 1 || got[0] != `/api/herdr/move-to-tui {"all":true}` {
		t.Fatalf("asked %q", got)
	}
}

// TestHdsMoveBackShots renders the note's new states and the other
// languages into $ALMA_SHOTS.
func TestHdsMoveBackShots(t *testing.T) {
	if os.Getenv("ALMA_SETTINGS_SHOTS") == "" {
		t.Skip("no shots asked for")
	}
	t.Cleanup(func() { i18n.SetLanguage("en") })
	for name, m := range map[string]herdr.Migration{
		"moved": {Started: true, Finished: true, Auto: true, Total: 6, Done: 6, Moved: 6, OnCore: 6},
		"going": {OnCore: 4, Stay: true, Back: herdr.MoveBack{Started: true, Running: true, Total: 6, Done: 2, Current: "Rewrite the pricing page"}},
		"back":  {Legacy: 6, Stay: true, Back: herdr.MoveBack{Started: true, Finished: true, Total: 6, Done: 6, Moved: 6}},
	} {
		m.Known, m.Core = true, "running"
		r := newHdsMoveRig(t, name == "going", m)
		r.shot(t, "move-note-"+name)
	}
	for _, l := range []string{"zh", "ja", "ru"} {
		i18n.SetLanguage(l)
		r := newHdsMoveRig(t, false, herdr.Migration{Known: true, Core: "running", Legacy: 3, OnCore: 6, Stay: true})
		r.more(t)
		r.shot(t, "move-menu-"+l)
		r.a.hds.moreMenu = false
		r.a.hdsAsk(&hdsPending{kind: "moveAllTui"})
		r.settle()
		r.shot(t, "move-ask-"+l)
	}
}
