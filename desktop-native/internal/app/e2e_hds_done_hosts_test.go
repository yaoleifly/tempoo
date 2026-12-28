//go:build e2e

package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// TestE2EHdsMenuOwnHost: in All computers, what a row's menu does goes to
// the row's computer, not the selected one, though both have a tab t5.
func TestE2EHdsMenuOwnHost(t *testing.T) {
	hdsFakeDone = &hdsDoneFake{tabs: map[string]int64{}, later: map[string]int64{}}
	defer func() { hdsFakeDone = nil }()
	studio := &hdsDoneFake{tabs: map[string]int64{}, later: map[string]int64{}}
	target, _ := url.Parse(hdsFakeHerdr(t))
	rp := httputil.NewSingleHostReverseProxy(target)
	const prefix = "/api/herdr-remote/tok/studio"
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, prefix) {
			if strings.HasSuffix(r.URL.Path, "/done") || strings.HasSuffix(r.URL.Path, "/later") {
				studio.serve(w, r)
				return
			}
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)

	a, p, tt := hdtE2E(t, 280, 900, func(a *App, c *ui.Context, pal *theme.Palette) {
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
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.ctx = context.Background()
	p.post(func() {
		reg := herdr.NewRegistry(front.URL, hdsAllRemote{[]herdr.RemoteHost{{ID: "studio", Label: "Studio"}}}, hdsPrefs{})
		a.hds.reg = reg
		a.hds.watched = map[string]bool{}
		reg.Subscribe(func() { a.update(func() {}) })
		reg.Refresh()
	})
	const row = "Look into flaky tests"
	settle := func() {
		hdtSettle(p, tt, 500*time.Millisecond)
		for range 30 {
			tt.Advance(16 * time.Millisecond)
		}
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !ok(); {
			hdtSettle(p, tt, 100*time.Millisecond)
			if time.Now().After(end) {
				t.Fatalf("never saw %s: %q", what, tt.Texts())
			}
		}
	}
	wait("two computers", func() bool { return a.hds.reg != nil && len(a.hds.reg.State().Hosts) == 2 })
	p.post(func() { a.hdsSetAllHosts(true) })
	wait("both computers' rows", func() bool { return len(tt.FindAll(row)) >= 4 })
	wait("both computers' Done", func() bool {
		return a.hds.reg.Store(herdr.LocalHostID).State().DoneTabs != nil && a.hds.reg.Store("studio").State().DoneTabs != nil
	})
	settle()
	menu := func() {
		t.Helper()
		all := tt.FindAll(row)
		r := all[len(all)-1]
		if s, _ := tt.Find("Studio"); r.Y < s.Y {
			t.Fatalf("the last row isn't Studio's: %q", tt.Texts())
		}
		tt.RightClickAt(r.X+20, r.Y+r.H/2)
		settle()
	}

	if sel := a.hdsSelected(); sel.Host == nil || sel.Host.ID != herdr.LocalHostID {
		t.Fatalf("selected %+v", sel.Host)
	}
	menu()
	if err := tt.Click("Done"); err != nil {
		t.Fatalf("%v in %q", err, tt.Texts())
	}
	wait("Studio's chat Done", func() bool { return studio.at("t5") > 0 })
	if hdsFakeDone.at("t5") != 0 {
		t.Fatal("this Mac's chat was marked Done instead")
	}
	p.post(func() { a.hdsSetDone(a.hdsOnHost(a.hdsSelected(), "studio"), "t5", false) })
	wait("it back", func() bool { return studio.at("t5") == 0 && len(tt.FindAll(row)) >= 4 })
	settle()

	// What it asks about first is that computer's too.
	menu()
	if err := tt.Click("Rename tab…"); err != nil {
		t.Fatalf("%v in %q", err, tt.Texts())
	}
	settle()
	if pd := a.hds.pending; pd == nil || pd.host != "studio" {
		t.Fatalf("asked about %+v", pd)
	}
}

// TestE2EHdsSettleOpen: the Done key on the open chat marks it and goes on
// to the next one waiting, not on one still at work, and takes it back.
func TestE2EHdsSettleOpen(t *testing.T) {
	hdsFakeDone = &hdsDoneFake{tabs: map[string]int64{}, later: map[string]int64{}}
	defer func() { hdsFakeDone = nil }()
	a, p, tt := hdtE2E(t, 280, 580, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Children(func() { a.hdsNav(c, pal, sel) })
	})
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.hdsConnect(hdsFakeHerdr(t))
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); {
			hdtSettle(p, tt, 100*time.Millisecond)
			if time.Now().After(end) {
				t.Fatalf("never saw %s; route %q, done %v", what, a.cvRoute(), hdsFakeDone.at("t5"))
			}
		}
	}
	wait("the chats", func() bool {
		if a.hds.reg == nil {
			return false
		}
		sel := a.hdsSelected()
		pn := sel.State.Snapshot.FindPane("p4")
		return sel.State.Live && sel.State.DoneTabs != nil && pn != nil && pn.AgentStatus == herdr.StatusDone
	})
	press := func(pane string) {
		p.post(func() {
			a.hdsOpenPane(herdr.LocalHostID, pane)
			a.hds.shownPane = pane // as the main area does when it draws it
			a.hdsSettleOpen()
		})
		hdtSettle(p, tt, 300*time.Millisecond)
	}
	open := func() string { _, pane, _ := hdsRouteOf(a.cvRoute()); return pane }

	press("p5")
	wait("t5 Done", func() bool { return hdsFakeDone.at("t5") > 0 })
	if got := open(); got == "p5" || got == "" {
		t.Fatalf("still on %q", got)
	}
	press("p5") // again: back in the list, and it stays open
	wait("t5 back", func() bool { return hdsFakeDone.at("t5") == 0 })
	if got := open(); got != "p5" {
		t.Fatalf("left for %q", got)
	}
	press("p2") // at work
	if hdsFakeDone.at("t2") != 0 || open() != "p2" {
		t.Fatalf("a working chat was marked Done, or left: %q", open())
	}
}
