package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// ⌘⇧X opens the new chat's project picker with its search focused; Enter
// takes the first match, Escape closes it, and ⌘⇧X again closes it too.
func TestUx17WorkspacePicker(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	a, _ := liveApp()
	a.cmpInit()
	a.cmp.models = []api.CmpModel{{ProviderID: "p", ProviderName: "P", ProviderType: "openai", ID: "m", Name: "M",
		Capabilities: api.CmpCaps{FunctionCalling: true}}}
	a.defaultModel = "p:m"
	w := a.cmpWs()
	w.list = []api.CmpWorkspace{{ID: "w1", Name: "alpha", Path: "/tmp/alpha"}, {ID: "w2", Name: "beta", Path: "/tmp/beta"}}
	w.at = time.Now()
	a.newChat()
	tt := ui.NewTester(a.View, 1100, 760)
	frames := func() {
		for i := 0; i < 4; i++ {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if w.p.open {
		t.Fatal("the picker opened by itself")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyX)
	frames()
	if !w.p.open {
		t.Fatal("⌘⇧X did not open the project picker")
	}
	if _, ok := tt.Find("Search projects…"); !ok {
		t.Fatalf("no search field: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	frames()
	if w.p.open {
		t.Fatal("Escape did not close it")
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyX)
	frames()
	tt.Type("bet")
	tt.Key(0, ui.KeyEnter)
	frames()
	if w.p.open {
		t.Fatal("Enter did not close it")
	}
	if sel := a.cmpWsSelection(""); sel.id != "w2" {
		t.Fatalf("Enter took %q, want w2", sel.id)
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyX)
	frames()
	if !w.p.open {
		t.Fatal("⌘⇧X did not open it again")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyX) // from its search field
	frames()
	if w.p.open {
		t.Fatal("⌘⇧X again did not close it")
	}
}

// On a new chat the centered composer leaves too little space strictly above
// its folder trigger for both the toggles and the project list; the picker
// opens with enough room to show project rows clearly (X: @CaptainXTop).
func TestUx17WorkspacePickerNewChatListRoom(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{"standard", 1100, 760},
		{"compact", 900, 640},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
			t.Setenv("ALMA_DATA_DIR", t.TempDir())
			a, _ := liveApp()
			a.cmpInit()
			a.cmp.models = []api.CmpModel{{ProviderID: "p", ProviderName: "P", ProviderType: "openai", ID: "m", Name: "M",
				Capabilities: api.CmpCaps{FunctionCalling: true}}}
			a.defaultModel = "p:m"
			w := a.cmpWs()
			w.list = []api.CmpWorkspace{
				{ID: "w1", Name: "alpha", Path: "/tmp/alpha"},
				{ID: "w2", Name: "beta", Path: "/tmp/beta"},
				{ID: "w3", Name: "gamma", Path: "/tmp/gamma"},
				{ID: "w4", Name: "delta", Path: "/tmp/delta"},
				{ID: "w5", Name: "epsilon", Path: "/tmp/epsilon"},
			}
			w.at = time.Now()
			a.newChat()
			tt := ui.NewTester(a.View, tc.w, tc.h)
			frames := func() {
				for i := 0; i < 4; i++ {
					tt.Advance(100 * time.Millisecond)
					tt.Frame()
				}
			}
			frames()
			tt.Key(ui.Cmd|ui.Shift, ui.KeyX)
			frames()
			if !w.p.open {
				t.Fatal("project picker did not open")
			}
			// Panel stays inside the window vertically.
			pr := w.p.rect
			if pr.H < 440 {
				t.Fatalf("picker height = %.1f, want >= 440 so the project list is visible", pr.H)
			}
			if pr.Y < 0 || pr.Y+pr.H > float32(tc.h) {
				t.Fatalf("picker rect %+v overflows window height %d", pr, tc.h)
			}
			// Project rows sit above the footer button and occupy real space.
			searchRect, ok := tt.Find("Search projects…")
			if !ok {
				t.Fatal("missing search input")
			}
			selectDirRect, ok := tt.Find("Select directory…")
			if !ok {
				t.Fatal("missing Select Directory button")
			}
			listGap := selectDirRect.Y - (searchRect.Y + searchRect.H)
			if listGap < 150 {
				t.Fatalf("vertical room for project list = %.1fpx (search bottom %.1f, footer top %.1f), want >= 150px",
					listGap, searchRect.Y+searchRect.H, selectDirRect.Y)
			}
			// Clicking a project row selects it.
			if err := tt.Click("gamma"); err != nil {
				t.Fatalf("click gamma: %v", err)
			}
			frames()
			if sel := a.cmpWsSelection(""); sel.id != "w3" {
				t.Fatalf("clicked gamma: got workspace %q, want w3", sel.id)
			}
		})
	}
}
