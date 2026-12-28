package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// awakeHerdr is this computer's Alma server with one agent in herdr, whose
// status say sends to whoever listens; drop closes the link and refuses new
// ones.
type awakeHerdr struct {
	mu     sync.Mutex
	conns  map[*websocket.Conn]bool
	pane   map[string]any
	online bool
	down   bool
	closed bool // the agent's pane, closed in herdr
}

func (h *awakeHerdr) msgs() [][]byte {
	on, _ := json.Marshal(map[string]any{"type": "herdr", "online": h.online})
	panes := []any{h.pane}
	if h.closed {
		panes = []any{}
	}
	snap, _ := json.Marshal(map[string]any{"type": "snapshot", "snapshot": map[string]any{
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "app", "number": 1}},
		"tabs":       []any{map[string]any{"tab_id": "t1", "workspace_id": "w1", "number": 1, "label": "fix"}},
		"panes":      panes,
	}})
	return [][]byte{on, snap}
}

func (h *awakeHerdr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/ws/herdr") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"online":true}`))
		return
	}
	h.mu.Lock()
	down := h.down
	h.mu.Unlock()
	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	h.mu.Lock()
	h.conns[c] = true
	for _, b := range h.msgs() {
		_ = c.Write(r.Context(), websocket.MessageText, b)
	}
	h.mu.Unlock()
	for {
		if _, _, err := c.Read(r.Context()); err != nil {
			break
		}
	}
	h.mu.Lock()
	delete(h.conns, c)
	h.mu.Unlock()
	c.CloseNow()
}

func (h *awakeHerdr) say(t *testing.T, change func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change()
	for c := range h.conns {
		for _, b := range h.msgs() {
			if err := c.Write(t.Context(), websocket.MessageText, b); err != nil {
				t.Error(err)
			}
		}
	}
}

func (h *awakeHerdr) status(t *testing.T, s string) {
	h.say(t, func() { h.pane["agent_status"] = s })
}

func (h *awakeHerdr) drop() {
	h.mu.Lock()
	h.down = true
	cs := h.conns
	h.conns = map[*websocket.Conn]bool{}
	h.mu.Unlock()
	for c := range cs {
		c.CloseNow()
	}
}

// TestUx22AwakeAgents: Claude Code at work in this computer's herdr holds
// the computer awake as Alma's own reply does, with the same setting; the
// hold outlasts it a little, so an agent that reads as done between two tool
// calls doesn't drop it (X: @wfg77177).
func TestUx22AwakeAgents(t *testing.T) {
	settle := ux22AgentsSettle
	keep := ux22KeepAwake
	defer func() { ux22AgentsSettle, ux22KeepAwake = settle, keep }()
	ux22AgentsSettle = 150 * time.Millisecond
	ux22KeepAwake = func() func() { return func() {} }
	// The UI thread of the test: one thing at a time. The hold is read off
	// this app: one an earlier test left running may take its own meanwhile.
	var ui sync.Mutex
	held, takes := 0, 0
	a, _ := liveApp()
	count := func() {
		switch {
		case a.awakeRelease != nil && held == 0:
			held = 1
			takes++
		case a.awakeRelease == nil:
			held = 0
		}
	}
	a.post = func(fn func()) { ui.Lock(); defer ui.Unlock(); fn(); count() }
	redraws := 0
	a.postQuiet = func(fn func()) {
		ui.Lock()
		defer ui.Unlock()
		p := a.post
		a.post = func(fn func()) { redraws++; fn() }
		fn()
		a.post = p
		count()
	}
	read := func() (int, int) { ui.Lock(); defer ui.Unlock(); return held, takes }
	wait := func(want int, why string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if h, _ := read(); h == want {
				return
			} else if time.Now().After(end) {
				t.Fatalf("%s: held %d, want %d", why, h, want)
			}
		}
	}
	// still is that nothing changes for longer than the settle.
	still := func(want int, why string) {
		t.Helper()
		for end := time.Now().Add(3 * ux22AgentsSettle); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if h, _ := read(); h != want {
				t.Fatalf("%s: held %d, want %d", why, h, want)
			}
		}
	}
	set := func(k string, on bool) {
		a.update(func() { a.settingsTree = map[string]any{"general": map[string]any{k: on}} })
	}

	h := &awakeHerdr{conns: map[*websocket.Conn]bool{}, online: true, pane: map[string]any{
		"pane_id": "p1", "tab_id": "t1", "workspace_id": "w1", "agent": "claude", "agent_status": "idle"}}
	srv := httptest.NewServer(h)
	defer srv.Close()
	reg := herdr.NewRegistry(srv.URL, nil, nil)
	defer reg.Close()
	a.ux22WatchAgents(reg.Store(herdr.LocalHostID))
	for end := time.Now().Add(10 * time.Second); len(reg.Store(herdr.LocalHostID).State().Snapshot.Panes) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no snapshot")
		}
	}

	still(0, "the agent idle")
	h.status(t, "working")
	wait(1, "the agent works")
	// Done for a moment between two tool calls: the same hold goes on.
	_, before := read()
	h.status(t, "done")
	h.status(t, "working")
	still(1, "done for a moment, then working")
	if _, n := read(); n != before {
		t.Fatalf("done for a moment: taken %d times, want %d", n, before)
	}
	h.status(t, "blocked")
	wait(0, "the agent waits for the user")

	// The setting, and Use Herdr, turned off mid-turn.
	h.status(t, "working")
	wait(1, "the agent works again")
	set("keepAwakeWhileAgentsWork", false)
	still(0, "the setting off")
	set("keepAwakeWhileAgentsWork", true)
	still(1, "the setting on again")
	set("herdrEnabled", false)
	still(0, "Use Herdr off")
	set("herdrEnabled", true)
	still(1, "Use Herdr on again")

	// An agent Alma put to sleep has quit; its last status says nothing.
	h.say(t, func() { h.pane["sleeping"] = true })
	wait(0, "the agent asleep")
	h.say(t, func() { h.pane["sleeping"] = false })
	wait(1, "the agent woken")

	// Its pane closed mid-turn: no status ever says it stopped.
	h.say(t, func() { h.closed = true })
	wait(0, "the pane closed")
	h.say(t, func() { h.closed = false })
	wait(1, "an agent at work in a new pane")

	// herdr stopped, then back; then the link gone.
	h.say(t, func() { h.online = false })
	wait(0, "herdr stopped")
	h.say(t, func() { h.online = true })
	wait(1, "herdr back")
	h.drop()
	wait(0, "the link gone")

	if redraws != 0 {
		t.Errorf("%d redraws for a hold nobody sees", redraws)
	}
}

// TestUx22AwakeAgentsClose: the app watches this computer's herdr from the
// moment it connects, an agent already at work included; Close lets go, and
// nothing the agent does after takes the hold back.
func TestUx22AwakeAgentsClose(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	none := &hoStore{path: filepath.Join(t.TempDir(), hoHostsFile), sealer: x3FakeSealer{ok: true}, now: time.Now}
	defer func(f func() func(), s func() *hoStore) { ux22KeepAwake, hoStoreFn = f, s }(ux22KeepAwake, hoStoreFn)
	hoStoreFn = func() *hoStore { return none } // no other computers
	ux22KeepAwake = func() func() { return func() {} }
	h := &awakeHerdr{conns: map[*websocket.Conn]bool{}, online: true, pane: map[string]any{
		"pane_id": "p1", "tab_id": "t1", "workspace_id": "w1", "agent": "codex", "agent_status": "working"}}
	srv := httptest.NewServer(h)
	defer srv.Close()
	a, _ := liveApp()
	posted := make(chan func(), 4096)
	a.post = func(fn func()) { posted <- fn }
	a.postQuiet = a.post
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.After(10 * time.Second); !cond(); {
			select {
			case fn := <-posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			case <-end:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	a.hdsConnect(srv.URL)
	until("the hold for an agent at work", func() bool { return a.awakeRelease != nil })
	defer a.hds.reg.Close()
	s := a.hds.reg.Running(herdr.LocalHostID)
	a.Close()
	if a.awakeRelease != nil {
		t.Fatal("still held after Close")
	}
	h.status(t, "done")
	until("the agent done", func() bool { return !ux22AgentsWorking(s.State()) })
	h.status(t, "working")
	until("the agent at work after Close", func() bool { return ux22AgentsWorking(s.State()) })
	a.ux22AgentsChanged(s) // one posted before Close, run after it
	a.update(func() {})
	for len(posted) > 0 {
		(<-posted)()
	}
	if a.awakeRelease != nil {
		t.Fatal("held by an agent at work after Close")
	}
}

// TestUx22AgentsWorking: only an agent in the middle of a turn counts.
func TestUx22AgentsWorking(t *testing.T) {
	st := func(p herdr.Pane) herdr.State {
		return herdr.State{Connected: true, HerdrOnline: true, Snapshot: herdr.Snapshot{Panes: []herdr.Pane{{ID: "sh"}, p}}}
	}
	for name, c := range map[string]struct {
		pane herdr.Pane
		want bool
	}{
		"working":  {herdr.Pane{Agent: "claude", AgentStatus: herdr.StatusWorking}, true},
		"blocked":  {herdr.Pane{Agent: "claude", AgentStatus: herdr.StatusBlocked}, false},
		"done":     {herdr.Pane{Agent: "claude", AgentStatus: herdr.StatusDone}, false},
		"sleeping": {herdr.Pane{Agent: "claude", AgentStatus: herdr.StatusWorking, Sleeping: true}, false},
		"a shell":  {herdr.Pane{AgentStatus: herdr.StatusWorking}, false},
	} {
		if got := ux22AgentsWorking(st(c.pane)); got != c.want {
			t.Errorf("%s = %v, want %v", name, got, c.want)
		}
	}
	off := st(herdr.Pane{Agent: "claude", AgentStatus: herdr.StatusWorking})
	off.Connected = false
	if ux22AgentsWorking(off) {
		t.Error("the link gone still counts")
	}
}
