//go:build e2e

package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// p1Settle pumps posted UI work and frames until cond holds or d passes;
// unlike pump.until it never fails the test (a late gauge only costs
// pixels, not correctness).
func p1Settle(p *pump, tt *ui.Tester, d time.Duration, cond func() bool) {
	deadline := time.After(d)
	tick := time.NewTicker(8 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		select {
		case fn := <-p.ch:
			fn()
		case <-tick.C:
			tt.Frame()
		case <-deadline:
			return
		}
	}
}

// p1Shot is shot() for a thread view compared against an Electron ref
// taken without the e2e sandbox's test plugins: it waits for the async
// context gauge ("1%" ring, as in the ref) and leaves the br/f2 test
// plugins' status-bar chips out of this one frame only.
func p1Shot(t *testing.T, a *App, p *pump, tt *ui.Tester, name string) {
	t.Helper()
	if a.current != "" {
		p1Settle(p, tt, 3*time.Second, func() bool { return a.ctxUsage[a.current] != nil })
	}
	saved := qwPlItems
	qwPlItems = nil
	tt.Frame()
	tt.Frame()
	shot(t, tt, name)
	qwPlItems = saved
	tt.Frame()
}

// p1RclickAt right-clicks where the ref's Playwright locator click lands:
// the centre of the row's .thread-title-text span (px, py, read from the
// ref dump), not the row's centre, so the context menu opens at the same
// point. It falls back to the row centre if that point is off the row.
func p1RclickAt(x *sbE2E, title string, px, py float32) {
	r, ok := x.tt.Find(title)
	if !ok || px < r.X || px > r.X+r.W || py < r.Y || py > r.Y+r.H {
		x.t.Logf("p1: %q title point (%v,%v) not on row %v; row centre", title, px, py, r)
		x.rclick(title)
		return
	}
	x.tt.Move(px, py)
	x.tt.RightClickAt(px, py)
}

// p1HomeSettled waits for the home hero's suggestion fetch to finish and
// its 450ms height animation to land, so a shot never catches the
// loading skeleton pills.
func p1HomeSettled(a *App, p *pump, tt *ui.Tester) {
	tt.Frame()
	p1Settle(p, tt, 8*time.Second, func() bool { return !a.a1().suggLoading })
	tt.Advance(700 * time.Millisecond)
}

// p1WsSearchCheck asserts the project search really filtered: the field
// holds the query and the card shows its empty state.
func p1WsSearchCheck(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	w := a.cmpWs()
	r, ok := tt.Find("Search projects…")
	t.Logf("p1: ws search q=%q open=%v field=%v/%v empty=%v", w.q, w.p.open, r, ok, tt.HasText("No matching projects"))
	if w.q != "zzz" || !tt.HasText("No matching projects") {
		t.Errorf("p1: project search did not filter (q=%q)", w.q)
	}
}
