package app

// framer-motion's `layout` for a list: when an item leaves the flow, the
// others glide from where they stood to their new place on SPRING instead
// of jumping there. mygo has no layout animation, and an element's new box
// is known only a frame late, so the move is predicted: an item's offset
// changes by the slots (size plus gap) of the items that left (or came)
// between it and the list's anchored edge, the start for a list that
// grows downward or rightward, the end for one that stands on its bottom
// (a card over the composer, whose top edge drops as it shrinks).

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

type (
	hdcFlipKey   struct{}
	hdcFlipMoveK struct{}
	hdcPopOutK   struct{}
)

// hdcFlipSpring is framer's SPRING {duration .35, bounce 0}.
var hdcFlipSpring = hdsFramerSpring(350*time.Millisecond, 0)

// hdcFlip is a list's layout animation, kept on its host.
type hdcFlip struct {
	prev  []string
	slot  map[string]float32
	delta map[string]float32
	// An added item that would push a kept one is first laid out of the
	// flow, unseen, for one frame (hold), so that its slot is known when
	// it goes in (held) and the items it pushes glide by it, as the older
	// page does (hdcOlderMeasure).
	hold, held map[string]bool
	added      map[string]bool
	keys       []string
	end        bool
	items      []hdcFlipEl
	c          *ui.Context
	inL, inR   float32
}

type hdcFlipEl struct {
	e   ui.Element
	key string
	x   bool
}

// hdcFlipOn starts this frame's layout animation of the list on host,
// whose items in flow are keys in order. end anchors the list at its end
// edge. Build each item with Item, then call Done.
func hdcFlipOn(c *ui.Context, host ui.Element, keys []string, end bool) *hdcFlip {
	fl := ui.Local(host, hdcFlipKey{}, func() hdcFlip {
		return hdcFlip{slot: map[string]float32{}, delta: map[string]float32{}, hold: map[string]bool{},
			held: map[string]bool{}, added: map[string]bool{}}
	})
	clear(fl.delta)
	clear(fl.added)
	fl.items = fl.items[:0]
	fl.c, fl.end, fl.inL, fl.inR = c, end, 0, 0
	fl.hold, fl.held = fl.held, fl.hold
	clear(fl.hold)
	was := make(map[string]bool, len(fl.prev))
	for _, k := range fl.prev {
		was[k] = true
	}
	// pushes: a kept item stands between the added one at i and the free
	// edge, so it moves when the added one goes in.
	pushes := func(i int) bool {
		if end {
			for _, k := range keys[:i] {
				if was[k] {
					return true
				}
			}
			return false
		}
		for _, k := range keys[i+1:] {
			if was[k] {
				return true
			}
		}
		return false
	}
	fl.keys = fl.keys[:0]
	for i, k := range keys {
		if !was[k] {
			if !fl.held[k] && len(fl.prev) > 0 && pushes(i) {
				fl.hold[k] = true
				continue
			}
			fl.added[k] = true
		}
		fl.keys = append(fl.keys, k)
	}
	if !hdcSameKeys(fl.prev, fl.keys) && len(fl.prev) > 0 {
		now := make(map[string]bool, len(keys))
		for _, k := range keys {
			now[k] = true
		}
		// The start-anchored list's items after a removed one move back
		// by its slot: they start that far ahead (+). The end-anchored
		// list's items before it move forward: they start that far back.
		acc := float32(0)
		walk := func(k string) {
			if !now[k] {
				acc += fl.slot[k]
				delete(fl.slot, k)
			} else if !fl.hold[k] {
				fl.delta[k] += fl.sign() * acc
			}
		}
		if end {
			for i := len(fl.prev) - 1; i >= 0; i-- {
				walk(fl.prev[i])
			}
		} else {
			for _, k := range fl.prev {
				walk(k)
			}
		}
	}
	for k := range fl.added {
		if len(fl.prev) == 0 {
			delete(fl.added, k) // the first items: nothing to move
		}
	}
	fl.prev = append(fl.prev[:0], fl.keys...)
	return fl
}

func (f *hdcFlip) sign() float32 {
	if f.end {
		return -1
	}
	return 1
}

func hdcSameKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Inset is the host's padding at the start and end of the cross axis: a
// held item is laid out as wide as one in the flow.
func (f *hdcFlip) Inset(l, r float32) *hdcFlip {
	f.inL, f.inR = l, r
	return f
}

// Held reports whether the item under key is laid out of sight this
// frame, to be measured: its own entrance waits for the next.
func (f *hdcFlip) Held(key string) bool { return f.hold[key] }

// Item measures the item e under key (its slot is its size along the axis
// plus gap); Done glides it along x or y from where it stood to its place.
// A held item is laid out of the flow, unseen.
func (f *hdcFlip) Item(e ui.Element, key string, x bool, gap float32) {
	if f.hold[key] {
		e.Absolute().Left(f.inL).Top(0).Opacity(0).IgnoreInput(true)
		if !x {
			e.Right(f.inR)
		}
		f.c.AnimationFrame() // it goes in the next frame
		return
	}
	if b := e.LayoutBounds(); b.W > 0 || b.H > 0 {
		s := b.H
		if x {
			s = b.W
		}
		f.slot[key] = s + gap
	}
	f.items = append(f.items, hdcFlipEl{e, key, x})
}

// Done moves the items: by the slots of those that left, and of those
// that came, now measured, between each and the anchored edge.
func (f *hdcFlip) Done() {
	if len(f.added) > 0 {
		acc := float32(0)
		walk := func(k string) {
			if f.added[k] {
				acc += f.slot[k]
			} else {
				f.delta[k] -= f.sign() * acc
			}
		}
		if f.end {
			for i := len(f.keys) - 1; i >= 0; i-- {
				walk(f.keys[i])
			}
		} else {
			for _, k := range f.keys {
				walk(k)
			}
		}
	}
	for _, it := range f.items {
		e := it.e
		v := e.Spring(hdcFlipMoveK{}, 0, hdcFlipSpring)
		if d := f.delta[it.key]; d != 0 {
			e.Jump(hdcFlipMoveK{}, v+d)
			v = e.Spring(hdcFlipMoveK{}, 0, hdcFlipSpring)
		}
		if v != 0 {
			if it.x {
				e.Translate(v, 0)
			} else {
				e.Translate(0, v)
			}
		}
	}
}

// hdcPopOut is popLayout's leaving item: out of the flow at once, laid
// over where it stood (frozen at its last box in host) while it exits.
func hdcPopOut(e, host ui.Element, leaving bool) {
	type popAt struct {
		x, y, w, h float32
		ok         bool
	}
	at := ui.Local(e, hdcPopOutK{}, func() popAt { return popAt{} })
	if !leaving {
		at.ok = false
		return
	}
	if !at.ok {
		b, h := e.LayoutBounds(), host.LayoutBounds()
		if b.W <= 0 && b.H <= 0 {
			return
		}
		at.x, at.y, at.w, at.h, at.ok = b.X-h.X, b.Y-h.Y, b.W, b.H, true
	}
	// Its box, too: out of the flow it would shrink to its content.
	e.Absolute().Left(at.x).Top(at.y).Width(at.w).Height(at.h)
}

// hdcOlderHold is how many leading groups of an older page that just came
// stay out of the flow this frame, to be measured out of sight: those
// before the group that was first. When the old first item folded into an
// older steps group, that group is held too (cut is where the old first
// item is in it, > 0): the old first group stands in for it in the flow,
// built from the items it had, so nothing on screen moves this frame.
func hdcOlderHold(c *ui.Context, ps *hdcPaneSt, groups [][]herdr.ChatItem, first string) (hold, cut int) {
	if ps.anchor == nil {
		return 0, 0
	}
	f := c.Frame()
	prev := ps.firstID
	if ps.oldHold > 0 {
		// If MyGo runs a second build pass in the same frame before layout
		// measures hdc-older-measure, keep holding the same leading groups.
		if f == 0 || f != ps.oldHoldFrame || ps.oldHoldPrev == "" {
			return 0, 0
		}
		prev = ps.oldHoldPrev
	} else if prev == "" || first == prev {
		return 0, 0
	}
	for i, g := range groups {
		for j := range g {
			if g[j].ID == prev {
				if ps.oldHold == 0 {
					ps.oldHoldPrev = prev
				}
				return i, j
			}
		}
	}
	return 0, 0
}

// hdcOlderMeasure lays the held groups out of sight at the transcript's
// width; the frame after, they go in and the scroll moves by their height
// (and the gap after them, less "Load earlier" if it went; less the stand-in
// they replace, standH, when the last one was cut), in the same frame, as
// the browser's scroll anchoring keeps the reader's place. It returns true on
// the frame the measured groups enter the flow and shift the scroll offset.
func hdcOlderMeasure(c *ui.Context, ps *hdcPaneSt, held [][]herdr.ChatItem, render func([]herdr.ChatItem), hasOlder bool, left, right, contentW float32) bool {
	m := ui.Column(c.Key("hdc-older-measure")).Absolute().Top(0).Left(left).Gap(chatBlock).LineHeight(1.4).Opacity(0).IgnoreInput(true)
	if contentW > 0 {
		m.Width(contentW)
	} else {
		m.Right(right)
	}
	f := c.Frame()
	if ps.oldHold > 0 && len(held) == 0 && (f == 0 || f != ps.oldHoldFrame) {
		d := m.LayoutBounds().H + chatBlock
		if ps.oldStandH > 0 {
			d -= ps.oldStandH + chatBlock
		}
		if !hasOlder {
			d -= 22.75 + chatBlock
		}
		ps.scroll.Y = max(0, ps.scroll.Y+d)
		ps.anchor, ps.oldHold, ps.oldHoldFrame, ps.oldHoldPrev, ps.oldStandH = nil, 0, 0, "", 0
		return true
	}
	if len(held) == 0 {
		return false
	}
	ps.oldHold = len(held)
	ps.oldHoldFrame = f
	c.Invalidate() // the next frame inserts the measured groups into the flow
	m.Children(func() {
		for _, g := range held {
			render(g)
		}
	})
	return false
}

