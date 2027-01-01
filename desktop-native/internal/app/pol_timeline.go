package app

import (
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"

	"github.com/egoist/mygo/ui"
)

// Timeline multi-select, as ConversationTimeline.tsx: a select button on
// the hover card toggles the turn, selected markers turn primary, and a
// pill under the track creates a snippet or a bundle from the picked
// turns (anchors in turn order). Clicking the track still only locates.

type polTlBtnKey struct{}
type polTlBarKey struct{ n int }

// polTlSync resets the selection when the thread changes (the TSX
// remounts the timeline per thread).
func (a *App) polTlSync(ts *threadState) *polState {
	st := a.pol()
	if st.tlThread != ts.id {
		st.tlThread = ts.id
		clear(st.tlSel)
	}
	return st
}

// polTlSelected reports whether turn i is picked; used by the markers
// (h-[2.5px] bg-primary).
func (a *App) polTlSelected(ts *threadState, turns []cvTurn, i int) bool {
	st := a.polTlSync(ts)
	if len(st.tlSel) == 0 || i < 0 || i >= len(turns) {
		return false
	}
	msgs := a.shownMsgs(ts)
	if turns[i].msg < 0 || turns[i].msg >= len(msgs) {
		return false
	}
	return st.tlSel[msgs[turns[i].msg].ID]
}

// polTlAnchors lists the selected turns' anchor ids in turn order.
func (a *App) polTlAnchors(ts *threadState, turns []cvTurn) []string {
	st := a.pol()
	msgs := a.shownMsgs(ts)
	var ids []string
	for _, t := range turns {
		if t.msg >= 0 && t.msg < len(msgs) && st.tlSel[msgs[t.msg].ID] {
			ids = append(ids, msgs[t.msg].ID)
		}
	}
	return ids
}

// polTlSelectBtn is the card's select toggle: absolute right-2 top-2
// size-6 rounded-full border; Plus (2.2) / Check (2.5) at 13px. It
// reports whether it took the click, so the card does not also locate.
func (a *App) polTlSelectBtn(c *ui.Context, p *theme.Palette, ts *threadState, turns []cvTurn, i int) bool {
	if i < 0 || i >= len(turns) || turns[i].msg < 0 || turns[i].msg >= len(a.shownMsgs(ts)) {
		return false
	}
	st := a.polTlSync(ts)
	id := a.shownMsgs(ts)[turns[i].msg].ID
	on := st.tlSel[id]
	label := i18n.T("references.timeline.select", "Select this turn")
	if on {
		label = i18n.T("references.timeline.deselect", "Deselect")
	}
	b := ui.ButtonBase(c.Key(polTlBtnKey{})).Absolute().Right(6.5).Top(6.5).Size(19.5, 19.5).Radius(9.75).
		Justify(ui.Center).AlignItems(ui.Center).Label(label)
	hov := b.Hovered()
	bg, border, fg := p.Background.Alpha(0.8), p.Border, p.MutedForeground
	switch {
	case on:
		bg, border, fg = p.Primary, p.Primary, p.PrimaryForeground
	case hov:
		border, fg = p.Primary, p.Primary
	}
	b.Background(bg).Border(1, border).Transition(colorFade(hoverDuration))
	b.Children(func() {
		if on {
			ui.Icon(c, polSCheck).Size(10.5625, 10.5625).TextColor(fg)
		} else {
			ui.Icon(c, polTPlus).Size(10.5625, 10.5625).TextColor(fg)
		}
	})
	if b.Clicked() {
		if on {
			delete(st.tlSel, id)
		} else {
			st.tlSel[id] = true
		}
		return true
	}
	return false
}

// polTlBar is the selection pill: absolute right-0 top-full mt-2 under
// the track, rounded-full border-border/70 bg-popover/95 py-1 pl-2.5
// pr-1 shadow-lg; "Create snippet (n)" | "Bundle" | clear.
func (a *App) polTlBar(c *ui.Context, p *theme.Palette, ts *threadState, turns []cvTurn, trackBottom float32) {
	st := a.polTlSync(ts)
	if len(st.tlSel) == 0 {
		return
	}
	n := 0
	for _, id := range a.polTlAnchors(ts, turns) {
		if id != "" {
			n++
		}
	}
	if n == 0 {
		return
	}
	T := i18n.T
	threadID := ts.id
	reset := func() { clear(a.pol().tlSel) }
	textBtn := func(key any, label string) bool {
		b := ui.ButtonBase(c.Key(key)).AlignItems(ui.Center).Label(label)
		fg := p.Foreground
		if b.Hovered() {
			fg = p.Primary
		}
		b.Children(func() {
			ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg).MaxLines(1).
				Transition(colorFade(hoverDuration))
		})
		return b.Clicked()
	}
	tipShadow(ui.Row(c.Key(polTlBarKey{})).Absolute().Right(cvTlRight).Top(trackBottom+6.5).AlignItems(ui.Center).Gap(3.25).
		Padding(3.25, 3.25, 3.25, 8.125).Radius(999).Background(p.Popover.Alpha(0.95)).Border(1, p.Border.Alpha(0.7)), p).
		BackdropBlur(12).
		Children(func() {
			if textBtn(polTlBarKey{1}, T("references.timeline.createSnippet", "Create snippet ({{count}})", "count", n)) {
				a.pjOpenSnippetDialog(threadID, a.polTlAnchors(ts, turns), reset)
			}
			ui.Box(c).Size(1, 9.75).Background(p.Border)
			if textBtn(polTlBarKey{2}, T("references.timeline.createBundle", "Bundle")) {
				a.pjOpenBundleDialog(threadID, a.polTlAnchors(ts, turns), reset)
			}
			x := ui.ButtonBase(c.Key(polTlBarKey{3})).Size(16.25, 16.25).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
				Label(T("references.timeline.clear", "Clear selection"))
			fg := p.MutedForeground
			if x.Hovered() {
				x.Background(p.Muted)
				fg = p.Foreground
			}
			x.Transition(colorFade(hoverDuration)).Children(func() {
				ui.Icon(c, polX).Size(9.75, 9.75).TextColor(fg)
			})
			if x.Clicked() {
				reset()
			}
		})
}
