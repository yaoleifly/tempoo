package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A custom theme's base30 chat_bubble_bg / chat_bubble_fg color the user's
// messages and nothing else; left out, the bubble has the color of the
// small labels, as before (X: @zyh6036).
func TestTcBubbleFromTheme(t *testing.T) {
	for _, typ := range []string{"light", "dark"} {
		dark := typ == "dark"
		b30, _ := tcGenerate(tcSimple{"#FAF9F5", "#141413", "#B34F2E", "#788C5D"}, typ)
		plain := tcPaletteFrom(dark, tcMap(typ, b30))
		if plain.ChatUserBg != plain.Secondary || plain.ChatUserFg != plain.Foreground {
			t.Fatalf("%s: unset bubble %v on %v", typ, plain.ChatUserFg, plain.ChatUserBg)
		}
		b30["chat_bubble_bg"] = "#d7e8ff"
		set := tcPaletteFrom(dark, tcMap(typ, b30))
		if set.ChatUserBg != ui.Hex("#d7e8ff") || set.ChatUserFg != plain.ChatUserFg {
			t.Fatalf("%s: set bubble %v on %v", typ, set.ChatUserFg, set.ChatUserBg)
		}
		b30["chat_bubble_fg"] = "#102a4c"
		set = tcPaletteFrom(dark, tcMap(typ, b30))
		if set.ChatUserFg != ui.Hex("#102a4c") {
			t.Fatalf("%s: set text %v", typ, set.ChatUserFg)
		}
		set.ChatUserBg, set.ChatUserFg = plain.ChatUserBg, plain.ChatUserFg
		if *set != *plain {
			t.Fatalf("%s: the bubble's colors moved another one:\n%+v\n%+v", typ, *set, *plain)
		}
		b30["chat_bubble_bg"], b30["chat_bubble_fg"] = "blue-ish", ""
		if got := tcPaletteFrom(dark, tcMap(typ, b30)); *got != *plain {
			t.Fatalf("%s: a value that is no color should leave the theme as it is", typ)
		}
	}
}

// The editor has them in a folded card of the Advanced tab: an unset key
// shows the color it follows, a set one goes back by one click, and
// Simple mode's new colors leave them alone.
func TestTcEditorBubble(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	a.settingsOpen = true
	a.settingsTab = "themeConfig"
	tt := ui.NewTester(a.SettingsView, 1100, 900)
	tt.SetScale(2)
	frames := func() {
		for i := 0; i < 6; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	b30, b16 := tcGenerate(tcSimple{"#FAF9F5", "#141413", "#B34F2E", "#788C5D"}, "light")
	b30["chat_bubble_bg"] = "#d7e8ff"
	st := pageState[tcPageState](&a.sw, "themeConfig")
	st.ed.open(&api.CustomTheme{Name: "paper", DisplayName: "Paper", Type: "light", Base30: b30, Base16: b16})
	st.edOpen = true
	frames()
	st.ed.setMode("advanced")
	frames()
	if got := st.ed.optionalDefault("chat_bubble_bg"); got != apCSSHex(tcC(b30["darker_black"])) {
		t.Fatalf("the unset bubble shows %s", got)
	}
	if tt.HasText("chat_bubble_bg") {
		t.Fatal("the card should start folded")
	}
	// Both optional cards start folded, open on a click and fold again.
	bring := func(title string) {
		t.Helper()
		for i := 0; i < 20; i++ {
			if r, ok := tt.Find(title); ok && r.Y < 610 {
				return
			}
			tt.Scroll(400, 500, 0, 80)
			frames()
		}
		t.Fatalf("no card %q in reach", title)
	}
	bring("Chat bubble")
	tt.Click("Chat bubble")
	frames()
	artThumbShot(t, tt, "theme-bubble")
	if !tt.HasText("chat_bubble_bg") || !tt.HasText("chat_bubble_fg") {
		t.Fatal("a click did not open the Chat Bubble card")
	}
	tt.Click("Chat bubble")
	frames()
	if tt.HasText("chat_bubble_bg") {
		t.Fatal("a second click did not fold the card")
	}
	tt.Click("Chat bubble")
	frames()
	if v, ok := st.ed.base30["chat_bubble_fg"]; ok {
		t.Fatalf("showing the card set the text color to %q", v)
	}
	// The button's label is one match, its text another.
	if n, keys := len(tt.FindAll("Reset to default")), len(tt.FindAll("chat_bubble_bg")); n > 2*keys {
		t.Fatalf("%d resets, %d keys %v", n, keys, tt.FindAll("Reset to default"))
	}
	tt.Click("Reset to default")
	frames()
	if v, ok := st.ed.base30["chat_bubble_bg"]; ok {
		t.Fatalf("reset left %q", v)
	}
	st.ed.base30["chat_bubble_fg"] = "#102a4c"
	st.ed.mode = "simple"
	st.ed.simple.accent = "#ff8800"
	st.ed.regen()
	if st.ed.base30["chat_bubble_fg"] != "#102a4c" {
		t.Fatal("Simple mode dropped the bubble's text color")
	}
	st.ed.mode = "advanced"
	for i := 0; i < 20 && !tt.HasText("inline_code_bg"); i++ {
		if r, ok := tt.Find("Inline code"); ok && r.Y < 660 {
			tt.Click("Inline code")
		} else {
			tt.Scroll(400, 500, 0, 80)
		}
		frames()
	}
	if !tt.HasText("inline_code_bg") {
		t.Fatal("a click did not open the inline code card")
	}
	d30, d16 := tcGenerate(tcSimple{"#1c1c1f", "#e8e6e3", "#c9a227", "#7aa2f7"}, "dark")
	st.ed.open(&api.CustomTheme{Name: "night", DisplayName: "Night", Type: "dark", Base30: d30, Base16: d16})
	frames()
	artThumbShot(t, tt, "theme-bubble-dark")
}
