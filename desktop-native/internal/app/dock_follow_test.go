package app

import (
	"slices"
	"testing"
	"time"
)

// iconsRig puts a clock and a Dock of the test's own under iconsSync.
type iconsRig struct {
	a     *App
	now   time.Time
	turns []bool // what the Dock icon was told
	tray  bool   // the menu bar icon
	wait  func() // the turn waiting for dockSettle
	due   time.Time
	open  bool // a window that belongs in the Dock is open
}

func newIconsRig(t *testing.T, general map[string]any) *iconsRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	r := &iconsRig{a: New(), now: time.Unix(1_800_000_000, 0)}
	t.Cleanup(r.a.Close)
	ready, os, now, later, open, dock, tray, app, hidden := iconsReady, iconsOS, iconsNow, iconsLater, iconsDockOpen, iconsDock, iconsTray, menusApp, a2DockHidden
	t.Cleanup(func() {
		iconsReady, iconsOS, iconsNow, iconsLater, iconsDockOpen, iconsDock, iconsTray, menusApp, a2DockHidden = ready, os, now, later, open, dock, tray, app, hidden
	})
	iconsReady = func() bool { return true }
	iconsOS = "darwin"
	iconsNow = func() time.Time { return r.now }
	iconsLater = func(d time.Duration, fn func()) { r.due, r.wait = r.now.Add(d), fn }
	iconsDockOpen = func() bool { return r.open }
	iconsDock = func(v bool) { a2DockHidden = !v; r.turns = append(r.turns, v) }
	iconsTray = func(_ *App, v bool) { r.tray = v }
	menusApp, a2DockHidden = r.a, false
	// No quick chat key: registering one waits for an app that runs.
	tree := map[string]any{"general": general, "keybindings": map[string]any{"quickChat": ""}}
	r.a.settingsTree = tree
	r.a.sw.local, _ = deepCopy(tree).(map[string]any)
	r.a.sw.saved, _ = deepCopy(tree).(map[string]any)
	r.a.menus.sys.setUp = true
	r.a.menus.sys.tree = 1 // not the first frame
	r.a.menusSync()
	return r
}

func (r *iconsRig) pass(d time.Duration) {
	r.now = r.now.Add(d)
	if fn := r.wait; fn != nil && !r.now.Before(r.due) {
		r.wait = nil
		fn()
	}
}

// The Dock icon follows the click, not the settings as they were saved
// before it, and is still there once they are (X: @zyh6036).
func TestDockIconFollowsTheSwitch(t *testing.T) {
	r := newIconsRig(t, map[string]any{"hideDockIcon": true})
	if !slices.Equal(r.turns, []bool{false}) {
		t.Fatalf("at launch: %v", r.turns)
	}
	r.pass(time.Minute)
	r.a.sw.flip("general.hideDockIcon")
	if !slices.Equal(r.turns, []bool{false, true}) || a2DockHidden {
		t.Fatalf("turned off: %v, hidden %v", r.turns, a2DockHidden)
	}
	// Saved: the App's settings are the new ones.
	r.a.sw.saved, _ = deepCopy(r.a.sw.local).(map[string]any)
	r.a.settingsTree, _ = deepCopy(r.a.sw.local).(map[string]any)
	r.a.menusSync()
	r.pass(time.Minute)
	if !slices.Equal(r.turns, []bool{false, true}) {
		t.Fatalf("saved: %v", r.turns)
	}
}

// Clicked back and forth, the Dock icon turns once at a time and ends as
// the switch says.
func TestDockIconFastClicks(t *testing.T) {
	r := newIconsRig(t, map[string]any{})
	for range 6 { // on, off, on, off, on, off
		r.a.sw.flip("general.hideDockIcon")
		r.pass(50 * time.Millisecond)
	}
	if !slices.Equal(r.turns, []bool{false}) {
		t.Fatalf("while clicking: %v", r.turns)
	}
	r.pass(2 * time.Second)
	if !slices.Equal(r.turns, []bool{false, true}) || a2DockHidden {
		t.Fatalf("after: %v, hidden %v", r.turns, a2DockHidden)
	}
}

// An older save that lands between two clicks doesn't undo the later one,
// and a change made elsewhere is taken.
func TestDockIconSavedLate(t *testing.T) {
	r := newIconsRig(t, map[string]any{})
	r.a.sw.flip("general.hideDockIcon")
	first, _ := deepCopy(r.a.sw.local).(map[string]any)
	r.pass(2 * time.Second)
	r.a.sw.flip("general.hideDockIcon")
	r.a.sw.saved, r.a.settingsTree = first, first
	r.a.menusSync()
	r.pass(2 * time.Second)
	if !slices.Equal(r.turns, []bool{false, true}) {
		t.Fatalf("an older save: %v", r.turns)
	}
	tree := map[string]any{"general": map[string]any{"hideDockIcon": true}, "keybindings": r.a.settingsTree["keybindings"]}
	r.a.sw.local, _ = deepCopy(tree).(map[string]any)
	r.a.sw.saved, r.a.settingsTree = tree, tree
	r.a.menusSync()
	if !slices.Equal(r.turns, []bool{false, true, false}) {
		t.Fatalf("changed elsewhere: %v", r.turns)
	}
	// Show in Dock while a window is open.
	r.open = true
	r.pass(2 * time.Second)
	r.a.sw.flip("general.dockIconWithWindows")
	if !slices.Equal(r.turns, []bool{false, true, false, true}) {
		t.Fatalf("with a window open: %v", r.turns)
	}
	r.open = false
	r.pass(2 * time.Second)
	r.a.iconsSync() // the window closed
	if !slices.Equal(r.turns, []bool{false, true, false, true, false}) {
		t.Fatalf("the window closed: %v", r.turns)
	}
}

func TestTrayNeverHiddenWithTheDock(t *testing.T) {
	for _, c := range []struct {
		goos string
		w    iconWish
		want bool
	}{
		{"darwin", iconWish{hideTray: true}, true},
		{"darwin", iconWish{hideTray: true, hideDock: true}, false},
		{"windows", iconWish{hideTray: true, hideDock: true}, true},
		{"darwin", iconWish{hideDock: true}, false},
	} {
		if got := c.w.trayHidden(c.goos); got != c.want {
			t.Errorf("%s %+v: %v", c.goos, c.w, got)
		}
	}
}
