//go:build e2e

package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The reference is a development renderer reporting 0.4.230 with
// auto-update unsupported; g6ref.mjs then walks the support dialog.
func init() {
	aboutVersion = func() string { return "0.4.230" }
	aboutUpdatesEnabled = func() bool { return false }
	g6Extras["about"] = func(x *g6Ctx) {
		center := func(s string) (float32, float32, bool) {
			r, ok := x.tt.Find(s)
			return r.X + r.W/2, r.Y + r.H/2, ok
		}
		if err := x.tt.Click("Start a chat"); err != nil {
			x.t.Logf("support: %v", err)
			return
		}
		for i := range 6 {
			x.shot("sup-in-" + string(rune('0'+i)))
			x.settle(40 * time.Millisecond)
		}
		x.settle(1200 * time.Millisecond)
		x.tt.Move(1, 1)
		x.settle(300 * time.Millisecond)
		x.shot("sup-open")
		if cx, cy, ok := center("zero-permission"); ok {
			x.tt.Move(cx, cy)
			x.settle(900 * time.Millisecond)
			x.shot("sup-tooltip")
		}
		x.tt.Move(1, 1)
		x.settle(500 * time.Millisecond)
		if err := x.tt.Click("Share evidence (preview first)"); err != nil {
			x.t.Logf("clip: %v", err)
		}
		x.settle(700 * time.Millisecond)
		x.shot("sup-popover")
		if err := x.tt.Click("Version info"); err != nil {
			x.t.Logf("version: %v", err)
		}
		x.settle(1500 * time.Millisecond)
		x.shot("sup-export")
		// The preview's Cancel, left of Insert (the footer has one too).
		if r, ok := x.tt.Find("Insert into input"); ok {
			x.tt.ClickAt(r.X-6.5-20, r.Y+r.H/2)
		}
		x.settle(500 * time.Millisecond)
		st := pageState[aboutPage](&x.a.sw, "about")
		// The textarea is right of the paperclip.
		if r, ok := x.tt.Find("Share evidence (preview first)"); ok {
			x.tt.ClickAt(r.X+r.W+60, r.Y+r.H/2)
			x.settle(100 * time.Millisecond)
			x.tt.Type("How do I add a provider?")
		} else {
			st.sup.input = "How do I add a provider?"
		}
		x.tt.Move(1, 1)
		x.settle(300 * time.Millisecond)
		x.shot("sup-typed")
		x.tt.Key(0, ui.KeyEnter)
		x.settle(5000 * time.Millisecond)
		x.shot("sup-chat")
		x.tt.Key(0, ui.KeyEscape)
		for i := range 6 {
			x.shot("sup-out-" + string(rune('0'+i)))
			x.settle(40 * time.Millisecond)
		}
		x.settle(800 * time.Millisecond)
	}
}
