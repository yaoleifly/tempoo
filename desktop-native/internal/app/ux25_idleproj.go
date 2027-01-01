package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Projects with no threads, as T3Code's sidebar hides those with nothing
// going on: once there are a few, each with its "No threads yet" line, they
// push the projects in use down the list. They go to its end, folded under
// one "N empty projects" row that opens them. A project added in the last
// day stays where it is, and so does the one the composer has chosen: those
// are about to get a thread.

// ux25IdleMin is the fewest empty projects that fold: one is no clutter.
const ux25IdleMin = 2

// ux25IdleAge is how long an empty project stays in place after it's added.
const ux25IdleAge = 24 * time.Hour

// ux25IdleGroups moves the idle empty groups to the end; it returns how
// many there are (0 when too few to fold).
func (a *App) ux25IdleGroups(groups []sbProjGroup, now time.Time) int {
	chosen := a.cmpWsSelection(a.current).id
	idle := func(g *sbProjGroup) bool {
		if g.ws == nil || len(g.threads) > 0 || g.id == chosen {
			return false
		}
		t := sbParseTime(g.ws.CreatedAt)
		return !t.IsZero() && now.Sub(t) > ux25IdleAge
	}
	n := 0
	for i := range groups {
		if idle(&groups[i]) {
			n++
		}
	}
	if n < ux25IdleMin {
		return 0
	}
	busy := make([]sbProjGroup, 0, len(groups))
	rest := make([]sbProjGroup, 0, n)
	for i := range groups {
		if idle(&groups[i]) {
			rest = append(rest, groups[i])
		} else {
			busy = append(busy, groups[i])
		}
	}
	copy(groups, append(busy, rest...))
	return n
}

// ux25IdleFoldView is the row that opens or folds the empty projects.
func (a *App) ux25IdleFoldView(c *ui.Context, p *theme.Palette, it *sbProjItem) {
	s := &a.sb
	box := ui.Box(c.Key(it.key)).Height(sbHeadH()+sbHeadUnder()).Shrink(0).Padding(0, 0, sbHeadUnder(), 0)
	a.sbmoNoteRow("__idle__", box)
	box.Children(func() {
		label := i18n.T("sidebar.project.emptyProjects", "{{count}} empty projects", "count", it.hidden)
		// One more group's header, in a quieter ink: its words start where
		// Add Project's do (Discord: WuSix).
		b := sbHeadRow(ui.ButtonBase(c.Key("idle-fold"))).Label(label)
		if b.Hovered() {
			b.Background(sbHoverFill(p))
		}
		fg := p.MutedForeground.Alpha(0.65)
		if b.Hovered() {
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			sbHeadLead(c, p, s.projIdleShown, func() { ui.Icon(c, luFolder).Size(sbHeadGlyph, sbHeadGlyph).TextColor(fg.Alpha(0.6)) })
			ui.Text(c, label).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.4).TextColor(fg)
		})
		if b.Clicked() {
			s.projIdleShown = !s.projIdleShown
			s.proj.rev++
		}
	})
}
