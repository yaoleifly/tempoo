package app

import (
	"runtime"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The browser PiP stays with the main window unless the user keeps it
// above other apps (Discord: nb5p: it floated over every app with Alma in
// the background).
func TestBpPipPlacement(t *testing.T) {
	main := &mygo.Window{}
	if got := bpPipPlacementFor(main, false); got.parent != main || got.onTop || got.allSpaces {
		t.Fatalf("default placement %+v: want the main window's child, not on top", got)
	}
	if got := bpPipPlacementFor(main, true); got.parent != nil || !got.onTop || !got.allSpaces {
		t.Fatalf("above-apps placement %+v: want a free always-on-top panel on every Space", got)
	}
}

func TestBpPipSettings(t *testing.T) {
	a := &App{}
	if a.bpPipAboveApps() || !a.bpPipAutoShow() {
		t.Fatalf("defaults: aboveApps %v autoShow %v, want false true", a.bpPipAboveApps(), a.bpPipAutoShow())
	}
	old := map[string]any{"chat": map[string]any{"defaultModel": "p:m"}}
	a.settingsTree = old
	a.bpPipSetChat("browserPipAboveApps", true)
	a.bpPipSetChat("browserAutoPip", false)
	if !a.bpPipAboveApps() || a.bpPipAutoShow() {
		t.Fatalf("after set: aboveApps %v autoShow %v", a.bpPipAboveApps(), a.bpPipAutoShow())
	}
	if a.settingAt("chat.defaultModel") != "p:m" {
		t.Fatalf("other chat settings lost: %v", a.settingsTree)
	}
	// A new tree, so an open Settings window takes it up (settings.go begin).
	if chat := old["chat"].(map[string]any); len(chat) != 1 {
		t.Fatalf("the previous tree was written in place: %v", chat)
	}
	b := &App{}
	b.bpPipSetChat("browserPipAboveApps", true) // no tree yet
	if !b.bpPipAboveApps() {
		t.Fatal("set on an empty tree did not take")
	}
}

// The panel's context menu shows both settings checked as they stand, and
// turning the automatic show off closes the panel.
func TestBpPipMenu(t *testing.T) {
	pe, pl := ui.EditMenu, ui.LinkMenu
	t.Cleanup(func() { ui.EditMenu, ui.LinkMenu = pe, pl })
	menusContextMenu()

	a := &App{}
	defer bpPipForget(a)
	ps := &a.bpS().pip
	ps.items = []bpPipItem{{id: "browser:x", kind: "browser", label: "Browser"}}
	ps.active = "browser:x"
	pt := ui.NewTester(a.bpPipView, bpPipW, bpPipH)
	pt.Frame()
	pt.RightClickAt(bpPipW/2, bpPipH/2)
	want := []string{"Show automatically", "Keep above other apps"}
	if got := pt.Menu(); !slices.Equal(got, want) {
		t.Fatalf("menu %q, want %q", got, want)
	}
	if err := pt.ChooseMenuItem("Show automatically"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if a.bpPipAutoShow() {
		t.Fatal("Show automatically did not turn chat.browserAutoPip off")
	}
	if len(ps.items) != 0 {
		t.Fatalf("the panel stayed open: %d items", len(ps.items))
	}
	// Choosing it again turns it back on.
	pt.RightClickAt(bpPipW/2, bpPipH/2)
	if err := pt.ChooseMenuItem("Show automatically"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !a.bpPipAutoShow() {
		t.Fatal("Show automatically did not turn chat.browserAutoPip back on")
	}
	// Keep above other apps flips its setting (no window here to make again).
	pt.RightClickAt(bpPipW/2, bpPipH/2)
	if err := pt.ChooseMenuItem("Keep above other apps"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !a.bpPipAboveApps() {
		t.Fatal("Keep above other apps did not turn chat.browserPipAboveApps on")
	}
}

// A placement changed in Settings reaches only an open panel made with the
// other one; nothing happens without a panel.
func TestBpPipLevelFrameNoWindow(t *testing.T) {
	a := &App{}
	defer bpPipForget(a)
	a.settingsTree = map[string]any{"chat": map[string]any{"browserPipAboveApps": true}}
	a.bpPipLevelFrame()
	if ps := &a.bpS().pip; ps.win != nil || ps.opening {
		t.Fatalf("a placement change opened a panel: %+v", ps)
	}
}

func bpPipForget(a *App) {
	bpStatesMu.Lock()
	delete(bpStates, a)
	bpStatesMu.Unlock()
}

// Disabling computerUsePipEnabled disables browser auto-PiP when
// chat.browserAutoPip is unset; explicit chat.browserAutoPip still overrides
// in either direction (Discord: cheng).
func TestBpBrowserAutoPipPolicy(t *testing.T) {
	cases := []struct {
		name           string
		browserAuto    any
		computerUsePip any
		want           bool
	}{
		{"both unset", nil, nil, true},
		{"computerUse on, browser unset", nil, true, true},
		{"computerUse off, browser unset", nil, false, false},
		{"browser off, computerUse unset", false, nil, false},
		{"browser off, computerUse on", false, true, false},
		{"both off", false, false, false},
		{"browser explicitly on, computerUse off", true, false, true},
		{"both on", true, true, true},
	}
	for _, tc := range cases {
		if got := bpBrowserAutoPipOn(tc.browserAuto, tc.computerUsePip); got != tc.want {
			t.Errorf("%s: bpBrowserAutoPipOn(%v, %v) = %v, want %v", tc.name, tc.browserAuto, tc.computerUsePip, got, tc.want)
		}
	}

	a := &App{settingsTree: map[string]any{"computerUsePipEnabled": false}}
	if a.bpPipAutoShow() {
		t.Fatal("bpPipAutoShow() = true with computerUsePipEnabled=false and browserAutoPip unset")
	}
	a.settingsTree = map[string]any{
		"computerUsePipEnabled": false,
		"chat":                  map[string]any{"browserAutoPip": true},
	}
	if !a.bpPipAutoShow() {
		t.Fatal("bpPipAutoShow() = false when chat.browserAutoPip is explicitly true")
	}
}

// brIabMaybeAutoPip must not create a PiP mirror when computerUsePipEnabled
// is false and chat.browserAutoPip is unset (Discord: cheng).
func TestBpPipAutoShowBlockedByComputerUsePipDisabled(t *testing.T) {
	a := &App{settingsTree: map[string]any{"computerUsePipEnabled": false}}
	defer bpPipForget(a)
	w := a.bpWorkspace("ws-pip-off")
	tab := a.bpOpenURL(w, "https://example.com/", "agent")
	tab.creating = true

	a.brIabMaybeAutoPip(bpWsKey("ws-pip-off"), tab)
	if n := len(a.bpS().pip.items); n != 0 {
		t.Fatalf("auto PiP opened despite computerUsePipEnabled=false: %d items", n)
	}
}

// Turning PiP off in settings retires an auto-shown browser mirror on the next
// frame, while leaving a manually opened mirror alone.
func TestBpPipLevelFrameRetiresAutoShownWhenDisabled(t *testing.T) {
	a := &App{settingsTree: map[string]any{"computerUsePipEnabled": false}}
	defer bpPipForget(a)

	ps := &a.bpS().pip
	ps.items = []bpPipItem{{id: "browser:ws1", kind: "browser", label: "Browser"}}
	ps.active = "browser:ws1"
	ps.autoShown = true

	a.bpPipLevelFrame()
	if len(ps.items) != 0 {
		t.Fatalf("auto-shown browser PiP stayed open after disabling PiP: %d items", len(ps.items))
	}

	// Manually opened PiP stays open even when auto-PiP is disabled.
	ps.items = []bpPipItem{{id: "browser:ws1", kind: "browser", label: "Browser"}}
	ps.active = "browser:ws1"
	ps.autoShown = false

	a.bpPipLevelFrame()
	if len(ps.items) != 1 {
		t.Fatalf("manually opened browser PiP was closed: %d items", len(ps.items))
	}
}

// macOS Stage Manager collectionBehavior flags are mutually exclusive and keep
// the default panel on the active Space (not CanJoinAllSpaces) while always
// transient and excluded from Cmd+` cycling.
func TestBpPipCollectionBehaviorStageManager(t *testing.T) {
	def := bpPipCollectionBehavior(false)
	if def&bpPipBehaviorMoveToActiveSpace == 0 {
		t.Fatalf("default behavior %#x missing MoveToActiveSpace", def)
	}
	if def&bpPipBehaviorCanJoinAllSpaces != 0 {
		t.Fatalf("default behavior %#x must not combine CanJoinAllSpaces with MoveToActiveSpace", def)
	}
	if def&(bpPipBehaviorTransient|bpPipBehaviorIgnoresCycle|bpPipBehaviorFullScreenAuxiliary) != (bpPipBehaviorTransient | bpPipBehaviorIgnoresCycle | bpPipBehaviorFullScreenAuxiliary) {
		t.Fatalf("default behavior %#x missing transient/ignoresCycle/fullScreenAuxiliary", def)
	}

	above := bpPipCollectionBehavior(true)
	if above&bpPipBehaviorCanJoinAllSpaces == 0 {
		t.Fatalf("aboveApps behavior %#x missing CanJoinAllSpaces", above)
	}
	if above&bpPipBehaviorMoveToActiveSpace != 0 {
		t.Fatalf("aboveApps behavior %#x must not combine MoveToActiveSpace with CanJoinAllSpaces", above)
	}
	if above&(bpPipBehaviorTransient|bpPipBehaviorIgnoresCycle|bpPipBehaviorFullScreenAuxiliary) != (bpPipBehaviorTransient | bpPipBehaviorIgnoresCycle | bpPipBehaviorFullScreenAuxiliary) {
		t.Fatalf("aboveApps behavior %#x missing transient/ignoresCycle/fullScreenAuxiliary", above)
	}
}

// When auto-PiP is disabled, agent browser actions reveal the normal Browser
// dock inside the main window for the foreground workspace instead of silently
// parking the page or opening a floating PiP (Discord: cheng).
func TestBpA3AgentRevealWhenPipDisabled(t *testing.T) {
	// Auto-PiP on: closed dock stays closed.
	a := &App{current: "th-1"}
	s := a.artS()
	s.wsID, s.threadID, s.tab, s.open = "ws-1", "th-1", artTabFiles, false
	a.bpA3AgentReveal("ws-1")
	if s.open {
		t.Fatal("closed dock opened while auto-PiP was enabled")
	}

	// Auto-PiP off via computerUsePipEnabled=false: foreground workspace opens dock on Browser.
	a.settingsTree = map[string]any{"computerUsePipEnabled": false}
	a.bpA3AgentReveal("ws-1")
	if !s.open || s.tab != artTabPreview {
		t.Fatalf("with computerUsePipEnabled=false: open=%v tab=%q, want true %q", s.open, s.tab, artTabPreview)
	}

	// Background workspace must not open foreground dock.
	s.open, s.tab = false, artTabFiles
	a.bpA3AgentReveal("ws-other")
	if s.open {
		t.Fatal("background workspace opened foreground dock")
	}

	// Auto-PiP off via chat.browserAutoPip=false on an uncategorized thread (wsID == "").
	a.settingsTree = map[string]any{"chat": map[string]any{"browserAutoPip": false}}
	s.wsID, s.open, s.tab = "", false, artTabFiles
	a.bpA3AgentReveal("")
	if !s.open || s.tab != artTabPreview {
		t.Fatalf("uncategorized thread with browserAutoPip=false: open=%v tab=%q, want true %q", s.open, s.tab, artTabPreview)
	}

	// No active thread/owner: dock stays closed.
	a.current = ""
	s.open, s.tab = false, artTabFiles
	a.bpA3AgentReveal("")
	if s.open {
		t.Fatal("dock opened with no active thread owner")
	}
}

func TestC4PipShiftedBoundsClampsToWorkArea(t *testing.T) {
	wa := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 875}
	pb := mygo.Rectangle{X: 1000, Y: 600, Width: 380, Height: 250}

	got := c4PipShiftedBounds(pb, -100, -50, wa)
	if got != (mygo.Rectangle{X: 900, Y: 550, Width: 380, Height: 250}) {
		t.Fatalf("in-bounds shift = %+v", got)
	}
	// Stage Manager jump far left/up clamps inside work area.
	got = c4PipShiftedBounds(pb, -2000, -2000, wa)
	if got != (mygo.Rectangle{X: 0, Y: 25, Width: 380, Height: 250}) {
		t.Fatalf("negative clamp = %+v", got)
	}
	// Jump far right/down clamps inside work area.
	got = c4PipShiftedBounds(pb, 2000, 2000, wa)
	if got != (mygo.Rectangle{X: 1060, Y: 650, Width: 380, Height: 250}) {
		t.Fatalf("positive clamp = %+v", got)
	}
	// Empty work area leaves shifted coordinates alone.
	got = c4PipShiftedBounds(pb, 10, 20, mygo.Rectangle{})
	if got != (mygo.Rectangle{X: 1010, Y: 620, Width: 380, Height: 250}) {
		t.Fatalf("empty work area shift = %+v", got)
	}
}

// The panel is anchored to the main window's bottom-right corner (where it
// opens, above the composer): a move carries it by the move, a resize by how
// far the right/bottom edges went, and a resize that only drags the left or
// top edge leaves it alone.
func TestC4PipAnchorDeltaFollowsBottomRightCorner(t *testing.T) {
	last := mygo.Rectangle{X: 100, Y: 100, Width: 1200, Height: 800}
	cases := []struct {
		name   string
		next   mygo.Rectangle
		dx, dy int
	}{
		{"move", mygo.Rectangle{X: 150, Y: 40, Width: 1200, Height: 800}, 50, -60},
		{"grow right and bottom", mygo.Rectangle{X: 100, Y: 100, Width: 1400, Height: 900}, 200, 100},
		{"shrink right and bottom", mygo.Rectangle{X: 100, Y: 100, Width: 1000, Height: 700}, -200, -100},
		{"drag left and top edges only", mygo.Rectangle{X: 300, Y: 250, Width: 1000, Height: 650}, 0, 0},
		{"maximize", mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}, 620, 140},
		{"move and resize together", mygo.Rectangle{X: 50, Y: 60, Width: 1300, Height: 700}, 50, -140},
	}
	for _, c := range cases {
		dx, dy := c4PipAnchorDelta(last, c.next)
		if dx != c.dx || dy != c.dy {
			t.Errorf("%s: delta = %d,%d, want %d,%d", c.name, dx, dy, c.dx, c.dy)
		}
	}
}

func TestSettingsPipConsistencyAndSearch(t *testing.T) {
	s := &settingsWindow{local: map[string]any{"computerUsePipEnabled": false}}
	if s.raw("chat.browserAutoPip") != nil {
		t.Fatalf("raw(chat.browserAutoPip) = %v, want nil", s.raw("chat.browserAutoPip"))
	}
	if bpBrowserAutoPipOn(s.raw("chat.browserAutoPip"), s.raw("computerUsePipEnabled")) {
		t.Fatal("Settings Chat browser PiP switch reads ON despite computerUsePipEnabled=false")
	}

	a := &App{}
	hits := a.settingsSearch("画中画")
	hasBrowser, hasCU := false, false
	for _, h := range hits {
		if h.anchor == "settings-chat-browser-pip" {
			hasBrowser = true
		}
		if h.anchor == "settings-cu-pip" {
			hasCU = true
		}
	}
	if !hasBrowser {
		t.Fatalf("search for 画中画 missed settings-chat-browser-pip: %+v", hits)
	}
	if runtime.GOOS == "darwin" && !hasCU {
		t.Fatalf("search for 画中画 on darwin missed settings-cu-pip: %+v", hits)
	}
}
