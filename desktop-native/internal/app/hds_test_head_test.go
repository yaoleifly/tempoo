package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsTestHead is what stands over Herdr's list (hds_toggle.go), without the
// tabs, for a test that draws the list alone.
func hdsTestHead(a *App, c *ui.Context, p *theme.Palette, sel hdsSel) {
	ui.Row(c.Key("hds-test-head")).Shrink(0).Padding(8, 8, 4.875, 8).Children(func() {
		ui.Box(c).Grow(1)
		a.hdsFilterButton(c, p, sel)
	})
	a.hdsHeader(c, p, sel)
}

// hdsTestFoot is the computer at its foot.
func hdsTestFoot(a *App, c *ui.Context, p *theme.Palette, sel hdsSel) {
	ui.Row(c.Key("hds-test-foot")).Shrink(0).Padding(8).Children(func() {
		ui.Box(c).Grow(1)
		a.footComputer(c, p, a.hdsFootHost(sel))
	})
}

// hdsTestGroupMenu opens the filter icon's menu and its Group and sort.
func hdsTestGroupMenu(t *testing.T, tt *ui.Tester, settle func()) {
	t.Helper()
	if err := tt.Click("Filter"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	settle()
	r, ok := tt.Find("Group and sort")
	if !ok {
		t.Fatalf("no Group and sort in the menu: %q", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	settle()
}
