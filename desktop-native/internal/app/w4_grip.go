package app

// w4_grip.go: PromptInputTextarea's resize handle (resizable, the chat
// composer's default): h-1.5 cursor-ns-resize hover:bg-muted-foreground/10
// transition-colors duration-150 above the textarea, the tint cut to the
// form's rounded corners. Dragging up grows the textarea from its height
// (44 when it has none of its own) within [textareaMinHeight 64,
// textareaMaxHeight 280]; the height stays until an edit's resetHeight
// eases it back (sx_composer.go, whose fixed height it shares, as
// origin's one `height` state).

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w4GripMinH = 64
	w4GripMaxH = 280
)

type (
	w4GripKey     struct{}
	w4GripFadeKey struct{}
)

type w4GripState struct {
	dragging   bool
	key        string
	start, acc float32
	rect       ui.Rect // the handle's box, last frame (tests)
}

var w4Grips = map[*App]*w4GripState{}

// w4ComposerGrip builds the handle in place of the textarea's 4.875 top
// margin; true when it did (the caller then drops the margin). form is
// the card it lies in, radius the card's corners.
func (a *App) w4ComposerGrip(c *ui.Context, p *theme.Palette, key string, form ui.Element, radius float32) bool {
	if a.qwQuickChat() {
		return false
	}
	g := w4Grips[a]
	if g == nil {
		g = &w4GripState{}
		w4Grips[a] = g
	}
	h := ui.Box(c.Key(w4GripKey{})).FillWidth().Height(4.875).Shrink(0).Cursor(ui.CursorResizeNS)
	g.rect = h.Bounds()
	if _, dy, ok := h.Dragged(); ok {
		st := &a.cmp.sxEdit
		if !g.dragging || g.key != key {
			start := float32(sxResetToH)
			if st.key == key && st.phase == 2 {
				start = st.h
			}
			g.dragging, g.key, g.start, g.acc = true, key, start, 0
		}
		g.acc += dy
		// Dragging up (a negative dy) increases the height.
		nh := min(float32(w4GripMaxH), max(float32(w4GripMinH), g.start-g.acc))
		*st = sxCmpEdit{key: key, phase: 2, h: nh}
	} else if g.dragging && !h.Pressed() {
		g.dragging = false
	}
	shown := float32(0)
	if h.Hovered() || g.dragging {
		shown = 1
	}
	if shown = fadeValue(h, w4GripFadeKey{}, shown, 150*time.Millisecond); shown > 0 {
		w4GripTint(h, form.Bounds(), g.rect, radius, p.MutedForeground.Alpha(.1*shown))
	}
	return true
}

// w4GripTint paints the handle's tint inside the card's corners. The
// handle is as wide as the card and shorter than its corner's arc, so a
// plain background stuck out of both top corners, and a radius of the
// handle's own can be no larger than the handle is high: the tint is
// clipped to the card. With attachments above the handle the card's
// sides are straight there, and the clip cuts nothing.
func w4GripTint(h ui.Element, card, grip ui.Rect, radius float32, tint ui.Color) {
	border := float32(1)
	if w3On() { // no card round a retro field (w3Composer)
		border, radius = 0, 0
	}
	// Both boxes are the last frame's, so only their distance counts: the
	// card's top moves while the handle is dragged.
	above := max(grip.Y-card.Y-border, 0)
	h.Draw(func(pt *ui.Painter, r ui.Rect) {
		in := ui.Rect{X: r.X, Y: r.Y - above, W: r.W, H: max(card.H-2*border, r.H)}
		pt.Clip(in, max(radius-border, 0), func() { pt.Fill(r, tint, 0) })
	})
}
