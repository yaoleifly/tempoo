package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The theme editor's Copy to Clipboard turns into Copied for a moment,
// with no toast for it.
func TestUx21CopiedInPlace(t *testing.T) {
	a := New()
	a.settingsTree = map[string]any{}
	a.settingsOpen = true
	a.settingsTab = "themeConfig"
	tt := ui.NewTester(a.SettingsView, 980, 900)
	frames := func(d time.Duration) {
		for i := 0; i < 4; i++ {
			tt.Advance(d / 4)
			tt.Frame()
		}
	}
	frames(400 * time.Millisecond)
	st := pageState[tcPageState](&a.sw, "themeConfig")
	st.edOpen = true
	frames(400 * time.Millisecond)
	if err := tt.Click("Import / export"); err != nil {
		t.Fatal(err)
	}
	frames(400 * time.Millisecond)
	if err := tt.Click("Copy"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	frames(200 * time.Millisecond)
	if !tt.HasText("Copied") || tt.HasText("Copy") {
		t.Fatalf("after copy: %q", tt.Texts())
	}
	if tt.Clipboard() == "" {
		t.Fatal("nothing copied")
	}
	if tt.HasText("Theme copied to clipboard") || len(a.toasts) != 0 || len(w7SwToasts.toasts) != 0 {
		t.Fatalf("a toast as well: %+v", a.toasts)
	}
	frames(2200 * time.Millisecond)
	if !tt.HasText("Copy") {
		t.Fatalf("label did not come back: %q", tt.Texts())
	}
}
