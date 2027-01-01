//go:build e2e

package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// An agent's chat has the same menu on the same button.
func TestE2ETranslateMenuHerdr(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e := hdcE2ESetup(t, dark)
		tt := e.tt
		e.cur = "p2"
		tt.Frame()
		e.until(t, "transcript", func() bool { return tt.HasText("Worked for 1m 00s") })
		at := e.find(t, "Worked for 1m 00s")
		tt.Move(at.X+at.W/2, at.Y-30)
		e.idle(500 * time.Millisecond)
		all := tt.FindAll(i18n.T("liveTranslate.title", "Live translation") + ": " + ltModeLabel(ltOriginal))
		if len(all) == 0 {
			t.Fatalf("no translate button: %q", tt.Texts())
		}
		b := all[len(all)-1]
		tt.Move(b.X+b.W/2, b.Y+b.H/2)
		e.idle(100 * time.Millisecond)
		tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
		e.idle(500 * time.Millisecond)
		if e.a.ltMode() != ltOriginal || !tt.HasText(ltModeLabel(ltBilingual)) {
			t.Fatalf("mode %s; the menu is not there: %q", e.a.ltMode(), tt.Texts())
		}
		shot(t, tt, "lt-menu-herdr-"+map[bool]string{false: "light", true: "dark"}[dark])
		r := e.find(t, ltModeLabel(ltBilingual))
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		e.idle(500 * time.Millisecond)
		if e.a.ltMode() != ltBilingual || e.a.lt().menu.open {
			t.Fatalf("after the choice: mode %s, menu %+v", e.a.ltMode(), e.a.lt().menu)
		}
	}
}
