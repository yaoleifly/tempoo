package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// sxSettingsChip is SettingsWindowChip: while the Settings window is open,
// both sidebar footers show a rounded-full "Settings" pill (ml-1, the
// project footer's pill look) that brings the window back to the front.
func (a *App) sxSettingsChip(c *ui.Context, p *theme.Palette) {
	if !a.settingsOpen {
		return
	}
	label := i18n.T("settings.title", "Settings")
	ui.Box(c).Width(3.25).Shrink(0) // ml-1
	b := ui.ButtonBase(c.Key("sxSettingsChip")).Shrink(0).Gap(4.875).AlignItems(ui.Center).
		Label(label).Tooltip(i18n.T("sidebar.settingsWindowOpen", "Settings is open — bring it to the front"))
	a.sbmoPillLook(c, p, b, siSettings, label)
	if b.Clicked() {
		a.showSettings("", a.settingsAnchor)
	}
}

// sxStickyNow is ProjectSidebar's updateStickyHeader, decided in the frame
// it shows: the group headers' tops as the last frame laid them out are
// moved by what the user scrolled since (the tracked offset against the
// one the list laid out at), so the pinned header switches with the
// scroll, not a frame after it.
//
// The candidate is the last project header whose top reached the rows'
// start (start <= scrollTop, the pt-1 above the rows), dropped while its
// top is still at or below the scroller's top, or while its project is
// collapsed or empty. When the next section boundary (next project header,
// empty-projects fold, or Add Project) enters the sticky header's band,
// the returned push slides the pinned header up out of the way so it never
// overlaps the next header.
func (a *App) sxStickyNow() (string, float32) {
	s := &a.sb
	x := &s.mo.x
	if a.sidebarMode != "project" || !a.sidebarShown || s.mo.projScroll.Y <= 0 || x.listB.H == 0 {
		return "", 0
	}
	f, l := s.projList.Visible()
	lead := s.projLead
	if l < f || l < lead || len(s.projItems) == 0 {
		return "", 0
	}
	laid, _, _ := s.projList.Metrics()
	shift := s.mo.projScroll.Y - float32(laid)
	if shift > x.listB.H || -shift > x.listB.H {
		shift = 0 // a jump: the old tops say nothing; settle next frame
	}
	top := func(id string) (float32, bool) {
		seen, ok := x.hdr[id]
		if !ok || seen.frame+1 != x.frame {
			return 0, false
		}
		return seen.y - shift, true
	}
	start := max(f, lead)
	cand := -1
	for i := start; i <= l && i-lead < len(s.projItems); i++ {
		it := &s.projItems[i-lead]
		if it.kind != sbPKHeader || it.g >= len(s.proj.groups) {
			continue
		}
		y, ok := top(s.proj.groups[it.g].id)
		if !ok {
			continue
		}
		if y > x.listB.Y+3.25 {
			break
		}
		cand = it.g
	}
	if cand < 0 {
		if f < lead || f-lead >= len(s.projItems) {
			return "", 0 // top section (Alma/Bots/Rooms) is still in view above projects
		}
		it := &s.projItems[f-lead]
		if it.kind == sbPKHeader || it.g >= len(s.proj.groups) {
			return "", 0 // the first header in view has not reached the top
		}
		cand = it.g // the header of the first row's group is above the list
	}
	g := &s.proj.groups[cand]
	if y, ok := top(g.id); ok && y >= x.listB.Y {
		return "", 0
	}
	if s.projCollapsed[g.id] || len(g.threads) == 0 {
		return "", 0
	}
	var push float32
	for i := start; i <= l && i-lead < len(s.projItems); i++ {
		it := &s.projItems[i-lead]
		if it.g <= cand {
			continue
		}
		var key string
		switch it.kind {
		case sbPKHeader:
			if it.g < len(s.proj.groups) {
				key = s.proj.groups[it.g].id
			}
		case sbPKIdleFold:
			key = "__idle__"
		case sbPKAdd:
			key = "__add__"
		default:
			continue
		}
		if key == "" {
			continue
		}
		if ny, ok := top(key); ok {
			fold := s.projRevealed[g.id]
			h := x.stickyH
			if h <= 0 || x.sticky != g.id || x.stickyFold != fold {
				h = 3.25 + w3Num(mgRowH, 23.5) + 3.25
				if fold {
					h += 26
				}
			}
			if ny < x.listB.Y+h {
				push = (x.listB.Y + h) - ny
				if push >= h {
					return "", 0
				}
			}
		}
		break
	}
	return g.id, push
}

// sxMotionPolish enables sidebar_sbmo.go's smooth row motion: exit height
// folds on delete/archive (so neighboring rows close smoothly instead of
// jumping), joining/restored rows unfolding from nothing, and staggered
// batch delete smoke.
const sxMotionPolish = true

// sxMarkStatic marks a batch-deleted row: handleBatchDelete only calls
// markThreadDeleting, so its snapshot holds still rather than smoking.
func sxMarkStatic(mo *sbMotion, id string) {
	if mo.x.static == nil {
		mo.x.static = map[string]bool{}
	}
	mo.x.static[id] = true
}

// sxTakeStatic reports and forgets whether id was batch-deleted.
func sxTakeStatic(mo *sbMotion, id string) bool {
	if !mo.x.static[id] {
		return false
	}
	delete(mo.x.static, id)
	return true
}

// sbFootKey tells the modes' footers apart, built together while the
// modes cross-fade: by their padding, which differs.
type sbFootKey struct{ top, right float32 }

// sbFootFit is whether a footer's pills show their labels: not when,
// with every label, they would run past the footer's end, as on a narrow
// sidebar holding Settings, Archived and Restart to update; then each is
// its icon, its label in its tooltip (Discord: humorce).
type sbFootFit struct {
	need    float32 // what the row needs with every label, as built so far this frame
	last    float32 // last frame's whole need
	icons   float32 // what it needs with the icons alone
	compact bool
}

// sbFootPad is what a footer has besides its pills: More, the Crystal
// dock and the room around them.
const sbFootPad = iconBtn + 19.5 + 3.25 + 6.5

// sbFootBegin decides the footer's look by last frame's need and width.
func (a *App) sbFootBegin(c *ui.Context, row ui.Element, k sbFootKey) *sbFootFit {
	if a.sb.foot == nil {
		a.sb.foot = map[sbFootKey]*sbFootFit{}
	}
	f := a.sb.foot[k]
	if f == nil {
		f = &sbFootFit{}
		a.sb.foot[k] = f
	}
	if w := row.LayoutBounds().W; w > 0 && f.last > 0 {
		f.compact = f.last > w
	}
	f.need = sbFootPad + k.right + 6.5
	f.icons = f.need
	a.sb.footIn = f
	return f
}

// sbFootPill counts a pill of label in the footer being built, and
// reports whether it shows its icon alone.
func (a *App) sbFootPill(c *ui.Context, label string) bool {
	f := a.sb.footIn
	if f == nil {
		return false
	}
	tw, _ := c.MeasureText(0, ui.Span{Text: label, Size: 11, Weight: 500})
	f.need += 4.875 + 2*8.125 + 12 + 4.875 + tw + 0.11*float32(len([]rune(label)))
	f.icons += 4.875 + 2*5.6875 + 12
	return f.compact
}

// sbFootGap is the room before one of Alma's foot's icon buttons
// (footIcon), and counts both: an icon is as wide with labels as without.
func (a *App) sbFootGap(c *ui.Context) {
	ui.Box(c).Width(footGap).Shrink(0)
	if f := a.sb.footIn; f != nil {
		f.need += footGap + iconBtn
		f.icons += footGap + iconBtn
	}
}

// taken is the width of the pills built so far.
func (f *sbFootFit) taken() float32 {
	if f.compact {
		return f.icons
	}
	return f.need
}

// end keeps the frame's need; a change builds one more frame, which
// decides by it.
func (f *sbFootFit) end(a *App, c *ui.Context) {
	a.sb.footIn = nil
	if f.need != f.last {
		f.last = f.need
		c.AnimationFrame()
	}
}
