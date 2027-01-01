package app

import (
	"bytes"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A long chord ("Cmd+Shift+Space", "Cmd+Alt+Shift+A") sits whole in its
// field with room either side; the field used to be a fixed 104pt that
// cut the text on both ends.
func TestKeybindingFieldFitsChord(t *testing.T) {
	sh := newSettingsHarness(t, "keybindings", 4200)
	sh.a.kbSSet("quickChat", "Cmd+Shift+Space")
	sh.a.kbSSet("cycleTheme", "Cmd+Alt+Shift+A")
	sh.frames(20)
	// The field carries its row's name as its label; the title is the
	// other "Quick chat", at the row's left.
	field := func(row string) ui.Rect {
		var f ui.Rect
		for _, r := range sh.tt.FindAll(row) {
			if r.X > f.X {
				f = r
			}
		}
		return f
	}
	for _, rc := range [][2]string{{"Quick chat", "Cmd+Shift+Space"}, {"Cycle theme", "Cmd+Alt+Shift+A"}} {
		f := field(rc[0])
		text, ok := sh.tt.Find(kbLabel(rc[1]))
		if !ok || f.X < 500 {
			t.Fatalf("%s: field %v, text %v %v", rc[0], f, text, ok)
		}
		if text.X-f.X < 8 || f.X+f.W-(text.X+text.W) < 8 {
			t.Errorf("%s: text %v is not inside field %v with room either side", rc[1], text, f)
		}
	}
	before := field("Quick chat")
	pageState[kbSState](&sh.a.sw, "kbS").recording = "quickChat"
	sh.frames(10)
	if got := field("Quick chat"); got.W < before.W-0.5 || got.W > before.W+0.5 {
		t.Errorf("recording resized the Quick Chat field %v -> %v", before, got)
	}
	pageState[kbSState](&sh.a.sw, "kbS").recording = ""
	sh.frames(5)
	if f := field("New chat"); f.W < 104 {
		t.Errorf("a short chord's field narrowed to %v", f.W)
	}
}

// Shots of the Settings nav and the Channels and Keybindings pages, light
// and dark, into $ALMA_SETTINGS_SHOTS.
func TestSetPolishShots(t *testing.T) {
	dir := os.Getenv("ALMA_SETTINGS_SHOTS")
	if dir == "" {
		t.Skip("ALMA_SETTINGS_SHOTS not set")
	}
	save := func(sh *settingsHarness, name string) {
		var b bytes.Buffer
		if err := png.Encode(&b, sh.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/"+name+".png", b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		sh := newSettingsHarness(t, "channels", 760)
		sh.a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
		sh.tt.SetDark(dark)
		sh.frames(20)
		for _, tab := range []string{"telegram", "discord", "feishu", "lark", "dingtalk", "weixin", "raft", "email"} {
			pageState[chState](&sh.a.sw, "channels").tab = tab
			sh.frames(20)
			save(sh, "ch-"+tab+"-"+mode)
		}

		kb := newSettingsHarness(t, "keybindings", 900)
		kb.a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}}
		kb.tt.SetDark(dark)
		kb.a.kbSSet("quickChat", "Cmd+Shift+Space")
		kb.a.kbSSet("cycleTheme", "Cmd+Alt+Shift+A")
		kb.frames(20)
		save(kb, "kb-"+mode)
		pageState[kbSState](&kb.a.sw, "kbS").recording = "quickChat"
		kb.frames(20)
		save(kb, "kb-rec-"+mode)
	}
}
