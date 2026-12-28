//go:build e2e

package app

// Later herdr chats: Later in a row's context menu moves it into the bottom
// Later section with its target time badge (even while running); Back to list
// (and expiry) puts it back.

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestE2EHdsLater(t *testing.T) {
	fake := hdsFakeHerdr(t)
	a, p, tt := hdtE2E(t, 280, 580, func(a *App, c *ui.Context, pal *theme.Palette) {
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
	tt.SetDark(true)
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
	hdtSettle(p, tt, 800*time.Millisecond)
	away := func() { tt.Move(270, 570); hdtSettle(p, tt, 300*time.Millisecond) }
	away()
	exact := func(s string) bool {
		for _, x := range tt.Texts() {
			if x == s {
				return true
			}
		}
		return false
	}
	if exact("Later") {
		t.Fatalf("unexpected Later section before any Later tab: %q", tt.Texts())
	}
	shot(t, tt, "hds-later-before-dark")

	const row = "Look into flaky tests"
	// Set Later via context menu submenu.
	if err := tt.RightClick(row); err != nil {
		t.Fatal(err)
	}
	hdtSettle(p, tt, 400*time.Millisecond)
	if err := tt.Click("Later"); err != nil {
		t.Fatalf("Later menu item missing in %q: %v", tt.Texts(), err)
	}
	hdtSettle(p, tt, 400*time.Millisecond)
	if err := tt.Click("Tomorrow"); err != nil {
		t.Fatalf("Tomorrow preset missing in %q: %v", tt.Texts(), err)
	}
	hdtSettle(p, tt, 800*time.Millisecond)
	away()

	if !exact("Later") {
		t.Fatalf("Later section missing after setting Later: %q", tt.Texts())
	}
	ltR, ok := tt.Find("Later")
	if !ok {
		t.Fatalf("no Later header in %q", tt.Texts())
	}
	rowR, ok := tt.Find(row)
	if !ok || rowR.Y <= ltR.Y {
		t.Fatalf("row %q at y=%v not under Later header y=%v", row, rowR.Y, ltR.Y)
	}
	shot(t, tt, "hds-later-dark")

	// Cancel via context menu "Back to list".
	if err := tt.RightClick(row); err != nil {
		t.Fatal(err)
	}
	hdtSettle(p, tt, 400*time.Millisecond)
	if err := tt.Click("Back to list"); err != nil {
		t.Fatalf("Back to list missing in %q: %v", tt.Texts(), err)
	}
	hdtSettle(p, tt, 800*time.Millisecond)
	away()
	if exact("Later") {
		t.Fatalf("Later section remained after Back to list: %q", tt.Texts())
	}
	shot(t, tt, "hds-later-cancelled-dark")
}
