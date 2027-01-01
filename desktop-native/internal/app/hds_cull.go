package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// The Agents list builds the rows near its view only. MyGo builds and lays
// out the whole view in every frame that is not a repaint: each step of the
// pointer over the list, each frame of the ~20 a click fades and slides
// for. With a hundred agents in the list, building all their rows was a
// third of what such a frame cost, though thirty show (postmortem/430).
//
// A unit (a chat and the agents under it) well out of sight is an empty box
// of the height it had, as the chat's groups are (hdc_cull.go). It is built
// again as it nears the view, and once wherever it is when what sets its
// height changes: its children, their folds, a line of its split group.
//
// A place is known from the last frame, so it is only trusted down to the
// first unit this frame draws elsewhere than the last one did: what follows
// is built, and its places are known again in the frame after. Should
// something above the rows still pull an empty box into view (a section
// going away at once), painting it asks for the next frame.

// hdsCullMargin is how far out of sight a unit is still built (a variable
// for the tests, which compare with a list built whole).
var hdsCullMargin float32 = 240

type hdsCull struct {
	on    bool
	frame uint64
	// The part of the list built, from its content's top, which was at y0
	// in the window in the last frame.
	lo, hi, y0 float32
	// seq are the units in the order this frame draws them, last in the
	// last one's; same tells that they agree so far.
	seq, last []uint64
	same      bool
	retro     bool
	// shape is what set each unit's height when it was last built.
	shape map[uint64]uint64
	stubs int // the units this frame left empty
	seen  func(*ui.Painter, ui.Rect)
}

// hdsCullBegin starts a frame of the Agents list, before its rows; in is
// what holds them.
func (a *App) hdsCullBegin(c *ui.Context, in ui.Element) {
	s := &a.hds
	cu, sc := &s.cull, &s.navScroll
	if f := c.Frame(); f != cu.frame {
		cu.frame = f
		cu.seq, cu.last = cu.last[:0], cu.seq
	} else {
		// Built again before it is laid out (a click): the places are
		// still the last frame's.
		cu.seq = cu.seq[:0]
	}
	cu.same, cu.stubs = true, 0
	if cu.seen == nil {
		services := c.Services()
		cu.seen = func(*ui.Painter, ui.Rect) { services.Invalidate() }
	}
	if len(cu.shape) > 2*len(cu.last)+64 {
		clear(cu.shape)
	}
	if cu.shape == nil {
		cu.shape = map[uint64]uint64{}
	}
	h := sc.Bounds(c).H
	retro := w3On()
	// A search's rows, a row being dragged and a jump on its way build all,
	// and so does a screen reader's list.
	cu.on = h > 0 && !sc.Scrolling() && s.drag == nil && retro == cu.retro && !c.Accessible()
	cu.retro, cu.y0 = retro, in.LayoutBounds().Y
	top := min(sc.Y, sc.MaxY)
	cu.lo, cu.hi = top-hdsCullMargin, top+h+hdsCullMargin
}

// hdsCullEnd ends the list: rows drawn elsewhere (Alma's own sidebar) are
// built whole.
func (a *App) hdsCullEnd() { a.hds.cull.on = false }

// hdsCullUnit makes e, unit u's element, an empty box of the height it had
// when it is out of sight, and reports whether it did. where tells the
// places apart that list the same unit.
func (a *App) hdsCullUnit(e ui.Element, where string, sel hdsSel, u *hdsUnit, activeTab string) bool {
	s := &a.hds
	cu := &s.cull
	if cu.shape == nil {
		return false
	}
	host := ""
	if sel.Host != nil {
		host = sel.Host.ID
	}
	lead := u.Lead.RowID()
	id := hdsHashStr(hdsHashStr(hdsHashStr(hdsHash0, where), host), lead)
	i := len(cu.seq)
	cu.seq = append(cu.seq, id)
	if cu.same && (i >= len(cu.last) || cu.last[i] != id) {
		cu.same = false
	}
	if sel.Host != nil && u.Lead.Pane.ID != "" {
		// A Legion's commander has folds of its own (legion_nest.go).
		if ops := a.leadHub().legionOps; len(ops) > 0 {
			if _, ok := ops[leadHerdrRef(host, host != herdr.LocalHostID, u.Lead.Pane.ID)]; ok {
				return false
			}
		}
	}
	shape := a.hdsUnitShape(host, lead, u, activeTab)
	built, known := cu.shape[id]
	if cu.on && cu.same && known && built == shape &&
		len(a.ux3Side().ux3.next) >= 9 && // ⌘1–9 open the first rows wherever the list is (ux3_jump.go)
		!hdsUnitHas(u, activeTab) { // the highlight slides from the open chat's row
		if b := e.LayoutBounds(); b.H > 0 {
			if y := b.Y - cu.y0; y+b.H < cu.lo || y > cu.hi {
				e.Height(b.H).Draw(cu.seen)
				cu.stubs++
				a.ux3Unseen(host, u, activeTab)
				return true
			}
		}
	}
	if !known || built != shape {
		cu.shape[id] = shape
	}
	return false
}

// hdsUnitIn holds a unit's rows in its element. It comes and goes with
// them, so rows built again as they near the view are there at once: right
// in the unit's element, which stayed, the agents under the first would
// fade in as if they had just started, and fade out behind an empty box.
func hdsUnitIn(c *ui.Context) ui.Element { return ui.Column(c.Key("in")).Shrink(0) }

func hdsUnitHas(u *hdsUnit, tab string) bool {
	if tab == "" {
		return false
	}
	if u.Lead.RowID() == tab {
		return true
	}
	for i := range u.Kids {
		if u.Kids[i].RowID() == tab {
			return true
		}
	}
	return false
}

// FNV-1a.
const (
	hdsHash0   = 14695981039346656037
	hdsHashMul = 1099511628211
)

func hdsHashStr(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * hdsHashMul
	}
	return (h ^ 0xff) * hdsHashMul
}

// hdsUnitShape is what sets a unit's height: the rows it shows, and whether
// one has a second line.
func (a *App) hdsUnitShape(host, lead string, u *hdsUnit, activeTab string) uint64 {
	h := uint64(hdsHash0)
	str := func(s string) { h = hdsHashStr(h, s) }
	flag := func(b bool) {
		if b {
			h ^= 1
		}
		h *= hdsHashMul
	}
	split := host != "" && len(a.hdcSplit().trees) > 0
	row := func(cv *herdr.Conversation) {
		if split {
			flag(cv.Pane.ID != "" && cvSplitTreeOf(a.hdcSplit().trees, hdcSplitID(host, cv.Pane.ID)) != nil)
		}
		if a.hds.cull.retro { // a retro look keeps the subtitle
			flag(herdr.LatestTask(cv.Pane, cv.Title) != "")
		}
	}
	row(&u.Lead)
	if len(u.Kids) == 0 {
		return h
	}
	flag(a.hdsParentFolded(host, lead))
	flag(a.hds.kidsOpen[lead])
	for i := range u.Kids {
		k := &u.Kids[i]
		id := k.RowID()
		str(id)
		str(string(k.Pane.AgentStatus))
		flag(k.Unread)
		flag(id == activeTab) // shown though its parent is folded
		flag(a.lgFolded("hdsub:"+id, false))
		row(k)
	}
	return h
}
