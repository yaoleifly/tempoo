package app

// Unified horizontal side-panel animation tracker for the main conversation
// pane (view.go's root Row: sbLayer | main | leadPanel | apPanel | artDock).
//
// Whenever any flanking sidebar or right-hand panel animates open or closed,
// main changes width every frame. Without width holding, every visible chat
// row (and in Herdr chat, every un-culled group in the transcript window)
// re-measures and re-wraps text at a brand-new float width on every single
// frame — which is especially costly on Windows DirectWrite (Discord: tovelo).
//
// paneChromeBegin runs right after sbLayer and right before main so main
// knows the combined current and settled widths of ALL four flanking panels
// on every frame (including frame 0 of a toggle, mid-animation reversals,
// simultaneous multi-panel animations, and the final settled frame).

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// paneChromeState is the window's horizontal side-panel geometry for the
// current frame, computed before main builds.
type paneChromeState struct {
	winW       float32 // window width this frame
	restWinW   float32 // window width when all side panels were last settled
	sideNow    float32 // sum of flanking horizontal side panel widths now
	sideTarget float32 // sum of flanking horizontal side panel widths once settled
	sideRest   float32 // sideTarget when all side panels were last settled
	rightNow   float32 // the panels right of main (Lead, artifact, dock) now
	mainNow    float32 // max(0, winW - sideNow)
	mainTarget float32 // max(0, winW - sideTarget)
	animating  bool    // true while any flanking side panel is mid-slide (not user-dragged)
	resizing   bool    // true while the user is actively dragging a side panel edge
}

// targetDelta is how much wider main will be once all animating side panels
// settle, relative to its last resting layout.
func (pc *paneChromeState) targetDelta() float32 {
	return (pc.winW - pc.restWinW) + (pc.sideRest - pc.sideTarget)
}

// curDelta is how much wider main is on this frame, relative to its last
// resting layout.
func (pc *paneChromeState) curDelta() float32 {
	return (pc.winW - pc.restWinW) + (pc.sideRest - pc.sideNow)
}

// paneChromeBegin snapshots the current and settled widths of all horizontal
// side panels (left sidebar, Lead panel, Artifact panel, Artifacts dock)
// before main builds.
func (a *App) paneChromeBegin(c *ui.Context) {
	winW, _ := c.Size()
	reduceMotion := c.Preferences().ReduceMotion

	// 1. Left sidebar (sbLayer already ran before paneChromeBegin).
	sbCur := a.sb.fv.mainLeft
	sbTarget := a.sb.fv.mainTarget
	sbAnim := a.sb.fv.mainAnimating && !reduceMotion
	sbResize := a.sb.resizing

	// 2. Lead panel (right).
	leadCur, leadTarget, leadAnim := a.leadPanelChrome(reduceMotion)

	// 3. Artifact panel (right).
	apCur, apTarget, apAnim, apResize := a.apPanelChrome(winW, reduceMotion)

	// 4. Artifacts dock (right).
	dockCur, dockTarget, dockAnim, dockResize := a.artDockChrome(winW, leadTarget, apTarget, reduceMotion)

	sideNow := sbCur + leadCur + apCur + dockCur
	sideTarget := sbTarget + leadTarget + apTarget + dockTarget
	resizing := sbResize || apResize || dockResize
	animating := !resizing && (sbAnim || leadAnim || apAnim || dockAnim)

	pc := &a.pc
	pc.winW = winW
	pc.sideNow = sideNow
	pc.sideTarget = sideTarget
	pc.rightNow = leadCur + apCur + dockCur
	pc.mainNow = max(0, winW-sideNow)
	pc.mainTarget = max(0, winW-sideTarget)
	pc.resizing = resizing
	pc.animating = animating
	if !animating {
		pc.restWinW = winW
		pc.sideRest = sideTarget
	} else if pc.restWinW <= 0 {
		pc.restWinW = winW
		pc.sideRest = sideNow
	}
}

// paneChromeAnimating reports whether any flanking horizontal panel beside
// main is currently mid-slide (not user-dragged).
func (a *App) paneChromeAnimating() bool {
	return a.pc.animating || a.sbAnimating() || a.artDockAnimating() || a.leadPanelAnimating() || a.apPanelAnimating()
}

// leadCurrentRef returns the lead ref of the currently routed conversation
// (Alma thread or Herdr pane), or "" when none is shown.
func (a *App) leadCurrentRef() string {
	if a.current != "" {
		return leadAlmaRef(a.current)
	}
	if sel := a.hdcSelection(); sel != nil {
		return leadSelRef(sel)
	}
	return ""
}

// leadPanelChrome returns the Lead panel's current width, target width, and
// whether it is animating, evaluated BEFORE main runs so frame 0/1 of open
// and close transitions already know the settled width.
func (a *App) leadPanelChrome(reduceMotion bool) (cur, target float32, animating bool) {
	leadHubsMu.Lock()
	h := leadHubs[a]
	leadHubsMu.Unlock()
	if h == nil {
		return 0, 0, false
	}
	curRef := a.leadCurrentRef()
	refID := h.panelRef
	if refID == "" && h.panelBack != "" {
		if rb := h.refs[h.panelBack]; rb != nil && rb.links != nil && rb.links.Lead != nil && rb.ref == curRef {
			refID = h.panelBack
		}
	}
	r := h.refs[refID]
	open := false
	if r != nil && r.links != nil && r.links.Lead != nil {
		if r.ref == curRef || (h.frame > 0 && r.want >= h.frame) || (h.frame > 0 && r.want+1 >= h.frame && a.cvRoute() == h.panelRoute) {
			open = true
		}
	}
	if open {
		target = leadPanelW
	}
	if reduceMotion {
		return target, target, false
	}
	cur = h.panelCurW
	animating = h.panelAnimating || math.Abs(float64(target-cur)) > 0.5
	return cur, target, animating
}

// apPanelChrome returns the Artifact panel's current width, target width,
// whether it is animating, and whether the user is resizing it.
func (a *App) apPanelChrome(winW float32, reduceMotion bool) (cur, target float32, animating, resizing bool) {
	apStatesMu.Lock()
	s := apStates[a]
	apStatesMu.Unlock()
	if s == nil {
		return 0, 0, false, false
	}
	shown := s.open && len(s.arts) > 0 && s.thread == a.current && !s.full
	if shown {
		maxW := a.apMaxWidth(winW)
		w := s.width
		if w > maxW && !s.resizing {
			w = maxW
		}
		target = min(max(w, apMinWidth), maxW)
	}
	resizing = s.resizing
	if !s.wasShown || resizing || reduceMotion {
		return target, target, false, resizing
	}
	cur = s.rendered
	animating = s.animating || math.Abs(float64(target-cur)) > 0.5
	return cur, target, animating, false
}

// artDockChrome returns the Artifacts dock's current width, target width,
// whether it is animating, and whether the user is actively dragging it.
func (a *App) artDockChrome(winW, leadTarget, apTarget float32, reduceMotion bool) (cur, target float32, animating, resizing bool) {
	s := a.artS()
	open := s.open && a.artOwner() != ""
	var minW float32
	if open {
		effW := a.artEffectiveWidthWith(winW, apTarget+leadTarget)
		target = effW
		minW = min(effW, artMinWidth)
	}
	resizing = s.resizing && !s.snapping
	if resizing || reduceMotion || s.hdSnap {
		return target, target, false, resizing
	}
	cur = s.curW
	if open && cur < minW {
		cur = minW
	}
	animating = s.animating || math.Abs(float64(target-cur)) > 0.5
	return cur, target, animating, false
}

type (
	paneListRestKey struct{}
	paneRowRestKey  struct{}
	paneGutterKey   struct{}
	hdcRestWKey     struct{}
)

// paneHoldRowW computes the held content width for rows inside mainpane's
// virtualized chat list during any horizontal side-panel animation.
// Returns (holdRowW, curListW): when holdRowW > 0, rows should set Width(holdRowW)
// so text wraps at most once for the whole animation and never jiggles under
// ccwMaxW or 1-frame-stale Bounds().W.
func (a *App) paneHoldRowW(pane ui.Element, ts *threadState, split bool, ll, lrDef float32) (holdRowW, curListW float32) {
	restListW := ui.Local(pane, paneListRestKey{}, func() float32 { return 0 })
	restRowW := ui.Local(pane, paneRowRestKey{}, func() float32 { return 0 })
	restGutter := ui.Local(pane, paneGutterKey{}, func() float32 { return 0 })
	if restListW == nil || restRowW == nil || restGutter == nil {
		return 0, 0
	}
	lb := pane.LayoutBounds()
	pc := &a.pc
	if !pc.animating {
		if lb.W > 0 {
			*restListW = lb.W
		}
		return 0, lb.W
	}
	if split {
		return *restRowW, lb.W
	}
	var targetListW float32
	switch {
	case *restListW > 0:
		curListW = max(*restListW+pc.curDelta(), 0)
		targetListW = max(*restListW+pc.targetDelta(), 0)
	case pc.mainTarget > 0 && !a.qwQuickChat() && !a.cvTeamPaneBuilding():
		curListW = pc.mainNow
		targetListW = pc.mainTarget
	default:
		return *restRowW, lb.W
	}
	targetLR := a.t2ListPadRTarget(ts, lrDef)
	tEl, tEr := ccwExtra(targetListW, a.ccwMaxW(), ll, targetLR)
	w := targetListW - (ll + tEl) - (targetLR + tEr) - *restGutter
	if w > 0 {
		return w, curListW
	}
	return 0, curListW
}

// paneNoteRestRow records a resting chat row's laid-out width so the next
// panel animation knows the resting row width (used in splits and for
// classic scrollbar gutter detection).
func (a *App) paneNoteRestRow(pane, row ui.Element) {
	if a.pc.animating {
		return
	}
	if rw := row.LayoutBounds().W; rw > 0 {
		if restRowW := ui.Local(pane, paneRowRestKey{}, func() float32 { return 0 }); restRowW != nil {
			*restRowW = rw
		}
	}
}

// paneNoteRestGutter records any classic scrollbar gutter subtracted from
// listW so target row widths match to the pixel under retro themes too.
func (a *App) paneNoteRestGutter(pane ui.Element, listW, ll, lr, el, er float32) {
	if a.pc.animating || listW <= 0 {
		return
	}
	restRowW := ui.Local(pane, paneRowRestKey{}, func() float32 { return 0 })
	restGutter := ui.Local(pane, paneGutterKey{}, func() float32 { return 0 })
	if restRowW == nil || restGutter == nil || *restRowW <= 0 {
		return
	}
	avail := listW - (ll + el) - (lr + er)
	if g := avail - *restRowW; g > 0.5 && g < 32 {
		*restGutter = g
	} else {
		*restGutter = 0
	}
}

// paneHdcColWidths computes Herdr chat's current column width (for smooth
// horizontal centering without 1-frame lag) and held row content width
// (so hdc-rows never re-wraps or disables hdcCull during any sidebar, Lead
// panel, Artifact panel, or Artifacts dock slide animation).
//
// A chat's first frame has no width measured yet: it takes the one the last
// chat had. Laid out for none, it stood out of its column for that frame,
// and the first message of a new chat jumped aside and back (postmortem/629).
func (a *App) paneHdcColWidths(chatCol ui.Element, sel *hdcSel, layoutW float32) (colW, holdContentW float32) {
	if s := a.hdcSt(); sel == nil || !a.hdcSplitShown(sel.HostID, sel.Pane.ID) {
		switch {
		case layoutW > 0:
			if !a.pc.animating {
				s.colW, s.colMain = layoutW, a.pc.mainNow
			}
		case s.colW > 0:
			layoutW = max(0, s.colW+a.pc.mainNow-s.colMain)
		default:
			layoutW = a.pc.mainNow
		}
	}
	restColW := ui.Local(chatCol, hdcRestWKey{}, func() float32 { return 0 })
	restGutter := ui.Local(chatCol, paneGutterKey{}, func() float32 { return 0 })
	colW = layoutW
	if restColW == nil || restGutter == nil {
		return colW, 0
	}
	pc := &a.pc
	if !pc.animating {
		if layoutW > 0 {
			*restColW = layoutW
		}
		return colW, 0
	}
	fullMain := *restColW > 0 && pc.restWinW > 0 && math.Abs(float64(*restColW-(pc.restWinW-pc.sideRest))) <= 1.5
	var targetColW float32
	switch {
	case fullMain:
		colW = max(*restColW+pc.curDelta(), 0)
		targetColW = max(*restColW+pc.targetDelta(), 0)
	case *restColW > 0:
		targetColW = *restColW
	case pc.mainTarget > 0 && (sel == nil || !a.hdcSplitShown(sel.HostID, sel.Pane.ID)):
		colW = pc.mainNow
		targetColW = pc.mainTarget
	}
	if targetColW > 0 {
		tRowsL, tRowsR, _, _ := a.hdcColumn(targetColW)
		if w := targetColW - 9.75 - tRowsL - tRowsR - *restGutter; w > 0 {
			holdContentW = w
		}
	}
	return colW, holdContentW
}

// paneHdcNoteRestGutter records any classic scrollbar gutter inside hdc-scroll
// at rest so held widths match to the pixel under retro themes too.
func (a *App) paneHdcNoteRestGutter(chatCol ui.Element, colW, rowsW float32) {
	if a.pc.animating || colW <= 0 || rowsW <= 0 {
		return
	}
	if restGutter := ui.Local(chatCol, paneGutterKey{}, func() float32 { return 0 }); restGutter != nil {
		if g := (colW - 9.75) - rowsW; g > 0.5 && g < 32 {
			*restGutter = g
		} else {
			*restGutter = 0
		}
	}
}

func (a *App) paneHdcRestGutter(chatCol ui.Element) float32 {
	if restGutter := ui.Local(chatCol, paneGutterKey{}, func() float32 { return 0 }); restGutter != nil {
		return *restGutter
	}
	return 0
}


// paneComposerW returns the composer column's current width for cmpInColumn,
// avoiding the 1-frame-stale col.Bounds().W lag during horizontal side-panel
// animations.
func (a *App) paneComposerW(col ui.Element, split bool) float32 {
	restW := ui.Local(col, paneListRestKey{}, func() float32 { return 0 })
	w := col.Bounds().W
	if w <= 0 && !split && a.pc.mainNow > 0 {
		w = a.pc.mainNow
	}
	if restW == nil {
		return w
	}
	if !a.pc.animating {
		if w > 0 {
			*restW = w
		}
		return w
	}
	if !split && *restW > 0 {
		return max(*restW+a.pc.curDelta(), 0)
	}
	return w
}
