package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func newHdcViewModeServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/screen"):
			_, _ = w.Write([]byte(`{"text":"agent prompt > ","cols":100,"rows":30,"cursor":{"x":15,"y":0,"visible":true}}`))
		case strings.HasSuffix(r.URL.Path, "/chat"):
			_, _ = w.Write([]byte(`{"items":[{"id":"u1","kind":"user","text":"hello"},{"id":"a1","kind":"assistant","text":"world"}],"end":10,"has_more":false}`))
		case strings.HasSuffix(r.URL.Path, "/commands"):
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = w.Write([]byte(`{"models":[],"efforts":[]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
}

func TestHdcViewModeHeaderToggleAndPersistence(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := newHdcViewModeServer(t)
	defer srv.Close()

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.current, a.cv.page = "", "/agents"

	dock := &artState{hd: true, tab: artTabFiles, open: false}
	artStatesMu.Lock()
	artHdStates[a] = dock
	artStatesMu.Unlock()
	t.Cleanup(func() { artStatesMu.Lock(); delete(artHdStates, a); artStatesMu.Unlock() })

	backend := herdr.NewChatBackend("local", srv.URL)
	p1 := herdr.ChatPane{ID: "p1", Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/proj", AgentStatus: "idle"}
	p2 := herdr.ChatPane{ID: "p2", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s2", Cwd: "/tmp/proj", AgentStatus: "idle"}
	sel := &hdcSel{HostID: "local", Backend: backend, Pane: p1}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		a.hdcPane(c, p)
	}, 960, 640)
	tt.Frame()
	tt.Frame()

	// Default mode is Chat, and header exposes both Chat & Terminal segments even with a workspace Cwd.
	if got := hdcViewModeGet(); got != "chat" {
		t.Fatalf("default hdcViewModeGet() = %q, want chat", got)
	}
	if !tt.HasText("Chat") || !tt.HasText("Terminal") {
		t.Fatalf("header missing Chat/Terminal toggle; texts=%v", tt.Texts())
	}

	// Click Terminal in header -> switches main pane to Terminal, persists preference, and does not open dock.
	if err := tt.Click("Terminal"); err != nil {
		t.Fatalf("click Terminal: %v", err)
	}
	tt.Frame()
	if got := hdcViewModeGet(); got != "terminal" {
		t.Fatalf("after clicking Terminal, hdcViewModeGet() = %q, want terminal", got)
	}
	if dock.open {
		t.Fatal("switching main pane to Terminal unexpectedly opened the right dock")
	}

	// Let the 80ms crossfade settle on ui.Tester's virtual clock so main mounts hdtScreen.
	for range 5 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("Terminal input"); ok {
			break
		}
	}
	if _, ok := tt.Find("Terminal input"); !ok {
		t.Fatalf("main pane did not mount Terminal input after clicking Terminal; texts=%v", tt.Texts())
	}
	screen1 := a.hdt().screens["local|p1"]
	if screen1 == nil {
		t.Fatal("expected hdtScreenState for local|p1")
	}

	// Toggle back to Chat -> persists "chat", keeps cached hdtScreenState intact.
	if err := tt.Click("Chat"); err != nil {
		t.Fatalf("click Chat: %v", err)
	}
	for range 5 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if got := hdcViewModeGet(); got != "chat" {
		t.Fatalf("after clicking Chat, hdcViewModeGet() = %q, want chat", got)
	}
	ps1 := a.hdcSt().panes["local:p1"]
	if ps1 == nil || ps1.shown != "chat" {
		t.Fatalf("expected ps1.shown=chat after returning to Chat (ps1=%+v)", ps1)
	}

	// Toggle back to Terminal -> reuses exact same hdtScreenState (PTY never recreated).
	if err := tt.Click("Terminal"); err != nil {
		t.Fatalf("second click Terminal: %v", err)
	}
	for range 5 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("Terminal input"); ok {
			break
		}
	}
	if _, ok := tt.Find("Terminal input"); !ok {
		t.Fatalf("second toggle to Terminal did not mount Terminal input; texts=%v", tt.Texts())
	}
	if a.hdt().screens["local|p1"] != screen1 {
		t.Fatal("toggling Chat <-> Terminal recreated hdtScreenState instead of reusing live PTY state")
	}

	// Switch to pane p2 while pref is "terminal" -> p2 opens directly in Terminal view.
	sel = &hdcSel{HostID: "local", Backend: backend, Pane: p2}
	tt.Frame()
	tt.Frame()
	ps2 := a.hdcSt().panes["local:p2"]
	if ps2 == nil || ps2.shown != "screen" {
		t.Fatalf("pane p2 did not inherit persisted terminal preference (ps2=%+v)", ps2)
	}
}

func TestHdcViewModeSleepingAndReadOnlyFallback(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := newHdcViewModeServer(t)
	defer srv.Close()

	// Persist "terminal" preference before opening a sleeping or read-only pane.
	hdcViewModeSet("terminal")
	if got := hdcViewModeGet(); got != "terminal" {
		t.Fatalf("hdcViewModeGet() = %q, want terminal", got)
	}

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.current, a.cv.page = "", "/agents"

	backend := herdr.NewChatBackend("local", srv.URL)
	sleeping := &hdcSel{
		HostID:  "local",
		Backend: backend,
		Pane:    herdr.ChatPane{ID: "p-sleep", Agent: "agy", SessionAgent: "agy", SessionKind: "id", SessionID: "s-sleep", Cwd: "/tmp/proj", Sleeping: true},
	}
	hdcTestSelect = func(*App) *hdcSel { return sleeping }
	t.Cleanup(func() { hdcTestSelect = nil })

	if hdcPaneHasLiveTerminal(sleeping, nil) {
		t.Fatal("sleeping pane reported hasLiveTerminal=true")
	}
	if mode := hdcPaneEffectiveMode(sleeping, nil, true); mode != "chat" {
		t.Fatalf("sleeping pane effective mode = %q, want chat", mode)
	}

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		a.hdcPane(c, p)
	}, 960, 640)
	tt.Frame()
	tt.Frame()

	// Clicking disabled Terminal on a sleeping pane must not switch out of chat.
	_ = tt.Click("Terminal")
	tt.Frame()
	ps := a.hdcSt().panes["local:p-sleep"]
	if ps == nil || ps.shown != "chat" || ps.mode == "screen" {
		t.Fatalf("sleeping pane switched to terminal: ps=%+v", ps)
	}
	if _, ok := tt.Find("Terminal input"); ok {
		t.Fatal("sleeping pane mounted Terminal input")
	}

	// Read-only archived preview also refuses screen mode.
	ro := &hdcPaneSt{key: "local:p-ro", sel: &hdcSel{HostID: "local", Backend: backend, Pane: herdr.ChatPane{ID: "p-ro", Agent: "agy", SessionAgent: "agy", SessionKind: "id"}}, readOnly: true}
	if hdcPaneHasLiveTerminal(ro.sel, ro) {
		t.Fatal("read-only pane reported hasLiveTerminal=true")
	}
	if mode := hdcPaneEffectiveMode(ro.sel, ro, true); mode != "chat" {
		t.Fatalf("read-only pane effective mode = %q, want chat", mode)
	}
	a.hdcSetPaneMode(ro.sel, ro, "screen", false)
	if ro.mode == "screen" {
		t.Fatal("hdcSetPaneMode allowed screen mode on read-only pane")
	}

	// Plain non-chat shell pane always resolves to screen.
	shellSel := &hdcSel{HostID: "local", Backend: backend, Pane: herdr.ChatPane{ID: "p-sh", Cwd: "/tmp/proj"}}
	if mode := hdcPaneEffectiveMode(shellSel, nil, false); mode != "screen" {
		t.Fatalf("plain shell effective mode = %q, want screen", mode)
	}
}

func TestHdcViewModeDockYieldsAgentTerminal(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := newHdcViewModeServer(t)
	defer srv.Close()

	a := New()
	defer a.Close()
	a.post = func(fn func()) { fn() }
	a.current, a.cv.page = "", "/agents"

	dock := &artState{hd: true, tab: artTabTerminal, open: true, lastCurrent: "hd:local:p1"}
	dock.term.active = artTermAgentID
	artStatesMu.Lock()
	artHdStates[a] = dock
	artStatesMu.Unlock()
	t.Cleanup(func() { artStatesMu.Lock(); delete(artHdStates, a); artStatesMu.Unlock() })

	backend := herdr.NewChatBackend("local", srv.URL)
	sel := &hdcSel{
		HostID:  "local",
		Backend: backend,
		Pane:    herdr.ChatPane{ID: "p1", Agent: "claude", SessionAgent: "claude", SessionKind: "id", SessionID: "s1", Cwd: "/tmp/proj"},
	}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })

	_, ps := a.hdcSync(sel)
	ps.shown = "chat"

	// While main is in Chat mode, dock exposes the agent's terminal session.
	if agent, name := a.artHdAgentTerm(dock); agent == nil || name == "" {
		t.Fatalf("in Chat mode, artHdAgentTerm = (%v, %q), want non-nil agent", agent, name)
	}

	// Switching main to Terminal closes the redundant agent-only dock and yields artHdAgentTerm.
	a.hdcSetPaneMode(sel, ps, "screen", true)
	if dock.open {
		t.Fatal("expected agent-only Terminal dock to close when main switched to Terminal")
	}
	if dock.term.active == artTermAgentID {
		t.Fatal("expected dock.term.active to clear artTermAgentID")
	}
	if agent, _ := a.artHdAgentTerm(dock); agent != nil {
		t.Fatal("artHdAgentTerm must return nil while main pane displays screen")
	}

	// When the dock also has a user shell session, switching main to Terminal switches the dock
	// to the user shell instead of closing the dock.
	a.hdcSetPaneMode(sel, ps, "chat", true)
	ps.shown = "chat"
	dock.open, dock.tab = true, artTabTerminal
	dock.term.sessions = []*artTermSession{{id: "shell-1"}}
	dock.term.active = artTermAgentID

	a.hdcSetPaneMode(sel, ps, "screen", true)
	if !dock.open {
		t.Fatal("dock with user shell should stay open when main switches to Terminal")
	}
	if dock.term.active != "shell-1" {
		t.Fatalf("dock.term.active = %q, want shell-1", dock.term.active)
	}
	if agent, _ := a.artHdAgentTerm(dock); agent != nil {
		t.Fatal("artHdAgentTerm must still return nil while main shows screen")
	}

	// Returning main to Chat restores dock's agent session availability once transition settles.
	a.hdcSetPaneMode(sel, ps, "chat", true)
	ps.shown = "chat"
	if agent, _ := a.artHdAgentTerm(dock); agent == nil {
		t.Fatal("artHdAgentTerm did not recover after returning main pane to Chat")
	}

	// Filled dock mode (bpFocusActive) hides the main pane, so dock keeps the agent session even
	// if main's preference is terminal.
	a.hdcSetPaneMode(sel, ps, "screen", true)
	a.artSetFill(true)
	if a.hdcMainShowsScreen(sel) {
		t.Fatal("hdcMainShowsScreen must be false while bpFocusActive is true")
	}
	if agent, _ := a.artHdAgentTerm(dock); agent == nil {
		t.Fatal("artHdAgentTerm must remain available in filled dock mode")
	}
	a.artSetFill(false)
}

// A pi started with --no-session (X: @shenggxhz) never has a conversation to
// show: the chat says why rather than that Alma can't tell the session yet.
func TestHdcSaysWhyAnUnsavedPiHasNoChat(t *testing.T) {
	fxWithLang(t, "en")
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat"):
			_, _ = w.Write([]byte(`{"error":{"code":"session_not_saved","message":"session_not_saved"}}`))
		case strings.HasSuffix(r.URL.Path, "/screen"):
			_, _ = w.Write([]byte(`{"text":"> ","cols":100,"rows":30,"cursor":{"x":2,"y":0,"visible":true}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	posted := make(chan func(), 256)
	a.post = func(fn func()) { posted <- fn }
	a.current, a.cv.page = "", "/agents"
	pane := herdr.ChatPane{ID: "hc:t8k", Agent: "pi", SessionAgent: "pi", Cwd: "/tmp/proj", AgentStatus: "idle"}
	sel := &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", srv.URL), Pane: pane}
	hdcTestSelect = func(*App) *hdcSel { return sel }
	t.Cleanup(func() { hdcTestSelect = nil })
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) { a.hdcPane(c, p) }, 960, 640)
	lgRunUntil(t, tt, posted, "why there is no chat", func() bool {
		return strings.Contains(strings.Join(tt.Texts(), "\n"), "started with --no-session")
	})
	if all := strings.Join(tt.Texts(), "\n"); strings.Contains(all, "can't tell which") || strings.Contains(all, "doesn't share a transcript") {
		t.Errorf("says something else too: %s", all)
	}
	hdcNoticeShot(t, tt, "pi-no-session")
}
