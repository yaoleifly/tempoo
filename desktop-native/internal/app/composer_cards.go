package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The composer toolbar's hover cards (Project, Tools & Skills, Reasoning,
// Aspect ratio, and the prompt-app editor's Tools and Reasoning) work as
// one menu bar, the way a Mac's menus do (X: @Xezn_w). Each card used to
// keep its own timers and play its own 220ms exit, so a pointer swept
// across the row left two or three cards stacked, one fading out over the
// next; one toggled on a click, one ignored it, one opened at once and
// the rest after 80ms. Now:
//
//   - at most one card is up: a card that opens takes the bar, and the one
//     it takes it from goes at once, with no exit played over it;
//   - a card opens once the pointer rests on its trigger (cmpCardOpenDelay,
//     cmpCardSwitchDelay once another is up), so a quick sweep across the
//     row opens nothing on the way;
//   - while the pointer heads from the open card's trigger toward the card
//     (the aim triangle), a sibling it crosses waits, for cmpCardAimHold at
//     most, before it takes over;
//   - a click on a trigger opens its card at once and never closes it (a
//     card is not pinned by a click: it closes cmpCardCloseDelay after the
//     pointer left trigger and card, or on Escape or a press outside);
//   - while a click menu holds the composer (More, the model picker, a
//     card opened from More), no hover card opens over it.
//
// The timers are frame times (c.Now, c.After), not real ones, so a Tester
// steps them.

const (
	cmpCardOpenDelay   = 90 * time.Millisecond  // rest on a trigger before its card opens
	cmpCardSwitchDelay = 60 * time.Millisecond  // rest on a sibling's trigger before it takes over
	cmpCardCloseDelay  = 120 * time.Millisecond // after the pointer left trigger and card
	cmpCardAimHold     = 220 * time.Millisecond // longest a sibling waits while the pointer aims at the open card
	cmpCardAimPad      = float32(12)            // the aim triangle's slack beyond the card's edge
)

// cmpCards is the bar: the hover cards it knows, the one that holds it,
// and the pointer's last point on that one's trigger, the aim triangle's
// apex.
type cmpCards struct {
	cards    []*cmpHover
	cur      *cmpHover
	exitX    float32
	exitY    float32
	haveExit bool
}

func (g *cmpCards) join(h *cmpHover) {
	for _, x := range g.cards {
		if x == h {
			return
		}
	}
	g.cards = append(g.cards, h)
}

// cut closes h at once, with no exit: another card takes its place.
func cmpCardCut(h *cmpHover) {
	h.open = false
	h.leftAt = time.Time{}
	h.pres = presence{}
	h.gen++
}

// take gives the bar to h: every other card goes at once. A card built
// earlier in this frame is already on screen, so h waits for the next
// frame rather than show over it.
func (g *cmpCards) take(c *ui.Context, h *cmpHover) {
	f := c.Frame()
	for _, x := range g.cards {
		if x != h && (x.open || x.pres.leaving) && x.drawn == f {
			h.waitFrame = f
		}
	}
	g.show(h)
}

// show opens h from outside a frame (a shortcut): it takes the bar as a
// hover does.
func (g *cmpCards) show(h *cmpHover) {
	for _, x := range g.cards {
		if x != h && (x.open || x.pres.leaving) {
			cmpCardCut(x)
		}
	}
	h.open, h.leftAt = true, time.Time{}
	h.gen++
	g.cur, g.haveExit = h, false
}

// cmpHeld reports whether a click menu holds the composer: More, the model
// picker, the goal card, the permission modes, or Tools & Skills opened from
// More.
func (a *App) cmpHeld() bool {
	return a.cmp.moreP.open || a.cmp.goalP.open || a.cmp.permP.open || a.cmp.modelOpen || (a.cmp.capsP.open && a.cmp.capsPinned)
}

// track runs a hover card for this frame: trig is its trigger, in whether
// the pointer is on the trigger or on the open card, click whether the
// trigger was clicked. It joins h to the bar.
func (h *cmpHover) track(a *App, c *ui.Context, trig ui.Element, in, click bool) {
	g := &a.cmp.cards
	g.join(h)
	h.hover = true
	now := c.Now()
	if in != h.want {
		h.want = in
		h.at = now
		h.leftAt = time.Time{}
		if !in {
			h.quiet = false // Escape's close lasts while the pointer stays
			if h.open {
				h.leftAt = now // what opened it by hand (⌘⇧E) stays until the pointer has been and gone
			}
		}
	}
	px, py, over := trig.PointerPosition()
	tb := trig.Bounds()
	px, py = px+tb.X, py+tb.Y
	if a.cmpHeld() {
		if h.open || h.pres.leaving {
			cmpCardCut(h)
		}
		return
	}
	if !in {
		if !h.open || h.leftAt.IsZero() {
			return
		}
		hold := cmpCardCloseDelay
		if g.cur == h && g.haveExit && cmpCardAims(g.exitX, g.exitY, px, py, h.rect) {
			hold = cmpCardAimHold // on its way to the card, across a sibling
		}
		if el := now.Sub(h.leftAt); el >= hold {
			h.open, h.leftAt = false, time.Time{}
			h.gen++
		} else {
			c.After(hold - el)
		}
		return
	}
	if h.open {
		if over && g.cur == h {
			g.exitX, g.exitY, g.haveExit = px, py, true
		}
		return
	}
	if click {
		h.quiet = false
		g.take(c, h)
		return
	}
	if h.quiet || !over {
		return
	}
	d := cmpCardOpenDelay
	if o := g.cur; o != nil && o != h && o.open {
		d = cmpCardSwitchDelay
		if g.haveExit && cmpCardAims(g.exitX, g.exitY, px, py, o.rect) {
			d = cmpCardAimHold
		}
	}
	if el := now.Sub(h.at); el >= d {
		g.take(c, h)
	} else {
		c.After(d - el)
	}
}

// cmpCardAims reports whether the pointer at (px, py), having left the
// open card's trigger at (ex, ey), is on its way to the card r: inside the
// triangle from (ex, ey) to the card's near edge, a little wider than the
// card, or on the card itself. The card opens over or under its trigger.
func cmpCardAims(ex, ey, px, py float32, r ui.Rect) bool {
	if r.W <= 0 || r.H <= 0 {
		return false
	}
	if px >= r.X && px <= r.X+r.W && py >= r.Y && py <= r.Y+r.H {
		return true
	}
	edge := r.Y + r.H // the card above: its bottom edge
	if r.Y >= ey {
		edge = r.Y // the card below: its top edge
	}
	return pointInTriangle(px, py, ex, ey, r.X-cmpCardAimPad, edge, r.X+r.W+cmpCardAimPad, edge)
}
