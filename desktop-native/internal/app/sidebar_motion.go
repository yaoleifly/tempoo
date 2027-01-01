package app

import (
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The sidebar's motion, as Sidebar.tsx and ProjectSidebar.tsx play it:
//
//   - a deleted row lifts away in smoke (handleThreadDelete's Web
//     Animation, MESSAGE_SMOKE_DURATION_MS); a row that leaves the list
//     otherwise stays in place, inert, for as long (markThreadDeleting's
//     snapshot), then goes;
//   - the rows of a project expanded play a staggered entrance, and those
//     of one collapsing a staggered exit before they leave the list;
//   - the lists fade under their edges while there is more to scroll;
//   - the thread the server focuses (thread_focus) sweeps a highlight
//     across its row for a second (.fleeting.highlight), a ring in GTD.
//
// Everything runs on the frame's clock (Context.Now), from sbMotionTick.

const (
	sbSmokeDur      = 750 * time.Millisecond // MESSAGE_SMOKE_DURATION_MS
	sbCollapseExit  = 260 * time.Millisecond // PROJECT_COLLAPSE_EXIT_MS
	sbEnterWindow   = 450 * time.Millisecond // isEntering's Date.now() - at < 450
	sbEnterDur      = 220 * time.Millisecond
	sbExitDur       = 160 * time.Millisecond
	sbHighlightDur  = time.Second
	// A project just added: long enough to be found after the folder dialog.
	sbProjHighlightDur = 1800 * time.Millisecond
	sbSimpleFadeH   = 32.5 // h-10
	sbProjFadeH     = 26   // h-8
	sbSimpleFadeDur = 200 * time.Millisecond
	sbProjFadeDur   = 300 * time.Millisecond
)

var (
	sbEaseCSS   = ui.CubicBezier(0.25, 0.1, 0.25, 1) // ease
	sbEaseEnter = ui.CubicBezier(0.25, 1, 0.5, 1)
	sbEaseExit  = ui.CubicBezier(0.4, 0, 1, 1)
)

// sbGhost is a row that left the list, drawn where it was until its time
// is up.
type sbGhost struct {
	t     api.Thread
	index int       // its place in the list it left
	at    time.Time // zero until a frame stamps it
	smoke bool      // deleted here: it lifts away
}

type sbMotion struct {
	now time.Time // the frame's time, as sbMotionTick last saw it

	built  bool
	prev   []api.Thread // the visible threads, as the last rebuild saw them
	scope  string       // the project scope prev was listed under (ux39ScopeKey)
	ghosts []sbGhost
	smoked map[string]bool // deleted here: out of the list at once
	defer_ []string        // active threads deleted here, removed when their smoke ends
	delQ   []string        // deletes asked mid-build, started next frame
	gver   int
	rows   []int // Simple's rows: vis with the ghosts in place
	rowsK  sbVisKey
	shown  []int // the rows the Simple list was built with
	src    []int // the project build's threads: vis and the ghosts

	simpleScroll, projScroll, gtdScroll, smartScroll ui.ScrollState
	mode                                string // the mode the lists were last built for

	hl   string // the highlighted thread
	hlAt time.Time
	// hlProj is the project whose header is lit since hlProjAt, just added
	// (sb_reveal.go).
	hlProj   string
	hlProjAt time.Time

	openID  string // the project just expanded
	openAt  time.Time
	closeID string // the project collapsing
	closeAt time.Time

	x sbmoState // sidebar_sbmo.go: folds, the batch stagger, the pinned header
}

// sbMotionTick stamps and expires what runs on the clock; the sidebar
// calls it first thing each frame.
func (a *App) sbMotionTick(c *ui.Context) {
	mo := &a.sb.mo
	now := c.Now()
	mo.now = now
	if mo.mode != a.sidebarMode {
		// Each mode is its own component in the renderer: switching
		// mounts the new list at its top.
		mo.mode = a.sidebarMode
		mo.simpleScroll.Y, mo.projScroll.Y, mo.gtdScroll.Y, mo.smartScroll.Y = 0, 0, 0, 0
		a.threadList.ScrollTo(0, ui.Start)
		a.sb.projList.ScrollTo(0, ui.Start)
		a.sb.gtdList.ScrollTo(0, ui.Start)
		a.sb.smart.list.ScrollTo(0, ui.Start)
	}
	if len(mo.delQ) > 0 {
		q := mo.delQ
		mo.delQ = nil
		for _, id := range q {
			a.sbDeleteRowNow(id)
		}
	}
	a.sbFlushFreshGone(c)
	var wake time.Duration
	soon := func(d time.Duration) {
		if d > 0 && (wake == 0 || d < wake) {
			wake = d
		}
	}
	if len(mo.ghosts) > 0 {
		kept := mo.ghosts[:0]
		for _, g := range mo.ghosts {
			if g.at.IsZero() {
				g.at = now
			}
			if left := a.sbmoGhostLife(&g) - now.Sub(g.at); left > 0 {
				kept = append(kept, g)
				soon(left)
				continue
			}
			if i := slices.Index(mo.defer_, g.t.ID); i >= 0 {
				mo.defer_ = slices.Delete(mo.defer_, i, i+1)
				if a.threadByID(g.t.ID) != nil {
					a.deleteThread(g.t.ID)
				}
			}
		}
		if len(kept) != len(mo.ghosts) {
			clear(mo.ghosts[len(kept):])
			mo.ghosts = kept
			mo.gver++
			a.sbForgetSmoked()
		}
	}
	if mo.hl != "" {
		if mo.hlAt.IsZero() {
			mo.hlAt = now
		}
		if left := sbHighlightDur - now.Sub(mo.hlAt); left > 0 {
			soon(left)
		} else {
			mo.hl = ""
		}
	}
	if mo.hlProj != "" {
		if mo.hlProjAt.IsZero() {
			mo.hlProjAt = now
		}
		if left := sbProjHighlightDur - now.Sub(mo.hlProjAt); left > 0 {
			soon(left)
		} else {
			mo.hlProj = ""
		}
	}
	if mo.openID != "" {
		if mo.openAt.IsZero() {
			mo.openAt = now
		}
		if left := sbEnterWindow - now.Sub(mo.openAt); left > 0 {
			soon(left)
		} else {
			mo.openID = ""
		}
	}
	if mo.closeID != "" {
		if mo.closeAt.IsZero() {
			mo.closeAt = now
		}
		if left := sbCollapseExit - now.Sub(mo.closeAt); left > 0 {
			soon(left)
		} else {
			a.sbCommitCollapse()
		}
	}
	a.sbmoTick(c, now)
	if wake > 0 {
		c.After(wake)
	}
}

// sbForgetSmoked drops the deleted ids that left both the threads and
// the ghosts.
func (a *App) sbForgetSmoked() {
	mo := &a.sb.mo
	for id := range mo.smoked {
		if a.threadByID(id) == nil && !mo.hasGhost(id) {
			delete(mo.smoked, id)
		}
	}
}

func (mo *sbMotion) hasGhost(id string) bool {
	for i := range mo.ghosts {
		if mo.ghosts[i].t.ID == id {
			return true
		}
	}
	return false
}

// sbMotionDiff follows the visible list from the last rebuild to vis:
// the rows that left become ghosts, those back drop theirs, and a new
// row that is the current thread is focused (thread_focus).
func (a *App) sbMotionDiff(vis []int) {
	mo := &a.sb.mo
	if !a.threadsReady {
		return
	}
	snap := func() {
		mo.prev = mo.prev[:0]
		for _, ti := range vis {
			mo.prev = append(mo.prev, a.threads[ti])
		}
	}
	if !mo.built {
		mo.built, mo.scope = true, a.ux39ScopeKey()
		snap()
		return
	}
	if k := a.ux39ScopeKey(); k != mo.scope {
		// Another workspace or project filter is a new list, not the old
		// one's rows leaving: they went at once instead of fading and
		// folding for 320ms over the new rows (Discord: Sloan, 切换工作区
		// 延迟显示项目).
		mo.scope = k
		kept := mo.ghosts[:0]
		for _, g := range mo.ghosts {
			if g.smoke {
				kept = append(kept, g)
			}
		}
		clear(mo.ghosts[len(kept):])
		mo.ghosts = kept
		mo.gver++
		snap()
		return
	}
	cur := make(map[string]struct{}, len(vis))
	for _, ti := range vis {
		cur[a.threads[ti].ID] = struct{}{}
	}
	changed := false
	kept := mo.ghosts[:0]
	for _, g := range mo.ghosts {
		if _, back := cur[g.t.ID]; back && !g.smoke {
			changed = true
			continue
		}
		kept = append(kept, g)
	}
	clear(mo.ghosts[len(kept):])
	mo.ghosts = kept
	was := make(map[string]struct{}, len(mo.prev))
	for i := range mo.prev {
		t := &mo.prev[i]
		was[t.ID] = struct{}{}
		if _, ok := cur[t.ID]; ok || mo.smoked[t.ID] || mo.hasGhost(t.ID) {
			continue
		}
		if a.persThread(t.ID) || a.sbBotCardThread(t.ID) {
			// It belongs to Alma's card or Bots/Rooms above the list, not a
			// chat that was removed.
			continue
		}
		mo.ghosts = append(mo.ghosts, sbGhost{t: *t, index: i, at: mo.now})
		changed = true
	}
	if a.current != "" {
		if _, ok := cur[a.current]; ok {
			if _, old := was[a.current]; !old {
				a.sbFocusThread(a.current)
			}
		}
	}
	if changed {
		mo.gver++
	}
	a.sbmoDiff(vis)
	snap()
}

// sbThread is the thread of an index the rows carry: into a.threads, or
// past its end into the ghosts.
func (a *App) sbThread(ti int) *api.Thread {
	if ti < len(a.threads) {
		return &a.threads[ti]
	}
	if k := ti - len(a.threads); k < len(a.sb.mo.ghosts) {
		return &a.sb.mo.ghosts[k].t
	}
	return nil
}

// sbGhostAt is the ghost of a row's index, nil for a live thread.
func (a *App) sbGhostAt(ti int) *sbGhost {
	if k := ti - len(a.threads); ti >= len(a.threads) && k < len(a.sb.mo.ghosts) {
		return &a.sb.mo.ghosts[k]
	}
	return nil
}

// sbRows is the Simple list's rows: the visible threads, with the ghosts
// back at their places (renderedThreads).
func (a *App) sbRows() []int {
	vis := a.sbVisible()
	mo := &a.sb.mo
	if len(mo.ghosts) == 0 {
		return vis
	}
	if mo.rowsK == a.sb.visKey && mo.rows != nil {
		return mo.rows
	}
	mo.rowsK = a.sb.visKey
	rows := append(mo.rows[:0], vis...)
	order := make([]int, len(mo.ghosts))
	for k := range order {
		order[k] = k
	}
	slices.SortStableFunc(order, func(x, y int) int { return mo.ghosts[x].index - mo.ghosts[y].index })
	for _, k := range order {
		rows = slices.Insert(rows, min(mo.ghosts[k].index, len(rows)), len(a.threads)+k)
	}
	mo.rows = rows
	return rows
}

// sbProjSources is what the project build groups: the visible threads
// and the ghosts, which sort into their groups as the live ones do.
func (a *App) sbProjSources() []int {
	mo := &a.sb.mo
	vis := a.sbVisible()
	if len(mo.ghosts) == 0 {
		return vis
	}
	mo.src = append(mo.src[:0], vis...)
	for k := range mo.ghosts {
		mo.src = append(mo.src, len(a.threads)+k)
	}
	return mo.src
}

// sbDeleteRow is handleThreadDelete: the row lifts away in smoke while
// the delete goes out. The open thread stays open until the smoke ends
// (the renderer navigates home then), so it is removed only then.
//
// It is asked from inside the list's build (the row's button, the confirm
// dialog), where taking the thread out would shift the rows still to be
// built under their keys, so it starts at the top of the next frame.
func (a *App) sbDeleteRow(id string) {
	a.ux21OwnMove() // the rows under it close up (ux21_shift.go)
	a.sb.mo.delQ = append(a.sb.mo.delQ, id)
	a.update(func() {}) // wake the next frame
}

func (a *App) sbDeleteRowNow(id string) {
	mo := &a.sb.mo
	t := a.threadByID(id)
	if t == nil {
		a.deleteThread(id)
		return
	}
	idx := slices.IndexFunc(mo.prev, func(p api.Thread) bool { return p.ID == id })
	if idx < 0 {
		idx = len(mo.prev)
	}
	if i := slices.IndexFunc(mo.ghosts, func(g sbGhost) bool { return g.t.ID == id }); i >= 0 {
		mo.ghosts = slices.Delete(mo.ghosts, i, i+1)
	}
	// A batch delete holds still (sx_sidebar.go).
	static := sxTakeStatic(mo, id)
	mo.ghosts = append(mo.ghosts, sbGhost{t: *t, index: idx, at: mo.now, smoke: !static}) // this frame starts it
	if mo.smoked == nil {
		mo.smoked = map[string]bool{}
	}
	mo.smoked[id] = true
	mo.gver++
	if a.current == id && !static {
		mo.defer_ = append(mo.defer_, id)
	} else {
		a.deleteThread(id)
	}
	a.sbTouch()
}

// sbGhostRow draws a ghost's row, inert: in smoke, lifting 20 DIPs while
// it grows 10%, blurs to 8 and fades.
func (a *App) sbGhostRow(c *ui.Context, g *sbGhost, row func()) {
	b := ui.Box(c.Key(sbGhostKey{g.t.ID})).IgnoreInput(true)
	if g.smoke {
		el := float32(0)
		if !g.at.IsZero() {
			el = float32(c.Now().Sub(g.at)-a.sbmoDelay(g.t.ID)) / float32(sbSmokeDur)
		}
		k := sbEaseCSS(min(max(el, 0), 1))
		b.Opacity(1-k).TransformOrigin(0.5, 0.5).Scale(1+0.1*k, 1+0.1*k).Translate(0, -20*k)
		if k > 0 {
			b.Blur(8 * k)
		}
		if k < 1 {
			c.AnimationFrame()
		}
	}
	b.Children(row)
}

type sbGhostKey struct{ id string }

// sbProjToggle collapses or expands a group, saved in
// ui.projectSidebarSections ({id: true} = collapsed). Expanding is at
// once, its rows entering staggered; collapsing plays the rows' exit
// first and takes them out after it. Clicking the collapsing group again
// cancels the collapse; another group's click finishes it at once.
func (a *App) sbProjToggle(id string) {
	s := &a.sb
	mo := &s.mo
	if mo.closeID == id {
		mo.closeID = ""
		s.proj.rev++
		return
	}
	if mo.closeID != "" {
		a.sbCommitCollapse()
	}
	if s.projCollapsed[id] {
		delete(s.projCollapsed, id)
		mo.openID, mo.openAt = id, mo.now
		a.sbSaveCollapsed()
		return
	}
	if mo.openID == id {
		mo.openID = ""
	}
	mo.closeID, mo.closeAt = id, mo.now
	s.proj.rev++
}

// sbCommitCollapse takes the collapsing group's rows out.
func (a *App) sbCommitCollapse() {
	mo := &a.sb.mo
	id := mo.closeID
	if id == "" {
		return
	}
	mo.closeID = ""
	a.sb.projCollapsed[id] = true
	a.sbSaveCollapsed()
}

func (a *App) sbSaveCollapsed() {
	s := &a.sb
	s.proj.rev++
	m := make(map[string]any, len(s.projCollapsed))
	a.n1SectionsAsFalse(m) // n1: expanded saved as false (deep merge)
	for k := range s.projCollapsed {
		m[k] = true
	}
	a.sbSaveUI(map[string]any{"projectSidebarSections": m})
}

// sbProjMotion plays a project item's entrance or exit on its box:
// project-row-enter (rows only, 18ms apart up to 12) and project-row-exit
// (rows 12ms apart up to 8; the fold and the empty line at once).
func (a *App) sbProjMotion(c *ui.Context, e ui.Element, it *sbProjItem, gid string) {
	mo := &a.sb.mo
	now := c.Now()
	if t := a.sbThread(it.ti); it.kind == sbPKRow && t != nil && a.current != "" && t.ID == a.current {
		return // the open chat stays under its shut project (sbProjBuild)
	}
	switch {
	case mo.closeID != "" && mo.closeID == gid:
		var d time.Duration
		if it.kind == sbPKRow {
			d = time.Duration(min(it.idx, 8)) * 12 * time.Millisecond
		}
		k := float32(0)
		if !mo.closeAt.IsZero() {
			k = sbEaseExit(min(max(float32(now.Sub(mo.closeAt)-d)/float32(sbExitDur), 0), 1))
		}
		e.Opacity(1-k).Translate(0, -5*k)
		c.AnimationFrame()
	case mo.openID != "" && mo.openID == gid && it.kind == sbPKRow:
		if mo.openAt.IsZero() {
			e.Opacity(0)
			c.AnimationFrame()
			return
		}
		el := now.Sub(mo.openAt) - time.Duration(min(it.idx, 12))*18*time.Millisecond
		if el >= sbEnterDur {
			return
		}
		k := sbEaseEnter(min(max(float32(el)/float32(sbEnterDur), 0), 1))
		e.Opacity(k).Translate(0, -5*(1-k))
		c.AnimationFrame()
	}
}

// sbScrollFades are the gradient indicators over a list's edges: from
// the background (the sidebar's in dark) to transparent, shown while the
// list scrolls further that way.
func sbScrollFades(c *ui.Context, p *theme.Palette, s *ui.ScrollState, h, op float32, d time.Duration) {
	bg := p.Background
	if p.Dark {
		bg = p.Sidebar
	}
	fade := func(key string, top, on bool) {
		e := ui.Box(c.Key(key)).Absolute().Left(0).Right(0).Height(h).PassThrough().IgnoreInput(true)
		if top {
			e.Top(0).LinearGradient(ui.LinearGradient{From: bg, To: bg.Alpha(0), Angle: 180, Oklab: true})
		} else {
			e.Bottom(0).LinearGradient(ui.LinearGradient{From: bg, To: bg.Alpha(0), Angle: 0, Oklab: true})
		}
		o := float32(0)
		if on {
			o = op
		}
		e.Opacity(fadeValue(e, sbHoverKey{}, o, d))
	}
	fade("sbFadeTop", true, s.Y > 0)
	fade("sbFadeBottom", false, s.Y < s.MaxY-1)
}

// sbFocusThread is thread_focus: the row sweeps its highlight for a
// second, and in GTD the thread's status section opens.
func (a *App) sbFocusThread(id string) {
	mo := &a.sb.mo
	mo.hl, mo.hlAt = id, time.Time{} // the next frame starts it
	if t := a.threadByID(id); t != nil && a.sidebarMode == "gtd" {
		sec := "status-" + sbThreadMeta(t).GtdStatus
		if !a.sbGtdOpen(sec) {
			a.sbGtdToggle(sec)
		}
	}
}

// The .fleeting mask: linear-gradient(60deg, black 25%, rgba(0,0,0,.2)
// 50%, black 75%), 400% wide, its position eased from 100% to 0% over
// the second. P is that position.
const sbFleetSrc = `package main

var P float

func ColorEffect(pos vec2, color vec4) vec4 {
	s := rectSize()
	x := pos.x + 3*s.x*P
	t := ((x-2*s.x)*0.8660254-(pos.y-s.y/2)*0.5)/(4*s.x*0.8660254+s.y*0.5) + 0.5
	a := 1.0
	if t > 0.25 && t <= 0.5 {
		a = 1 - 0.8*(t-0.25)/0.25
	} else if t > 0.5 && t < 0.75 {
		a = 0.2 + 0.8*(t-0.5)/0.25
	}
	return color * a
}
`

var sbFleet = sync.OnceValues(func() (*shader.Shader, *shader.Values) {
	s := shader.MustCompile(sbFleetSrc)
	return s, s.NewValues()
})

var sbFleetP = sync.OnceValue(func() shader.Uniform {
	s, _ := sbFleet()
	return s.Uniform("P")
})

// sbFleeting sweeps the highlight over the row of the focused thread.
func (a *App) sbFleeting(c *ui.Context, e ui.Element, id string) {
	mo := &a.sb.mo
	if mo.hl != id || id == "" {
		return
	}
	el := float32(0)
	if !mo.hlAt.IsZero() {
		el = float32(c.Now().Sub(mo.hlAt)) / float32(sbHighlightDur)
	}
	if el >= 1 {
		return
	}
	s, v := sbFleet()
	v.Float(sbFleetP(), 1-sbEaseCSS(max(el, 0)))
	e.Effect(s.Effect(shader.Options{Values: v}))
	c.AnimationFrame()
}

// GTD's sticky header: the last section or collapsible header scrolled
// past the top, and how far the approaching next header pushes it up.
func (a *App) sbGtdStickyState() (idx int, push float32) {
	s := &a.sb
	y := s.mo.gtdScroll.Y
	if s.gtdLead > 0 {
		y -= s.gtdLeadH
	}
	if y <= 0 {
		return -1, 0
	}
	last := -1
	var lastH float32
	cum := float32(0)
	for i := range s.gtdItems {
		it := &s.gtdItems[i]
		h := sbGtdItemH(it)
		if it.kind == sbGKRow && it.ti < len(a.threads) && a.sbExtraOf(a.threads[it.ti].ID).partner != "" {
			h += 15
		}
		if it.kind == sbGKSection || it.kind == sbGKHeader {
			if cum < y {
				last = i
				lastH = h
				if it.kind == sbGKHeader && it.gap {
					lastH -= sbNavSubGap
				}
			} else if last >= 0 {
				if dist := cum - y; dist < lastH {
					push = lastH - dist
				}
				break
			} else {
				break
			}
		}
		cum += h
	}
	return last, push
}

func (a *App) sbGtdStickyIndex() int {
	i, _ := a.sbGtdStickyState()
	return i
}

// sbGtdSticky is the overlay over the GTD list's top: the sticky header
// on the background (the sidebar's in dark) with its shadow, pushed up
// cleanly when the next header approaches.
func (a *App) sbGtdSticky(c *ui.Context, p *theme.Palette) {
	i, push := a.sbGtdStickyState()
	if i < 0 {
		return
	}
	bg := p.Background
	if p.Dark {
		bg = p.Sidebar
	}
	it := a.sb.gtdItems[i]
	it.gap = false // pinned at the top: no air above it
	ui.Box(c.Key("sbGtdStickyClip")).Absolute().Top(0).Left(0).Right(0).Clip().Children(func() {
		ui.Column(c.Key("sbGtdSticky")).Margin(-push, 0, 0, 0).Background(bg).
			Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Children(func() {
			a.sbGtdItemView(c, p, &it)
		})
	})
}
