package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Chromium gives a <textarea> the UA's resize: both, drawn as the resizer
// grip in its bottom-right corner; dragging it sets the box's height (the
// runner's min-h-[100px] still holds), which then wins over
// field-sizing-content. The width stays w-full here: the form's column
// would let a wider box overflow the dialog.

type fxPaTextareaSt struct {
	h, startH, dy float32 // h 0: sized by its content
	resizing      bool
}

// fxPaTextareas keys each textarea's height by the runner's value pointer.
var fxPaTextareas = map[*string]*fxPaTextareaSt{}

var fxPaGrip = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10" viewBox="0 0 10 10"><path d="M9.5 2.5 2.5 9.5M9.5 6.5 6.5 9.5" stroke="currentColor" stroke-width="1" fill="none" stroke-linecap="round"/></svg>`)

// fxPaTextarea is the runner's Textarea with the resizer.
func fxPaTextarea(c *ui.Context, p *theme.Palette, v *string, placeholder string, minH float32, paste func(string) bool) {
	st := fxPaTextareas[v]
	if st == nil {
		st = &fxPaTextareaSt{}
		fxPaTextareas[v] = st
	}
	ui.Box(c.Key("ta-wrap")).FillWidth().Children(func() {
		in := x2TaNoGrip(func() ui.Element { return g5Textarea(c.Key("in"), p, v, placeholder, minH).Lines(1, 1000) }).FontSize(13).LineHeight(1.5).OnPaste(paste)
		if st.h > 0 {
			in.Height(st.h)
		}
		grip := ui.Box(c.Key("grip")).Absolute().Right(1).Bottom(1).Size(12, 12).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorResizeNWSE).Label("Resize")
		col := ui.RGBA(0, 0, 0, 0.45)
		if p.Dark {
			col = ui.RGBA(255, 255, 255, 0.45)
		}
		grip.Children(func() { ui.Icon(c, fxPaGrip).Size(10, 10).TextColor(col) })
		if _, dy, ok := grip.Dragged(); ok {
			if !st.resizing {
				st.resizing, st.dy = true, 0
				st.startH = in.Bounds().H
				if st.h > 0 {
					st.startH = st.h
				}
			}
			st.dy += dy
			st.h = max(minH, st.startH+st.dy)
		}
		if _, _, ended := grip.DragEnded(); ended {
			st.resizing = false
		}
	})
}
