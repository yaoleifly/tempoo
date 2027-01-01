//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// TestE2ESxSidebar shoots both footers with the Settings window open
// (SettingsWindowChip, CrystalDock before PluginUpdatesBadge) and the
// project sidebar's pinned header at the sbmo refs' offsets.
func TestE2ESxSidebar(t *testing.T) {
	x := sbmoE2E(t)
	mo := &x.a.sb.mo
	for _, scheme := range []string{"light", "dark"} {
		x.tt.SetDark(scheme == "dark")
		x.a.settingsOpen = true
		x.setMode("simple", nil)
		x.a.navigate("")
		x.reset()
		x.shot(scheme + "-sx-footer-simple")
		x.setMode("project", nil)
		x.reset()
		x.shot(scheme + "-sx-footer-project")
		x.a.settingsOpen = false
		for _, y := range []float32{20, 120, 300} {
			mo.projScroll.Y = y
			x.wait(300 * time.Millisecond)
			x.shot(scheme + "-sx-proj-sticky-" + itoa(int(y)))
			t.Logf("%s y=%v sticky=%q", scheme, y, mo.x.sticky)
		}
		mo.projScroll.Y = 0
		x.wait(300 * time.Millisecond)
	}
}

// TestE2ESxEdit shoots Edit's composer: focused, caret at the end, 64 high,
// and the 200ms ease back to 52 on Cancel.
func TestE2ESxEdit(t *testing.T) {
	seed := `{"threads": [` + msgSeedThreads(strings.ReplaceAll(msgEditSeed, "{S}", "light")) + `, ` +
		msgSeedThreads(strings.ReplaceAll(msgEditSeed, "{S}", "dark")) + `]}`
	a, p, tt, _ := msgE2EStart(t, seed)
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		eid := "msg-e-" + scheme
		a.msgUI = msgUIState{}
		a.openThread(eid)
		p.until(t, eid, 10*time.Second, tt, func() bool {
			ts := a.states[eid]
			return ts != nil && ts.data != nil && len(ts.data.Messages) == 4
		})
		tt.Advance(500 * time.Millisecond)
		tt.Move(640, 20)
		tt.Advance(700 * time.Millisecond)
		shot(t, tt, scheme+"-sx-c1-rest")
		ts := a.states[eid]
		a.msgStartEdit(eid, &ts.data.Messages[2])
		tt.Advance(500 * time.Millisecond)
		t.Logf("%s edit: %+v caret=%d", scheme, a.cmp.sxEdit, a.cmp.caret)
		shot(t, tt, scheme+"-sx-c3-edit")
		a.msgCancelEdit()
		last := 0
		for _, ms := range []int{0, 30, 60, 90, 120, 240} {
			if ms > 0 {
				tt.Advance(time.Duration(ms-last) * time.Millisecond)
				last = ms
			} else {
				tt.Frame()
			}
			if ms == 90 || ms == 240 {
				shot(t, tt, scheme+"-sx-c5-reset-"+itoa(ms))
			}
			t.Logf("%s reset %dms: phase %d", scheme, ms, a.cmp.sxEdit.phase)
		}
	}
}

// TestE2ESxDates shoots time clues' custom range calendar in ja and zh.
func TestE2ESxDates(t *testing.T) {
	a, tt, p, _ := pjE2ESetup(t)
	defer i18n.SetLanguage("en")
	for _, lang := range []string{"en", "ja", "zh-CN"} {
		i18n.SetLanguage(lang)
		a.pjOpenTimeClues()
		a.pj().clues.customOpen = true
		pjSettle(p, t, tt, 700*time.Millisecond)
		shot(t, tt, "light-sx-dates-"+lang)
		t.Logf("%s: %s / %s / %s", lang, sxFormatDay(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), true, true), sxMonthTitle(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)), sxLocaleDateTime(time.Date(2026, 11, 2, 15, 4, 5, 0, time.UTC)))
		a.pj().clues.open = false
		pjSettle(p, t, tt, 300*time.Millisecond)
	}
}

// TestE2ESxFooterFits: on a narrow sidebar with Settings open and an
// update downloaded, nothing in the footer runs past the sidebar (Discord:
// humorce). They are icons at every width, and the computer ends the row.
func TestE2ESxFooterFits(t *testing.T) {
	x := sbmoE2E(t)
	t.Cleanup(func() { aboutUpd = aboutUpdate{} })
	aboutUpd = aboutUpdate{status: "update-downloaded", version: "9.9.9"}
	x.a.settingsOpen = true
	defer func() { x.a.settingsOpen = false }()
	w0 := x.a.sb.width
	defer func() { x.a.sb.width = w0 }()
	for _, mode := range []string{"simple", "project"} {
		x.setMode(mode, nil)
		x.a.navigate("")
		x.a.sb.width = 220
		x.reset()
		x.shot("light-sx-footer-narrow-" + mode)
		if r, ok := x.tt.Find("Restart to update"); !ok || r.W > 40 || r.X+r.W > 220 {
			t.Fatalf("%s at 220: the update is %+v (found %v), want an icon inside the sidebar", mode, r, ok)
		}
		x.a.sb.width = 420
		x.reset()
		x.shot("light-sx-footer-wide-" + mode)
		if r, ok := x.tt.Find("Restart to update"); !ok || r.W > 40 {
			t.Fatalf("%s at 420: the update is %+v (found %v), want an icon", mode, r, ok)
		}
	}
}
