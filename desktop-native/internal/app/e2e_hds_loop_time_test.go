//go:build e2e

package app

import (
	"testing"
	"time"
)

// A loop's next run stands at the row's end: in the time's place on a
// settled row, right beside the spinner on a working one, in a section
// whose widest time is "Yesterday" as in any other.
func TestE2EHdsLoopTime(t *testing.T) {
	for scheme, dark := range map[string]bool{"light": false, "dark": true} {
		t.Run(scheme, func(t *testing.T) {
			e := hdsFilterRig(t, dark)
			tt, a := e.tt, e.a
			now := time.Now()
			run := func(d time.Duration) (hdOngoing, string) {
				at := now.Add(d).UnixMilli()
				return hdOngoing{Loop: &hdOgLoop{Prompt: "check", Every: 1800, Next: at}}, hdOgClock(at, now)
			}
			working, w := run(11 * time.Minute)
			settled, s := run(17 * time.Minute)
			sel := a.hdsSelected()
			a.update(func() {
				a.hds.ongoing = map[string]*hdOgHost{sel.Host.ID: {at: now.Add(time.Hour), byPane: map[string]hdOngoing{
					"p10": working, // herdr, at work
					"p12": settled, // mygo, idle
				}}}
			})
			for _, tab := range []string{"t10", "t12", "t13", "t16"} {
				if !a.hdsIsPinned(sel.Host.ID, tab) {
					a.hdsSetPinned(sel.Host.ID, tab, true)
				}
			}
			e.until(t, "the loops' times", func() bool { return tt.HasText(w) && tt.HasText(s) })
			e.rest()
			shot(t, tt, "hds-loop-time-"+scheme)
			edge := float32(242) // where a row's time ends in the 266pt sidebar
			if r := e.find(t, s); edge-(r.X+r.W) > 1 {
				t.Errorf("settled: %q ends at %.1f, the row at %.1f", s, r.X+r.W, edge)
			}
			// The spinner is 12 wide, a row's gap 9.
			if r := e.find(t, w); edge-(r.X+r.W) > 12+9+1 {
				t.Errorf("working: %q ends at %.1f, %.1f from the row's end", w, r.X+r.W, edge-(r.X+r.W))
			}
		})
	}
}
