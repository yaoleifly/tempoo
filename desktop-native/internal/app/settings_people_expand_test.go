package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A click on a person lays their form out in the frames it asks for:
// the rows under it move down at once, not when the pointer next moves
// (Discord: majestic_unicorn_94489).
func TestPeopleRowExpandLaysOut(t *testing.T) {
	fxWithLang(t, "en")
	a := New()
	a.settingsTree = map[string]any{}
	a.sw.tab, a.settingsTab = "people", "people"
	tt := ui.NewTester(a.SettingsView, 980, 740)
	frames := func() {
		for i := 0; i < 40; i++ {
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	st := pageState[peopleState](&a.sw, "people")
	st.loaded, st.loading = true, false
	st.people = []api.PersonProfile{
		{Name: "Ada Lovelace", Content: "Writes the first program.", Frontmatter: api.PersonFrontmatter{TelegramID: "1815", Username: "ada"}},
		{Name: "Grace Hopper", Frontmatter: api.PersonFrontmatter{Username: "grace"}},
	}
	frames()
	before, ok := tt.Find("Grace Hopper")
	if !ok {
		t.Fatalf("no Grace Hopper row: %q", tt.Texts())
	}
	// The pointer rests on the row, as a hand about to click it: the
	// hover fade asks for no frames after the click.
	ada, _ := tt.Find("Ada Lovelace")
	tt.Move(ada.X+ada.W/2, ada.Y+ada.H/2)
	frames()
	if err := tt.Click("Ada Lovelace"); err != nil {
		t.Fatal(err)
	}
	// Only the frames the click asked for: nothing moves the pointer.
	save, ok := tt.Find("Save")
	if !ok {
		t.Fatalf("the opened row shows no Save: %q", tt.Texts())
	}
	after, _ := tt.Find("Grace Hopper")
	if after.Y <= before.Y || after.Y < save.Y+save.H {
		t.Fatalf("Grace Hopper at y %.1f (was %.1f), Save ends at %.1f: the row under the opened one did not move", after.Y, before.Y, save.Y+save.H)
	}
}
