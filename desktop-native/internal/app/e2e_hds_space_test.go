//go:build e2e

package app

// Origin 8167b572 (HerdrSidebar.test.tsx), as the filter icon has it now:
// with the space chips scrolled out of sight, its menu lists the spaces.

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestE2EHdsSpaceSwitcher(t *testing.T) {
	fake := hdsFakeHerdr(t)
	// Short enough that one space's one-line rows (30 high) still scroll
	// past the chips; the window has room for the menu below.
	a, p, tt := hdtE2E(t, 640, 600, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Absolute().Top(0).Left(0).Width(280).Height(140).Children(func() {
			hdsTestHead(a, c, pal, sel)
			a.hdsNav(c, pal, sel)
		})
	})
	p.post(func() { a.hdsSetWsStyle(hdsWsChips) })
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.hdsConnect(fake)
	for end := time.Now().Add(10 * time.Second); ; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if a.hds.reg != nil {
			if sel := a.hdsSelected(); sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5 {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("herdr never went live")
		}
	}
	hdtSettle(p, tt, 2*time.Second) // past the fake's second snapshot
	sel := a.hdsSelected()
	host := sel.Host.ID
	// settle draws the frames of a menu's way in or out however slow the
	// computer is: one still leaving is over the list and takes its wheel.
	settle := func() {
		hdtSettle(p, tt, 400*time.Millisecond)
		for range 30 {
			tt.Advance(16 * time.Millisecond)
		}
	}
	// menu opens the filter icon's menu and says whether it lists the spaces.
	menu := func() bool {
		t.Helper()
		if err := tt.Click("Filter"); err != nil {
			t.Fatal(err)
		}
		settle()
		if !a.hds.moreMenu || !tt.HasText("Group and sort") {
			t.Fatalf("the menu did not open: %q", tt.Texts())
		}
		return tt.HasText("All workspaces")
	}
	shut := func() {
		tt.Key(0, ui.KeyEscape)
		settle()
		if a.hds.moreMenu {
			t.Fatal("Escape left the menu open")
		}
	}
	scrollTo := func(y float32) {
		tt.Scroll(140, 110, 0, y-a.hds.navScroll.Y)
		settle()
		if a.hds.navScroll.Y != y {
			t.Fatalf("scrolled to %v, want %v", a.hds.navScroll.Y, y)
		}
	}

	if !a.hds.barIn {
		t.Fatalf("no space chips: %q", tt.Texts())
	}
	if a.hds.navScroll.MaxY <= a.hds.barBottom {
		t.Fatalf("the list scrolls %v, not past the chips at %v", a.hds.navScroll.MaxY, a.hds.barBottom)
	}
	if menu() {
		t.Fatal("the menu lists the spaces while the chips are in sight")
	}
	shut()
	// Scrolled to where the chips' bottom edge only touches the top, they
	// still intersect.
	scrollTo(a.hds.barBottom)
	if a.hds.barGone {
		t.Fatalf("the chips count as gone with their edge at the top (scroll %v, bar %v)", a.hds.navScroll.Y, a.hds.barBottom)
	}
	scrollTo(a.hds.barBottom + 1)
	if !menu() {
		t.Fatalf("scrolled past the chips (%v > %v): the menu does not list the spaces", a.hds.navScroll.Y, a.hds.barBottom)
	}
	shot(t, tt, "hds-space-menu")

	// All, then each space, in order. The menu is drawn last.
	last := func(l string) ui.Rect {
		t.Helper()
		all := tt.FindAll(l)
		if len(all) == 0 {
			t.Fatalf("no menu row %q: %q", l, tt.Texts())
		}
		return all[len(all)-1]
	}
	rows := []ui.Rect{last("All workspaces"), last("alma"), last("herdr")}
	if !(rows[0].Y < rows[1].Y && rows[1].Y < rows[2].Y) {
		t.Fatalf("menu rows out of order: %v", rows)
	}
	tt.ClickAt(rows[2].X+rows[2].W/2, rows[2].Y+rows[2].H/2)
	settle()

	var pref string
	artPrefGet("alma.herdr.project."+host, &pref)
	if got := a.hdsProject(host); got != "w2" || pref != "w2" {
		t.Fatalf("project %q, pref %q, want w2", got, pref)
	}
	if a.hds.moreMenu || a.hds.navScroll.Y != 0 {
		t.Fatalf("after a pick: menu %v, scroll %v; want closed, at the top", a.hds.moreMenu, a.hds.navScroll.Y)
	}
	if tt.HasText("Port the store to Go") {
		t.Fatal("the list still shows the other space")
	}
	// Back at the top, the chips have it again.
	if menu() {
		t.Fatal("the menu still lists the spaces with the chips in sight")
	}
	shut()
}
