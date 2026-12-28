package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// An agent's menu keeps its open submenu while the pointer crosses another
// item on its way there; staying on that item opens its own, and an item
// without one closes it (Discord: 李飞).
func TestHdsCtxMenuSubmenuAim(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	a := New()
	p := theme.Light()
	sel := hdsSel{Host: &herdr.Host{ID: "h1", Label: "mac1"}}
	a.hdsOpenCtx(&hdsCtxMenu{tab: &herdr.Tab{ID: "t1"}, laterTabID: "t1", canMu: true, x: 20, y: 20})
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill()
		a.hdsCtxMenuView(c, p, sel)
	}, 700, 500)
	wait := func(d time.Duration) {
		for ; d > 0; d -= 20 * time.Millisecond {
			tt.Advance(20 * time.Millisecond)
			tt.Frame()
		}
	}
	at := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q in %q", label, tt.Texts())
		}
		return r
	}
	is := func(want, when string) {
		t.Helper()
		if a.hds.ctxSubOpen != want {
			t.Fatalf("%s: %q is open, want %q", when, a.hds.ctxSubOpen, want)
		}
	}
	wait(400 * time.Millisecond)
	group, later, pin := at("Group"), at("Later"), at("Pin")
	const x = 150 // near the items' chevrons
	midY := func(r ui.Rect) float32 { return r.Y + r.H/2 }

	tt.Move(x, midY(group))
	wait(400 * time.Millisecond)
	is("group", "on Group")
	sub := a.hds.ctxCoyote.subRect
	if sub.W <= 0 || sub.X < x {
		t.Fatalf("the submenu is at %v", sub)
	}

	// Down and right, over Later's edge, into the submenu.
	for i := range 6 {
		k := float32(i+1) / 6
		tt.Move(x+(sub.X+20-x)*k, midY(group)+(sub.Y+sub.H-6-midY(group))*k)
		wait(20 * time.Millisecond)
		is("group", "on the way")
	}
	wait(600 * time.Millisecond)
	is("group", "in the submenu")

	// Straight down: Later's own, after a moment.
	tt.Move(x, midY(group))
	wait(40 * time.Millisecond)
	tt.Move(x-60, midY(later))
	wait(400 * time.Millisecond)
	is("later", "on Later")

	// Stopped on the way: the item under the pointer is what is meant.
	tt.Move(x, midY(group))
	wait(400 * time.Millisecond)
	is("group", "back on Group")
	tt.Move(x+8, midY(later)-6)
	wait(100 * time.Millisecond)
	is("group", "a moment on Later")
	wait(400 * time.Millisecond)
	is("later", "stopped on Later")

	tt.Move(x-60, midY(pin))
	wait(400 * time.Millisecond)
	is("", "on Pin")
}

// A pointer at rest in the corridor means the item under it; in the submenu
// it holds as long as it stays.
func TestCoyoteSubmenuRest(t *testing.T) {
	var st subCoyoteState
	st.subRect = ui.Rect{X: 200, Y: 100, W: 140, H: 120}
	st.noteTrigger("move", 180, 110, true)
	now := time.Unix(1000, 0)
	if !st.shouldHold(now, 192, 150, true) || !st.shouldHold(now.Add(subCoyoteRest-time.Millisecond), 192, 150, true) {
		t.Fatal("dropped on the way")
	}
	if st.shouldHold(now.Add(subCoyoteRest), 192, 150, true) {
		t.Fatal("still held by a pointer that stopped")
	}
	if !st.shouldHold(now.Add(time.Second), 210, 150, true) || !st.shouldHold(now.Add(time.Minute), 210, 150, true) {
		t.Fatal("dropped in the submenu")
	}
}
