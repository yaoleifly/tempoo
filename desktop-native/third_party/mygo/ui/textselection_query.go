package ui

import "github.com/egoist/mygo/internal/text"

// TextSelection is the text selection of a Selectable container, as the
// last frame laid it out: what a floating toolbar over selected text needs.
type TextSelection struct {
	// Scope identifies the Selectable container holding the selection.
	Scope uint64
	// Parts are the selected parts of each paragraph, in order.
	Parts []SelectedText
	// Rect bounds the selection in window coordinates.
	Rect Rect
	// Dragging is set while the pointer is still extending it.
	Dragging bool
	// Visible reports whether the selection is painted: the window has
	// focus and the container is the focused one.
	Visible bool
	// PointerX and PointerY are where the pointer is, in window
	// coordinates: once a drag let the selection go, where it was released
	// (a mouseup's clientX and clientY).
	PointerX, PointerY float32
	// Unit is what the press that made it selects by: 1 a rune, 2 a word
	// (a double click), 3 a line (a triple click); 0 for a selection made
	// otherwise (the keyboard, Select All, SelectText).
	Unit int
}

// SelectionWithin reports whether the window's text selection is inside the
// element with that ID (Element.ID), as the last frame built it: a toolbar
// over the text of a list tells it by this from text selected in a dialog
// or a popover that lies over the list, whose boxes overlap the list's.
func (c *Context) SelectionWithin(id uint64) bool {
	rt := c.runtime()
	if rt == nil || id == 0 {
		return false
	}
	if _, _, selected := rt.textSelectionBounds(); !selected {
		return false
	}
	for _, part := range rt.selectedTexts(rt.selection.scope) {
		for s := rt.states[part.ID]; s != nil; s = rt.states[s.parent] {
			if s.id == id {
				return true
			}
			if s.parent == 0 {
				break
			}
		}
	}
	return false
}

// TextSelection returns the window's current non-empty text selection
// across selectable text, if there is one.
func (c *Context) TextSelection() (TextSelection, bool) {
	rt := c.runtime()
	if rt == nil {
		return TextSelection{}, false
	}
	a, b, selected := rt.textSelectionBounds()
	if !selected {
		return TextSelection{}, false
	}
	scope := rt.selection.scope
	parts := rt.selectedTexts(scope)
	if len(parts) == 0 {
		return TextSelection{}, false
	}
	sel := TextSelection{Scope: scope, Parts: parts, Dragging: rt.selection.dragging, PointerX: rt.pointerX, PointerY: rt.pointerY, Unit: rt.selection.unit}
	if f := rt.states[rt.focused]; f != nil && rt.windowFocus() && f.textScope == scope {
		sel.Visible = true
	}
	first, last := rt.textPointIndex(a), rt.textPointIndex(b)
	var r Rect
	have := false
	add := func(q Rect) {
		if q.W <= 0 && q.H <= 0 {
			return
		}
		if !have {
			r, have = q, true
			return
		}
		x0, y0 := min(r.X, q.X), min(r.Y, q.Y)
		x1, y1 := max(r.X+r.W, q.X+q.W), max(r.Y+r.H, q.Y+q.H)
		r = Rect{x0, y0, x1 - x0, y1 - y0}
	}
	caret := func(s *state, at int) (Rect, bool) {
		ed := s.editor
		if ed == nil || ed.layout == nil {
			return Rect{}, false
		}
		x, y, h := ed.layout.CaretAt(text.CaretPosition{Index: ed.displayIndex(min(at, ed.buf.n))})
		return transformRect(s.world, Rect{s.x + ed.originX + x, s.y + ed.originY + y, 1, h}), true
	}
	for i := first; i <= last && i >= 0 && i < len(rt.texts); i++ {
		s := rt.texts[i]
		if s.textScope != scope || s.editor == nil {
			continue
		}
		from, to := 0, s.editor.buf.n
		if i == first {
			from = min(a.at, to)
		}
		if i == last {
			to = min(b.at, to)
		}
		p, ok1 := caret(s, from)
		q, ok2 := caret(s, to)
		if !ok1 || !ok2 {
			add(transformRect(s.world, Rect{s.x, s.y, s.w, s.h}))
			continue
		}
		if p.Y == q.Y {
			add(p)
			add(q)
			continue
		}
		// Across lines: the paragraph's width from the first line's top
		// to the last line's bottom.
		ed := s.editor
		box := transformRect(s.world, Rect{s.x + ed.originX, s.y, ed.layout.Width, s.h})
		add(Rect{box.X, p.Y, box.W, q.Y + q.H - p.Y})
	}
	sel.Rect = r
	return sel, true
}

// SelectText replaces the window's text selection with runes fromAt of
// paragraph fromID through toAt of paragraph toID, as a drag let go there
// would leave it. The IDs are SelectedText IDs, of paragraphs in one
// Selectable container. It reports whether they were.
func (c *Context) SelectText(fromID uint64, fromAt int, toID uint64, toAt int) bool {
	rt := c.runtime()
	if rt == nil {
		return false
	}
	a, b := rt.states[fromID], rt.states[toID]
	if a == nil || b == nil || a.editor == nil || b.editor == nil || a.textScope == 0 || a.textScope != b.textScope {
		return false
	}
	p := textPoint{fromID, min(max(fromAt, 0), a.editor.buf.n)}
	q := textPoint{toID, min(max(toAt, 0), b.editor.buf.n)}
	rt.selection = textSelection{scope: a.textScope, anchor: p, caret: q, start: [2]textPoint{p, q}}
	c.Invalidate()
	return true
}

// TextSelectionEnds is where the window's text selection starts and ends,
// as the Selectable container it is in and the elements holding its two
// ends (Element.ID), whichever comes first; zeros without one. An empty
// selection counts: a click leaves one, which Shift and the next click
// extend. A container building only what is in view builds these too, and
// what lies between them: a selection is dropped with the element an end
// is in, and copying takes the text that is there (alma patch).
func (c *Context) TextSelectionEnds() (scope, anchor, caret uint64) {
	rt := c.runtime()
	if rt == nil {
		return 0, 0, 0
	}
	s := &rt.selection
	return s.scope, s.anchor.id, s.caret.id
}

// ClearTextSelection drops the window's text selection.
func (c *Context) ClearTextSelection() {
	if rt := c.runtime(); rt != nil {
		rt.selection = textSelection{}
	}
}

// TextSelecting reports whether the pointer is down selecting text, and in
// which Selectable container, even while the selection is still empty (a
// press that has not moved yet).
func (c *Context) TextSelecting() (scope uint64, ok bool) {
	rt := c.runtime()
	if rt == nil || rt.pressed == nil || !rt.selection.dragging {
		return 0, false
	}
	return rt.selection.scope, true
}
