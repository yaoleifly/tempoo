//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui"
)

// The Color Scheme tab's extra shots, in tc/ref.mjs's order and names.
func init() {
	g6Extras["themeConfig"] = func(x *g6Ctx) {
		tt, ms := x.tt, time.Millisecond
		click := func(s string) {
			if err := tt.Click(s); err != nil {
				x.t.Logf("click %q: %v", s, err)
			}
		}
		// Frames of the blurred dialog are slow to render here; move the
		// clock past every transition before a settled shot.
		done := func() { tt.Advance(600 * ms); tt.Frame(); x.settle(50 * ms) }
		off := func(d time.Duration) { tt.Move(1, 1); x.settle(d) }
		x.shot("tc-rest")
		if r, ok := tt.Find("Paper"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
		}
		x.settle(400 * ms)
		x.shot("tc-hover")
		tt.Move(600, 400)
		tt.Scroll(600, 400, 0, 6000)
		x.settle(600 * ms)
		off(300 * ms)
		x.shot("tc-bottom")
		tt.Move(600, 400)
		tt.Scroll(600, 400, 0, -8000)
		x.settle(600 * ms)
		tt.ClickAt(596, 84) // the search input
		tt.Type("nord")
		off(500 * ms)
		x.shot("tc-search")
		tt.ClickAt(596, 84)
		for range 4 {
			tt.Key(0, ui.KeyBackspace)
		}
		x.settle(300 * ms)
		click("Paper")
		off(500 * ms)
		x.shot("tc-select")
		click("Default")
		off(400 * ms)
		click("Create theme")
		for i := range 8 {
			x.shot("tc-dlg-anim-" + string(rune('0'+i)))
			tt.Advance(25 * ms)
			tt.Frame()
		}
		x.settle(500 * ms)
		done()
		x.shot("tc-create")
		click(tcDefaultSimple.background)
		x.settle(500 * ms)
		done()
		x.shot("tc-picker")
		tt.Key(0, ui.KeyEscape)
		x.settle(400 * ms)
		if all := tt.FindAll("Dark"); len(all) > 0 { // the editor's, over the page's
			r := all[len(all)-1]
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		}
		x.settle(400 * ms)
		done()
		x.shot("tc-type")
		click("Interface")
		x.settle(500 * ms)
		done()
		x.shot("tc-advanced")
		click("Syntax")
		x.settle(400 * ms)
		done()
		x.shot("tc-adv-syntax")
		click("Import / export")
		x.settle(400 * ms)
		done()
		x.shot("tc-adv-import")
		tt.Key(0, ui.KeyEscape)
		x.settle(600 * ms)
		done()

		nord, paper := tcThemes["nord"], tcThemes["paper"]
		for _, body := range []map[string]any{
			{"name": "my-theme", "displayName": "My Theme", "type": "dark", "base30": nord.Base30, "base16": nord.Base16, "basedOn": "nord"},
			{"name": "paper-two", "displayName": "Paper Two", "type": "light", "base30": paper.Base30, "base16": map[string]string{}},
		} {
			b, _ := json.Marshal(body)
			if r, err := http.Post(x.base+"/api/custom-themes", "application/json", bytes.NewReader(b)); err == nil {
				r.Body.Close()
			} else {
				x.t.Logf("post custom theme: %v", err)
			}
		}
		x.a.tcLoadCustoms(true)
		off(1500 * ms)
		done()
		x.shot("tc-custom")
		click("Edit")
		x.settle(600 * ms)
		done()
		x.shot("tc-edit")
		tt.Key(0, ui.KeyEscape)
		x.settle(600 * ms)
		click("Delete")
		x.settle(600 * ms)
		done()
		x.shot("tc-delete")
		tt.Key(0, ui.KeyEscape)
		x.settle(400 * ms)
	}
}
