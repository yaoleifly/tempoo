package ui

// PointerHeld reports whether the primary button is still down since a
// press in the window, wherever that was. An element stops telling (Pressed,
// Dragged) once a frame does not build it, or builds it elsewhere: what an
// app draws at the pointer for a drag that began on a list's row asks this,
// and so ends with the button, not with the row. The release of such a
// press gets a frame too.
func (c *Context) PointerHeld() bool {
	rt := c.runtime()
	return rt != nil && rt.buttonHeld
}
