//go:build e2e

package app

// All computers (Discord: oreoft): the sidebar lists every computer's
// chats, a section each; a row opens its pane on its own computer.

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

type hdsAllRemote struct{ hosts []herdr.RemoteHost }

func (f hdsAllRemote) Info() (string, bool, []herdr.RemoteHost, error) {
	return "tok", true, f.hosts, nil
}
func (hdsAllRemote) Status(string) (herdr.TunnelStatus, error) {
	return herdr.TunnelStatus{State: herdr.TunnelReady}, nil
}
func (hdsAllRemote) Connect(string) error   { return nil }
func (hdsAllRemote) Reconnect(string) error { return nil }

func TestE2EHdsAllHosts(t *testing.T) {
	fake := hdsFakeHerdr(t)
	// The remote computer's herdr is the same fake, behind the proxy path.
	target, _ := url.Parse(fake)
	rp := httputil.NewSingleHostReverseProxy(target)
	const prefix = "/api/herdr-remote/tok/studio"
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, prefix) {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			rp.ServeHTTP(w, r)
			return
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
			hdsTestHead(a, c, pal, sel)
			a.hdsNav(c, pal, sel)
			hdsTestFoot(a, c, pal, sel)
		})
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
	for end := time.Now().Add(10 * time.Second); ; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if a.hds.reg != nil && len(a.hds.reg.State().Hosts) == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never saw two computers")
		}
	}
	p.post(func() { a.hdsSetAllHosts(true) })
	const row = "Look into flaky tests"
	for end := time.Now().Add(15 * time.Second); ; {
		hdtSettle(p, tt, 200*time.Millisecond)
		if len(tt.FindAll(row)) >= 4 { // a row's label and its text, on each computer
			break
		}
		if time.Now().After(end) {
			t.Fatalf("rows of both computers never showed: %q", tt.Texts())
		}
	}
	hdtSettle(p, tt, 1200*time.Millisecond)
	tt.Move(270, 890)
	hdtSettle(p, tt, 300*time.Millisecond)
	if !tt.HasText("All computers") || !tt.HasText(hdsHostName(nil)) || !tt.HasText("Studio") {
		t.Fatalf("header or sections missing: %q", tt.Texts())
	}
	local, _ := tt.Find(hdsHostName(nil))
	studio, _ := tt.Find("Studio")
	all := tt.FindAll(row)
	first, last := all[0], all[len(all)-1]
	if !(local.Y < first.Y && first.Y < studio.Y && studio.Y < last.Y) {
		t.Fatalf("sections out of order: This Mac %v, row %v, Studio %v, row %v", local.Y, first.Y, studio.Y, last.Y)
	}
	shot(t, tt, "hds-allhosts")

	// Every computer's pins sit in one Pinned section above the
	// computers, as on the phone (Discord: oreoft).
	p.post(func() { a.hdsSetPinned(herdr.LocalHostID, "t5", true); a.hdsSetPinned("studio", "t5", true) })
	for end := time.Now().Add(5 * time.Second); ; {
		hdtSettle(p, tt, 200*time.Millisecond)
		pn, ok := tt.Find("Pinned")
		mac, _ := tt.Find(hdsHostName(nil))
		ys := map[float32]bool{}
		for _, r := range tt.FindAll(row) {
			if ok && pn.Y < r.Y && r.Y < mac.Y {
				ys[r.Y] = true
			}
		}
		if len(ys) >= 2 && len(tt.FindAll(row)) == len(all) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("both pins never sat in one Pinned section: %q", tt.Texts())
		}
	}
	shot(t, tt, "hds-allhosts-pinned")
	p.post(func() { a.hdsSetPinned(herdr.LocalHostID, "t5", false); a.hdsSetPinned("studio", "t5", false) })
	for end := time.Now().Add(5 * time.Second); tt.HasText("Pinned"); {
		hdtSettle(p, tt, 200*time.Millisecond)
		if time.Now().After(end) {
			t.Fatalf("Pinned stayed after unpinning: %q", tt.Texts())
		}
	}
	hdtSettle(p, tt, 600*time.Millisecond)
	all = tt.FindAll(row)
	last = all[len(all)-1]

	// A row under Studio opens its pane on Studio.
	tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
	hdtSettle(p, tt, 600*time.Millisecond)
	if h, pane, _ := hdsRouteOf(a.cvRoute()); h != "studio" || pane == "" {
		t.Fatalf("row under Studio opened %q", a.cvRoute())
	}
	if !a.hdsAllHostsOn(a.hdsSelected()) {
		t.Fatal("opening a row left All computers")
	}

	// Picking one computer in the menu leaves All computers.
	if err := tt.Click("All computers"); err != nil {
		t.Fatal(err)
	}
	hdtSettle(p, tt, 500*time.Millisecond)
	ms := tt.FindAll(hdsHostName(nil))
	if len(ms) == 0 {
		t.Fatalf("no menu: %q", tt.Texts())
	}
	m := ms[len(ms)-1]
	tt.ClickAt(m.X+m.W/2, m.Y+m.H/2)
	hdtSettle(p, tt, 600*time.Millisecond)
	if a.hdsAllHostsOn(a.hdsSelected()) {
		t.Fatal("a computer picked in the menu kept All computers")
	}
	var v string
	artPrefGet(hdsAllHostsPref, &v)
	if v != "0" {
		t.Fatalf("pref = %q", v)
	}
}
