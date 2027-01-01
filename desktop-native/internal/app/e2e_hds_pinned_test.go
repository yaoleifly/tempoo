//go:build e2e

package app

// Pinned herdr chats: Pin in a row's context menu moves it into a Pinned
// section on top, out of Settled; Unpin puts it back.

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestE2EHdsPinned(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) { hdsPinnedE2E(t, dark, name) })
	}
}

func hdsPinnedE2E(t *testing.T, dark bool, scheme string) {
	fake := hdsFakeHerdr(t)
	a, p, tt := hdtE2E(t, 280, 560, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Background(pal.Sidebar).Children(func() {
			a.hdsHeader(c, pal, sel)
			a.hdsNav(c, pal, sel)
		})
		a.hdsCtxMenuView(c, pal, sel)
	})
	tt.SetDark(dark)
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.hdsConnect(fake)
	for end := time.Now().Add(10 * time.Second); ; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if a.hds.reg != nil {
			sel := a.hdsSelected()
			if pn := sel.State.Snapshot.FindPane("p4"); sel.State.Live && pn != nil && pn.AgentStatus == herdr.StatusDone {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("herdr never reached the second snapshot")
		}
	}
	hdtSettle(p, tt, 1200*time.Millisecond)
	away := func() { tt.Move(270, 550); hdtSettle(p, tt, 300*time.Millisecond) }
	away()
	y := func(s string) float32 {
		t.Helper()
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
		return r.Y
	}
	exact := func(s string) bool {
		for _, x := range tt.Texts() {
			if x == s {
				return true
			}
		}
		return false
	}
	const row = "Look into flaky tests"
	if exact("Pinned") {
		t.Fatalf("a Pinned section with nothing pinned: %q", tt.Texts())
	}
	menu := func(item string) {
		t.Helper()
		if err := tt.RightClick(row); err != nil {
			t.Fatal(err)
		}
		hdtSettle(p, tt, 400*time.Millisecond)
		if err := tt.Click(item); err != nil {
			t.Fatalf("%v in %q", err, tt.Texts())
		}
		hdtSettle(p, tt, 800*time.Millisecond)
		away()
	}
	menu("Pin")
	host := a.hdsSelected().Host.ID
	if pins := a.hdsPinnedTabs(host); len(pins) != 1 {
		t.Fatalf("pins after Pin: %q", pins)
	}
	var saved []string
	artPrefGet(hdsPinnedKey(host), &saved)
	if len(saved) != 1 {
		t.Fatalf("pinned pref %q", saved)
	}
	pn, ny := y("Pinned"), y("Needs you")
	if r := y(row); !(pn < r && r < ny) {
		t.Fatalf("pinned row at %v, not between Pinned %v and Needs you %v", r, pn, ny)
	}
	shot(t, tt, "hds-pinned-"+scheme)

	// A pinned chat waiting on you is under Needs you as well.
	const asking = "Fix the sidebar toggle"
	// (Its rows there have the same menu.)
	p.post(func() { a.hdsSetPinned(host, "t1", true) })
	hdtSettle(p, tt, 800*time.Millisecond)
	pn, ny = y("Pinned"), y("Needs you")
	var above, below bool
	for _, r := range tt.FindAll(asking) {
		above = above || (pn < r.Y && r.Y < ny)
		below = below || r.Y > ny
	}
	if !above || !below {
		t.Fatalf("pinned and asking: in Pinned %v, under Needs you %v; %q", above, below, tt.Texts())
	}
	shot(t, tt, "hds-pinned-asking-"+scheme)
	a.post(func() { a.hdsSetPinned(host, "t1", false) })
	// The pin store saves off the UI thread: wait for the exact set.
	pinsAre := func(want ...string) {
		t.Helper()
		same := func() bool {
			got := a.hdsPinnedTabs(host)
			if len(got) != len(want) {
				return false
			}
			for _, w := range want {
				if !slices.Contains(got, w) {
					return false
				}
			}
			return true
		}
		for end := time.Now().Add(5 * time.Second); !same(); {
			if time.Now().After(end) {
				t.Fatalf("pins %q, want %q", a.hdsPinnedTabs(host), want)
			}
			hdtSettle(p, tt, 100*time.Millisecond)
		}
		hdtSettle(p, tt, 800*time.Millisecond)
	}
	pinsAre("t5")

	// A pinned agent at work, alone in Pinned: its spinner keeps Pinned's
	// own trailing column, not the list's, which Settled's times ("Wed")
	// widen — that left a blank gap before the spinner.
	a.post(func() { a.hdsSetPinned(host, "t5", false); a.hdsSetPinned(host, "t2", true) })
	pinsAre("t2")
	pn, ny = y("Pinned"), y("Needs you")
	if r := y("Port the store to Go"); !(pn < r && r < ny) {
		t.Fatalf("working pinned row at %v, not in Pinned; %q", r, tt.Texts())
	}
	// Its mode shows while the pointer is on the row.
	r, _ := tt.Find("Port the store to Go")
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	hdtSettle(p, tt, 400*time.Millisecond)
	var spin, mode ui.Rect
	for _, r := range tt.FindAll("Working…") {
		if pn < r.Y && r.Y < ny {
			spin = r
		}
	}
	for _, r := range tt.FindAll("Ask every time · Click to switch") {
		if pn < r.Y && r.Y < ny {
			mode = r
		}
	}
	if spin.W == 0 || mode.W == 0 {
		t.Fatalf("pinned working row: spinner %+v, mode button %+v; %q", spin, mode, tt.Texts())
	}
	if gap := spin.X - (mode.X + mode.W); gap > 12 { // a row's own spacing is 9
		t.Fatalf("a %vpx gap before the pinned row's spinner (mode %+v, spinner %+v)", gap, mode, spin)
	}
	shot(t, tt, "hds-pinned-working-"+scheme)
	a.post(func() { a.hdsSetPinned(host, "t2", false); a.hdsSetPinned(host, "t5", true) })
	pinsAre("t5")

	menu("Unpin")
	if exact("Pinned") || len(a.hdsPinnedTabs(host)) != 0 {
		t.Fatalf("after Unpin: %q", tt.Texts())
	}
	if r := y(row); r < y("Settled") {
		t.Fatalf("unpinned row at %v, above Settled", r)
	}
}
