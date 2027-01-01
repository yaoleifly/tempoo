//go:build e2e

package app

// The herdr chat pane against a fake herdr host serving the same fixtures
// as the Electron reference (h2-out/hdc-ref.mjs): a working Claude pane with
// two subagents, an idle one with a suggestion, and the slash list.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdE2EPage is the herdr page right of a 266-wide sidebar as the window
// lays it out: the page, its dock beside it (filling the area in fill
// mode, as main() steps aside), and the dock's rail.
func (a *App) hdE2EPage(c *ui.Context, pl *theme.Palette, key string) {
	ui.Row(c.Key(key)).Fill().AlignItems(ui.Stretch).Padding(0, 0, 0, 266).Children(func() {
		if a.bpFocusActive() {
			a.hdcFillFrame()
		} else {
			ui.Column(c.Key(key+"-page")).Grow(1).MinWidth(0).Padding(39, 0, 0, 0).Children(func() { a.hdsPage(c, pl) })
		}
		a.artDock(c, pl)
	})
	if a.artOwner() != "" {
		a.toolRail(c, pl)
	}
}

// hdcFakeSubagent, when set, is what /api/herdr/subagent answers (a
// func(*http.Request) any answers each request).
var hdcFakeSubagent any

// hdcFakeSwarm answers GET /api/herdr/swarm: func(*http.Request) any.
var hdcFakeSwarm any

// hdcFakePRs is what /api/herdr/prs answers: a failing PR on p1, a green
// one on p2.
var hdcFakePRs = `{"prs":{` +
	`"p1":{"number":812,"url":"https://github.com/me/alma/pull/812","title":"Keep the ledger merge-only","state":"OPEN","draft":false,"branch":"ledger","base":"main","checks":"failure","mergeable":"MERGEABLE"},` +
	`"p2":{"number":808,"url":"https://github.com/me/alma/pull/808","title":"Group the settings by use","state":"OPEN","draft":false,"branch":"settings","base":"main","checks":"success","mergeable":"MERGEABLE"}}}`

// hdcFakeLanded is what /api/herdr/landed answers ("" for {}).
var hdcFakeLanded string

// hdcFakeReplies is what POST /api/herdr/replies answers ("" for {}).
var hdcFakeReplies string

// hdcFakeWsIcons is what /api/herdr/workspace-icons answers ("" for {}).
var hdcFakeWsIcons string

// hdcFakeWsIconPut is the last PUT /api/herdr/workspace-icons body.
var hdcFakeWsIconPut atomic.Value

// hdcE2EScreen, when set, changes what pane id's terminal shows.
var hdcE2EScreen func(id, text string) string

// hdcE2EFixture, when set, changes the fixture hdcE2ESetup serves.
var hdcE2EFixture func(*hdcFixture)

// hdcE2ELead draws the Lead panel beside the pane and Hand off… over
// it, as view.go does (e2e_lead_test.go).
var hdcE2ELead bool

// hdcE2ERealSel leaves the selection to the window's own path: the page
// follows the route and hdcSelection reads the registry, no stand-in.
var hdcE2ERealSel bool

// hdcE2EChatPage, when set, answers /api/herdr/chat first (nil: the
// fixture's page): older pages, a paged session.
var hdcE2EChatPage func(*http.Request) any

// hdcE2EMux adds routes to the fake host.
var hdcE2EMux func(*http.ServeMux)

// hdcE2ESel, when set, edits the fixture pane's selection: another
// computer's pane is the same fixture with Remote set.
var hdcE2ESel func(*hdcSel)

// hdcE2ERPC, when set, hears each RPC the fake herdr host is sent.
var hdcE2ERPC func(method string, params map[string]any)

type hdcFixture struct {
	Snapshot struct {
		Panes []struct {
			PaneID      string `json:"pane_id"`
			WorkspaceID string `json:"workspace_id"`
			TabID       string `json:"tab_id"`
			Cwd         string `json:"cwd"`
			Agent       string `json:"agent"`
			Title       string `json:"terminal_title_stripped"`
			Status      string `json:"agent_status"`
			Session     struct {
				Agent, Kind, Value string
			} `json:"agent_session"`
		} `json:"panes"`
		Tabs []struct {
			TabID  string `json:"tab_id"`
			Number int    `json:"number"`
			Label  string `json:"label"`
		} `json:"tabs"`
	} `json:"snapshot"`
	Chats    map[string]json.RawMessage `json:"chats"`
	Screens  map[string]string          `json:"screens"`
	Commands json.RawMessage            `json:"commands"`
}

func hdcLoadFixture(t *testing.T) *hdcFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "hdc_fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx hdcFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	return &fx
}

// hdcFakeHerdr serves the chat routes of one herdr host.
func hdcFakeHerdr(t *testing.T, fx *hdcFixture, more ...func(*http.ServeMux)) *httptest.Server {
	mux := http.NewServeMux()
	for _, f := range more {
		f(mux)
	}
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		switch x := v.(type) {
		case json.RawMessage:
			w.Write(x)
		default:
			json.NewEncoder(w).Encode(x)
		}
	}
	mux.HandleFunc("/api/herdr/chat", func(w http.ResponseWriter, r *http.Request) {
		if hdcE2EChatPage != nil {
			if v := hdcE2EChatPage(r); v != nil {
				write(w, v)
				return
			}
		}
		if c, ok := fx.Chats[r.URL.Query().Get("pane")]; ok && r.URL.Query().Get("before") == "" {
			write(w, c)
			return
		}
		write(w, map[string]any{"error": map[string]any{"code": "no_session"}})
	})
	mux.HandleFunc("/api/herdr/commands", func(w http.ResponseWriter, r *http.Request) { write(w, fx.Commands) })
	mux.HandleFunc("/api/herdr/subagent", func(w http.ResponseWriter, r *http.Request) {
		if f, ok := hdcFakeSubagent.(func(*http.Request) any); ok {
			write(w, f(r))
			return
		}
		if hdcFakeSubagent != nil {
			write(w, hdcFakeSubagent)
			return
		}
		write(w, map[string]any{"items": []any{}})
	})
	mux.HandleFunc("/api/herdr/swarm", func(w http.ResponseWriter, r *http.Request) {
		if f, ok := hdcFakeSwarm.(func(*http.Request) any); ok {
			write(w, f(r))
			return
		}
		write(w, map[string]any{"swarm": nil})
	})
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if hdcE2ERPC != nil {
			hdcE2ERPC(req.Method, req.Params)
		}
		if req.Method == "pane.read" {
			id, _ := req.Params["pane_id"].(string)
			text := fx.Screens[id]
			if hdcE2EScreen != nil {
				text = hdcE2EScreen(id, text)
			}
			if req.Params["format"] != "ansi" {
				text = herdr.PromptStripAnsi(text)
			}
			write(w, map[string]any{"result": map[string]any{"read": map[string]any{"text": text}}})
			return
		}
		write(w, map[string]any{"result": map[string]any{}})
	})
	mux.HandleFunc("/ws/herdr/chat", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		if hdcE2EChatPush != nil && r.URL.Query().Get("pane") == hdcE2EChatPushPane {
			for {
				select {
				case m := <-hdcE2EChatPush:
					if c.Write(r.Context(), websocket.MessageText, m) != nil {
						return
					}
				case <-r.Context().Done():
					return
				}
			}
		}
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// hdcE2ESnapshot, when set, edits the snapshot the sidebar is served.
var hdcE2ESnapshot func(string) string

// hdcE2ESnapPush, when set, takes later snapshots for the sidebar's
// socket to send, as herdr does when a pane opens or closes.
var hdcE2ESnapPush chan string

// hdcE2EChatPush, when set, takes messages for p1's chat socket to send:
// a reply growing as the agent streams it.
var hdcE2EChatPush chan []byte

// hdcE2EChatPushPane is the pane whose stream hdcE2EChatPush feeds.
var hdcE2EChatPushPane = "p1"

// hdcE2EDock puts the artifacts dock right of the pane, as the window's
// row does (view.go).
var hdcE2EDock bool

// hdcE2EBar draws main()'s top strip over the pane (with hdcE2EDock).
var hdcE2EBar bool

// hdcE2EToasts draws the window's toasts over it all.
var hdcE2EToasts bool

// hdcE2EOverlay, when set, draws over it all last (the window-wide layers).
var hdcE2EOverlay func(a *App, c *ui.Context, pl *theme.Palette)

// hdcE2EKeys takes the window's shortcuts as view.go does (palShortcuts,
// ux15Shortcuts): the dock's keys, ⌘⇧G, ⌘⇧K.
var hdcE2EKeys bool

// hdcFakeArchive is what /api/herdr/archive answers; set, the events
// socket says the host has archived chats (hds_archive.go).
var hdcFakeArchive string

// hdcFakeArchiveSearch answers POST /api/herdr/archive/search from its body,
// hdcFakeArchiveChat GET /api/herdr/archive/chat.
var (
	hdcFakeArchiveSearch func(body string) string
	hdcFakeArchiveChat   string
)

// hdcFakeDeleted holds the body of the last POST /api/herdr/delete.
var hdcFakeDeleted atomic.Value

// hdcFakeMutes is the fake herdr's answer to GET /api/herdr/mutes.
var hdcFakeMutes = `{"workspaces":[],"tabs":[]}`

// hdcFakeSidebar serves what the herdr sidebar reads: the fixture's
// snapshot, live.
func hdcFakeSidebar(t *testing.T) func(*http.ServeMux) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "hdc_fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if hdcE2ESnapshot != nil {
		raw.Snapshot = json.RawMessage(hdcE2ESnapshot(string(raw.Snapshot)))
	}
	return func(mux *http.ServeMux) {
		mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.HasSuffix(r.URL.Path, "/info"):
				w.Write([]byte(`{"online":true}`))
			case strings.HasSuffix(r.URL.Path, "/mutes"):
				w.Write([]byte(hdcFakeMutes))
			case strings.HasSuffix(r.URL.Path, "/prs"):
				w.Write([]byte(hdcFakePRs))
			case strings.HasSuffix(r.URL.Path, "/replies") && hdcFakeReplies != "":
				w.Write([]byte(hdcFakeReplies))
			case strings.HasSuffix(r.URL.Path, "/landed") && hdcFakeLanded != "":
				w.Write([]byte(hdcFakeLanded))
			case strings.HasSuffix(r.URL.Path, "/workspace-icons") && r.Method == http.MethodPut:
				body, _ := io.ReadAll(r.Body)
				hdcFakeWsIconPut.Store(string(body))
				w.Write([]byte(`{"icon":null}`))
			case strings.HasSuffix(r.URL.Path, "/workspace-icons") && hdcFakeWsIcons != "":
				out := hdcFakeWsIcons
				var put struct {
					Workspace string
					Image     *string
				}
				if p, _ := hdcFakeWsIconPut.Load().(string); p != "" && json.Unmarshal([]byte(p), &put) == nil && put.Image == nil {
					// The icon Reset icon took back is no longer the chosen one.
					out = strings.NewReplacer(`"`+put.Workspace+`",`, "", `,"`+put.Workspace+`"]`, "]", `["`+put.Workspace+`"]`, "[]").Replace(out)
				}
				w.Write([]byte(out))
			case strings.HasSuffix(r.URL.Path, "/pr/merge"):
				w.Write([]byte(`{"ok":true}`))
			case strings.HasSuffix(r.URL.Path, "/delete") && r.Method == http.MethodPost:
				body, _ := io.ReadAll(r.Body)
				hdcFakeDeleted.Store(string(body))
				w.Write([]byte(`{"ok":true,"removed":[]}`))
			case strings.HasSuffix(r.URL.Path, "/archive/search") && hdcFakeArchiveSearch != nil:
				body, _ := io.ReadAll(r.Body)
				w.Write([]byte(hdcFakeArchiveSearch(string(body))))
			case strings.HasSuffix(r.URL.Path, "/archive/chat") && hdcFakeArchiveChat != "":
				w.Write([]byte(hdcFakeArchiveChat))
			case strings.HasSuffix(r.URL.Path, "/archive") && hdcFakeArchive != "":
				w.Write([]byte(hdcFakeArchive))
			default:
				w.Write([]byte(`{}`))
			}
		})
		mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"herdr","online":true}`))
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"snapshot","snapshot":`+string(raw.Snapshot)+`}`))
			if hdcFakeArchive != "" {
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"archived","count":3}`))
			}
			if push := hdcE2ESnapPush; push != nil {
				go func() {
					for {
						select {
						case snap := <-push:
							_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"snapshot","snapshot":`+snap+`}`))
						case <-ctx.Done():
							return
						}
					}
				}()
			}
			for {
				if _, _, err := c.Read(ctx); err != nil {
					return
				}
			}
		})
	}
}

func (fx *hdcFixture) pane(id string) herdr.ChatPane {
	for _, p := range fx.Snapshot.Panes {
		if p.PaneID != id {
			continue
		}
		cp := herdr.ChatPane{ID: p.PaneID, WorkspaceID: p.WorkspaceID, TabID: p.TabID, Cwd: p.Cwd, Agent: p.Agent, Title: p.Title,
			AgentStatus: p.Status, SessionAgent: p.Session.Agent, SessionKind: p.Session.Kind, SessionID: p.Session.Value, WorkspaceLabel: "alma"}
		for _, tb := range fx.Snapshot.Tabs {
			if tb.TabID == p.TabID {
				cp.TabLabel, cp.TabNumber, cp.HasTab = tb.Label, tb.Number, true
			}
		}
		return cp
	}
	return herdr.ChatPane{}
}

type hdcE2E struct {
	url string // the fake server's
	a   *App
	tt  *ui.Tester
	p   *pump
	cur string
}

// offers is whether the open chat's empty box shows s as its ghost text,
// which no text on the screen has: it is the field's placeholder.
func (e *hdcE2E) offers(s string) bool {
	st := e.a.hdcSt()
	for key, ps := range st.panes {
		if ps.suggestion != "" && hdcGhost(st.draft(key), herdr.ReplyChips(ps.suggestion, nil)) == s {
			return true
		}
	}
	return false
}

// idle plays d of frames. It builds the window first: a test that calls
// the app directly (findKey, hdsOpenSearch) stands in for the key or click
// that would have, and the herdr faces no longer build it every frame.
func (e *hdcE2E) idle(d time.Duration) {
	e.tt.Invalidate()
	for el := time.Duration(0); el < d; el += 16 * time.Millisecond {
		e.drain()
		e.tt.Advance(16 * time.Millisecond)
	}
	e.drain()
}

// drain runs the posted work, which builds the window after it, as
// a.update's Window.Update does.
func (e *hdcE2E) drain() {
	for {
		select {
		case fn := <-e.p.ch:
			fn()
			e.tt.Invalidate()
		default:
			return
		}
	}
}

// hdcE2ESetup renders the pane where origin's main panel puts it (the
// sidebar's width to its left, the window's top bar above).
func hdcE2ESetup(t *testing.T, dark bool) *hdcE2E {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fx := hdcLoadFixture(t)
	if hdcE2EFixture != nil {
		hdcE2EFixture(fx)
	}
	more := []func(*http.ServeMux){hdcFakeSidebar(t)}
	if hdcE2EMux != nil {
		more = append(more, hdcE2EMux)
	}
	srv := hdcFakeHerdr(t, fx, more...)
	b := herdr.NewChatBackend("local", srv.URL)
	e := &hdcE2E{cur: "p1", url: srv.URL}
	cvSplitLocalDel(hdcSplitTreesKey) // no split left by an earlier test
	sels := map[string]*hdcSel{}
	if !hdcE2ERealSel {
		hdcTestSelect = func(a *App) *hdcSel {
			s := sels[e.cur]
			if s == nil {
				s = &hdcSel{HostID: "local", HostName: "This Mac", Backend: b, Pane: fx.pane(e.cur)}
				if hdcE2ESel != nil {
					hdcE2ESel(s)
				}
				sels[e.cur] = s
			}
			return s
		}
		t.Cleanup(func() { hdcTestSelect = nil })
	}
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		a.w3Begin(pl, nil) // the retro themes, as view.go reads them
		a.ltFrame()        // live translation's per-frame work, as view.go does
		if hdcE2ELead {
			a.leadFrame()
		}
		if hdcE2EKeys {
			a.palShortcuts(c)
			a.ux15Shortcuts(c)
		}
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			if hdcE2EDock {
				a.hdsFollowRoute() // as hdsPage does: the dock is the routed chat's
				ui.Row(c.Key("hdc-e2e-row")).Fill().AlignItems(ui.Stretch).Padding(0, 0, 0, 266).Children(func() {
					if a.bpFocusActive() { // the dock fills, as main() steps aside
						a.hdcFillFrame()
					} else {
						if hdcE2EBar { // the window's top strip over the pane, as main() draws it
							ui.Column(c.Key("hdc-e2e-main")).Grow(1).MinWidth(0).Clip().Children(func() {
								a.topBar(c, pl)
								a.hdcPane(c, pl)
							})
						} else {
							ui.Column(c.Key("hdc-e2e-main")).Grow(1).MinWidth(0).Padding(39, 0, 0, 0).Children(func() {
								a.hdcPane(c, pl)
							})
						}
					}
					if hdcE2ELead {
						a.leadPanel(c, pl)
					}
					a.artDock(c, pl)
				})
				if a.artOwner() != "" {
					a.toolRail(c, pl) // the dock's rail, as view.go draws it
				}
				a.bpFloating(c, pl) // the filled dock's composer, as view.go draws it
				a.bpOverlays(c, pl) // tab restore, PiP, parked pages, as view.go draws them
			} else {
				ui.Column(c.Key("hdc-e2e-main")).Fill().Padding(39, 0, 0, 266).Children(func() {
					if hdcE2ERealSel {
						a.hdsPage(c, pl) // the route picks the pane, as the window does
					} else {
						a.hdcPane(c, pl)
					}
				})
			}
			if hdcE2EChrome {
				a.gwmChrome(c, pl) // the window's own buttons, as view.go draws them
			}
			// The herdr sidebar, on the chat shown: the whole window. With no
			// cur the route is the test's own.
			if sel := a.hdsSelected(); sel.Host != nil && e.cur != "" && hdsActivePane(sel, a.cvRoute()) != e.cur {
				route := herdr.PaneRoute(sel.Host.ID, e.cur)
				a.post(func() { a.hdsReplace(route) })
			}
			a.hdsSidebar(c, pl, 1)
			if hdcE2ELead {
				a.leadHandoffDialog(c, pl)
			}
			if hdcE2EToasts {
				a.toastCards(c, pl) // as view.go draws them
			}
			if hdcE2EOverlay != nil {
				hdcE2EOverlay(a, c, pl)
			}
			a.hdsSplitGhost(c) // a row dragged out to split, as view.go draws it
		})
	}
	a.sbInit() // the sidebar's width, as the window's first frame sets it
	a.hdsConnect(srv.URL)
	hdcSeedFavicon(t) // before the first frame asks for it
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	tt.SetDark(dark)
	t.Cleanup(a.Close)
	if base := os.Getenv("ALMA_E2E_URL"); base != "" {
		a.Connect(base)
	}
	e.a, e.tt, e.p = a, tt, p
	return e
}

func (e *hdcE2E) until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	// Not pump.until: the clock runs while it waits, as it does in the app
	// — a reply that has arrived comes in line by line (the reveal), and
	// with the clock still only its first line ever shows.
	for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(8 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		e.drain()
		e.tt.Advance(8 * time.Millisecond)
	}
	e.idle(900 * time.Millisecond)
}

func (e *hdcE2E) find(t *testing.T, s string) ui.Rect {
	t.Helper()
	r, ok := e.tt.Find(s)
	if !ok {
		t.Fatalf("%q not found; texts: %s", s, strings.Join(e.tt.Texts(), " | "))
	}
	return r
}

// hdcHasPRs is whether the rows' PRs have come.
func (a *App) hdcHasPRs() bool {
	h := a.hds.prs["local"]
	return h != nil && len(h.byPane) > 0
}

// overRow rests the pointer on the sidebar's row of title: what its branch
// is shows on the row looked at.
func (e *hdcE2E) overRow(t *testing.T, title string) {
	t.Helper()
	for _, r := range e.tt.FindAll(title) {
		if r.X+r.W/2 < 200 && r.Y > 60 {
			e.tt.Move(r.X+min(r.W/2, 40), r.Y+r.H/2)
			e.idle(400 * time.Millisecond)
			return
		}
	}
	t.Fatalf("no row %q; texts: %s", title, strings.Join(e.tt.Texts(), " | "))
}

func testE2EHdc(t *testing.T, dark bool) {
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	e := hdcE2ESetup(t, dark)
	tt := e.tt
	e.until(t, "working transcript", func() bool { return tt.HasText("Keep the ledger merge-only") })
	tt.Move(640, 5)
	e.idle(1500 * time.Millisecond)
	shot(t, tt, "working-"+scheme)

	// The subagents pill: the "2" left of the working bar.
	for _, r := range tt.FindAll("2") {
		if r.Y > 600 && r.X < 340 {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			e.idle(900 * time.Millisecond)
			shot(t, tt, "subagents-"+scheme)
			tt.Key(0, ui.KeyEscape)
			e.idle(600 * time.Millisecond)
			break
		}
	}

	// Idle with a suggestion.
	e.cur = "p2"
	tt.Frame()
	e.until(t, "suggestion", func() bool { return e.offers("Run the tests") })
	tt.Move(640, 5)
	e.idle(1200 * time.Millisecond)
	shot(t, tt, "idle-"+scheme)

	// The slash list.
	r := e.find(t, "Attach files") // the textarea is above the toolbar
	tt.ClickAt(r.X+200, r.Y-25)
	e.idle(200 * time.Millisecond)
	tt.Type("/c")
	e.until(t, "slash list", func() bool { return tt.HasText("/compact") || tt.HasText("compact") })
	shot(t, tt, "slash-"+scheme)
}

// testE2EHdcCode opens the steps line and its Bash and Read cards: the
// code blocks' shiki colours.
func testE2EHdcCode(t *testing.T, dark bool) {
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	e := hdcE2ESetup(t, dark)
	tt := e.tt
	e.until(t, "working transcript", func() bool { return tt.HasText("Keep the ledger merge-only") })
	r := e.find(t, "Ran 1 command, read 1 file")
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.idle(800 * time.Millisecond)
	for _, name := range []string{"Bash", "Read"} {
		r := e.find(t, name)
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		e.idle(600 * time.Millisecond)
	}
	tt.Move(640, 5)
	e.idle(900 * time.Millisecond)
	shot(t, tt, "code-"+scheme)
}

func TestE2EHdcCodeLight(t *testing.T) { testE2EHdcCode(t, false) }
func TestE2EHdcCodeDark(t *testing.T)  { testE2EHdcCode(t, true) }

func TestE2EHdcLight(t *testing.T) { testE2EHdc(t, false) }
func TestE2EHdcDark(t *testing.T)  { testE2EHdc(t, true) }

// hdcSeedFavicon puts github.com's favicon (Google s2's, as the ref's
// browser loaded it) in the favicon cache: mac1 cannot reach the favicon
// services in time, which left the glyph blank, its loading state.
func hdcSeedFavicon(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "hdc_favicon.png"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := ui.DecodeImage(b)
	if err != nil {
		t.Fatal(err)
	}
	msgFaviconsMu.Lock()
	msgFavicons["github.com"] = &msgFavicon{src: src}
	msgFaviconsMu.Unlock()
}

// TestE2EHdcPR: each row's PR as #N, and its actions in the row's menu.
func TestE2EHdcPR(t *testing.T) {
	e := hdcE2ESetup(t, false)
	tt := e.tt
	e.until(t, "PRs", func() bool { return e.a.hdcHasPRs() })
	tt.Move(640, 5)
	e.idle(900 * time.Millisecond)
	shot(t, tt, "pr-list")
	if tt.HasText("#812") || tt.HasText("#808") {
		t.Fatal("a row not looked at shows its PR")
	}

	e.overRow(t, "claude")
	shot(t, tt, "pr-hover")
	r := e.find(t, "#812")
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.idle(600 * time.Millisecond)
	if !tt.HasText("Fix CI") || tt.HasText("Merge PR…") {
		t.Fatalf("a failing PR's menu: want Fix CI and no Merge; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	shot(t, tt, "pr-menu-failing")
	tt.Key(0, ui.KeyEscape)
	e.idle(600 * time.Millisecond)

	e.overRow(t, "review")
	r = e.find(t, "#808")
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.idle(600 * time.Millisecond)
	shot(t, tt, "pr-menu-green")
	m := e.find(t, "Merge PR…")
	tt.ClickAt(m.X+m.W/2, m.Y+m.H/2)
	e.until(t, "merge dialog", func() bool { return tt.HasText("Merge pull request #808?") })
	shot(t, tt, "pr-merge-confirm")
}
