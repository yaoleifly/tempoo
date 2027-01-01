package app

// Lead's views (docs/lead.md, Clients): the strip over the composer, the
// panel on the right, the banners at the top of a conversation, the mark
// on a lead chat's sidebar row, and the menus' items.

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	// leadIcMark is Lucide's network: a lead and its threads.
	leadIcMark = lucide(`<rect x="16" y="16" width="6" height="6" rx="1"/><rect x="2" y="16" width="6" height="6" rx="1"/><rect x="9" y="2" width="6" height="6" rx="1"/><path d="M5 16v-3a1 1 0 0 1 1-1h12a1 1 0 0 1 1 1v3"/><path d="M12 12V8"/>`)
	// leadIcForward (Lucide's forward): Hand off, Continued in.
	leadIcForward = lucide(`<polyline points="15 17 20 12 15 7"/><path d="M4 18v-2a4 4 0 0 1 4-4h12"/>`)
	// leadIcFrom (Lucide's corner-down-left): Continued from.
	leadIcFrom = lucide(`<polyline points="9 10 4 15 9 20"/><path d="M20 4v7a4 4 0 0 1-4 4H4"/>`)
	// leadIcAlma (Lucide's message-circle): an Alma chat among agents.
	leadIcAlma      = lucide(`<path d="M7.9 20A9 9 0 1 0 4 16.1L2 22Z"/>`)
	leadIcArchive   = lucide(`<rect width="20" height="5" x="2" y="3" rx="1"/><path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>`)
	leadIcOpen      = lucide(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	leadIcChevronR  = lucide(`<path d="m9 18 6-6-6-6"/>`)
	leadIcSort      = lucide(`<path d="m21 16-4 4-4-4"/><path d="M17 20V4"/><path d="m3 8 4-4 4 4"/><path d="M7 4v16"/>`)
	leadIcArrowDown = lucide(`<path d="M12 5v14"/><path d="m19 12-7 7-7-7"/>`)
	leadIcArrowUp   = lucide(`<path d="m5 12 7-7 7 7"/><path d="M12 19V5"/>`)
	leadIcClock     = lucide(`<circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/>`)
)

// leadEaseOut is the strong ease-out every lead view enters on.
var leadEaseOut = ui.CubicBezier(.23, 1, .32, 1)

const (
	leadPanelW   = 340
	leadEnterDur = 240 * time.Millisecond
	leadLeaveDur = 180 * time.Millisecond
)

type (
	leadPanelWKey struct{}
	leadChevKey   struct{}
)

// ---- Dots ----

// leadDotView draws a thread's state as a dot: working ones breathe,
// needs-you in the primary color, done a small check, error a ring.
func leadDotView(c *ui.Context, p *theme.Palette, state string, size float32, phase float64) {
	d := leadDotFor(state)
	col := leadDotColor(p, d.role)
	breathe := d.breathe && !c.Preferences().ReduceMotion
	fps := float32(30)
	if !d1Active(c) {
		fps = d1ClockInactiveFPS
	}
	ui.Box(c).Size(size+6, size+6).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		switch {
		case d.check:
			s := size * .72
			path := new(ui.Path).MoveTo(cx-s, cy+.05*s).LineTo(cx-.28*s, cy+.72*s).LineTo(cx+s, cy-.62*s)
			pt.StrokePath(path, 1.65, col)
		case d.ring:
			pt.Stroke(ui.Rect{X: cx - size/2, Y: cy - size/2, W: size, H: size}, col, size/2, 1.45)
		default:
			if breathe {
				v := hdcSwarmPulse(pt.Now(), phase)
				hdcSwarmCircle(pt, cx, cy, size/2+3.2*v, col.Alpha(.28*(1-v)))
				pt.AnimationFrameRate(fps)
			}
			hdcSwarmCircle(pt, cx, cy, size/2, col)
		}
	})
}

// leadAgentMark is an agent's mark, in one quiet tone.
func leadAgentMark(c *ui.Context, p *theme.Palette, agent string, box float32) {
	if agent == "alma" || agent == "" {
		ui.Box(c).Size(box, box).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, leadIcAlma).Size(box-2, box-2).TextColor(p.Foreground.Alpha(.45))
		})
		return
	}
	hdsAgentMarkSized(c, p, agent, box, true)
}

// ---- The strip over the composer ----

// leadStrip is the strip over a composer whose chat leads threads: a dot a
// thread, then "3 threads · 2 working", "1 needs you"; a click opens the
// panel. side pads it as the composer it sits on.
func (a *App) leadStrip(c *ui.Context, p *theme.Palette, ref string, side float32) {
	r := a.leadWant(ref)
	var l *api.LeadLinks
	if r != nil {
		l = r.links
	}
	shown := leadStripShown(l)
	hdcReveal(c, "lead-strip", shown, func() {
		if !shown {
			return
		}
		ui.Column(c.Key("lead-strip-pad")).FillWidth().Padding(0, side, 4.875, side).Children(func() {
			a.leadStripBody(c, p, r)
		})
	})
}

func (a *App) leadStripBody(c *ui.Context, p *theme.Palette, r *leadRef) {
	h := a.leadHub()
	live, _ := leadKidsSorted(r.links, h.threadSort())
	n := leadCount(live)
	summary, needs := leadStripText(n)
	open := h.panelRef == r.ref
	b := ui.ButtonBase(c.Key("lead-strip")).FillWidth().MinHeight(34).AlignItems(ui.Center).Gap(8.125).Radius(12).
		Padding(4.875, 9.75, 4.875, 9.75).Border(1, p.Border.Alpha(.7)).Label(i18n.T("lead.openPanel", "Open the lead")).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .06))
	bg := p.Background.Alpha(.95)
	if b.Hovered() || open {
		bg = p.Muted.Alpha(.6)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.985, .985)
	}
	b.Children(func() {
		ui.Row(c.Key("dots")).Shrink(0).AlignItems(ui.Center).Children(func() {
			for i, ch := range live {
				if i == 10 {
					ui.Text(c, "+"+strconv.Itoa(len(live)-10)).FontSize(11).FontFeatures("tnum").TextColor(p.MutedForeground).Margin(0, 0, 0, 2)
					break
				}
				leadDotView(c.Key("d"+ch.Ref), p, leadStands(&ch), 6.5, float64(i)*.17)
			}
		})
		ui.Text(c.Key("s"), summary).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		if needs != "" {
			ui.Text(c.Key("n"), "·").FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c.Key("y"), needs).FontSize(12.5).FontWeight(500).LineHeight(1.4).TextColor(leadNeedsColor(p)).SingleLine().Shrink(0)
		}
		ui.Box(c.Key("sp")).Grow(1)
		ui.Icon(c, leadIcChevronR).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0)
	})
	if b.Clicked() {
		if open {
			h.panelClose()
		} else {
			h.panelRef, h.panelBack = r.ref, ""
			a.leadRefresh(r.ref)
		}
	}
}

// ---- Banners ----

// leadBannersView draws the conversation's banners, one muted line each,
// each opening what it names. padL/padR line them up with the messages.
func (a *App) leadBannersView(c *ui.Context, p *theme.Palette, ref string, padL, padR float32) {
	r := a.leadWant(ref)
	if r == nil {
		return
	}
	bs := leadBanners(r.links)
	if len(bs) == 0 {
		return
	}
	ui.Column(c.Key("lead-banners")).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(4.875, padR, 0, padL).Children(func() {
		for _, bn := range bs {
			a.leadBannerRow(c.Key("lb-"+bn.key), p, bn)
		}
	})
}

func (a *App) leadBannerRow(c *ui.Context, p *theme.Palette, bn leadBanner) {
	icon := leadIcMark
	switch bn.kind {
	case "from":
		icon = leadIcFrom
	case "to":
		icon = leadIcForward
	}
	b := ui.ButtonBase(c).Height(24).MaxWidth(560).MinWidth(0).Shrink(1).Padding(0, 8.125).Radius(radiusMd).
		AlignItems(ui.Center).Gap(6.5).Label(bn.text)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
		b.Background(p.Muted.Alpha(.5))
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(fg).Shrink(0)
		ui.Text(c, bn.text).FontSize(textSm).LineHeight(lhSm).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
	})
	if b.Clicked() {
		a.leadOpen(bn.open)
	}
}

// ---- The panel ----

// panelFollow keeps the panel with its conversation: a card opens its
// thread and the panel closes, and back on the lead's conversation it is
// open again, where it was; it had stayed closed (Discord: starryard).
// Only its X, Esc and the strip close it for good (panelClose).
func (h *leadHub) panelFollow() (*leadRef, bool) {
	on := func(r *leadRef) bool { return r != nil && r.want == h.frame && r.links != nil && r.links.Lead != nil }
	if h.panelRef == "" && h.panelBack != "" && on(h.refs[h.panelBack]) {
		h.panelRef, h.panelBack = h.panelBack, ""
	}
	r := h.refs[h.panelRef]
	open := on(r)
	if h.panelRef != "" && !open {
		h.panelBack, h.panelRef = h.panelRef, ""
	}
	return r, open
}

// panelClose closes the panel by the person's hand: it stays closed.
// It opens on its list the next time.
func (h *leadHub) panelClose() {
	if r := h.refs[h.panelRef]; r != nil {
		r.detailClose()
	}
	h.panelRef, h.panelBack = "", ""
}

// leadPanelW is the Lead panel's target width in the window's row (0 while closed).
func (a *App) leadPanelW() float32 {
	leadHubsMu.Lock()
	h := leadHubs[a]
	leadHubsMu.Unlock()
	if h == nil {
		return 0
	}
	return h.panelTargetW
}

// leadPanelAnimating reports whether the Lead panel is mid-slide.
func (a *App) leadPanelAnimating() bool {
	leadHubsMu.Lock()
	h := leadHubs[a]
	leadHubsMu.Unlock()
	return h != nil && h.panelAnimating
}

// leadPanel is the right panel of the conversation whose strip was
// clicked: the goal, Lead mode (Alma chats, herdr chats here), a card a thread, the archived
// ones folded. It closes with its X, Esc, the strip, or when its
// conversation leaves the screen.
func (a *App) leadPanel(c *ui.Context, p *theme.Palette) {
	h := a.leadHub()
	wasAnimating := h.panelAnimating
	r, open := h.panelFollow()
	if open {
		h.panelShown = r
	}
	if !h.panelPres.shown(open) || h.panelShown == nil {
		h.panelCurW, h.panelTargetW, h.panelAnimating = 0, 0, false
		if wasAnimating {
			c.Invalidate()
		}
		return
	}
	r = h.panelShown
	if open && !h.sortMenu.open && r.menu == "" && c.Shortcut(0, ui.KeyEscape) {
		if r.det.ref != "" {
			r.detailClose() // back to the list first
		} else {
			h.panelClose()
		}
	}
	box := ui.Column(c.Key("lead-panel")).FillHeight().Shrink(0).Clip()
	if h.panelPres.entering {
		box.Jump(leadPanelWKey{}, 0)
	}
	target, d := float32(0), leadLeaveDur
	if open {
		target, d = leadPanelW, leadEnterDur
	}
	w := box.AnimateWith(leadPanelWKey{}, target, d, leadEaseOut)
	settled := box.Settled(leadPanelWKey{})
	if !open && settled {
		h.panelPres.end(box)
	}
	h.panelCurW = w
	h.panelTargetW = target
	h.panelAnimating = !settled
	h.panelRoute = a.cvRoute()
	if wasAnimating && !h.panelAnimating {
		c.Invalidate()
	}
	if qq2006On() {
		box.Width(w).Background(ui.Transparent).BorderWidth(0)
	} else {
		box.Width(w).BorderWidth(0, 0, 0, 1).BorderColor(p.Border.Alpha(min(1, w/40)))
		if p == paletteLightCanvas || vbMica {
			box.Background(p.Background)
		}
	}
	box.Children(func() {
		inner := ui.Column(c.Key("in")).Width(leadPanelW).FillHeight().Shrink(0)
		// Keeping inner opaque inside its group-opacity layer avoids flipping
		// ClearType subpixel glyphs to grayscale and back during the slide on
		// Windows, while blending identically over p.Background.
		if !w3On() && p.Background.A == 255 {
			inner.Background(p.Background)
		}
		inner.Opacity(min(1, w/leadPanelW*1.4))
		inner.Children(func() {
			if qq2006On() {
				a.qq2006SideWindow(c, p, "qq-lead", "Lead", false, nil, func() { h.panelClose() }, func() {
					qq2006BevelWell(ui.Column(c.Key("qq-lead-well")).Grow(1).FillWidth().MinHeight(0).Margin(4).Clip(), qqC.white).Children(func() {
						a.leadPanelBody(c, p, r)
					})
				})
				return
			}
			a.leadPanelBody(c, p, r)
		})
	})
}

func (a *App) leadPanelBody(c *ui.Context, p *theme.Palette, r *leadRef) {
	h := a.leadHub()
	l := r.links
	// A thread open in the panel; the list keeps its place under it.
	kid := r.child(r.det.ref)
	if r.det.ref != "" && kid == nil {
		r.detailClose() // it left the lead
	}
	if kid != nil {
		a.leadDetailWant(r)
		if r.det.d != nil {
			kid = &r.det.d.Child
		}
	}
	// The window's own controls sit over the panel's top-right corner on
	// Windows and Linux while nothing is open to its right: its X ran under
	// the window's close, which got the click (Discord: WuSix, Windows 11).
	padR, ctl := float32(9.75), false
	if v := a.gwmChromeRightPadding(p.Dark); v > 0 && a.leadPanelRightmost() {
		padR, ctl = v, true
	}
	// Centred on the title strip's line (chromeMid), as the window's own
	// controls and the chat's title are: a top padding of chromeTop put
	// its title and X 5.6px under Minimize and Close (Discord: WuSix).
	ui.Row(c.Key("head")).Height(topBarH).Shrink(0).Padding(0, padR, topBarH-2*chromeMid, 16.25).AlignItems(ui.Center).Gap(6.5).DragWindow().Children(func() {
		if kid != nil {
			a.leadDetailHead(c, p, r, kid)
		} else {
			ui.Icon(c, leadIcMark).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, i18n.T("lead.title", "Lead")).FontSize(mgText).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).TextAlign(ui.Start)
		}
		if g3GhostIcon(c, p, gwmPanelCloseIcon(ctl, luX), 14, i18n.T("common.close", "Close"), p.MutedForeground, p.Foreground, p.Muted.Alpha(.6)).Clicked() {
			h.panelClose()
		}
		if ctl {
			gwmCtlDivider(c, p) // apart from the window's own close
		}
	})
	sortMode := h.threadSort()
	live, archived := leadKidsSorted(l, sortMode)
	turned := r.pageShown != r.det.ref
	first := !r.pageDrawn
	r.pageShown, r.pageDrawn = r.det.ref, true
	list := ui.Column(c.Key("list")).FillWidth().Grow(1).MinHeight(0).Hidden(kid != nil)
	leadSwap(c, list, turned && !first && kid == nil, -10)
	list.Children(func() { a.leadListBody(c, p, r, live, archived, sortMode) })
	if kid != nil {
		page := ui.Column(c.Key("page")).FillWidth().Grow(1).MinHeight(0)
		leadSwap(c, page, turned && !first, 10)
		page.Children(func() { a.leadDetailBody(c, p, r, kid) })
	}
	a.leadCardMenu(c, p, r)
	a.leadDeleteDialog(c, p, r)
	a.leadSortMenu(c, p, h)
}

// leadListBody is the panel's list: the goal, Lead mode, the threads.
func (a *App) leadListBody(c *ui.Context, p *theme.Palette, r *leadRef, live, archived []api.LeadChild, sortMode leadThreadSort) {
	h, li := a.leadHub(), r.links.Lead
	ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("col")).FillWidth().Padding(0, 9.75, 19.5, 9.75).Children(func() {
			a.leadGoalView(c, p, r, li)
			if leadModeRef(r.ref) {
				ui.Row(c.Key("mode")).Height(36).Padding(0, 6.5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("lead.mode", "Lead mode")).FontSize(mgText).LineHeight(lhSm).TextColor(p.Foreground).Grow(1).TextAlign(ui.Start)
					if sSwitch(c, p, i18n.T("lead.mode", "Lead mode"), li.Active) && !r.modeBusy {
						a.leadSetMode(r.ref, !li.Active)
					}
				})
			}
			ui.Column(c.Key("hair")).FillWidth().Padding(6.5).Children(func() {
				ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(.7))
			})
			if len(live)+len(archived) > 0 {
				a.leadThreadsHeader(c, p, h, len(live), sortMode)
			}
			if len(live) == 0 {
				ui.Text(c.Key("none"), i18n.T("lead.noThreads", "No threads yet")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).Padding(9.75, 6.5).TextAlign(ui.Start)
			}
			now := c.Now()
			for i, ch := range live {
				a.leadCard(c.Key("c-"+ch.Ref), p, r, ch, now, float64(i)*.17, false)
			}
			if len(archived) > 0 {
				a.leadArchivedFold(c, p, r, archived, now)
			}
		})
	})
}

func leadSortIcon(mode leadThreadSort) *ui.SVG {
	switch mode {
	case leadSortNewest:
		return leadIcArrowDown
	case leadSortOldest:
		return leadIcArrowUp
	case leadSortRecent:
		return leadIcClock
	default:
		return luActivity
	}
}

// leadThreadsHeader shows the thread count on the left and a quiet sort
// switcher on the right (Discord: CHENTUOYAN).
func (a *App) leadThreadsHeader(c *ui.Context, p *theme.Palette, h *leadHub, liveCount int, mode leadThreadSort) {
	title := i18n.T("lead.threadsHeader", "Threads")
	if liveCount > 0 {
		title = hdcPlural("lead.threads", "{{count}} thread", "{{count}} threads", liveCount)
	}
	ui.Row(c.Key("threads-head")).FillWidth().Height(28).Padding(0, 6.5, 4, 6.5).AlignItems(ui.Center).Gap(6.5).Children(func() {
		ui.Text(c.Key("cnt"), title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextAlign(ui.Start)
		b := ui.ButtonBase(c.Key("lead-sort-btn")).Height(24).Padding(0, 7.5).Radius(radiusMd).
			AlignItems(ui.Center).Gap(4.5).Border(1, p.Border.Alpha(.6)).Shrink(0).
			Label(i18n.T("lead.sort.label", "Sort"))
		bg := p.Muted.Alpha(.32)
		if b.Hovered() || h.sortMenu.open {
			bg = p.Muted.Alpha(.72)
		}
		b.Background(bg).Transition(colorFade(hoverDuration))
		b.Children(func() {
			ui.Icon(c, leadIcSort).Size(11.5, 11.5).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, leadSortTitle(mode)).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground.Alpha(.88)).SingleLine()
		})
		if b.Clicked() {
			if h.sortMenu.open {
				h.sortMenu.open = false
			} else {
				bb := b.Bounds()
				h.sortMenu.open = true
				h.sortMenu.x = bb.X + bb.W
				h.sortMenu.y = bb.Y + bb.H + 4
			}
		}
	})
}

// leadSortMenu is the dropdown choosing how a lead's threads are ordered.
func (a *App) leadSortMenu(c *ui.Context, p *theme.Palette, h *leadHub) {
	m := &h.sortMenu
	if !m.pres.shown(m.open) {
		return
	}
	open := m.open
	cur := h.threadSort()
	const w = 172
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "lead-sort-menu", p, w)
		x, y, dx := mrCtxPosC(c, m.x-w, m.y, w, panel.LayoutBounds().H)
		panel.Absolute().Left(x).Top(y)
		m.pres.radix(panel, open, dx, 0, .5, .5)
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			m.open = false
		}
		panel.FocusGroup(ui.Vertical)
		panel.Children(func() {
			for _, mode := range leadSortModes {
				var trailing func()
				if mode == cur {
					trailing = func() {
						ui.Icon(c, luCheck).Size(13, 13).TextColor(p.Foreground).Shrink(0)
					}
				}
				if sbMenuItem(c, p, "sort-"+string(mode), leadSortIcon(mode), p.MutedForeground, leadSortTitle(mode), p.Foreground, trailing).Clicked() && open {
					m.open = false
					h.setThreadSort(mode)
				}
			}
		})
	})
}

// leadGoalView is the goal: its text, a click edits it in place.
func (a *App) leadGoalView(c *ui.Context, p *theme.Palette, r *leadRef, li *api.LeadInfo) {
	if r.goalEdit {
		ui.Column(c.Key("goal-edit")).FillWidth().Gap(6.5).Padding(3.25, 3.25, 6.5, 3.25).Children(func() {
			ta := g3Textarea(c, p, &r.goalDraft, i18n.T("lead.goalPlaceholder", "What should the threads get done?"), 8).FillWidth()
			if g3Mounted(ta) {
				ta.Focus()
			}
			ui.Row(c).Justify(ui.End).Gap(6.5).Children(func() {
				if mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Label: i18n.T("common.cancel", "Cancel")}).Clicked() {
					r.goalEdit = false
				}
				if mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("common.save", "Save"), Spin: r.goalBusy, Disabled: r.goalBusy}).Clicked() {
					a.leadSaveGoal(r, r.goalDraft)
				}
			})
		})
		return
	}
	goal := strings.TrimSpace(li.Goal)
	b := ui.ButtonBase(c.Key("goal")).FillWidth().Padding(6.5, 6.5).Radius(radiusMd).Label(i18n.T("lead.editGoal", "Edit the goal"))
	if b.Hovered() {
		b.Background(p.Muted.Alpha(.5))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		if goal == "" {
			ui.Text(c, i18n.T("lead.addGoal", "Add a goal")).FontSize(mgText).LineHeight(1.5).TextColor(p.MutedForeground).TextAlign(ui.Start)
			return
		}
		ui.Text(c, goal).FontSize(mgText).LineHeight(1.5).TextColor(p.Foreground).MaxLines(6).Ellipsis("…").TextAlign(ui.Start)
	})
	if b.Clicked() {
		r.goalEdit, r.goalDraft = true, li.Goal
	}
}

// leadCardRailColor returns the quiet 2px left hairline rail color for active
// Lead threads so live threads stand out from settled ones at a glance (Discord: zkydoit).
func leadCardRailColor(p *theme.Palette, state string) (ui.Color, bool) {
	switch state {
	case "working":
		return leadWorkingColor(p).Alpha(.72), true
	case "starting":
		return leadWorkingColor(p).Alpha(.42), true
	case "needs_you":
		return leadNeedsColor(p).Alpha(.82), true
	case "error":
		return leadErrorColor(p).Alpha(.75), true
	}
	return ui.Color{}, false
}

// leadCardStateBadge draws the inline state cue inside a Lead card's meta row:
// active states wear a quiet monochrome hairline pill with a desaturated status
// signal, while completed/idle states recede into plain quiet text so running
// threads are immediately distinguishable from finished ones (Discord: zkydoit).
func leadCardStateBadge(c *ui.Context, p *theme.Palette, state, label string, phase float64) {
	switch state {
	case "working", "starting":
		col := leadWorkingColor(p)
		if state == "starting" {
			col = col.Alpha(.78)
		}
		breathe := !c.Preferences().ReduceMotion
		fps := float32(30)
		if !d1Active(c) {
			fps = d1ClockInactiveFPS
		}
		ui.Row(c.Key("st")).Height(17).Padding(0, 5.5).Radius(4.5).AlignItems(ui.Center).Gap(4).Shrink(0).
			Background(p.Foreground.Alpha(.045)).Border(1, col.Alpha(.34)).Children(func() {
			ui.Box(c.Key("d")).Size(6, 6).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				alpha := float32(1)
				if breathe {
					v := hdcSwarmPulse(pt.Now(), phase)
					alpha = 0.52 + 0.48*(1-v)
					pt.AnimationFrameRate(fps)
				}
				hdcSwarmCircle(pt, cx, cy, 2.25, col.Alpha(alpha))
			})
			ui.Text(c, label).FontSize(10.5).FontWeight(500).LineHeight(1.2).TextColor(col).SingleLine()
		})
	case "needs_you":
		col := leadNeedsColor(p)
		ui.Row(c.Key("st")).Height(17).Padding(0, 5.5).Radius(4.5).AlignItems(ui.Center).Gap(4).Shrink(0).
			Background(p.Foreground.Alpha(.045)).Border(1, col.Alpha(.45)).Children(func() {
			ui.Box(c.Key("d")).Size(5, 5).Radius(2.5).Background(col).Shrink(0)
			ui.Text(c, label).FontSize(10.5).FontWeight(500).LineHeight(1.2).TextColor(col).SingleLine()
		})
	case "error":
		col := leadErrorColor(p)
		ui.Row(c.Key("st")).Height(17).Padding(0, 5.5).Radius(4.5).AlignItems(ui.Center).Gap(4).Shrink(0).
			Background(p.Foreground.Alpha(.045)).Border(1, col.Alpha(.45)).Children(func() {
			ui.Text(c, label).FontSize(10.5).FontWeight(500).LineHeight(1.2).TextColor(col).SingleLine()
		})
	case "done":
		col := leadDoneColor(p)
		ui.Row(c.Key("st")).Height(17).AlignItems(ui.Center).Gap(3).Shrink(0).Children(func() {
			ui.Box(c.Key("ck")).Size(9, 9).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				s := float32(3.1)
				path := new(ui.Path).MoveTo(cx-s, cy+.05*s).LineTo(cx-.28*s, cy+.72*s).LineTo(cx+s, cy-.62*s)
				pt.StrokePath(path, 1.35, col)
			})
			ui.Text(c, label).FontSize(textXs).FontWeight(400).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.78)).SingleLine()
		})
	default:
		ui.Text(c.Key("st"), label).FontSize(textXs).FontWeight(400).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.7)).SingleLine().Shrink(0)
	}
}

// leadMetaRow is agent · computer · state #12 · 3m.
func leadMetaRow(c *ui.Context, p *theme.Palette, ch api.LeadChild, now time.Time, phase float64) {
	before, state, after := leadMeta(ch, now)
	agentPart := strings.TrimSuffix(before, " · ")
	agoPart := strings.TrimPrefix(after, " · ")
	ui.Row(c.Key("meta")).Grow(1).MinWidth(0).Height(18).AlignItems(ui.Center).Gap(4.5).Children(func() {
		ui.Text(c.Key("ag"), agentPart).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		ui.Text(c.Key("s1"), "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.55)).Shrink(0)
		leadCardStateBadge(c, p, leadStands(&ch), state, phase)
		if ch.PR != nil && ch.PR.Number > 0 {
			hdsPRBadge(c, p, leadPRHds(ch.PR))
		}
		if agoPart != "" {
			ui.Text(c.Key("s2"), "·").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.55)).Shrink(0)
			ui.Text(c.Key("tm"), agoPart).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(.72)).SingleLine().Shrink(0)
		}
	})
}

// leadCard is one thread: agent mark and title; agent · computer · state
// #12 · 3m; what it asks, else its last reply, in two lines. A click opens it
// in the panel; ⋯ or a right click, its menu.
func (a *App) leadCard(c *ui.Context, p *theme.Palette, r *leadRef, ch api.LeadChild, now time.Time, phase float64, dim bool) {
	wrap := ui.Box(c).FillWidth() // the caller keys it
	hover := wrap.Hovered() || r.menu == ch.Ref
	active := !dim && leadStateActive(leadStands(&ch))
	wrap.Children(func() {
		b := ui.ButtonBase(c.Key("card")).FillWidth().Column().AlignItems(ui.Start).Padding(8.125, 9.75, 8.125, 9.75).Radius(10).Gap(3.25).Label(leadTitle(ch.Title))
		if hover {
			b.Background(p.Muted.Alpha(.5))
		}
		b.Transition(colorFade(hoverDuration))
		if dim {
			b.Opacity(.72)
		}
		titleCol := p.Foreground
		titleWeight := 500
		replyCol := p.MutedForeground.Alpha(.88)
		if !active {
			titleCol = p.Foreground.Alpha(.66)
			titleWeight = 400
			replyCol = p.MutedForeground.Alpha(.64)
		}
		b.Children(func() {
			ui.Row(c.Key("t")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
				leadAgentMark(c, p, ch.Agent, 14)
				ui.Text(c, leadTitle(ch.Title)).FontSize(mgText).FontWeight(titleWeight).LineHeight(lhSm).TextColor(titleCol).
					SingleLine().Ellipsis("…").MinWidth(0).Grow(1).TextAlign(ui.Start)
				if hover {
					ui.Box(c.Key("slot")).Size(22, 18).Shrink(0) // where ⋯ sits
				} else {
					leadDotView(c.Key("dot"), p, leadStands(&ch), 6.5, phase)
				}
			})
			// Fixed 18px meta row height prevents vertical shift when a thread transitions working -> done.
			ui.Row(c.Key("m")).FillWidth().Height(18).AlignItems(ui.Center).Padding(0, 0, 0, 20.5).Children(func() {
				leadMetaRow(c, p, ch, now, phase)
			})
			// What it asks or needs, while it waits; else its last reply.
			s := leadAskLine(r.leadAskOf(&ch))
			if s == "" && leadCIFailed(&ch) {
				s = leadCIFailedText()
			}
			if s != "" {
				replyCol = p.Foreground.Alpha(.82)
			} else if ch.LastReply != nil {
				s = strings.Join(strings.Fields(*ch.LastReply), " ")
			}
			if s != "" {
				ui.Text(c.Key("r"), s).FontSize(12).LineHeight(1.45).TextColor(replyCol).MaxLines(2).Ellipsis("…").FillWidth().
					Padding(1.625, 0, 0, 20.5).TextAlign(ui.Start)
			}
		})
		if railCol, ok := leadCardRailColor(p, leadStands(&ch)); ok && !dim {
			ui.Box(c.Key("rail")).Absolute().Left(2).Top(9).Bottom(9).Width(2).Radius(1).Background(railCol).IgnoreInput(true)
		}
		if b.Clicked() {
			a.leadDetailOpen(r, ch)
		}
		if b.RightClicked() {
			bb := b.Bounds()
			x, y, _ := b.PointerPosition()
			r.menu, r.menuX, r.menuY = ch.Ref, bb.X+x, bb.Y+y
		}
		if hover {
			m := ui.ButtonBase(c.Key("more")).Absolute().Top(6.5).Right(6.5).Size(22, 22).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("lead.more", "More"))
			if m.Hovered() || r.menu == ch.Ref {
				m.Background(p.Muted)
			}
			m.Children(func() { ui.Icon(c, luEllipsis).Size(14, 14).TextColor(p.MutedForeground) })
			if m.Clicked() {
				mb := m.Bounds()
				r.menu, r.menuX, r.menuY = ch.Ref, mb.X, mb.Y+mb.H+4
			}
		}
	})
}

// leadArchivedFold is "Archived (n)", folded until clicked.
func (a *App) leadArchivedFold(c *ui.Context, p *theme.Palette, r *leadRef, archived []api.LeadChild, now time.Time) {
	b := ui.ButtonBase(c.Key("arch")).FillWidth().Height(30).Padding(0, 6.5).Margin(9.75, 0, 0, 0).Radius(radiusMd).Justify(ui.Start).AlignItems(ui.Center).Gap(4.875)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ic := ui.Icon(c.Key("chev"), leadIcChevronR).Size(12, 12).TextColor(fg).Shrink(0)
		ic.Rotate(ic.AnimateWith(leadChevKey{}, 90*boolf(r.showArchived), 180*time.Millisecond, ui.CubicBezier(.77, 0, .175, 1)))
		ui.Text(c, i18n.T("lead.archived", "Archived ({{count}})", "count", strconv.Itoa(len(archived)))).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
	})
	if b.Clicked() {
		r.showArchived = !r.showArchived
	}
	hdcReveal(c, "arch-list", r.showArchived, func() {
		for _, ch := range archived {
			a.leadCard(c.Key("a-"+ch.Ref), p, r, ch, now, 0, true)
		}
	})
}

// leadCardMenu is a card's menu: Open, Archive (Unarchive), Delete.
func (a *App) leadCardMenu(c *ui.Context, p *theme.Palette, r *leadRef) {
	open := r.menu != ""
	if open {
		r.menuShown = r.menu
	}
	if !r.menuPres.shown(open) {
		return
	}
	var ch *api.LeadChild
	for i := range r.links.Children {
		if r.links.Children[i].Ref == r.menuShown {
			ch = &r.links.Children[i]
		}
	}
	if ch == nil {
		r.menu, r.menuPres = "", presence{}
		return
	}
	const w = 156
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "lead-card-menu", p, w)
		x, y, dx := mrCtxPosC(c, r.menuX, r.menuY, w, panel.LayoutBounds().H)
		panel.Absolute().Left(x).Top(y)
		r.menuPres.radix(panel, open, dx, 0, .5, .5)
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			r.menu = ""
		}
		panel.FocusGroup(ui.Vertical)
		panel.Children(func() {
			if sbMenuItem(c, p, "open", leadIcOpen, p.Foreground, i18n.T("lead.openThread", "Open"), p.Foreground, nil).Clicked() && open {
				r.menu = ""
				a.leadOpen(ch.Open)
			}
			label := i18n.T("lead.archive", "Archive")
			if ch.Archived {
				label = i18n.T("lead.unarchive", "Unarchive")
			}
			if sbMenuItem(c, p, "archive", leadIcArchive, p.Foreground, label, p.Foreground, nil).Clicked() && open {
				r.menu = ""
				a.leadArchive(r, ch.Ref, !ch.Archived)
			}
			if ch.Deletable && sbMenuItem(c, p, "del", luTrash2, p.Destructive, i18n.T("herdr.menu.delete", "Delete…"), p.Destructive, nil).Clicked() && open {
				r.menu = ""
				r.del, r.delOpen = *ch, true
			}
		})
	})
}

// leadDeleteDialog asks before a thread is deleted with its chat.
func (a *App) leadDeleteDialog(c *ui.Context, p *theme.Palette, r *leadRef) {
	cancel := func() { r.delOpen = false }
	desc := i18n.T("sidebar.deleteConfirm.description", "This thread moves to Recently Deleted, where you can restore it within 30 days.")
	if r.del.Kind == "herdr" {
		desc = i18n.T("herdr.delete.description", "The agent quits and the chat leaves Alma, its archive and past sessions included.")
	}
	g3AlertDialog(c, p, "lead-delete", &r.delPres, r.delOpen, cancel, i18n.T("herdr.delete.title", "Delete {{name}}?", "name", r.del.Title), desc, func() {
		if g3AlertButton(c.Key("cancel"), p, false, i18n.T("common.cancel", "Cancel")).Clicked() && r.delOpen {
			cancel()
		}
		if g3AlertButton(c.Key("ok"), p, true, i18n.T("herdr.delete.action", "Delete")).Clicked() && r.delOpen {
			cancel()
			a.leadDelete(r, r.del.Ref)
		}
	})
}

// ---- The composer, the sidebar, the menus ----

// leadPlaceholder is a lead chat's empty composer.
func (a *App) leadPlaceholder(ph, key string, home bool) string {
	if home || key == "" || !a.leadActive(leadAlmaRef(key)) {
		return ph
	}
	return i18n.T("lead.placeholder", "Describe the goal — the lead splits it into threads")
}

// leadHerdrPlaceholder is a herdr chat's empty composer in lead mode.
func (a *App) leadHerdrPlaceholder(ph string, sel *hdcSel) string {
	if !a.leadActive(leadSelRef(sel)) {
		return ph
	}
	return i18n.T("lead.placeholder", "Describe the goal — the lead splits it into threads")
}

// leadSidebarMark is the small mark on a lead chat's row; in the primary
// color while one of its threads needs the person.
func (a *App) leadSidebarMark(c *ui.Context, p *theme.Palette, threadID string) sbInk {
	s, ok := a.leadSummary(leadAlmaRef(threadID))
	if !ok || !s.Active && s.Counts.Total == 0 {
		return sbInk{}
	}
	col := p.MutedForeground.Alpha(.75)
	if s.Counts.NeedsYou > 0 {
		col = p.Primary
	}
	return sbInk{ui.Icon(c.Key("lead-mark"), leadIcMark).Size(12, 12).TextColor(col).Shrink(0), col}
}

// leadNewMenu is the Alma pen's right-click menu: New chat, New lead.
func (a *App) leadNewMenu(c *ui.Context, p *theme.Palette, pen ui.Element) {
	m := &a.leadHub().newMenu
	if pen.RightClicked() {
		bb := pen.Bounds()
		m.open, m.x, m.y = true, bb.X, bb.Y+bb.H+4
	}
	if !m.pres.shown(m.open) {
		return
	}
	open := m.open
	const w = 156
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "lead-new-menu", p, w)
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, panel.LayoutBounds().H)
		panel.Absolute().Left(x).Top(y)
		m.pres.radix(panel, open, dx, 0, 0, 0)
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			m.open = false
		}
		panel.FocusGroup(ui.Vertical)
		panel.Children(func() {
			if sbMenuItem(c, p, "chat", icNewChat, p.Foreground, i18n.T("sidebar.newChat", "New Chat"), p.Foreground, nil).Clicked() && open {
				m.open = false
				a.newChat()
			}
			if sbMenuItem(c, p, "lead", leadIcMark, p.Foreground, i18n.T("lead.newLead", "New lead"), p.Foreground, nil).Clicked() && open {
				m.open = false
				a.leadNewLead()
			}
			if sbMenuItem(c, p, "legion", lgIFlag, p.Foreground, i18n.T("legion.title", "Legion"), p.Foreground, nil).Clicked() && open {
				m.open = false
				a.lgOpen()
			}
		})
	})
}

// leadThreadMenuItems are an Alma chat's menu's Lead items: Hand off…,
// and Lead mode with its check.
func (a *App) leadThreadMenuItems(c *ui.Context, p *theme.Palette, t *api.Thread, item func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool, check func(key string, icon *ui.SVG, label string, on bool) bool, close func()) {
	if t == nil || t.IsIncognito || a.client == nil {
		return
	}
	ref := leadAlmaRef(t.ID)
	if item("lead-handoff", leadIcForward, p.Foreground, i18n.T("lead.handoff.menu", "Hand off…"), p.Foreground) {
		close()
		a.leadHandoffOpen(ref)
	}
	on := a.leadActive(ref)
	if check("lead-mode", leadIcMark, i18n.T("lead.mode", "Lead mode"), on) {
		close()
		a.leadSetMode(ref, !on)
	}
}

// leadPanelRightmost is whether the Lead panel meets the window's right
// edge: no artifact panel or dock is open beside it (view.go's order).
func (a *App) leadPanelRightmost() bool {
	ap := a.apS()
	if ap.open && len(ap.arts) > 0 && !ap.full {
		return false
	}
	return !a.artS().open
}
