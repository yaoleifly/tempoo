package app

import (
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A row's star unfavourites it and a pinned row's pin unpins it, without
// opening the chat; the open chat's title strip switches its own star and
// pin (Discord: Been).
func TestSbMarksTakeAClick(t *testing.T) {
	s := func(v string) *string { return &v }
	one := 1
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "project"
	a.sb.workspaces = []api.Workspace{{ID: "p1", Name: "Website"}}
	now := time.Now().UTC().Format(time.RFC3339)
	a.threads = append(a.threads,
		api.Thread{ID: "f", Title: "Starred chat", WorkspaceID: s("p1"), UpdatedAt: now, IsFavorited: true},
		api.Thread{ID: "pn", Title: "Pinned chat", WorkspaceID: s("p1"), UpdatedAt: now, SidebarPinSlot: &one})
	a.threads[0].WorkspaceID = s("p1")
	a.sidebarShown = true
	a.sbTouch()
	tt := ui.NewTester(a.View, 1100, 760)
	tt.SetScale(2)
	frames := func() {
		for i := 0; i < 20; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	shot := func(name string) {
		if dir := os.Getenv("SB_MARKS_SHOTS"); dir != "" {
			f, _ := os.Create(dir + "/" + name + ".png")
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
	shot("before")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts: %v", label, err, tt.Texts())
		}
		frames()
	}

	click("Remove from Favorites") // the row's star
	if a.threadByID("f").IsFavorited {
		t.Fatal("the row's star left the chat favourited")
	}
	if a.current != "t1" {
		t.Fatalf("the star opened %q", a.current)
	}

	click("Unpin from sidebar") // the pinned row's pin
	if a.threadByID("pn").SidebarPinSlot != nil {
		t.Fatal("the pinned row's pin left it pinned")
	}
	if a.current != "t1" {
		t.Fatalf("the pin opened %q", a.current)
	}

	// In the title strip both are its tools' size and stand clear of the
	// count after them (Discord: INNOKSADK).
	var pin ui.Rect
	for _, l := range []string{"Add to Favorites", "Pin to sidebar"} {
		r, ok := tt.Find(l)
		if !ok || r.Y > cvTitleH || r.W != tbToolW || r.H != tbToolW {
			t.Fatalf("%s: %+v, not a tool's %v in the title strip", l, r, tbToolW)
		}
		pin = r
	}
	for _, s := range tt.Texts() {
		if !strings.HasSuffix(s, " message") && !strings.HasSuffix(s, " messages") {
			continue
		}
		if r, ok := tt.Find(s); ok && r.Y < cvTitleH && r.X-(pin.X+pin.W) < tbToolGap+cvMetaCountPad {
			t.Fatalf("%q starts %v after the pin", s, r.X-(pin.X+pin.W))
		}
	}

	click("Add to Favorites") // the title strip's star
	if !a.threadByID("t1").IsFavorited {
		t.Fatal("the title strip's star did not favourite the open chat")
	}
	click("Pin to sidebar") // the title strip's pin
	if p := a.threadByID("t1").SidebarPinSlot; p == nil || *p != 1 {
		t.Fatalf("the title strip's pin: slot %v", p)
	}
	shot("after")
}
