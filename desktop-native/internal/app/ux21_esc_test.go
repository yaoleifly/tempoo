package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Escape in Settings closes what is on top: the theme editor, or the
// picker open in it, and Settings only when nothing is.
func TestUx21SettingsEscape(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	a.settingsOpen = true
	a.settingsTab = "themeConfig"
	tt := ui.NewTester(a.SettingsView, 980, 740)
	frames := func() {
		for i := 0; i < 4; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	st := pageState[tcPageState](&a.sw, "themeConfig")
	st.edOpen = true
	frames()
	st.ed.cloneSel.open = true
	frames()
	tt.Key(0, ui.KeyEscape)
	frames()
	if !a.settingsOpen || !st.edOpen {
		t.Fatalf("Escape over the editor's select: settings %v, editor %v", a.settingsOpen, st.edOpen)
	}
	st.ed.cloneSel.open = false
	frames()
	tt.Key(0, ui.KeyEscape)
	frames()
	if !a.settingsOpen || st.edOpen {
		t.Fatalf("Escape over the editor: settings %v, editor %v", a.settingsOpen, st.edOpen)
	}
	tt.Key(0, ui.KeyEscape)
	frames()
	if a.settingsOpen {
		t.Fatal("Escape with nothing open left Settings open")
	}
}
