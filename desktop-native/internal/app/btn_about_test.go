package app

import (
	"bytes"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

// About's Downloading… and Check now sit side by side as one kind
// of button: the same height and the same top, in light and dark (the
// first was a hand-rolled copy at another radius and grey).
func TestAboutUpdateButtonsMatch(t *testing.T) {
	prev, enabled := aboutUpd, aboutUpdatesEnabled
	aboutUpdatesEnabled = func() bool { return true }
	t.Cleanup(func() { aboutUpd, aboutUpdatesEnabled = prev, enabled })
	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		aboutUpd = aboutUpdate{status: "update-available", version: "9.9.9", downloading: true}
		sh := newSettingsHarness(t, "about", 900)
		sh.a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
		sh.tt.SetDark(dark)
		sh.frames(20)
		// The status line and the button's own text also read Downloading…;
		// the button is the tallest of them.
		var dl ui.Rect
		for _, r := range sh.tt.FindAll("Downloading…") {
			if r.H > dl.H {
				dl = r
			}
		}
		ok1 := dl.H > 0
		ck, ok2 := sh.tt.Find("Check now")
		if !ok1 || !ok2 {
			t.Fatalf("%s: buttons %v %v", mode, ok1, ok2)
		}
		if dl.H != ck.H || dl.Y != ck.Y {
			t.Errorf("%s: Downloading… %v vs Check now %v", mode, dl, ck)
		}
		if dir := os.Getenv("ALMA_SETTINGS_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, sh.tt.Image())
			_ = os.WriteFile(dir+"/about-dl-"+mode+".png", b.Bytes(), 0o644)
		}
	}
}
