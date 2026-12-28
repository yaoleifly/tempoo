//go:build e2e

package app

// Boards against an in-memory boards server (board.ts's rules for
// placing and starting cards) in front of the faked herdr: make a board,
// add cards, drag one to In progress, then let the server move cards on
// and tell the app with board_changed.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type bdFake struct {
	mu      sync.Mutex
	boards  []*bdBoard
	cards   []*bdCard
	n       int
	moves   []string // "id column index" of every PATCH that moved a card
	gathers int      // POST /gather calls
}

func (f *bdFake) id(prefix string) string { f.n++; return fmt.Sprintf("%s_%d", prefix, f.n) }

func (f *bdFake) board(key string) *bdBoard {
	for _, b := range f.boards {
		if b.ID == key || strings.EqualFold(b.Name, key) {
			return b
		}
	}
	return nil
}

func (f *bdFake) card(id string) *bdCard {
	for _, c := range f.cards {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (f *bdFake) column(boardID, col string, except string) []*bdCard {
	var out []*bdCard
	for _, c := range f.cards {
		if c.BoardID == boardID && c.Column == col && c.ID != except {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// place is board.ts's place: index among the column's other cards;
// none = the bottom on a column change, else where it was.
func (f *bdFake) place(c *bdCard, col string, index *int) {
	others := f.column(c.BoardID, col, c.ID)
	i := len(others)
	if index != nil {
		i = max(0, min(*index, len(others)))
	} else if col == c.Column {
		i = 0
		for _, o := range others {
			if o.Order < c.Order {
				i++
			}
		}
	}
	from := c.Column
	c.Column = col
	order := append(append(append([]*bdCard{}, others[:i]...), c), others[i:]...)
	for k, o := range order {
		o.Order = k
	}
	if from != col {
		for k, o := range f.column(c.BoardID, from, c.ID) {
			o.Order = k
		}
	}
}

func (f *bdFake) counts(b *bdBoard) {
	b.Counts = bdCounts{}
	for _, c := range f.cards {
		if c.BoardID != b.ID {
			continue
		}
		switch c.Column {
		case "todo":
			b.Counts.Todo++
		case "doing":
			b.Counts.Doing++
		case "review":
			b.Counts.Review++
		case "done":
			b.Counts.Done++
		}
		if c.NeedsYou {
			b.Counts.NeedsYou++
		}
	}
}

func (f *bdFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	js := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(status int, msg string) {
		js(status, map[string]any{"error": map[string]any{"code": "bad_request", "message": msg}})
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	str := func(k string) (string, bool) { v, ok := in[k].(string); return v, ok }
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/boards"), "/"), "/")
	if parts[0] == "" {
		parts = nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	switch {
	case len(parts) == 0 && r.Method == http.MethodGet:
		out := []bdBoard{}
		for _, b := range f.boards {
			f.counts(b)
			out = append(out, *b)
		}
		js(200, map[string]any{"boards": out})
	case len(parts) == 0 && r.Method == http.MethodPost:
		name, _ := str("name")
		if strings.TrimSpace(name) == "" {
			fail(400, "A board needs a name.")
			return
		}
		if f.board(name) != nil {
			fail(400, "There is already a board called "+name+".")
			return
		}
		b := &bdBoard{ID: f.id("b"), Name: strings.TrimSpace(name), CreatedAt: now, UpdatedAt: now}
		b.Workspace, _ = str("workspace")
		b.Cwd, _ = str("cwd")
		b.Agent, _ = str("agent")
		f.boards = append(f.boards, b)
		js(200, map[string]any{"board": b})
	case len(parts) >= 2 && parts[0] == "cards":
		c := f.card(parts[1])
		if c == nil {
			fail(404, "No such card.")
			return
		}
		switch {
		case len(parts) == 2 && r.Method == http.MethodDelete:
			var rest []*bdCard
			for _, o := range f.cards {
				if o.ID != c.ID {
					rest = append(rest, o)
				}
			}
			f.cards = rest
			js(200, map[string]any{"ok": true})
		case len(parts) == 2 && r.Method == http.MethodPatch:
			c.Error = ""
			if v, ok := str("title"); ok {
				c.Title = v
			}
			if v, ok := str("body"); ok {
				c.Body = v
			}
			col, hasCol := str("column")
			var index *int
			if v, ok := in["index"].(float64); ok {
				i := int(v)
				index = &i
			}
			if hasCol || index != nil {
				if !hasCol {
					col = c.Column
				}
				f.moves = append(f.moves, fmt.Sprintf("%s %s %v", c.ID, col, in["index"]))
				f.place(c, col, index)
				if col == "doing" && c.Chat == nil {
					c.Chat = &bdChat{PaneID: "p1", WorkspaceID: "w1", Workspace: "alma", Agent: "claude", Status: "working", Title: "Raising the timeout to 30s"}
					c.StartedAt = now
				}
			}
			c.UpdatedAt = now
			js(200, map[string]any{"card": c})
		case len(parts) == 3 && parts[2] == "send" && r.Method == http.MethodPost:
			f.place(c, "doing", nil)
			c.NeedsYou, c.LastReply = false, ""
			if c.Chat != nil {
				c.Chat.Status = "working"
			}
			js(200, map[string]any{"card": c})
		default:
			fail(404, "Not found.")
		}
	default:
		b := f.board(parts[0])
		if b == nil {
			fail(404, "No such board.")
			return
		}
		switch {
		case len(parts) == 1 && r.Method == http.MethodGet:
			out := []bdCard{}
			for _, col := range bdColumns {
				for _, c := range f.column(b.ID, col, "") {
					out = append(out, *c)
				}
			}
			f.counts(b)
			js(200, map[string]any{"board": b, "cards": out})
		case len(parts) == 1 && r.Method == http.MethodPatch:
			if v, ok := str("name"); ok {
				b.Name = v
			}
			if v, ok := str("workspace"); ok {
				b.Workspace = v
			}
			if v, ok := str("cwd"); ok {
				b.Cwd = v
			}
			if v, ok := str("agent"); ok {
				b.Agent = v
			}
			if v, ok := in["parallel"].(float64); ok {
				b.Parallel = int(v)
			}
			if v, ok := in["follow"].(bool); ok {
				b.Follow = v
			}
			js(200, map[string]any{"board": b})
		case len(parts) == 2 && parts[1] == "gather" && r.Method == http.MethodPost:
			// board.ts's gather: an agent chat no card holds becomes a card
			// in the column of its state, once.
			f.gathers++
			added := 0
			held := false
			for _, c := range f.cards {
				if c.Chat != nil && c.Chat.PaneID == "p3" {
					held = true
				}
			}
			if !held {
				c := &bdCard{ID: f.id("c"), BoardID: b.ID, Title: "Port the server to Go", Column: "doing", CreatedAt: now, UpdatedAt: now, StartedAt: now,
					Chat: &bdChat{PaneID: "p3", WorkspaceID: "w1", Workspace: "alma", Agent: "codex", Status: "working", Title: "Port the server to Go"}}
				c.Order = len(f.column(b.ID, "doing", ""))
				f.cards = append(f.cards, c)
				added++
			}
			f.counts(b)
			js(200, map[string]any{"board": b, "added": added, "cards": []string{}, "paneId": "p9"})
		case len(parts) == 2 && parts[1] == "cards" && r.Method == http.MethodPost:
			title, _ := str("title")
			c := &bdCard{ID: f.id("c"), BoardID: b.ID, Title: title, Column: "todo", CreatedAt: now, UpdatedAt: now}
			c.Body, _ = str("body")
			c.Order = len(f.column(b.ID, "todo", ""))
			f.cards = append(f.cards, c)
			js(200, map[string]any{"card": c})
		default:
			fail(404, "Not found.")
		}
	}
}

// bdFakeServer serves /api/boards* from f and everything else from the
// faked herdr (its socket too).
func bdFakeServer(t *testing.T, f *bdFake) string {
	t.Helper()
	herdrURL, _ := url.Parse(hdsFakeHerdr(t))
	proxy := httputil.NewSingleHostReverseProxy(herdrURL)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/boards", f.serve)
	mux.HandleFunc("/api/boards/", f.serve)
	mux.Handle("/", proxy)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestE2EBdLight(t *testing.T) { bdE2E(t, false) }
func TestE2EBdDark(t *testing.T)  { bdE2E(t, true) }

func bdE2E(t *testing.T, dark bool) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	llm := fakeLLM(t) // the dock runs a card in an Alma chat
	// One per run: the server keeps the first run's provider, whose fake LLM has gone.
	prov := "fake" + scheme
	pb, _ := json.Marshal(map[string]any{"id": prov, "name": "Fake " + scheme, "type": "custom", "apiKey": "x", "baseURL": llm,
		"enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"})
	if r, err := http.Post(base+"/api/providers", "application/json", strings.NewReader(string(pb))); err != nil {
		t.Fatal(err)
	} else {
		r.Body.Close()
	}
	if err := api.NewClient(base).UpdateSettings(context.Background(), map[string]any{
		"chat":       map[string]any{"defaultModel": prov + ":fake-1"},
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
	}); err != nil {
		t.Fatal(err)
	}
	fb := &bdFake{}
	fake := bdFakeServer(t, fb)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	a.hds.foldedRead, a.hds.byWorkspace = true, true
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	tt.SetDark(dark)
	a.hdsConnect(fake)
	a.Connect(base)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p, base: base}
	e.settle(t, "connect", func() bool { return a.connected && a.threadsReady && a.hds.reg != nil })
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	name := func(s string) string { return "bd-" + scheme + "-" + s }
	away := func() { tt.Move(1270, 810) }
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
		e.idle(350 * time.Millisecond)
	}
	typeIn := func(s string) {
		tt.Type(s)
		e.drain()
		tt.Frame()
	}
	fetched := func(what string, cond func() bool) {
		t.Helper()
		e.wait(t, what, func() bool { return a.bdSt().inflight == 0 && cond() })
		e.idle(400 * time.Millisecond)
	}

	click("Herdr")
	e.wait(t, "boards probed", func() bool { return a.bdSt().probed })
	if !a.bdSt().avail {
		t.Fatal("Boards not available against the fake")
	}
	e.idle(300 * time.Millisecond)
	if !tt.HasText("Boards") {
		t.Fatal("no Boards entry in the sidebar")
	}
	click("Boards")
	if a.cvRoute() != bdRoute {
		t.Fatalf("route = %q", a.cvRoute())
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("1-empty"))

	// New board.
	click("New board")
	typeIn("Alma 0.5")
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("2-new-board"))
	// The place is a Select of the computer's workspaces and folders.
	// It starts at the workspace the sidebar is in.
	space := a.hdsSelected().State.Snapshot.Workspaces[0]
	ws, place := space.Label, bdSpacePlace(space.Label, space.Folder)
	if got := a.bdSt().form.place; got != place {
		t.Fatalf("New board starts at %q, want the selected workspace %q", got, place)
	}
	var trig ui.Rect // the dialog's trigger: rightmost, past the sidebar's chips
	for _, r := range tt.FindAll(ws) {
		if r.X > trig.X {
			trig = r
		}
	}
	tt.ClickAt(trig.X+trig.W/2, trig.Y+trig.H/2)
	e.idle(350 * time.Millisecond)
	if !a.bdSt().form.placeSel.open {
		t.Fatal("the place Select did not open")
	}
	if !tt.HasText("Choose folder…") {
		t.Fatal("no Choose folder… in the place Select")
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("2b-place"))
	var item *ui.Rect
	for _, r := range tt.FindAll(ws) {
		if r.Y > trig.Y && r.X >= trig.X-1 { // the list under the trigger, not the sidebar's
			item = &r
			break
		}
	}
	if item == nil {
		t.Fatalf("workspace %q not listed in the place Select", ws)
	}
	tt.ClickAt(item.X+item.W/2, item.Y+item.H/2)
	e.idle(350 * time.Millisecond)
	if got := a.bdSt().form.place; got != place {
		t.Fatalf("place = %q, want %q", got, place)
	}
	click("Create board")
	fetched("board created", func() bool {
		return len(a.bdSt().boards) == 1 && a.bdSt().boardID != "" && a.bdSt().cardsFor == a.bdSt().boardID
	})
	if b := fb.board("Alma 0.5"); b == nil {
		t.Fatal("the server has no board Alma 0.5")
	} else if b.Workspace != ws {
		t.Fatalf("board workspace = %q, want %q", b.Workspace, ws)
	}

	// Cards: Enter adds and keeps the composer open for the next.
	click("Add card")
	titles := []string{"Fix login timeout", "Raise the upload limit to 50 MB", "Sidebar flickers on resize", "Write the 0.5 release notes"}
	for _, s := range titles {
		typeIn(s)
		tt.Key(0, ui.KeyEnter)
		e.drain()
		fetched("card "+s, func() bool { return a.bdSt().card(bdFind(a, s)) != nil })
	}
	tt.Key(0, ui.KeyEscape)
	e.idle(300 * time.Millisecond)
	if a.bdSt().adding {
		t.Fatal("Escape left the composer open")
	}
	if n := len(a.bdSt().column("todo")); n != 4 {
		t.Fatalf("todo has %d cards", n)
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("3-todo"))

	// Drag "Fix login timeout" into In progress.
	src, ok := tt.Find("Fix login timeout")
	if !ok {
		t.Fatal("no card Fix login timeout")
	}
	dst, ok := tt.Find("In progress")
	if !ok {
		t.Fatal("no In progress column")
	}
	x0, y0 := src.X+20, src.Y+src.H/2
	x1, y1 := dst.X+60, dst.Y+80
	tt.Move(x0, y0)
	tt.Frame()
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 12; i++ {
		f := float32(i) / 12
		tt.Move(x0+(x1-x0)*f, y0+(y1-y0)*f)
		tt.Advance(16 * time.Millisecond)
	}
	e.idle(100 * time.Millisecond)
	if a.bdSt().overCol != "doing" {
		t.Fatalf("over column = %q mid-drag", a.bdSt().overCol)
	}
	shot(t, tt, name("4-dragging"))
	tt.Release(x1, y1)
	e.drain()
	tt.Frame()
	moved := bdFind(a, "Fix login timeout")
	if cd := a.bdSt().card(moved); cd == nil || cd.Column != "doing" {
		t.Fatal("the drop did not move the card at once")
	}
	fetched("moved", func() bool { cd := a.bdSt().card(moved); return cd != nil && cd.Chat != nil })
	away()
	e.idle(400 * time.Millisecond)
	shot(t, tt, name("5-dropped"))

	// Reorder within To do: the last card to the top.
	last := bdFind(a, "Write the 0.5 release notes")
	src, _ = tt.Find("Write the 0.5 release notes")
	top, _ := tt.Find("Raise the upload limit to 50 MB")
	x0, y0 = src.X+20, src.Y+src.H/2
	x1, y1 = top.X+20, top.Y+2
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 10; i++ {
		f := float32(i) / 10
		tt.Move(x0+(x1-x0)*f, y0+(y1-y0)*f)
		tt.Advance(16 * time.Millisecond)
	}
	tt.Release(x1, y1)
	e.drain()
	fetched("reordered", func() bool { return true })
	if col := a.bdSt().column("todo"); len(col) == 0 || col[0].ID != last {
		t.Fatalf("todo after reorder: %v", bdTitles(col))
	}

	// The server moves cards on its own: the first stops and waits for
	// review, another is blocked in progress, one couldn't start.
	fb.mu.Lock()
	lim := fb.card(bdFind(a, "Raise the upload limit to 50 MB"))
	fb.place(lim, "doing", nil)
	lim.Chat = &bdChat{PaneID: "p4", WorkspaceID: "w1", Workspace: "alma", Agent: "codex", Status: "blocked", Title: "Asking which proxy to change"}
	lim.NeedsYou = true
	login := fb.card(moved)
	fb.place(login, "review", nil)
	login.Chat.Status = "done"
	login.LastReply = "Raised the login timeout to 30s and added a retry with backoff. Tests pass; the e2e login suite is green."
	flick := fb.card(bdFind(a, "Sidebar flickers on resize"))
	flick.Error = "Say where it runs: set the board’s workspace or folder (or the card’s)."
	done := &bdCard{ID: fb.id("c"), BoardID: login.BoardID, Title: "Bump Electron to 30", Column: "done",
		Chat: &bdChat{PaneID: "p5", Workspace: "alma", Agent: "claude", Status: "gone"}}
	fb.cards = append(fb.cards, done)
	boardID := login.BoardID
	fb.mu.Unlock()
	p.post(func() {
		a.handleEvent(api.Event{Type: "board_changed", Data: json.RawMessage(`{"boardId":"` + boardID + `"}`)})
	})
	fetched("server moves", func() bool {
		cd := a.bdSt().card(moved)
		return cd != nil && cd.Column == "review" && len(a.bdSt().column("done")) == 1
	})
	away()
	e.idle(600 * time.Millisecond)
	shot(t, tt, name("6-board"))
	if !tt.HasText("Needs you") || !tt.HasText("Chat closed") {
		t.Fatal("no Needs you badge or Chat closed status")
	}

	// The review card's details.
	click("Fix login timeout")
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("7-card"))
	if a.bdSt().detail != moved {
		t.Fatal("the card's details did not open")
	}
	click("Send back with a note")
	typeIn("Also cover the SSO login path.")
	e.idle(200 * time.Millisecond)
	shot(t, tt, name("8-send-back"))
	click("Send back")
	fetched("sent back", func() bool {
		cd := a.bdSt().card(moved)
		return cd != nil && cd.Column == "doing" && a.bdSt().detail == ""
	})

	// Board settings, Advanced open, once the details have finished leaving.
	away()
	e.idle(400 * time.Millisecond)
	click("Board settings")
	if !a.bdSt().settings {
		t.Fatal("Board settings did not open")
	}
	click("Advanced")
	if !a.bdSt().settings || !a.bdSt().form.adv {
		t.Fatal("Advanced did not unfold in Board settings")
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("9-settings"))
	tt.Key(0, ui.KeyEscape)
	e.idle(300 * time.Millisecond)

	// Sync from agents (X: @Orz_C): the agent chats no card holds come in
	// as cards in the column of their state; again, nothing is doubled. It
	// waits for Board settings to finish leaving: its backdrop takes clicks.
	e.wait(t, "settings closed", func() bool { return !a.bdSt().settings })
	e.idle(700 * time.Millisecond)
	doing := len(a.bdSt().column("doing"))
	click("Sync from agents")
	fetched("gathered", func() bool { return fb.gathers == 1 && len(a.bdSt().column("doing")) == doing+1 })
	tt.Move(0, 0)
	if r, ok := tt.Find("Sync from agents"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2) // its tooltip in the shot
	}
	e.idle(900 * time.Millisecond)
	shot(t, tt, name("9b-gathered"))
	if !tt.HasText("Port the server to Go") {
		t.Fatal("the gathered card is not on the board")
	}
	click("Sync from agents")
	fetched("gathered again", func() bool { return fb.gathers == 2 })
	if n := len(a.bdSt().column("doing")); n != doing+1 {
		t.Fatalf("a second sync left %d cards in progress, want %d", n, doing+1)
	}
	// The rest runs on the board as it was.
	fb.mu.Lock()
	var kept []*bdCard
	for _, c := range fb.cards {
		if c.Chat == nil || c.Chat.PaneID != "p3" {
			kept = append(kept, c)
		}
	}
	fb.cards = kept
	boardNow := fb.boards[0].ID
	fb.mu.Unlock()
	p.post(func() {
		a.handleEvent(api.Event{Type: "board_changed", Data: json.RawMessage(`{"boardId":"` + boardNow + `"}`)})
	})
	fetched("ungathered", func() bool { return len(a.bdSt().column("doing")) == doing })
	away()
	e.idle(300 * time.Millisecond)

	// A card dragged out of the dock's Boards tab fills a chat's composer
	// with its text (Discord: Sloan).
	a.hdsOpenPane(herdr.LocalHostID, "p5") // pi: opens as a chat
	e.wait(t, "chat open", func() bool { return a.hdcSelection() != nil })
	a.artOpen(artTabBoard)
	e.idle(700 * time.Millisecond)
	away()
	e.idle(300 * time.Millisecond)
	// p5 is in workspace herdr, the board is alma's: the dock shows none
	// for it, with New board, not alma's board kept from the chat before
	// (X: @JonahFu).
	if _, ok := tt.Find("Write the 0.5 release notes"); ok || !a.bdDockSt().dockNone {
		t.Fatalf("beside a chat in workspace herdr the dock shows alma's board (none %v)", a.bdDockSt().dockNone)
	}
	if !tt.HasText("New board") {
		t.Fatal("no New board in the dock beside a workspace without a board")
	}
	shot(t, tt, name("10a-dock-none"))
	dockPick := func(board string) {
		t.Helper()
		click("Switch board")
		var at ui.Rect // the dock's switcher: rightmost
		for _, r := range tt.FindAll(board) {
			if r.X > at.X {
				at = r
			}
		}
		if at.W == 0 {
			t.Fatalf("%q is not in the dock's switcher", board)
		}
		tt.ClickAt(at.X+at.W/2, at.Y+at.H/2)
		e.idle(500 * time.Millisecond)
		if a.bdDockSt().dockNone {
			t.Fatalf("the dock still shows none after %q was picked", board)
		}
	}
	dockPick("Alma 0.5") // remembered for workspace herdr from now on
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("10-dock"))
	sel := a.hdcSelection()
	ph := i18n.T("herdr.composer.placeholder", "Message {{name}}", "name", sel.Pane.AgentName())
	src, ok = tt.Find("Write the 0.5 release notes")
	if !ok {
		t.Fatal("no card in the dock's Boards tab")
	}
	dst, ok = tt.Find(ph)
	if !ok {
		t.Fatalf("no composer %q", ph)
	}
	if src.X < dst.X+dst.W/2 {
		t.Fatalf("the card (%v) is not in the dock, right of the composer (%v)", src, dst)
	}
	x0, y0 = src.X+20, src.Y+src.H/2
	x1, y1 = dst.X+40, dst.Y+dst.H/2
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 14; i++ {
		f := float32(i) / 14
		tt.Move(x0+(x1-x0)*f, y0+(y1-y0)*f)
		tt.Advance(16 * time.Millisecond)
	}
	e.idle(100 * time.Millisecond)
	shot(t, tt, name("11-drag-to-composer"))
	tt.Release(x1, y1)
	e.drain()
	e.idle(300 * time.Millisecond)
	d := a.hdcSt().draft(sel.HostID + ":" + sel.Pane.ID)
	if d.text != "Write the 0.5 release notes" {
		t.Fatalf("composer after the drop = %q", d.text)
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("12-filled"))

	// Beside an Alma chat: a card added from the dock's field lands in To
	// do, and a card's play button runs it in that chat, the card moving
	// to Review rather than starting a herdr agent (Discord: Sloan).
	click("Alma")
	e.idle(300 * time.Millisecond)
	a.send("hello")
	e.wait(t, "alma chat", func() bool {
		ts := a.states[a.current]
		return a.current != "" && ts != nil && ts.data != nil && len(ts.data.Messages) >= 2 && !a.generating[a.current]
	})
	a.artOpen(artTabBoard)
	e.idle(700 * time.Millisecond)
	if a.bdDockSt().dockNone { // the chat's project has no board
		shot(t, tt, name("13b-dock-none"))
		dockPick("Alma 0.5")
	}
	shot(t, tt, name("13a-dock"))
	if _, ok := tt.Find("Add card"); !ok {
		t.Fatalf("no Add card beside the chat: route %q, chat %q, dock owner %q", a.cvRoute(), a.current, a.artOwner())
	}
	click("Add card")
	typeIn("Check the onboarding copy")
	tt.Key(0, ui.KeyEnter)
	e.drain()
	fetched("added from the dock", func() bool {
		id := bdFind(a, "Check the onboarding copy")
		cd := a.bdSt().card(id)
		return id != "" && cd.Column == "todo" && a.bdDockSt().dockAdd == ""
	})
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("13-dock-added"))
	todo := a.bdDockSt().column("todo")
	if len(todo) == 0 {
		t.Fatal("To do is empty after adding from the dock")
	}
	first := todo[0]
	thread := a.current
	click("Run in this chat")
	fetched("ran in the chat", func() bool {
		cd := a.bdSt().card(first.ID)
		ts := a.states[thread]
		if cd == nil || cd.Column != "review" || ts == nil || ts.data == nil {
			return false
		}
		for i := range ts.data.Messages {
			m := &ts.data.Messages[i]
			for _, pt := range m.Message.Parts {
				if m.Role() == "user" && pt.Type == "text" && strings.Contains(pt.Text, first.Title) {
					return true
				}
			}
		}
		return false
	})
	if a.bdSt().detail != "" {
		t.Fatal("the play button also opened the card's details")
	}
	fb.mu.Lock()
	cd := fb.card(first.ID)
	started := cd == nil || cd.Chat != nil
	fb.mu.Unlock()
	if started {
		t.Fatal("running in the chat started a herdr chat on the card")
	}
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("14-dock-ran"))

	// Clicked, a dock card opens its details over the chat, to edit there
	// rather than on the board page (Discord: Sloan).
	route := a.cvRoute()
	var tile *bdCard
	for _, c := range a.bdDockSt().column("todo") {
		if c.ID != first.ID {
			c := c
			tile = &c
			break
		}
	}
	if tile == nil {
		t.Fatal("no other card in To do to open")
	}
	var at ui.Rect // the dock's: rightmost
	for _, r := range tt.FindAll(tile.Title) {
		if r.X > at.X {
			at = r
		}
	}
	tt.ClickAt(at.X+at.W/2, at.Y+at.H/2)
	e.idle(400 * time.Millisecond)
	if a.cvRoute() != route || a.bdDockSt().detail != tile.ID {
		t.Fatalf("a dock card's click: route %q (was %q), details %q", a.cvRoute(), route, a.bdDockSt().detail)
	}
	edited := tile.Title + " again"
	a.bdDockSt().detForm.name = edited
	away()
	e.idle(300 * time.Millisecond)
	shot(t, tt, name("15-dock-details"))
	tt.Key(0, ui.KeyEscape)
	e.drain()
	fetched("edited from the dock", func() bool {
		fb.mu.Lock()
		defer fb.mu.Unlock()
		c := fb.card(tile.ID)
		return a.bdDockSt().detail == "" && c != nil && c.Title == edited
	})
	if a.cvRoute() != route {
		t.Fatalf("closing the details left the chat: %q", a.cvRoute())
	}

	// Right-clicked, a card offers Edit, which opens the same details
	// (Discord: Sloan, "左键右键都没法去修改内容").
	at = ui.Rect{}
	for _, r := range tt.FindAll(edited) {
		if r.X > at.X {
			at = r
		}
	}
	tt.RightClickAt(at.X+at.W/2, at.Y+at.H/2)
	e.idle(200 * time.Millisecond)
	if m := tt.Menu(); !apHas(m, i18n.T("common.edit", "Edit")) || !apHas(m, i18n.T("board.deleteCard", "Delete card")) {
		tt.CloseMenu()
		t.Fatalf("a dock card's right-click menu: %v", m)
	}
	if err := tt.ChooseMenuItem(i18n.T("common.edit", "Edit")); err != nil {
		t.Fatal(err)
	}
	e.idle(400 * time.Millisecond)
	if a.cvRoute() != route || a.bdDockSt().detail != tile.ID {
		t.Fatalf("Edit from a dock card's menu: route %q (was %q), details %q", a.cvRoute(), route, a.bdDockSt().detail)
	}
	shot(t, tt, name("16-dock-menu-edit"))
	tt.Key(0, ui.KeyEscape)
	e.drain()

	fb.mu.Lock()
	t.Logf("moves: %v", fb.moves)
	fb.mu.Unlock()
}

// bdFind is the id of the card titled s, "" for none.
func bdFind(a *App, s string) string {
	for _, cd := range a.bdSt().cards {
		if cd.Title == s {
			return cd.ID
		}
	}
	return ""
}

func bdTitles(cs []bdCard) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Title)
	}
	return out
}
