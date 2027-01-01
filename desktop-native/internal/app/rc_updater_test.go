package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A remote chat shows this computer's update badge; clicking it opens this
// computer's Software Update dialog over the remote chat. It used to open
// the remote chat's own dialog, which a remote chat never draws, so the
// badge did nothing until the window switched back to This Computer.
func TestRcUpdateBadgeOpensDialog(t *testing.T) {
	root := New()
	kid := New()
	kid.rc.parent = root
	kid.rc.host = "mbp"
	aboutUpd = aboutUpdate{status: "update-available", version: "9.9.9", pending: &pkgUpdate{Version: "9.9.9"}}
	t.Cleanup(func() { aboutUpd = aboutUpdate{} })
	view := func(c *ui.Context) {
		p := kid.palette(c)
		ui.Row(c).Fill().Children(func() { kid.cvUpdateBadgeButton(c, p) })
		kid.cvAppOverlays(c, p)
	}
	tt := ui.NewTester(view, 1000, 700)
	tt.Frame()
	if tt.HasText("Download now") {
		t.Fatal("dialog shown before the click")
	}
	if err := tt.Click("Update"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !root.cvApp().updOpen || kid.cvApp().updOpen {
		t.Fatalf("updOpen root=%v kid=%v; want the root's", root.cvApp().updOpen, kid.cvApp().updOpen)
	}
	if !tt.HasText("Download now") {
		t.Fatalf("the remote chat drew no Software Update dialog; texts %v", tt.Texts())
	}
}
