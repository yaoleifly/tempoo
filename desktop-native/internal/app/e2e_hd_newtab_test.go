//go:build e2e

package app

// New tab → Terminal from the herdr sidebar, at a fake herdr host: the new
// shell opens on its screen, with the keys and the terminal's cursor
// (Discord: smithereens — a new terminal showed no cursor, and an agent's
// page stayed up for seconds before it).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

type hdNewTabHost struct {
	mu     sync.Mutex
	shell  bool // the new tab's pane is in the snapshot
	conns  map[*websocket.Conn]bool
	method []string
	params []map[string]any // each RPC's, beside method
	delay  time.Duration    // until the hub's snapshot shows the new tab
	wide   bool             // the new shell at herdr-core's 200×120, with a right prompt
	git    bool             // w1 is a git repository (hds_worktree.go)
	wt     herdr.WorktreeSetting
	puts   []map[string]any // the worktree settings put
	// A tab.create asking for a worktree waits wtDelay, as its computer
	// makes one; wtFail fails the next such ask with it.
	wtDelay time.Duration
	wtFail  string
	// wts is GET /api/herdr/worktrees' answer; with it w1 is the
	// repository's main folder and w2 one of its worktrees. gone is the
	// workspaces whose worktree was removed (wtNo refuses that), made the
	// label of the workspace created.
	wts  []any
	wtNo string
	gone []string
	made string
	// models is GET /api/herdr/models' answer by agent (hds_launch.go).
	models map[string]any
	// agent runs in the new tab's pane from start on, which takes starts,
	// at work; said is its transcript, once there is one.
	agent  string
	starts time.Duration
	said   []any
}

func (h *hdNewTabHost) snapshot() map[string]any {
	s := hdsFixture("done")
	for _, p := range s["panes"].([]any) {
		p.(map[string]any)["agent_session"].(map[string]any)["kind"] = "id"
	}
	if h.shell {
		s["tabs"] = append(s["tabs"].([]any), map[string]any{"tab_id": "t9", "workspace_id": "w1", "number": 4, "label": ""})
		s["panes"] = append(s["panes"].([]any), map[string]any{"pane_id": "p9", "tab_id": "t9", "workspace_id": "w1",
			"cwd": "/Users/me/code/alma", "agent": nil, "agent_status": "unknown", "terminal_title_stripped": "zsh"})
		if h.agent != "" {
			p := s["panes"].([]any)[len(s["panes"].([]any))-1].(map[string]any)
			p["agent"], p["agent_status"] = h.agent, "working"
			p["agent_session"] = map[string]any{"agent": h.agent, "kind": "id", "value": "s9"}
		}
		s["workspaces"].([]any)[0].(map[string]any)["tab_count"] = 4
	}
	if h.wts != nil {
		ws := s["workspaces"].([]any)
		main, linked := ws[0].(map[string]any), ws[1].(map[string]any)
		main["folder"] = "/Users/me/code/alma"
		linked["label"], linked["git_repo"] = "feature/login", true
		linked["folder"], linked["worktree_of"] = "/Users/me/alma/worktrees/alma/feature-login", "/Users/me/code/alma"
		if h.made != "" {
			s["workspaces"] = append(ws, map[string]any{"workspace_id": "w9", "label": h.made, "tab_count": 1, "git_repo": true,
				"folder": "/Users/me/alma/worktrees/alma/calm-heron", "worktree_of": "/Users/me/code/alma"})
			s["tabs"] = append(s["tabs"].([]any), map[string]any{"tab_id": "t9", "workspace_id": "w9", "number": 1, "label": ""})
			s["panes"] = append(s["panes"].([]any), map[string]any{"pane_id": "p9", "tab_id": "t9", "workspace_id": "w9",
				"cwd": "/Users/me/alma/worktrees/alma/calm-heron", "agent": nil, "agent_status": "unknown", "terminal_title_stripped": "zsh"})
		}
	}
	if h.git {
		w := s["workspaces"].([]any)[0].(map[string]any)
		w["git_repo"] = true
		w["worktree_setting"] = map[string]any{"on": h.wt.On, "base": h.wt.Base}
	}
	return s
}

func hdNewTabFake(t *testing.T, h *hdNewTabHost) string {
	t.Helper()
	h.conns = map[*websocket.Conn]bool{}
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	cursor := map[string]any{"row": 0, "col": 2, "visible": true}
	cols, rows := 90, 30
	if h.wide {
		cursor["col"], cols, rows = 16, 200, 120
	}
	screen := func(id string) string {
		if id == "p9" {
			if h.wide {
				return "me@mac ~ %" + strings.Repeat(" ", 182) + "12:34:56"
			}
			return "$ "
		}
		return "\x1b[1;32m❯\x1b[0m claude\r\n working on " + id
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			js(w, map[string]any{"online": true})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			js(w, map[string]any{"workspaces": []any{}, "tabs": []any{}})
		case strings.HasSuffix(r.URL.Path, "/models"):
			h.mu.Lock()
			m, ok := h.models[r.URL.Query().Get("agent")]
			h.mu.Unlock()
			if !ok {
				m = map[string]any{"models": []any{}, "efforts": []any{}}
			}
			js(w, m)
		case strings.HasSuffix(r.URL.Path, "/commands"):
			js(w, map[string]any{"commands": []any{}})
		case strings.HasSuffix(r.URL.Path, "/worktrees"):
			js(w, map[string]any{"worktrees": h.wts})
		case strings.HasSuffix(r.URL.Path, "/worktrees/remove"):
			var body struct {
				Workspace string `json:"workspace"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.mu.Lock()
			no := h.wtNo
			if no == "" {
				h.gone = append(h.gone, body.Workspace)
			}
			h.mu.Unlock()
			if no != "" {
				w.WriteHeader(http.StatusConflict)
				js(w, map[string]any{"error": map[string]any{"code": no, "message": "refused: " + no}})
				return
			}
			js(w, map[string]any{"ok": true})
		case strings.HasSuffix(r.URL.Path, "/worktree-settings"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.mu.Lock()
			h.puts = append(h.puts, body)
			if v, ok := body["on"].(bool); ok {
				h.wt.On = v
			}
			if v, ok := body["base"].(string); ok {
				h.wt.Base = v
			}
			wt := h.wt
			h.mu.Unlock()
			js(w, map[string]any{"workspace": body["workspace"], "on": wt.On, "base": wt.Base})
		case strings.HasSuffix(r.URL.Path, "/rpc"):
			var body struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.mu.Lock()
			h.method = append(h.method, body.Method)
			h.params = append(h.params, body.Params)
			h.mu.Unlock()
			id, _ := body.Params["pane_id"].(string)
			switch body.Method {
			case "tab.create":
				if wt := body.Params["worktree"]; wt == true || wt != nil {
					h.mu.Lock()
					d, fail := h.wtDelay, h.wtFail
					h.wtFail = ""
					conns := make([]*websocket.Conn, 0, len(h.conns))
					for c := range h.conns {
						conns = append(conns, c)
					}
					h.mu.Unlock()
					// The steps, spread over the wait, to whoever asked under an id.
					progress, _ := wt.(map[string]any)["progress"].(string)
					say := func(step, detail string) {
						if progress == "" {
							return
						}
						b, _ := json.Marshal(map[string]any{"type": "worktree_progress", "id": progress, "step": step, "detail": detail})
						for _, c := range conns {
							_ = c.Write(context.Background(), websocket.MessageText, b)
						}
					}
					steps := [][2]string{{"repo", "alma"}, {"fetch", "origin"}, {"base", "origin/main"}, {"dir", "~/alma/worktrees/alma/brave-otter"}, {"branch", "brave-otter"}}
					if fail != "" {
						steps = steps[:4]
					}
					for _, st := range steps {
						say(st[0], st[1])
						time.Sleep(d / time.Duration(len(steps)))
					}
					if fail != "" {
						js(w, map[string]any{"error": map[string]any{"message": fail}})
						return
					}
					say("open", "brave-otter")
					time.Sleep(d/6 + 400*time.Millisecond)
				}
				h.mu.Lock()
				h.shell = true
				snap := h.snapshot()
				conns := make([]*websocket.Conn, 0, len(h.conns))
				for c := range h.conns {
					conns = append(conns, c)
				}
				h.mu.Unlock()
				js(w, map[string]any{"result": map[string]any{"tab": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "p9"}}})
				// The hub's next snapshot, a moment after.
				go func() {
					time.Sleep(h.delay)
					b, _ := json.Marshal(map[string]any{"type": "snapshot", "snapshot": snap})
					for _, c := range conns {
						_ = c.Write(context.Background(), websocket.MessageText, b)
					}
				}()
			case "agent.start":
				h.mu.Lock()
				d := h.starts
				h.mu.Unlock()
				time.Sleep(d)
				js(w, map[string]any{"result": map[string]any{}})
			case "workspace.create":
				h.mu.Lock()
				h.made, _ = body.Params["label"].(string)
				if h.made == "" {
					h.made = "calm-heron"
				}
				b, _ := json.Marshal(map[string]any{"type": "snapshot", "snapshot": h.snapshot()})
				conns := make([]*websocket.Conn, 0, len(h.conns))
				for c := range h.conns {
					conns = append(conns, c)
				}
				h.mu.Unlock()
				for _, c := range conns {
					_ = c.Write(context.Background(), websocket.MessageText, b)
				}
				js(w, map[string]any{"result": map[string]any{"workspace": map[string]any{"workspace_id": "w9"}, "root_pane": map[string]any{"pane_id": "p9"}}})
			case "pane.read":
				js(w, map[string]any{"result": map[string]any{"read": map[string]any{"text": screen(id), "cursor": cursor}}})
			case "pane.layout":
				js(w, map[string]any{"result": map[string]any{"layout": map[string]any{"panes": []any{
					map[string]any{"pane_id": id, "rect": map[string]any{"width": cols, "height": rows}}}}}})
			default:
				js(w, map[string]any{"result": map[string]any{}})
			}
		case strings.HasSuffix(r.URL.Path, "/chat"):
			id := r.URL.Query().Get("pane")
			h.mu.Lock()
			said := h.said
			h.mu.Unlock()
			if id == "p9" && said != nil {
				js(w, map[string]any{"page": map[string]any{"start": 0, "end": len(said), "items": said}})
				return
			}
			if id == "p9" {
				js(w, map[string]any{"error": map[string]any{"code": "no_session"}})
				return
			}
			js(w, map[string]any{"page": map[string]any{"start": 0, "end": 1, "items": []any{map[string]any{
				"id": "a-" + id, "kind": "assistant", "text": "Chat of " + id + ".", "images": []any{}, "queued": false,
				"time": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)}}}})
		default:
			js(w, map[string]any{})
		}
	})
	idle := func(c *websocket.Conn, r *http.Request) {
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}
		}
	}
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		h.mu.Lock()
		h.conns[c] = true
		snap := h.snapshot()
		h.mu.Unlock()
		defer func() { h.mu.Lock(); delete(h.conns, c); h.mu.Unlock() }()
		for _, m := range []map[string]any{{"type": "herdr", "online": true}, {"type": "snapshot", "snapshot": snap}} {
			b, _ := json.Marshal(m)
			_ = c.Write(r.Context(), websocket.MessageText, b)
		}
		idle(c, r)
	})
	mux.HandleFunc("/ws/herdr/chat", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		idle(c, r)
	})
	mux.HandleFunc("/ws/herdr/screen", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		id := r.URL.Query().Get("pane")
		b, _ := json.Marshal(map[string]any{"type": "screen", "seq": 1, "cols": cols, "rows": rows, "read": map[string]any{"text": screen(id)}, "cursor": cursor})
		_ = c.Write(r.Context(), websocket.MessageText, b)
		idle(c, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestE2EHdNewTabTerminal(t *testing.T) {
	t.Run("from a chat", func(t *testing.T) { hdNewTabRun(t, nil) })
	t.Run("from a chat being typed in", func(t *testing.T) {
		hdNewTabRun(t, func(t *testing.T, e *artE2E) {
			e.tt.Type("half a thought")
			e.idle(200 * time.Millisecond)
			if a, _ := e.tt.TextInputActive(); !a {
				t.Fatalf("the composer did not take the typing")
			}
		})
	})
	t.Run("wide shell", func(t *testing.T) { hdNewTabRunWith(t, &hdNewTabHost{delay: 100 * time.Millisecond, wide: true}, nil) })
	t.Run("snapshot at 2.5s", func(t *testing.T) { hdNewTabRunAt(t, 2500*time.Millisecond, nil) })
	t.Run("snapshot at 5s", func(t *testing.T) { hdNewTabRunAt(t, 5*time.Second, nil) })
	t.Run("from a terminal", func(t *testing.T) {
		hdNewTabRun(t, func(t *testing.T, e *artE2E) {
			e.a.update(func() {
				s := e.a.hdcSt()
				s.panes[s.key].mode = "screen"
			})
			e.idle(time.Second)
			e.wait(t, "p3's terminal focused", func() bool {
				st := e.a.hdt().screens[herdr.LocalHostID+"|p3"]
				return st != nil && st.focused
			})
		})
	})
}

func hdNewTabRun(t *testing.T, before func(*testing.T, *artE2E)) {
	hdNewTabRunWith(t, &hdNewTabHost{delay: 100 * time.Millisecond}, before)
}

func hdNewTabRunAt(t *testing.T, delay time.Duration, before func(*testing.T, *artE2E)) {
	hdNewTabRunWith(t, &hdNewTabHost{delay: delay}, before)
}

func hdNewTabRunWith(t *testing.T, h *hdNewTabHost, before func(*testing.T, *artE2E)) {
	delay := h.delay
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fake := hdNewTabFake(t, h)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		a.w3Begin(pl, nil)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			a.hdE2EPage(c, pl, "hdnt-main")
			a.hdsSidebar(c, pl, 1)
			a.sbChrome(c, pl) // New tab is the window's new-chat button on this side
		})
	}
	a.sbInit()
	a.hdsConnect(fake)
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p}
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	// An agent's chat open, as before the new tab.
	a.hdsOpenPane(herdr.LocalHostID, "p3")
	e.wait(t, "p3's chat", func() bool { return tt.HasText("Chat of p3.") })
	e.idle(600 * time.Millisecond)
	if before != nil {
		before(t, e)
	}

	if err := tt.Click("New tab"); err != nil {
		t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
	}
	e.idle(300 * time.Millisecond)
	// The menu's Terminal, not the dock rail's.
	picked := false
	for _, r := range tt.FindAll("Terminal") {
		if r.X < 266 {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			picked = true
			break
		}
	}
	if !picked {
		t.Fatalf("no Terminal in the new-tab menu; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	// Until the terminal is up, and then on past the hub's snapshot: the
	// stand-in pane must hand over to the listed one without a blink.
	clicked := time.Now()
	var log []string
	last, ready, closed := "", time.Duration(-1), false
	deadline := time.Now().Add(delay + 2*time.Second)
	for time.Now().Before(deadline) {
		select {
		case fn := <-p.ch:
			fn()
		case <-time.After(8 * time.Millisecond):
			tt.Advance(16 * time.Millisecond)
		}
		st := a.hdt().screens[herdr.LocalHostID+"|p9"]
		on := a.cvRoute() == herdr.PaneRoute(herdr.LocalHostID, "p9") && st != nil && st.focused && st.n3b.curRow != nil
		if on && ready < 0 {
			ready = time.Since(clicked)
		}
		if tt.HasText("Pane closed") {
			closed = true
		}
		now := fmt.Sprintf("route=%s p9 up=%v p3 chat=%v closed=%v", a.cvRoute(), on, tt.HasText("Chat of p3."), tt.HasText("Pane closed"))
		if now != last {
			log = append(log, fmt.Sprintf("%5dms %s", time.Since(clicked).Milliseconds(), now))
			last = now
		}
	}
	if t.Failed() || ready < 0 || ready > time.Second || closed {
		t.Logf("after Terminal:\n%s", strings.Join(log, "\n"))
	}
	shot(t, tt, "hdnt-"+strings.NewReplacer("/", "-", " ", "-").Replace(t.Name()))
	if ready < 0 || ready > time.Second {
		t.Errorf("the new terminal was up %v after the click; the page before stayed meanwhile", ready)
	}
	if closed {
		t.Errorf("the new tab showed Pane closed before the snapshot listed it")
	}
	st := a.hdt().screens[herdr.LocalHostID+"|p9"]
	if a.cvRoute() != herdr.PaneRoute(herdr.LocalHostID, "p9") {
		t.Fatalf("route %q, want p9's", a.cvRoute())
	}
	if st == nil || !st.focused {
		t.Errorf("the new terminal does not have the keys")
	}
	if st == nil || st.n3b.curRow == nil {
		t.Errorf("the new terminal draws no cursor")
	}
}
