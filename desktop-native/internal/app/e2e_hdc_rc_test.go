//go:build e2e

package app

import (
	"testing"
	"time"
)

// TestE2EHdcRcShots shoots the herdr chat on a wide window, the whole
// window (sidebar, top strip, chat), with the reading column on: a working
// pane and an idle one, light and dark.
func TestE2EHdcRcShotsLight(t *testing.T) { hdcRcShots(t, false) }
func TestE2EHdcRcShotsDark(t *testing.T)  { hdcRcShots(t, true) }

func hdcRcShots(t *testing.T, dark bool) {
	hdcE2EDock, hdcE2EBar = true, true
	t.Cleanup(func() { hdcE2EDock, hdcE2EBar = false, false })
	{
		scheme := "light"
		if dark {
			scheme = "dark"
		}
		e := hdcE2ESetup(t, dark)
		a, tt := e.a, e.tt
		tt.SetSize(1800, 900)
		e.until(t, "working transcript", func() bool { return tt.HasText("Keep the ledger merge-only") })
		// After the settings have loaded, which would replace it.
		polSetTree(a, "ui", "chatWidth", "standard")
		// The user's question ends on the column's right edge, not the pane's.
		e.until(t, "reading column", func() bool {
			r, ok := tt.Find("Why does the sidebar flicker when a thread finishes streaming? Please find the cause and fix it.")
			return ok && r.X+r.W < 1500
		})
		tt.Move(900, 5)
		e.idle(1500 * time.Millisecond)
		shot(t, tt, "rc-working-"+scheme)
		e.cur = "p2"
		tt.Frame()
		e.until(t, "suggestion", func() bool { return e.offers("Run the tests") })
		tt.Move(900, 5)
		e.idle(1200 * time.Millisecond)
		shot(t, tt, "rc-idle-"+scheme)
		// The dock's tools are at the header's end, not on a rail over
		// the chat; the first opens the dock.
		if len(tbStripRects) < 2 {
			t.Fatalf("no dock tools in the header: %v", tbStripRects)
		}
		for _, r := range tbStripRects {
			if r.Y+r.H > 39 {
				t.Errorf("a dock tool at y %v–%v, under the top strip", r.Y, r.Y+r.H)
			}
		}
		x, y := artRailButtonAt(0)
		tt.Move(x, y)
		e.idle(900 * time.Millisecond)
		shot(t, tt, "rc-tip-"+scheme)
		tt.ClickAt(x, y)
		e.until(t, "the dock open", func() bool { return a.artS().open })
		tt.Move(900, 5)
		e.idle(1200 * time.Millisecond)
		shot(t, tt, "rc-dock-open-"+scheme)
	}
}
