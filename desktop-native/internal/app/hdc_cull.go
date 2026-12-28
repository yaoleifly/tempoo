package app

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// MyGo builds, lays out and commits the whole view every frame, and the
// chat builds every group of its window (hdc_window.go), up to 240 items,
// Markdown and all. A keystroke in the composer changed nothing in them and
// still rebuilt them all, twice (the edit asks for a second build pass):
// at 150 turns typing took 60–75 ms a key, locally or from another Mac
// alike, and grew with the session (X: @9Xiaorun80689). A group well out of
// sight, a viewport or more above or below it, is now an empty box of the
// height it had (hdcCullStub), as a list builds only the rows it shows; it
// is built again as the reader nears it.
//
// What a group shows does not change while it is out of sight, but for the
// things it is never stood in for during: a reply being written or that
// came in moments ago, a group holding the text selection, and any frame
// the view or the window moves far at once (a jump's glide, an older page
// put above, the window's start moving, find or a cite reaching an item).
// Heights are kept for one width and theme; another builds everything once.

// hdcCullKey is what the heights kept were laid out for.
type hdcCullKey struct {
	w     float32
	base  *markdown.Theme
	gen   int
	retro string
}

// hdcCull is the chat's culling in this frame.
type hdcCull struct {
	key hdcCullKey
	// first is the window's first item in the last frame: the groups'
	// places are from that frame, of no use once something went above.
	first string
	on    bool
	// rowsY is the rows' top on screen in the last frame; lo and hi, the
	// part of the rows built in this one, from their top.
	rowsY, lo, hi float32
	sel           ui.Rect
	hasSel        bool
	// imgs are the images of each group, as it was last built: a group
	// stood in for keeps its pictures in the lightbox's pages.
	imgs map[string][]string
}

// hdcCullMargin is how far out of sight a group is still built, at least.
const hdcCullMargin = 400

// hdcCullBegin decides whether this frame stands in for the groups out of
// sight; rows is the column of the rows, contentW its inner content width
// (held constant during sidebar/panel slides so culling stays active),
// first the window's first item, still that no older page is being put above.
func (a *App) hdcCullBegin(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, rows ui.Element, contentW float32, first string, still bool) {
	cu := &ps.cull
	sc := &ps.scroll
	rb := rows.LayoutBounds()
	wKey := contentW
	if wKey <= 0 {
		wKey = rb.W
	}
	wKey = float32(math.Round(float64(wKey*4))) / 4
	md := a.hdcMarkdown(p)
	key := hdcCullKey{w: wKey, base: md.base, gen: md.gen, retro: md.retro}
	view := sc.Bounds(c)
	cu.on = still && key == cu.key && first == cu.first && rb.W > 0 && wKey > 0 && view.H > 0 &&
		!sc.Scrolling() && ps.anchor == nil && ps.oldHold == 0 && len(a.hdcWinTargets(ps)) == 0
	cu.key, cu.first = key, first
	if !cu.on {
		return
	}
	top := min(sc.Y, sc.MaxY)
	m := max(view.H, hdcCullMargin) + float32(math.Abs(float64(sc.Lag()))) // on its way to the end (FollowAnimation)
	cu.rowsY, cu.lo, cu.hi = rb.Y, top-m, top+view.H+m
	ts, ok := c.TextSelection()
	cu.sel, cu.hasSel = ts.Rect, ok
}

// hdcCullStub makes e, group g's element, an empty box of the height it
// had when the group is far out of sight, and reports whether it did.
func hdcCullStub(ps *hdcPaneSt, g []herdr.ChatItem, e ui.Element) bool {
	cu := &ps.cull
	if !cu.on {
		return false
	}
	b := e.LayoutBounds()
	if b.H <= 0 {
		return false
	}
	if y := b.Y - cu.rowsY; y+b.H >= cu.lo && y <= cu.hi {
		return false
	}
	if cu.hasSel && b.Y < cu.sel.Y+cu.sel.H && cu.sel.Y < b.Y+b.H {
		return false
	}
	if hdcCullLive(ps, g) {
		return false
	}
	e.Height(b.H)
	for i := range g {
		delete(ps.citeRects, g[i].ID) // hdc_cite.go: no reply under a selection here
	}
	ps.imgNow = append(ps.imgNow, cu.imgs[g[0].ID]...)
	return true
}

// hdcCullLive tells a group still moving on its own: a reply being
// written, or one that came in moments ago and rises or reveals.
func hdcCullLive(ps *hdcPaneSt, g []herdr.ChatItem) bool {
	if at, ok := ps.arrivedAt[g[0].ID]; ok && time.Since(at) < 2*hdcRevealFor {
		return true
	}
	for i := range g {
		if g[i].Streaming {
			return true
		}
		if _, ok := ps.streamedAt[g[i].ID]; ok {
			return true
		}
	}
	return false
}

// hdcCullBuilt keeps the images group id built, from imgNow[from:].
func hdcCullBuilt(ps *hdcPaneSt, id string, from int) {
	cu := &ps.cull
	if len(ps.imgNow) > from {
		if cu.imgs == nil || len(cu.imgs) > 2048 {
			cu.imgs = map[string][]string{}
		}
		cu.imgs[id] = append(cu.imgs[id][:0], ps.imgNow[from:]...)
	} else if _, ok := cu.imgs[id]; ok {
		delete(cu.imgs, id)
	}
}
