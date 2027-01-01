//go:build e2e

package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The User Interface section's states, as g6bref/ref.mjs shoots them: a
// hovered tile, the font combobox open and searched, the section
// scrolled, GTD mode with the label manager, its dialog and the delete
// alert.
func init() {
	g6Extras["ui"] = func(x *g6Ctx) {
		tt := x.tt
		tt.Move(596, 198)
		x.settle(400 * time.Millisecond)
		x.shot("ui-hover-dark")
		tt.Move(1, 1)

		if err := tt.Click("System default"); err != nil {
			x.t.Errorf("ui: font combobox: %v", err)
			return
		}
		x.settle(600 * time.Millisecond)
		x.shot("ui-font-open")
		tt.Type("Hel")
		x.settle(400 * time.Millisecond)
		x.shot("ui-font-search")
		tt.Key(0, ui.KeyEscape)
		x.settle(400 * time.Millisecond)

		for i, dy := range []float32{400, 400, 400, 800, 2000} {
			tt.Move(600, 400)
			tt.Scroll(600, 400, 0, dy)
			x.settle(500 * time.Millisecond)
			x.shot("ui-s" + string(rune('1'+i)))
		}

		// scrollIntoViewIfNeeded leaves the sidebar card where the
		// reference has its Projects tile description.
		// The tile is culled while offscreen: step back up until it
		// renders, then line it up.
		for range 20 {
			if r, ok := tt.Find("Grouped by workspace"); ok && r.H > 0 && r.Y > 0 && r.Y < 740 {
				tt.Scroll(600, 400, 0, r.Y-425.1)
				x.settle(300 * time.Millisecond)
				break
			}
			tt.Scroll(600, 400, 0, -300)
			x.settle(150 * time.Millisecond)
		}
		if err := tt.Click("GTD"); err != nil {
			x.t.Errorf("ui: gtd: %v", err)
			return
		}
		x.settle(800 * time.Millisecond)
		x.shot("ui-gtd")

		if err := tt.Click("Add label"); err != nil {
			x.t.Errorf("ui: add label: %v", err)
			return
		}
		x.settle(700 * time.Millisecond)
		x.shot("ui-label-dialog")
		tt.Type("Work")
		x.settle(200 * time.Millisecond)
		if err := tt.Click("#3b82f6"); err != nil {
			x.t.Errorf("ui: swatch: %v", err)
		}
		x.settle(400 * time.Millisecond)
		x.shot("ui-label-dialog-filled")
		if err := tt.Click("Create"); err != nil {
			x.t.Errorf("ui: create: %v", err)
			return
		}
		x.settle(1200 * time.Millisecond)
		x.shot("ui-label-list")
		if err := tt.Click("Delete label"); err != nil {
			x.t.Errorf("ui: delete: %v", err)
			return
		}
		x.settle(700 * time.Millisecond)
		x.shot("ui-label-delete")
		tt.Key(0, ui.KeyEscape)
		x.settle(500 * time.Millisecond)
	}
}
