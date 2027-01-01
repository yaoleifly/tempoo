//go:build e2e

package app

// The herdr sidebar as one list (hds_filter.go, sb_foot_computer.go): the
// tabs with the filter icon at their end, the list right under them, and
// the computer in the foot.

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsFilterRig is the whole window over the workspaces of
// hdsWsStyleSnapshot, on this computer and on one called Studio.
func hdsFilterRig(t *testing.T, dark bool) *hdcE2E {
	t.Helper()
	const prefix = "/api/herdr-remote/tok/studio"
	hdcE2ESnapshot = func(s string) string { // each space's chat by its own name
		s = hdsWsStyleSnapshot(s)
		for i, l := range []string{"herdr", "magpie", "mygo", "website", "relay", "tokenspeed", "atlas"} {
			s = strings.Replace(s, `"label":"claude","number":1,"tab_id":"t`+strconv.Itoa(i+10)+`"`, `"label":"Work on `+l+`","number":1,"tab_id":"t`+strconv.Itoa(i+10)+`"`, 1)
		}
		return s
	}
	png := func(b []byte) string { return `"data:image/png;base64,` + base64.StdEncoding.EncodeToString(b) + `"` }
	hdcFakeWsIcons = `{"icons":{"w2":` + png(hdsHerdrPNG) + `,"w3":` + png(hdsAlmaPNG) + `},"custom":[]}`
	hdcE2EMux = func(mux *http.ServeMux) {
		mux.HandleFunc(prefix+"/", func(w http.ResponseWriter, r *http.Request) {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			mux.ServeHTTP(w, r)
		})
	}
	t.Cleanup(func() { hdcE2ESnapshot, hdcFakeWsIcons, hdcE2EMux = nil, "", nil })
	e := hdcE2ESetup(t, dark)
	a := e.a
	reg := herdr.NewRegistry(e.url, hdsAllRemote{[]herdr.RemoteHost{{ID: "studio", Label: "Studio"}}}, hdsPrefs{})
	a.update(func() { // after hdsConnect's own
		a.ctx = context.Background()
		a.hds.reg = reg
		a.hds.watched = map[string]bool{}
		reg.Subscribe(func() { a.update(func() {}) })
		reg.Refresh()
	})
	e.tt.Frame()
	for end := time.Now().Add(15 * time.Second); !(e.tt.HasText("Work on atlas") && len(reg.State().Hosts) == 2); e.idle(50 * time.Millisecond) {
		if time.Now().After(end) {
			shot(t, e.tt, "hds-filter-stuck")
			t.Fatalf("no chats on %d computers: %q", len(reg.State().Hosts), e.tt.Texts())
		}
	}
	e.rest()
	return e
}

func (e *hdcE2E) rest() { // the pointer off everything
	e.tt.Move(640, 5)
	e.idle(400 * time.Millisecond)
}

func (e *hdcE2E) click(t *testing.T, label string) {
	t.Helper()
	if err := e.tt.Click(label); err != nil {
		t.Fatalf("%v: %q", err, e.tt.Texts())
	}
	e.idle(400 * time.Millisecond)
}

// menu clicks the last match: a menu is drawn over what it covers.
func (e *hdcE2E) menu(t *testing.T, label string) {
	t.Helper()
	all := e.tt.FindAll(label)
	if len(all) == 0 {
		t.Fatalf("no %q: %q", label, e.tt.Texts())
	}
	r := all[len(all)-1]
	e.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	e.idle(400 * time.Millisecond)
}

func testE2EHdsFilter(t *testing.T, dark bool) {
	scheme := map[bool]string{false: "light", true: "dark"}[dark]
	e := hdsFilterRig(t, dark)
	tt, a := e.tt, e.a

	// Nothing over the list: the first group stands right under the tabs.
	if a.hds.wsStyle != hdsWsFilter {
		t.Fatalf("style %q, want the filter icon by default", a.hds.wsStyle)
	}
	tab, head := e.find(t, "Herdr"), e.find(t, "Needs you")
	if gap := head.Y - (tab.Y + tab.H); gap < 0 || gap > 30 {
		t.Errorf("the list starts %.1fpt under the tabs: %v %v", gap, tab, head)
	}
	if tt.HasText("Workspaces") {
		t.Errorf("a workspaces heading: %q", tt.Texts())
	}
	shot(t, tt, "hds-filter-all-"+scheme)

	// The icon's menu picks one.
	e.click(t, "Filter")
	for _, l := range []string{"All workspaces", "magpie", "Unread only", "New workspace…", "Group and sort"} {
		if !tt.HasText(l) {
			t.Errorf("no %q in the menu: %q", l, tt.Texts())
		}
	}
	shot(t, tt, "hds-filter-menu-"+scheme)
	g := e.find(t, "Group and sort")
	tt.Move(g.X+g.W/2, g.Y+g.H/2)
	e.idle(500 * time.Millisecond)
	if !tt.HasText("Workspace style") || !tt.HasText("Sort workspaces") || !tt.HasText("Group by status") {
		t.Errorf("group and sort: %q", tt.Texts())
	}
	shot(t, tt, "hds-filter-group-"+scheme)
	e.menu(t, "mygo")
	e.rest()
	sel := a.hdsSelected()
	if ws := a.hdsProjectOf(sel); ws == nil || ws.Label != "mygo" {
		t.Fatalf("picked %v", ws)
	}
	if tt.HasText("Work on atlas") || !tt.HasText("Work on mygo") {
		t.Errorf("the list still holds the others: %q", tt.Texts())
	}
	shot(t, tt, "hds-filter-one-"+scheme)

	// Its name opens the same list, with what is done to it at the end.
	e.click(t, "mygo")
	if !tt.HasText("Manage mygo") || !tt.HasText("website") {
		t.Errorf("the name's menu: %q", tt.Texts())
	}
	m := e.find(t, "Manage mygo")
	tt.Move(m.X+m.W/2, m.Y+m.H/2)
	e.idle(500 * time.Millisecond)
	if !tt.HasText("Rename workspace…") || !tt.HasText("Close workspace…") {
		t.Errorf("manage: %q", tt.Texts())
	}
	shot(t, tt, "hds-filter-one-menu-"+scheme)
	tt.Key(0, ui.KeyEscape)
	e.idle(400 * time.Millisecond)
	if tt.HasText("Manage mygo") {
		t.Error("Escape left the menu open")
	}

	// × goes back to all of them.
	e.click(t, "All workspaces")
	if a.hdsProjectOf(a.hdsSelected()) != nil || !tt.HasText("Work on atlas") {
		t.Errorf("× left %v", a.hdsProjectOf(a.hdsSelected()))
	}

	// The computer is in the foot; its menu opens upward.
	pc := e.find(t, hdsHostName(nil))
	if pc.Y < 770 {
		t.Errorf("the computer is at %v, not in the foot", pc)
	}
	e.click(t, hdsHostName(nil))
	st := e.find(t, "Studio")
	if st.Y > pc.Y {
		t.Errorf("the menu opened downward: %v under %v", st, pc)
	}
	shot(t, tt, "hds-filter-host-"+scheme)
	e.menu(t, "All computers")
	e.rest()
	if !a.hdsAllHostsOn(a.hdsSelected()) {
		t.Error("All computers did nothing")
	}
	shot(t, tt, "hds-filter-allhosts-"+scheme)
	e.menu(t, "All computers") // the foot's
	e.menu(t, "Studio")
	e.rest()
	if id := a.hds.reg.State().Selected; id != "studio" {
		t.Errorf("on %q, want studio", id)
	}
	shot(t, tt, "hds-filter-studio-"+scheme)

	// Cards keep their place: no row of the picked one's name, no list of
	// them in the icon's menu.
	a.post(func() { a.hds.reg.Select(herdr.LocalHostID); a.hdsSetWsStyle(hdsWsCards) })
	e.idle(900 * time.Millisecond)
	shot(t, tt, "hds-filter-cards-"+scheme)
	e.click(t, "Filter")
	if tt.HasText("All workspaces") || !tt.HasText("Unread only") {
		t.Errorf("the cards' filter menu: %q", tt.Texts())
	}
	shot(t, tt, "hds-filter-cards-menu-"+scheme)
	tt.Key(0, ui.KeyEscape)
	e.idle(400 * time.Millisecond)
}

func TestE2EHdsFilterLight(t *testing.T) { testE2EHdsFilter(t, false) }
func TestE2EHdsFilterDark(t *testing.T)  { testE2EHdsFilter(t, true) }
