//go:build e2e

package app

// Done herdr chats: the check at a row's end puts it in the folded Done
// section, the toast's Undo and the section's own button bring it back; the
// clock beside it opens Later's times alone. An older computer's rows keep
// Archive and Delete.

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestE2EHdsDone(t *testing.T) {
	hdsFakeDone = &hdsDoneFake{tabs: map[string]int64{}, later: map[string]int64{}}
	defer func() { hdsFakeDone = nil }()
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
			if pn := sel.State.Snapshot.FindPane("p4"); sel.State.Live && sel.State.DoneTabs != nil && pn != nil && pn.AgentStatus == herdr.StatusDone {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("herdr never reached the second snapshot")
		}
	}
	hdtSettle(p, tt, 800*time.Millisecond)
	// Under load a wall-clock wait draws few frames: a closing menu would
	// still be there to take the next click.
	settle := func() {
		hdtSettle(p, tt, 500*time.Millisecond)
		for range 30 {
			tt.Advance(16 * time.Millisecond)
		}
	}
	away := func() { tt.Move(270, 570); settle() }
	has := func(s string) bool {
		for _, x := range tt.Texts() {
			if x == s {
				return true
			}
		}
		return false
	}
	hover := func(row string) {
		t.Helper()
		r, ok := tt.Find(row)
		if !ok {
			t.Fatalf("no row %q in %q", row, tt.Texts())
		}
		tt.Move(r.X+20, r.Y+r.H/2)
		settle()
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("click %q: %v in %q", s, err, tt.Texts())
		}
		settle()
	}
	menu := func(row string) {
		t.Helper()
		r, ok := tt.Find(row)
		if !ok {
			t.Fatalf("no row %q in %q", row, tt.Texts())
		}
		tt.RightClickAt(r.X+20, r.Y+r.H/2)
		settle()
	}
	undo := func() {
		t.Helper()
		for i := range a.toasts { // the newest is first
			if fn := a.toasts[i].onAction; fn != nil {
				a.toasts = nil
				fn()
				settle()
				return
			}
		}
		t.Fatal("no Undo")
	}
	away()
	if has("Done") {
		t.Fatalf("a Done section with nothing in it: %q", tt.Texts())
	}

	// Hovered, a chat that has finished offers Later and Done.
	const row, tab = "Look into flaky tests", "t5"
	hover(row)
	shot(t, tt, "hds-done-hover-dark")
	click("Done")
	away()
	if hdsFakeDone.at(tab) == 0 || !has("Done") || has(row) {
		t.Fatalf("after Done: kept %d, %q", hdsFakeDone.at(tab), tt.Texts())
	}
	shot(t, tt, "hds-done-folded-dark")

	undo()
	if hdsFakeDone.at(tab) != 0 || !has(row) || has("Done") {
		t.Fatalf("after Undo: kept %d, %q", hdsFakeDone.at(tab), tt.Texts())
	}

	// The clock opens the times, and nothing else, and one of them puts the
	// chat off.
	hover(row)
	click("Later")
	if !has("Tomorrow") || has("Rename tab…") {
		t.Fatalf("the clock's times: %q", tt.Texts())
	}
	shot(t, tt, "hds-done-clock-dark")
	click("Tomorrow")
	away()
	if _, ok := a.hdsTabLaterUntil(herdr.LocalHostID, tab, time.Now().UnixMilli()); !ok {
		t.Fatal("not put off")
	}

	// Done from the menu takes it out of Later; Undo puts it off again.
	menu(row)
	shot(t, tt, "hds-done-menu-dark")
	click("Done")
	away()
	if hdsFakeDone.at(tab) == 0 {
		t.Fatal("the menu's Done kept nothing")
	}
	if has("Later") {
		t.Fatalf("Done and still in Later: %q", tt.Texts())
	}
	undo()
	if _, ok := a.hdsTabLaterUntil(herdr.LocalHostID, tab, time.Now().UnixMilli()); !ok || hdsFakeDone.at(tab) != 0 {
		t.Fatal("Undo did not put it off again")
	}
	menu(row)
	click("Done")
	away()

	// A finished chat not looked at yet is no news once it is Done.
	if n := hdsDoneUnread(a.hdsConversations(a.hdsSelected(), ptrTo(a.hdsSelected().Activity.State()), "")); n != 1 {
		t.Fatalf("unread before: %d, want p4's", n)
	}
	hover("Write the release notes")
	click("Done")
	away()
	if n := hdsDoneUnread(a.hdsConversations(a.hdsSelected(), ptrTo(a.hdsSelected().Activity.State()), "")); n != 0 {
		t.Fatalf("unread after: %d", n)
	}

	// Opened, the section has the last one first, and each its way back.
	click("Done")
	away()
	r4, ok4 := tt.Find("Write the release notes")
	r5, ok5 := tt.Find(row)
	if !ok4 || !ok5 || r4.Y >= r5.Y {
		t.Fatalf("Done, opened: %v %v in %q", r4, r5, tt.Texts())
	}
	shot(t, tt, "hds-done-open-dark")
	tt.SetDark(false)
	hover(row)
	shot(t, tt, "hds-done-open-hover-light")
	click("Back to list")
	away()
	if hdsFakeDone.at(tab) != 0 || hdsFakeDone.at("t4") == 0 {
		t.Fatalf("after Back to list: %d %d", hdsFakeDone.at(tab), hdsFakeDone.at("t4"))
	}

	// What works or waits can't be Done.
	for _, busy := range []string{"Port the store to Go", "Fix the sidebar toggle"} {
		if _, ok := tt.Find(busy); !ok {
			continue
		}
		dones := func() (n int) {
			for _, x := range tt.Texts() {
				if x == "Done" {
					n++
				}
			}
			return n
		}
		before := dones() // the section's own
		menu(busy)
		if !has("Mute notifications") || dones() != before {
			t.Fatalf("%q offers Done: %q", busy, tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		settle()
	}
}

func ptrTo[T any](v T) *T { return &v }

// TestE2EHdsDoneOldHost: a computer whose Alma keeps no Done offers none.
func TestE2EHdsDoneOldHost(t *testing.T) {
	fake := hdsFakeHerdr(t)
	a, p, tt := hdtE2E(t, 280, 580, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Children(func() { a.hdsNav(c, pal, sel) })
		a.hdsCtxMenuView(c, pal, sel)
	})
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.hdsConnect(fake)
	for end := time.Now().Add(10 * time.Second); a.hds.reg == nil || !a.hdsSelected().State.Live; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if time.Now().After(end) {
			t.Fatal("never live")
		}
	}
	hdtSettle(p, tt, 800*time.Millisecond)
	if err := tt.RightClick("Look into flaky tests"); err != nil {
		t.Fatal(err)
	}
	hdtSettle(p, tt, 500*time.Millisecond)
	for _, x := range tt.Texts() {
		if x == "Done" {
			t.Fatalf("Done offered: %q", tt.Texts())
		}
	}
}
