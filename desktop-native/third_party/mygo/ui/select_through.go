package ui

// alma patch: copying what the pointer selects as it lets go, and elements
// within a paragraph that take clicks without keeping the text under them
// from being selected.

// CopyOnSelect sets whether text the pointer selects in a Selectable
// container is copied as the button is let go, as Copy copies it: a drag,
// a double or a triple click. Text selected with the keyboard, and what is
// selected in a text input, is not. A view sets it every build; it holds
// for its window.
func (c *Context) CopyOnSelect(on bool) {
	if rt := c.runtime(); rt != nil {
		rt.copyOnSelect = on
	}
}

// SelectThrough lets a selection of the paragraph's text start on an
// element within it that takes clicks: dragging over it, or a double
// click, selects as it does over the text around it, and only a press let
// go where it went down is a click. Without it, as for a link, a press on
// the element is the element's. It needs the paragraph to be in a
// Selectable container, and does nothing outside one.
func (_handle Element) SelectThrough() Element {
	_node := _handle.node()
	if _node == nil {
		return Element{}
	}
	_node.selectThrough = true
	return _handle
}

// DropClick has Clicked report no click for the rest of this build: the
// view took the one there was, and others that ask it leave it alone.
func (_handle Element) DropClick() {
	if _node := _handle.node(); _node != nil && _node.hasState() {
		_node.st.clicks = 0
	}
}

// pressThrough starts a selection where the primary button went down on an
// element that lets selections through, and reports whether it did.
func (rt *engine) pressThrough(target *state, x, y float32, mods Modifiers, clicks int) bool {
	rt.through = 0
	if !target.selectThrough || target.flags&flagDisabled != 0 {
		return false
	}
	p := rt.states[target.parent]
	for p != nil && p.textScope == 0 && p.parent != 0 && p.selectThrough {
		p = rt.states[p.parent]
	}
	if p == nil || p.textScope == 0 || !rt.pressTextSelection(p, x, y, mods, clicks) {
		return false
	}
	target.pressed = false // the paragraph has the press
	rt.through = target.id
	return true
}

// releaseThrough clicks the element a press went down on when the press
// selected nothing and is let go over it.
func (rt *engine) releaseThrough() {
	s := rt.states[rt.through]
	rt.through = 0
	if s == nil || rt.selection.unit > 1 || rt.selection.anchor != rt.selection.caret {
		return
	}
	if s.flags&flagDisabled == 0 && rt.contains(s, Rect{s.x, s.y, s.w, s.h}, rt.pointerX, rt.pointerY) {
		s.clicks++
		s.clickMods = s.pressMods
	}
}
