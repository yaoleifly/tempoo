package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestVbLaunchGlassPreference(t *testing.T) {
	prev := vbGlassOn
	prevMac := vbMac
	prevMica := vbMica
	t.Cleanup(func() { vbGlassOn = prev; vbMac = prevMac; vbMica = prevMica })

	vbMac = true
	VbLaunchGlass("")
	if vbGlassOn {
		t.Fatal("expected translucent glass default off")
	}
	if VbMainVibrancy() != mygo.VibrancyNone {
		t.Fatalf("VbMainVibrancy() = %q, want none by default", VbMainVibrancy())
	}

	VbLaunchGlass(`{"ui":{"translucentGlass":true}}`)
	if !vbGlassOn {
		t.Fatal("expected translucent glass on when explicitly true")
	}
	if VbMainVibrancy() != mygo.VibrancyUnderWindow {
		t.Fatalf("VbMainVibrancy() = %q, want %q", VbMainVibrancy(), mygo.VibrancyUnderWindow)
	}

	VbLaunchGlass(`{"ui":{"translucentGlass":false}}`)
	if vbGlassOn {
		t.Fatal("expected translucent glass off when explicitly false")
	}
	if VbMainVibrancy() != mygo.VibrancyNone {
		t.Fatalf("VbMainVibrancy() = %q, want none when disabled", VbMainVibrancy())
	}

	// Main conversation canvas and right workspace dock stay 100% opaque even when sidebar vibrancy is on.
	vbMica = true
	if mf := vbMainFill(paletteDark); mf.A != 255 {
		t.Fatalf("vbMainFill dark alpha = %d, want 255 (opaque)", mf.A)
	}
	if df := vbDockFill(paletteDark); df.A != 255 {
		t.Fatalf("vbDockFill dark alpha = %d, want 255 (opaque)", df.A)
	}
}

func TestAdaptiveTabCapMakesRoom(t *testing.T) {
	// Plenty of space: stays at maxW.
	w, over := adaptiveTabCap(600, 3, 52, 168, 2, false)
	if over || w != 168 {
		t.Fatalf("3 tabs in 600px: got (%.1f, %v), want (168, false)", w, over)
	}
	// Tight space (5 tabs in 400px): shrinks cleanly below maxW with no overflow.
	inact, over := adaptiveTabCap(400, 5, 52, 168, 2, false)
	act, overAct := adaptiveTabCap(400, 5, 52, 168, 2, true)
	if over || overAct {
		t.Fatalf("5 tabs in 400px should not overflow: over=%v overAct=%v", over, overAct)
	}
	if inact >= 168 || inact < 52 {
		t.Fatalf("inactive shrunk tab width = %.1f, want in [52, 168)", inact)
	}
	if act <= inact {
		t.Fatalf("active tab width %.1f should expand past inactive %.1f", act, inact)
	}
	// Total width of 1 active + 4 inactive tabs + 4 gaps must fit inside stripW without clipping.
	if total := act + 4*inact + 4*2; total > 400.01 {
		t.Fatalf("total tab strip width %.2f exceeds stripW 400 (act=%.2f, inact=%.2f)", total, act, inact)
	}
	// Near minW boundary (7 tabs in 400px): boost clamps smoothly so inactive stays >= minW and total fits.
	inact7, over7 := adaptiveTabCap(400, 7, 54, 168, 2, false)
	act7, _ := adaptiveTabCap(400, 7, 54, 168, 2, true)
	if over7 || inact7 < 53.99 || act7+6*inact7+6*2 > 400.01 {
		t.Fatalf("7 tabs in 400px: act=%.2f inact=%.2f over=%v", act7, inact7, over7)
	}
	// Extreme count (12 tabs in 400px): hits minW and reports overflow.
	minCap, overMin := adaptiveTabCap(400, 12, 52, 168, 2, false)
	if !overMin || minCap != 52 {
		t.Fatalf("12 tabs in 400px: got (%.1f, %v), want (52, true)", minCap, overMin)
	}
}

func TestCmpSlashSkillsFirstAndExpand(t *testing.T) {
	a, _ := liveApp()
	a.cmpInit()
	for i := range 6 {
		a.cmp.skillList = append(a.cmp.skillList, api.SKSkill{
			ID:      "sk-" + itoa(i),
			Name:    "skill-" + itoa(i),
			Enabled: true,
		})
	}
	s := a.cmpSlashRefresh("t1", "/")
	if len(s.items) == 0 || s.items[0].kind != cmpSlashSkill {
		t.Fatalf("expected skill first on /, got %+v", s.items)
	}
	foundMore := false
	for _, it := range s.items {
		if it.kind == cmpSlashMoreSkills {
			foundMore = true
			break
		}
	}
	if !foundMore {
		t.Fatalf("expected 'All skills' expand row when >4 skills + commands exist: %+v", s.items)
	}
	a.cmpSlashExpand(s, cmpSlashMoreSkills)
	s = a.cmpSlashRefresh("t1", "/")
	skillCount := 0
	for _, it := range s.items {
		if it.kind == cmpSlashSkill {
			skillCount++
		}
	}
	if skillCount != 6 {
		t.Fatalf("after expanding All skills, got %d skills, want 6", skillCount)
	}
}

func TestHdcUserWithSkillChips(t *testing.T) {
	got := hdcUserWithSkillChips("/design-review the launch page")
	if got != "[design-review](<hdc-skill:design-review>) the launch page\\\n" && got[:len("[design-review](<hdc-skill:design-review>) ")] != "[design-review](<hdc-skill:design-review>) " {
		t.Fatalf("expected inline skill badge for /design-review, got %q", got)
	}
	gotCodex := hdcUserWithSkillChips("$ship release now")
	if len(gotCodex) < len("[ship](<hdc-skill:ship>) ") || gotCodex[:len("[ship](<hdc-skill:ship>) ")] != "[ship](<hdc-skill:ship>) " {
		t.Fatalf("expected inline skill badge for $ship, got %q", gotCodex)
	}
	// Filesystem path must NOT become a skill chip.
	gotPath := hdcUserWithSkillChips("/Users/me/test.png look at this")
	if len(gotPath) >= 12 && gotPath[:12] == "[Users](<hdc" {
		t.Fatalf("filesystem path must not become skill chip: %q", gotPath)
	}
}

func TestQuotaPacingRemainingFraction(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	// 5-hour window resetting in 2 hours -> 40% of window remaining.
	w := api.GatewayQuotaWindow{
		Name:     "5 hours",
		ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339),
	}
	rem, ok := quotaPacingRemFrac(w, now)
	if !ok || math.Abs(rem-0.4) > 0.001 {
		t.Fatalf("5h window with 2h left: got (%.4f, %v), want (0.4, true)", rem, ok)
	}
	// Explicit WindowSeconds overrides name inference.
	wCustom := api.GatewayQuotaWindow{
		Name:          "Custom",
		WindowSeconds: 3600,
		ResetsAt:      now.Add(15 * time.Minute).Format(time.RFC3339),
	}
	rem2, ok2 := quotaPacingRemFrac(wCustom, now)
	if !ok2 || math.Abs(rem2-0.25) > 0.001 {
		t.Fatalf("1h explicit window with 15m left: got (%.4f, %v), want (0.25, true)", rem2, ok2)
	}
	// Expired window yields ok=false.
	wPast := api.GatewayQuotaWindow{
		Name:     "5 hours",
		ResetsAt: now.Add(-1 * time.Minute).Format(time.RFC3339),
	}
	if _, ok := quotaPacingRemFrac(wPast, now); ok {
		t.Fatal("expired window should not render pacing tick")
	}
}

func TestSbUndoInlineAndTake(t *testing.T) {
	a, _ := liveApp()
	undone := false
	a.sbPushUndo(false, "Done", func() { undone = true })
	if u := a.sbActiveUndo(); u == nil || u.label != "Done" {
		t.Fatalf("expected active undo entry, got %+v", u)
	}
	if !a.sbTakeUndo() || !undone {
		t.Fatal("sbTakeUndo did not execute undo callback")
	}
	if a.sbActiveUndo() != nil {
		t.Fatal("expected undo entry cleared after taking")
	}
}

func TestGwLbFilenameAndMultiPills(t *testing.T) {
	img1 := api.GwImage{ID: "1", URL: "http://127.0.0.1:23001/files/halo-night.png", Filename: "halo-night.png"}
	img2 := api.GwImage{ID: "2", URL: "http://127.0.0.1:23001/files/halo-layers.png", Filename: "halo-layers.png"}
	if got := gwLbDisplayName(&img1); got != "halo-night.png" {
		t.Fatalf("gwLbDisplayName = %q, want halo-night.png", got)
	}
	a, _ := liveApp()
	a.gw().lb.images = []api.GwImage{img1, img2}
	a.gw().lb.total = 2
	a.gw().lb.idx = 0
	a.gw().lb.scale = 1
	tt := ui.NewTester(a.gwLightboxView, 1000, 700)
	tt.Frame()
	if !tt.HasText("halo-night.png") || !tt.HasText("halo-layers.png") {
		t.Fatalf("expected filename pill switcher in lightbox: %v", tt.Texts())
	}
	if !tt.HasText("1 / 2") {
		t.Fatalf("expected counter 1 / 2 in lightbox: %v", tt.Texts())
	}
	if err := tt.Click("halo-layers.png"); err != nil {
		t.Fatalf("clicking pill failed: %v", err)
	}
	tt.Frame()
	if a.gw().lb.idx != 1 {
		t.Fatalf("clicking second pill did not switch image: idx=%d", a.gw().lb.idx)
	}
}
