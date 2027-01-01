package app

import (
	"runtime"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ⌘1–⌘9 (Ctrl elsewhere) open the sidebar's first nine visible
// conversations, as T3Code's: holding the modifier alone shows each row's
// number in place of its status, so the jump can be read before it is
// made. The rows are whatever the sidebar shows, in its order: Alma's
// threads, the herdr side's agents (X: @xyb, where ⌘n did nothing), or
// both with the agents merged into Alma's (hds_merge.go).

// ux3Target is a row ⌘n opens: an Alma thread, or a herdr agent's pane.
type ux3Target struct {
	Thread     string
	Host, Pane string
	// Merged: the agent's row is in Alma's sidebar, which stays when it
	// opens (hds_merge.go).
	Merged bool
}

type ux3State struct {
	order, next []ux3Target // the rows drawn last frame, and this frame
	// steps are the last frame's agents with those out of sight in their
	// places (hds_cull.go), each once: what ux3Step walks. stepsNext is
	// this frame's, and seen what is in it.
	steps, stepsNext []ux3Target
	seen             map[ux3Target]bool
}

// ux3Begin starts a sidebar frame's row list.
func (a *App) ux3Begin() {
	s := &a.ux3
	s.order, s.next = s.next, s.order[:0]
	if a.sidebarShown { // closed, it has no rows: the keys keep the last ones
		s.steps, s.stepsNext = s.stepsNext, s.steps[:0]
		clear(s.seen)
	}
}

// ux3Walk puts an agent in the list ux3Step walks.
func (a *App) ux3Walk(t ux3Target) {
	s := &a.ux3
	if s.seen[t] {
		return // listed twice: Needs you and its workspace
	}
	if s.seen == nil {
		s.seen = map[ux3Target]bool{}
	}
	s.seen[t] = true
	s.stepsNext = append(s.stepsNext, t)
}

// ux3Unseen records the rows of a unit left empty, out of sight.
func (a *App) ux3Unseen(host string, u *hdsUnit, activeTab string) {
	side := a.ux3Side()
	if host == "" || !side.sidebarShown {
		return
	}
	for _, cv := range a.hdsUnitShown(host, u, activeTab) {
		if cv.Pane.ID != "" {
			side.ux3Walk(ux3Target{Host: host, Pane: cv.Pane.ID, Merged: a.hds.inMerge})
		}
	}
}

// ux3Step opens the row after (1) or before (-1) the conversation shown,
// round from the last to the first, and the first when none of them is. It
// reports whether the sidebar lists agents: with none in it the caller
// walks Alma's threads its own way (X: @OipsAnthony, where the keys did
// nothing on Herdr's side).
func (a *App) ux3Step(dir int) bool {
	if k := a.rcSideKid(); k != nil {
		a = k // its sidebar is the one shown (rc_side.go)
	}
	r := a.rcRoot()
	var rows []ux3Target
	for _, t := range a.ux3.steps {
		if a.sidebarShown || r.ux3There(t) {
			rows = append(rows, t)
		}
	}
	herdrSide := a.hdsSidebarOn()
	if len(rows) == 0 {
		return herdrSide
	}
	if !herdrSide { // the agents stand over Alma's threads (hds_merge.go)
		for _, i := range a.sbVisible() {
			rows = append(rows, ux3Target{Thread: a.threads[i].ID})
		}
	}
	host, pane, _ := hdsRouteOf(r.cvRoute())
	i := slices.IndexFunc(rows, func(t ux3Target) bool {
		if pane != "" {
			return t.Pane == pane && t.Host == host
		}
		return t.Thread != "" && t.Thread == a.current
	})
	switch n := len(rows); {
	case i >= 0:
		i = (i + dir + n) % n
	case pane == "" && a.current != "":
		return false // a thread the sidebar doesn't list
	case dir < 0:
		i = n - 1
	default:
		i = 0
	}
	a.ux3Open(rows[i])
	return true
}

// ux3There reports whether an agent of the last rows still runs.
func (a *App) ux3There(t ux3Target) bool {
	if a.hds.reg == nil {
		return false
	}
	st, _ := a.hdsWatch(t.Host)
	return st.State().Snapshot.FindPane(t.Pane) != nil
}

// ux3Side is the App whose sidebar the agent rows being drawn are in:
// another computer's lists them too (hds_merge.go).
func (a *App) ux3Side() *App {
	if s := &a.hds; s.inMerge && s.mergeFor != nil {
		return s.mergeFor
	}
	return a
}

// ux3Row records a drawn thread row; it returns the row's number (1–9),
// or 0.
func (a *App) ux3Row(id string) int {
	return a.ux3Add(ux3Target{Thread: id})
}

// ux3Agent records a drawn agent row. An agent listed twice (Needs you and
// its workspace) keeps the number it was first given.
func (a *App) ux3Agent(host, pane string, merged bool) int {
	a.ux3Walk(ux3Target{Host: host, Pane: pane, Merged: merged})
	// Only the first nine have a number: the rest need no looking up.
	for i, t := range a.ux3.next[:min(9, len(a.ux3.next))] {
		if t.Thread == "" && t.Pane == pane && t.Host == host {
			return i + 1
		}
	}
	return a.ux3Add(ux3Target{Host: host, Pane: pane, Merged: merged})
}

func (a *App) ux3Add(t ux3Target) int {
	a.ux3.next = append(a.ux3.next, t)
	return ux3Num(len(a.ux3.next))
}

func ux3Num(n int) int {
	if n <= 9 {
		return n
	}
	return 0
}

// ux3Pick is the nth row (1–9) of order.
func ux3Pick(order []ux3Target, n int) (ux3Target, bool) {
	if n < 1 || n > 9 || n > len(order) {
		return ux3Target{}, false
	}
	return order[n-1], true
}

// ux3Held: only the primary modifier is down, the badges show.
func ux3Held(c *ui.Context) bool { return c.Modifiers() == ui.Cmd }

// ux3Shortcuts opens the nth row on ⌘n. A terminal with the focus keeps
// the chords it uses: ⌘ is never a terminal's, and off the Mac Ctrl+2–8
// are control codes it handles before the app sees them.
func (a *App) ux3Shortcuts(c *ui.Context) {
	if k := a.rcSideKid(); k != nil {
		a = k // its sidebar is the one shown (rc_side.go)
	}
	for i := 0; i < 9; i++ {
		if !c.Shortcut(ui.Cmd, ui.Key1+ui.Key(i)) {
			continue
		}
		if t, ok := ux3Pick(a.ux3.order, i+1); ok {
			a.ux3Open(t)
		}
	}
}

// ux3Open opens a row's conversation, unless it is the one shown.
func (a *App) ux3Open(t ux3Target) {
	if t.Thread != "" {
		if t.Thread != a.current || a.rcSideKid() == a {
			a.navigate(t.Thread)
		}
		return
	}
	r := a.rcRoot() // herdr is this computer's side
	if t.Merged {
		r.hds.mergeStay = true // Alma's sidebar stays beside it (hds_merge.go)
		r.sidebarShown = a.sidebarShown
	}
	if r.cvRoute() != herdr.PaneRoute(t.Host, t.Pane) {
		r.hdsOpenPane(t.Host, t.Pane)
	}
}

// ux3Badge is a row's ⌘n.
func ux3Badge(c *ui.Context, p *theme.Palette, n int) {
	ui.Text(c, ux3Label(n)).Shrink(0).FontSize(10.5).LineHeight(1.4).FontFeatures("tnum").
		Padding(0, 4.875).MarginEnd(3.25).Radius(4.875).Border(1, p.Border.Alpha(.6)).TextColor(p.MutedForeground)
}

// ux3Label is ⌘n on macOS, Ctrl+n elsewhere.
func ux3Label(n int) string { return ux3Mod() + itoa(n) }

// ux3Mod is the primary modifier as a key cap reads it: ⌘ on macOS,
// Ctrl+ elsewhere, where ui.Cmd is Ctrl.
func ux3Mod() string {
	if runtime.GOOS == "darwin" {
		return "⌘"
	}
	return "Ctrl+"
}
