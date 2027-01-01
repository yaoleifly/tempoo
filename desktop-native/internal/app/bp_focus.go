package app

// Artifact focus mode (Chat.tsx artifactFocusMode + dockGeometry.ts): the
// dock takes the whole content area and the composer floats over the
// page's bottom edge as a pill, expanding into the full composer on
// click; the handle under it tucks it away, leaving a tab.

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	bpFcBottom    = 36
	bpFcTucked    = 88
	bpFcPeek      = 18
	bpFcHandleTuc = 22
	bpFcHandleDrp = 24
	bpFcReveal    = 48
	bpFcDur       = 300 * time.Millisecond
)

var bpFcEase = ui.CubicBezier(0.32, 0.72, 0, 1)

type bpFcWKey struct{}
type bpFcYKey struct{}
type bpFcHKey struct{}

// artFillPref keeps the dock filled across restarts: one setting for
// Alma Chat's dock and Herdr Chat's, as the dock's width is one. -v2: up
// to 0.4.1337 a Herdr chat's "Show terminal" (and a command that only
// draws on the agent's screen) saved it on without anyone asking, so the
// old key starts everyone unfilled once.
const artFillPref = "alma:artifact-dock-filled-v2"

// bpFocusActive: focus mode only counts while the dock is open on a thread
// or a herdr chat with a folder. It is a preference, as the width is: a
// chat without a dock, or the dock closed by a thread switch, leaves it
// as it was, and the next dock opens filled. Only Restore (the button, its
// shortcut, Esc) or the person closing the dock ends it.
func (a *App) bpFocusActive() bool {
	if !a.bpFocusPref() || !a.artS().open || a.artOwner() == "" {
		return false
	}
	if a.artHdMode() {
		// A computer's screen has the herdr page to itself.
		if _, _, screen := hdsRouteOf(a.cvRoute()); screen {
			return false
		}
	}
	return true
}

// bpFocusPref is the fill setting, whether or not a dock is on screen.
func (a *App) bpFocusPref() bool {
	b := a.bpS()
	if !b.focusLoaded {
		b.focusLoaded = true
		b.focusMode = artPrefBool(artFillPref, false)
	}
	return b.focusMode
}

// bpSetFocus enters or leaves focus mode; the composer starts as a pill.
// The dock's own width (s.width, the one dragged) is never touched: Restore
// lays the dock out at it again.
func (a *App) bpSetFocus(on bool) {
	b := a.bpS()
	b.focusLoaded = true
	if b.focusMode != on {
		artPrefSet(artFillPref, on)
	}
	b.focusMode = on
	b.fcExpanded, b.fcHidden = false, false
}

// artSetFill is the dock tab bar's fill button: focus mode, for every tab
// and for a herdr chat's dock as for a thread's. The browser's toolbar had
// a button of its own for it, and a herdr chat's Terminal a second way to
// a full-size terminal; the one button replaces both.
func (a *App) artSetFill(on bool) {
	a.bpSetFocus(on)
	a.artS().fillTipHold = true // artifacts_dock.go
}

// artFillLabel is the fill button's name and tooltip, with its keys:
// the shortcut (toggleDockFill) both ways, and Esc to restore.
func (a *App) artFillLabel(filled bool) string {
	keys := ""
	if v, ok := a.palBinding("toggleDockFill"); ok {
		keys = kbLabel(v)
	}
	if !filled {
		l := i18n.T("artifactsUi.dockFill", "Fill the window")
		if keys != "" {
			l += " (" + keys + ")"
		}
		return l
	}
	l := i18n.T("artifactsUi.dockRestore", "Restore")
	if keys != "" {
		return l + " (" + keys + " / Esc)"
	}
	return l + " (Esc)"
}

// bpFocusDockWidth is resolveDockWidth in focus mode: all the width the
// main sidebar leaves.
func (a *App) bpFocusDockWidth(winW float32) (float32, bool) {
	if !a.bpFocusActive() {
		return 0, false
	}
	return max(0, winW-a.artSidebarOccupied()-a.artPanelW()-a.leadPanelW()), true
}

// bpFocusBox is focusComposerBox: the floating composer's width and centre.
func (a *App) bpFocusBox(winW float32, collapsed bool) (w, centerX float32) {
	left := float32(0)
	if a.sidebarShown {
		left = a.sbLaidW()
	}
	areaW := max(0, winW-left)
	if collapsed {
		w = min(max(areaW*0.26, 220), 360)
	} else {
		w = min(max(areaW*0.72, 320), 720)
	}
	return w, left + areaW/2
}

// bpFocusPulse is activityPulse over the live assistant message.
func (a *App) bpFocusPulse() (current string, recent []string) {
	ts := a.states[a.current]
	if ts == nil || ts.data == nil || !a.generating[a.current] {
		return "", nil
	}
	msgs := a.shownMsgs(ts)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.Role() != "assistant" {
			continue
		}
		d := a.msgDerive(m, true)
		var phs []*msgPhase
		for gi := range d.groups {
			g := &d.groups[gi]
			for pi := range g.phases {
				phs = append(phs, &g.phases[pi])
			}
		}
		line := func(ph *msgPhase, live bool) string {
			verb, rest := msgPhaseLabelHeld(m, ph, live, msgThinkSeconds(m, ph), a.msgHeld)
			if rest != "" {
				return verb + " " + rest
			}
			return verb
		}
		for j, ph := range phs {
			if j == len(phs)-1 {
				current = line(ph, !msgPhaseSettled(m, ph))
			} else {
				recent = append(recent, line(ph, false))
			}
		}
		return current, recent
	}
	return "", nil
}

// bpFloating draws the floating composer stack while focus mode is on.
func (a *App) bpFloating(c *ui.Context, p *theme.Palette) {
	if !a.bpFocusActive() {
		return
	}
	// A herdr chat's floats too: the selected pane's composer, so the agent
	// can be written to while its dock fills the window.
	hs, hps := a.bpFcHerdr()
	// dock: neither an Alma thread nor a herdr pane — no composer to float.
	if a.current == "" && hps == nil {
		return
	}
	b := a.bpS()
	winW, winH := c.Size()
	gen, turn := a.generating[a.current], a.current
	if hps != nil {
		gen, turn = hps.sel.Pane.AgentStatus == "working", hps.key
	}
	if gen && b.fcTurnID != turn {
		b.fcTurnID, b.fcTurnAt = turn, nowMs()
	} else if !gen {
		b.fcTurnID, b.fcTurnAt = "", 0
	}
	// A send from the expanded composer settles it back into the pill.
	if b.fcExpanded && gen && !b.fcWasExpanded && a.bpFcDraft() == "" {
		b.fcExpanded = false
	}
	b.fcWasExpanded = gen

	// useBottomProximity: a pass-through layer reports the pointer.
	probe := ui.Box(c.Key("bp-fc-probe")).Absolute().Left(0).Top(0).Size(winW, winH).PassThrough()
	if _, y, _ := probe.PointerPosition(); y >= winH-bpFcReveal && y <= winH {
		b.fcNear = true
	} else {
		b.fcNear = false
	}
	b.fcNear = a.bzFocusNear(b.fcNear, winW, winH) // bz_focus.go: the cursor over the page

	collapsed := !b.fcExpanded || b.fcHidden
	up := !b.fcHidden || b.fcExpanded
	bw, cx := a.bpFocusBox(winW, collapsed)
	tw := bw
	if !up {
		tw = bpFcTucked
	}
	ty := float32(0)
	if !up {
		h := b.fcHeight
		switch {
		case b.fcNear && h > 0:
			ty = bpFcBottom + max(0, h-bpFcPeek)
		case h > 0:
			ty = bpFcBottom + h + 8
		default:
			ty = bpFcBottom
		}
	}
	stack := ui.Column(c.Key("bp-fc")).Absolute().Bottom(bpFcBottom)
	w := stack.AnimateWith(bpFcWKey{}, tw, bpFcDur, bpFcEase)
	y := stack.AnimateWith(bpFcYKey{}, ty, bpFcDur, bpFcEase)
	stack.Width(w).Left(cx-w/2).Translate(0, y)
	stack.Children(func() {
		// The handle: behind the composer's bottom edge at rest, sliding
		// out on approach. fa3: built first, so it paints under the
		// composer as Electron's z-[-1] does.
		if !b.fcHidden {
			out := b.fcNear || b.fcExpanded
			hd := ui.ButtonBase(c.Key("bp-fc-handle")).Absolute().Bottom(-bpFcHandleDrp).Left(w/2-16.25).Size(32.5, 16.25).
				Radius(999).Border(1, p.Border.Alpha(0.6)).Background(p.Background.Alpha(0.85)).BackdropBlur(24).
				AlignItems(ui.Center).Justify(ui.Center).Shadow(0, 10, 15, -3, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 4, 6, -4, ui.RGBA(0, 0, 0, 0.1)).
				Label(i18n.T("activity.focus.hideComposer", "Hide composer"))
			hy := hd.AnimateWith(bpFcHKey{}, -bpFcHandleTuc*(1-boolf(out)), bpFcDur, bpFcEase)
			hd.Translate(0, hy)
			fg := p.MutedForeground
			if hd.Hovered() {
				fg = p.Foreground
			}
			hd.Children(func() { ui.Icon(c, bpIChevronDown).Size(11.375, 11.375).TextColor(fg) })
			if out && hd.Clicked() {
				b.fcExpanded, b.fcHidden = false, true
			}
		}
		cur, recent := a.bpFocusPulse()
		a.cvFocusActivityCard(c, p, cur, recent, b.fcTurnAt)
		if collapsed {
			a.bpFcPill(c, p, gen)
		} else {
			card := ui.Column(c.Key("bp-fc-card")).FillWidth().Radius(32).Border(1, p.Border.Alpha(0.6)).
				Background(p.Background.Alpha(0.75)).BackdropBlur(24).Padding(8).Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25))
			card.Children(func() {
				if hps != nil {
					a.hdcComposer(c, p, hs, hps, hs.store.State())
					return
				}
				a.composer(c, p, false)
			})
			a.bzFocusCollapse(card) // bz_focus.go: settle on a press away from it
		}
	})
	if r := stack.Bounds(); r.H > 0 {
		b.fcHeight = r.H
	}
	a.bzNoteHost(stack.Bounds()) // bz_focus.go
}

// bpFcHerdr is the herdr pane whose composer floats over the filled dock:
// nil off the herdr page, or with no pane to write to.
func (a *App) bpFcHerdr() (*hdcState, *hdcPaneSt) {
	if a.current != "" || !a.artHdMode() {
		return nil, nil
	}
	sel := a.hdcSelection()
	if sel == nil || sel.Backend == nil {
		return nil, nil
	}
	s, ps := a.hdcSync(sel)
	if s.store == nil {
		return nil, nil
	}
	return s, ps
}

// bpFcDraft is the floating composer's text: the herdr pane's draft, or
// the Alma thread's.
func (a *App) bpFcDraft() string {
	if a.current == "" && a.artHdMode() {
		if sel := a.hdcSelection(); sel != nil {
			return a.hdcSt().draft(sel.HostID + ":" + sel.Pane.ID).text
		}
		return ""
	}
	return a.draft[a.current]
}

// bpFcPill is the idle pill (or, tucked, the tab that brings it back).
func (a *App) bpFcPill(c *ui.Context, p *theme.Palette, gen bool) {
	b := a.bpS()
	pill := ui.ButtonBase(c.Key("bp-fc-pill")).FillWidth().Height(39).Radius(999).Border(1, p.Border.Alpha(0.6)).
		Background(p.Background.Alpha(0.7)).BackdropBlur(24).AlignItems(ui.Center).Shadow(0, 10, 15, -3, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 4, 6, -4, ui.RGBA(0, 0, 0, 0.1))
	if b.fcHidden {
		pill.Justify(ui.Center).Label(i18n.T("activity.focus.showComposer", "Show composer"))
	} else {
		pill.Gap(8.125).Padding(0, 13) // gap-2.5 px-4 (13px rem)
	}
	fg := p.MutedForeground
	if pill.Hovered() {
		fg = p.Foreground
	}
	pill.Children(func() {
		ui.Icon(c, bpIMessageSquare).Size(13, 13).TextColor(fg).Opacity(0.7).Shrink(0)
		if b.fcHidden {
			return
		}
		label := i18n.T("chat.typing", "Type a message...")
		labelFg := fg
		if gen {
			if r := a.y2RetryFor(a.current); r != nil {
				label = r.label(y2RetryNow())
				labelFg = y2RetryFg(p)
			} else {
				label = i18n.T("chat.aiThinking", "Thinking...")
			}
		}
		ui.Text(c, label).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(labelFg).MaxLines(1).Ellipsis("…")
		if gen {
			cvLoadingOrb(c, p, 16)
		}
	})
	if pill.Clicked() {
		if b.fcHidden {
			b.fcHidden = false
			return
		}
		b.fcExpanded = true
	}
}

// bpFocusEsc: Esc settles an expanded composer, else leaves focus mode.
func (a *App) bpFocusEsc() {
	b := a.bpS()
	if b.fcExpanded {
		b.fcExpanded = false
		return
	}
	a.bpSetFocus(false)
}
