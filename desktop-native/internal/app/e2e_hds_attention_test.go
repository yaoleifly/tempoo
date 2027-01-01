//go:build e2e

package app

// The sidebar's attention layout: Needs you, then Working, then Settled;
// each folds, and More switches to grouping by workspace and back.

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestE2EHdsAttention(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) { hdsAttentionE2E(t, dark, name) })
	}
}

func hdsAttentionE2E(t *testing.T, dark bool, scheme string) {
	fake := hdsFakeHerdr(t)
	a, p, tt := hdtE2E(t, 640, 560, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Background(pal.Sidebar).Children(func() {
			hdsTestHead(a, c, pal, sel)
			a.hdsNav(c, pal, sel)
		})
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
	ny, wk, st := y("Needs you"), y("Working"), y("Settled")
	if !(ny < wk && wk < st) {
		t.Fatalf("sections out of order: Needs you %v, Working %v, Settled %v", ny, wk, st)
	}
	if r := y("Port the store to Go"); !(r > wk && r < st) {
		t.Fatalf("the working agent at %v, not between Working %v and Settled %v", r, wk, st)
	}
	for _, s := range []string{"Refactor the hosts list", "Look into flaky tests"} {
		if r := y(s); r < st {
			t.Fatalf("%q at %v, above Settled %v", s, r, st)
		}
	}
	shot(t, tt, "hds-attention-"+scheme)

	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatal(err)
		}
		hdtSettle(p, tt, 700*time.Millisecond)
	}
	click("Settled")
	away()
	if tt.HasText("Refactor the hosts list") || !tt.HasText("Port the store to Go") {
		t.Fatalf("Settled folded: %q", tt.Texts())
	}
	var pref string
	artPrefGet("alma.herdr.settledFolded", &pref)
	if pref != "1" {
		t.Fatalf("settledFolded pref %q", pref)
	}
	shot(t, tt, "hds-attention-folded-"+scheme)
	click("Settled")
	// Working with one agent in it folds too (tangcuyu, Linux).
	click("Working")
	away()
	if tt.HasText("Port the store to Go") || !exact0(tt, "Working") {
		t.Fatalf("Working folded: %q", tt.Texts())
	}
	click("Working")
	away()
	if !tt.HasText("Port the store to Go") {
		t.Fatalf("Working unfolded: %q", tt.Texts())
	}
	// ... and so does it with that agent's conversation open.
	click("Port the store to Go")
	away()
	t.Logf("route %q", a.cvRoute())
	click("Working")
	away()
	if tt.HasText("Port the store to Go") || !exact0(tt, "Working") {
		t.Fatalf("Working with its agent open folded: %q", tt.Texts())
	}
	click("Working")
	away()

	hdsTestGroupMenu(t, tt, func() { hdtSettle(p, tt, 400*time.Millisecond) })
	click("Group by workspace")
	away()
	exact := func(s string) bool {
		for _, x := range tt.Texts() {
			if x == s {
				return true
			}
		}
		return false
	}
	if exact("Settled") || exact("Working") || !exact("Refactor the hosts list") {
		t.Fatalf("grouped by workspace: %q", tt.Texts())
	}
	artPrefGet("alma.herdr.groupByWorkspace", &pref)
	if pref != "1" {
		t.Fatalf("groupByWorkspace pref %q", pref)
	}
	shot(t, tt, "hds-attention-byworkspace-"+scheme)
	hdsTestGroupMenu(t, tt, func() { hdtSettle(p, tt, 400*time.Millisecond) })
	click("Group by status")
	away()
	if !exact("Settled") || !exact("Working") {
		t.Fatalf("back to status: %q", tt.Texts())
	}
}

func exact0(tt *ui.Tester, s string) bool {
	for _, x := range tt.Texts() {
		if x == s {
			return true
		}
	}
	return false
}
