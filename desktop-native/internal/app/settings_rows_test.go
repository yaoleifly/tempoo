package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A click on a switch row's text flips its switch, as a label's does, on
// every settings page and however the row is drawn. The personal agent's
// rows did, and lost it when they joined the others in one row.
func TestSettingsRowTextFlipsItsSwitch(t *testing.T) {
	p := theme.Light()
	var plain, first, second, busy, opened, linked, other int
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(600).Padding(16).Children(func() {
			sGroup(c, p, "Group", func() {
				if sSwitchRow(c.Key("plain"), p, "Plain title", "Plain words", plain%2 == 1, false) {
					plain++
				}
				if sSwitchRow(c.Key("off"), p, "Unavailable title", "", false, true) {
					t.Error("a switch that can't be used flipped")
				}
				sRowOf(c.Key("two"), p, sRowSpec{title: "Two title", control: func() {
					if sSwitch(c.Key("a"), p, "Switch A", first%2 == 1) {
						first++
					}
					if sSwitch(c.Key("b"), p, "Switch B", second%2 == 1) {
						second++
					}
				}})
				sRowOf(c.Key("busy"), p, sRowSpec{title: "Busy title", control: func() {
					if sSwitch(c, p, "Busy switch", false) && busy < 0 {
						t.Error("a guarded switch flipped")
					}
				}})
				sRowOf(c.Key("link"), p, sRowSpec{title: "Link title", desc: "Link words", link: "https://alma.now", linkText: "Read on", control: func() {
					if sSwitch(c, p, "Link switch", linked%2 == 1) {
						linked++
					}
				}})
				sRow(c.Key("button"), p, "Button title", "Button words", func() {
					if sButton(c, p, btnOutline, "Open", false).Clicked() {
						opened++
					}
				})
				// The next row's switch doesn't take a click on this one's text.
				if sSwitchRow(c.Key("after"), p, "After title", "", other%2 == 1, false) {
					other++
				}
			})
		})
	}, 640, 480)
	settle := func() {
		for i := 0; i < 5; i++ {
			tt.Frame()
		}
	}
	settle()
	click := func(s string) {
		t.Helper()
		rs := tt.FindAll(s) // the row's text comes before its switch
		if len(rs) == 0 {
			t.Fatalf("no %q in %q", s, tt.Texts())
		}
		tt.ClickAt(rs[0].X+4, rs[0].Y+rs[0].H/2)
		settle()
	}
	is := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d flips, want %d", what, got, want)
		}
	}
	click("Plain title")
	is("title", plain, 1)
	click("Plain words")
	is("description", plain, 2)
	rs := tt.FindAll("Plain title")
	sw := rs[len(rs)-1]
	if sw.X < 400 {
		t.Fatalf("the last %q is not the switch: %v", "Plain title", rs)
	}
	tt.ClickAt(sw.X+sw.W/2, sw.Y+sw.H/2)
	settle()
	is("the switch itself", plain, 3)

	click("Unavailable title")
	click("Busy title")
	click("Two title")
	is("first of two", first, 1)
	is("second of two", second, 0)
	click("Read on")
	is("the link in the text", linked, 0)
	if got := tt.OpenedURLs(); len(got) != 1 {
		t.Errorf("the link in the text opened %q", got)
	}
	click("Link words")
	is("the words before the link", linked, 1)
	click("Button title")
	click("Button words")
	is("a button's row", opened, 0)
	is("the row after", other, 0)
	click("After title")
	is("the row after", other, 1)
	is("the first row", plain, 3)
}
