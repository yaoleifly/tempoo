package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// A custom theme's base30 inline_code_bg / inline_code_fg color inline
// code in replies; left out, it keeps the wash of the text color; "none"
// takes the fill away (Discord: Shovelry).
func TestFb1InlineCodeFromTheme(t *testing.T) {
	b30 := tcDefaultBase30()
	b30["one_bg"], b30["white"] = "#f7f5f0", "#23211e"
	prose := func(b map[string]string) markdown.Theme {
		pal := tcPaletteFrom(false, tcMap("light", b))
		tcLayInlineCode(pal, b)
		th := markdown.Theme{FontSize: textBody}
		msgProseTheme(&th, pal)
		return th
	}
	plain := prose(b30)
	if want := fb1CodeWash(ui.Hex("#23211e")); plain.CodeBackground != want {
		t.Fatalf("unset fill %v, want the wash %v", plain.CodeBackground, want)
	}
	b30["inline_code_bg"], b30["inline_code_fg"] = "#fbeee0", "#b4532a"
	set := prose(b30)
	if set.CodeBackground != ui.Hex("#fbeee0") || set.Code != ui.Hex("#b4532a") {
		t.Fatalf("theme's inline code: bg %v fg %v", set.CodeBackground, set.Code)
	}
	b30["inline_code_bg"] = "none"
	clear := prose(b30)
	if clear.CodeBackground.A != 0 || clear.CodeBackground == (ui.Color{}) {
		t.Fatalf("none should be a clear fill that counts as set: %v", clear.CodeBackground)
	}
	// A plugin theme names them in camelCase.
	pal := tcPluginPalette(true, map[string]string{"inlineCodeBg": "#102030"})
	if pal.InlineCodeBg != ui.Hex("#102030") {
		t.Fatalf("plugin inlineCodeBg %v", pal.InlineCodeBg)
	}
}

// The editor's Inline Code card: unset keys show the colors they follow,
// and setting one keeps the other unset.
func TestTcEditorInlineCodeDefault(t *testing.T) {
	e := &tcEditor{typ: "light", base30: tcDefaultBase30()}
	e.base30["one_bg"], e.base30["white"] = "#f7f5f0", "#23211e"
	bg := e.optionalDefault("inline_code_bg")
	if bg == "#f7f5f0" || bg == "#000000" {
		t.Fatalf("default fill %s", bg)
	}
	e.base30["inline_code_bg"] = "#fbeee0"
	if got := e.optionalDefault("inline_code_bg"); got != bg {
		t.Fatalf("the default moved with the set value: %s vs %s", got, bg)
	}
	// Simple mode regenerates the table from four colors; the inline code
	// colors set in Advanced survive it.
	e.mode, e.simple = "simple", tcDefaultSimple
	e.simple.accent = "#ff8800"
	e.regen()
	if e.base30["inline_code_bg"] != "#fbeee0" {
		t.Fatalf("regen dropped inline_code_bg: %q", e.base30["inline_code_bg"])
	}
	g := tcBase30Groups[len(tcBase30Groups)-1]
	if !g.optional || len(g.keys) != 2 {
		t.Fatalf("inline code group %+v", g)
	}
}
