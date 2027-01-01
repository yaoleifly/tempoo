package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// In a window shorter than the theme editor, the dialog keeps to 90% of
// the window and scrolls its body: the title stays clear of the traffic
// lights and Save stays on screen (Lifesign).
func TestTcEditorShortWindow(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	a.settingsOpen = true
	a.settingsTab = "themeConfig"
	const wh = 400
	tt := ui.NewTester(a.SettingsView, 980, wh)
	frames := func() {
		for i := 0; i < 6; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	st := pageState[tcPageState](&a.sw, "themeConfig")
	st.edOpen = true
	frames()
	st.ed.setMode("advanced")
	frames()
	title, ok := tt.Find("Create theme")
	if !ok {
		t.Fatal("editor title not drawn")
	}
	if title.Y < wh*0.05-1 {
		t.Fatalf("editor title at y=%v, under the window's top inset", title.Y)
	}
	save, ok := tt.Find("Save")
	if !ok {
		t.Fatal("Save not drawn")
	}
	if save.Y+save.H > wh*0.95+1 {
		t.Fatalf("Save at y=%v..%v, past the panel's bottom", save.Y, save.Y+save.H)
	}
}
