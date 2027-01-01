package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The message list's overlays: the scroll-to-bottom button and the
// conversation timeline (ChatLayout / ConversationTimeline).

const (
	cvBtnSize     = 32.5 // w-10 h-10
	cvBtnBottom   = 26   // bottom: inputHeight + 26
	cvBtnDur      = 200 * time.Millisecond
	cvTlMinW      = 10
	cvTlMaxW      = 22
	cvTlSpacing   = 7
	cvTlDense     = 4
	cvTlMaxH      = 320
	cvTlTrackW    = 26 // w-8
	cvTlRight     = cgTlRight
	cvTlClose     = 140 * time.Millisecond // CLOSE_DELAY
	cvTlCardW     = 260                    // w-80
	cvTlPreview   = 400
	cvTlMinMsgs   = 5 // past this many messages the rail shows for one question too (cvTlWanted)
	cvTlBarBottom = 256
)

type cvScaleKey struct{}

// cvScrollButtonInner is the floating "Follow bottom" button, shown while the
// list does not follow its end: a 40px frosted circle (widening into a quiet
// monochrome pill when unseen messages arrived below), hover:scale-110 over
// 200ms, ArrowDown (or the loading orb while generating).
func (a *App) cvScrollButtonInner(c *ui.Context, p *theme.Palette, ts *threadState) {
	label := i18n.T("chat.followBottom", "Follow bottom")
	gen := a.generating[ts.id]
	unseen := ts.unseenBelow
	if gen {
		label = i18n.T("chat.followLiveReply", "Follow live reply")
	} else if unseen > 0 {
		label = i18n.T("chat.followNewMessages", "Jump to {{count}} new", "count", unseen)
	}
	b := ui.ButtonBase(c.Key("cv-scroll-bottom")).Height(cvBtnSize).MinWidth(cvBtnSize).Radius(cvBtnSize / 2).Label(label).Tooltip(label).Justify(ui.Center).AlignItems(ui.Center)
	if !gen && unseen > 0 {
		b.Padding(0, 12).Gap(5)
	} else {
		b.Width(cvBtnSize)
	}
	hovered := b.Hovered()
	fg := p.Foreground.Alpha(0.8)
	border := p.Border.Alpha(0.65)
	bg := p.Popover.Alpha(0.94)
	if p.Dark {
		fg = ui.RGBA(255, 255, 255, 0.8)
		border = ui.RGBA(255, 255, 255, 0.14)
		bg = p.Muted.Alpha(0.92)
	}
	if hovered {
		fg = p.Foreground
		if p.Dark {
			bg = p.Muted
		} else {
			bg = p.Popover
		}
	}
	// Clean translucent surface without BackdropBlur so scrolling under the
	// follow-bottom button avoids Metal encoder splits and offscreen blur passes.
	sc := float32(1)
	if hovered {
		sc = 1.1
	}
	if o := w3Cur.poi; o != nil { // flat and square, the accent on hover
		bg, fg = o.button(hovered, b.Pressed())
		b.Background(bg).Border(1, o.t.frame).ForceRadius(0)
		sc = 1
	} else {
		b.Background(bg).Border(1, border).Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25))
	}
	if sc = fadeValue(b, cvScaleKey{}, sc, cvBtnDur); sc != 1 {
		b.TransformOrigin(0.5, 0.5).Scale(sc, sc)
	}
	b.Children(func() {
		if gen {
			// LoadingOrb: the native spinner stands in for the orb.
			ui.Spinner(c).FontSize(textBody).TextColor(fg)
		} else {
			ui.Icon(c, cviArrowDown).Size(iconSize, iconSize).TextColor(fg)
			if unseen > 0 {
				ui.Text(c, itoa(unseen)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(fg)
			}
		}
	})
	if b.Clicked() {
		ts.unseenBelow = 0
		ls := a.chatListState(ts)
		ls.FollowEnd = true
		ls.ScrollToEnd()
	}
}

// cvRowEstimate is how tall a chat's row is taken to be until its rows
// are measured (ui.ListState.Estimate): at the list's default of 32 the
// first frame of a chat built the last 30 messages, each answer with its
// code and tables, of which 2 or 3 show; 40 MB and 30 ms on a 120 Hz
// display. Shorter rows, the list builds as it lays them out.
const cvRowEstimate = 240

// cvScrollButton places the button: left-1/2 -translate-x-1/2, bottom
// inputHeight + 26 (the list pane ends at the composer).
func (a *App) cvScrollButton(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts.data == nil || len(ts.data.Messages) == 0 || a.chatListState(ts).AtEnd() {
		return
	}
	ui.Row(c.Key("cv-scroll-row")).Absolute().Left(0).Right(0).Bottom(cvBtnBottom).Justify(ui.Center).PassThrough().Children(func() {
		a.cvScrollButtonInner(c, p, ts)
	})
}

// ---- conversation timeline ----

type cvTurn struct {
	msg    int // index of the turn's first message; -1: its prompt is not held yet
	title  string
	body   string
	length int
	width  float32
	card   bool // title and body are the hover card's (rgTlCardText), not the raw text
}

type cvTimeline struct {
	thread  string
	n       int
	lastID  string
	gen     bool
	ver     int  // the thread's lt.turnsVer the turns were built with
	srvOn   bool // and whether with its list of prompts
	turns   []cvTurn
	ids     []string // turn -> the message that opens it
	ofMsg   []int    // message index -> turn index
	hovered bool
	pointer int
	leftAt  time.Time
	jump    *cvTlJump // a click on a prompt not held yet, reading back to it
}

// cvTlJump is a click on a turn whose prompt is further back than the
// messages held: earlier pages are read until it is there, then the list
// goes to it.
type cvTlJump struct {
	thread, id string
	pages      int
	deadline   time.Time
}

// cvTlMaxPages is how many earlier pages a click reads back for its turn.
const cvTlMaxPages = 40

type cvTlKey struct{ i int }

// cvTurns groups the messages into prompt -> response turns, recomputed
// only when the list changes shape (not per frame).
func (a *App) cvTurns(ts *threadState) []cvTurn {
	tl := &a.cv.tl
	msgs := a.shownMsgs(ts)
	lastID := ""
	if len(msgs) > 0 {
		lastID = msgs[len(msgs)-1].ID
	}
	gen := a.generating[ts.id]
	var srv []api.ThreadTurn
	if ts.lt.earlier > 0 {
		srv = ts.lt.turns // lt_window.go: every prompt, while some are not held
	}
	if tl.thread == ts.id && tl.n == len(msgs) && tl.lastID == lastID && tl.gen == gen && tl.turns != nil &&
		tl.ver == ts.lt.turnsVer && tl.srvOn == (srv != nil) {
		return tl.turns
	}
	tl.thread, tl.n, tl.lastID, tl.gen, tl.ver, tl.srvOn = ts.id, len(msgs), lastID, gen, ts.lt.turnsVer, srv != nil
	tl.turns, tl.ids, tl.ofMsg = cvBuildTurns(msgs, srv, tl.turns[:0], tl.ids[:0], tl.ofMsg[:0])
	minL, maxL := 0, 1
	for i, t := range tl.turns {
		if i == 0 || t.length < minL {
			minL = t.length
		}
		maxL = max(maxL, t.length)
	}
	for i := range tl.turns {
		t := &tl.turns[i]
		// The card's text is made when its card shows (cvTimelineCard):
		// made for every turn here, a chat of 150 turns spent 30 ms of
		// the frame that opened it in toPreview's regexps.
		if maxL == minL {
			t.width = (cvTlMinW + cvTlMaxW) / 2
			continue
		}
		r := float32(t.length-minL) / float32(maxL-minL)
		t.width = float32(int((cvTlMinW+r*(cvTlMaxW-cvTlMinW))*4+0.5)) / 4
	}
	return tl.turns
}

// cvBuildTurns groups msgs into turns: each prompt opens one, the replies
// are its body. srv, when known, is every prompt on the thread's path
// while msgs is only its latest part (lt_window.go): the prompts before
// the first one held come first, as a title alone (msg -1), and the held
// turns follow, in their order. A held prompt srv lacks (one sent since
// it was asked for) stays after the one before it; the replies held
// before the first prompt held end the turn before it. A list that has
// none of the held prompts (another path) is left out: the held turns
// stand alone. It returns the turns, the message that opens each, and
// each message's turn; it fills the slices given.
func cvBuildTurns(msgs []api.Message, srv []api.ThreadTurn, turns []cvTurn, ids []string, ofMsg []int) ([]cvTurn, []string, []int) {
	var loc []cvTurn
	var locID []string
	lead := false // loc[0] is replies before the first prompt held
	locOf := make([]int, 0, len(msgs))
	cur := -1
	for i := range msgs {
		m := &msgs[i]
		role := m.Role()
		if role != "user" && role != "assistant" {
			locOf = append(locOf, max(cur, 0))
			continue
		}
		text := strings.TrimSpace(messageText(m)) // raw: toPreview needs the line starts (rg_timeline.go)
		if role == "user" || cur < 0 {
			t := cvTurn{msg: i, length: len(text)}
			if role == "user" {
				t.title = relayShown(text) // relay_note.go
			} else {
				t.body = text
				lead = true
			}
			loc = append(loc, t)
			locID = append(locID, m.ID)
			cur = len(loc) - 1
		} else {
			t := &loc[cur]
			if t.body == "" {
				t.body = text
			} else if text != "" {
				t.body += " " + text
			}
			t.length += len(text)
		}
		locOf = append(locOf, cur)
	}

	// The first held prompt the list has, by its place in the list.
	first := -1
	if srv != nil && len(loc) > 0 {
		pos := make(map[string]int, len(srv))
		for j, x := range srv {
			pos[x.ID] = j
		}
		for k, id := range locID {
			if k == 0 && lead {
				continue
			}
			if j, ok := pos[id]; ok && (first < 0 || j < first) {
				first = j
			}
		}
	}
	at := make([]int, len(loc)) // held turn -> its turn
	if first > 0 {
		held := make(map[string]bool, len(msgs))
		for i := range msgs {
			held[msgs[i].ID] = true
		}
		for _, x := range srv[:first] {
			if held[x.ID] {
				continue
			}
			text := strings.TrimSpace(x.Text)
			turns = append(turns, cvTurn{msg: -1, title: relayShown(text), length: len(text)})
			ids = append(ids, x.ID)
		}
	}
	for k := range loc {
		if k == 0 && lead && len(turns) > 0 {
			t := &turns[len(turns)-1]
			t.body, t.length = loc[0].body, t.length+loc[0].length
			at[0] = len(turns) - 1
			continue
		}
		at[k] = len(turns)
		turns = append(turns, loc[k])
		ids = append(ids, locID[k])
	}
	for _, k := range locOf {
		if k < len(at) {
			k = at[k]
		}
		ofMsg = append(ofMsg, k)
	}
	return turns, ids, ofMsg
}

// cvTlWanted: whether a chat of n messages, asked of them questions, has
// the rail. It takes a second question to have somewhere to jump to, which
// is a chat's third message, as on the phones (X: @LockUrLep).
func cvTlWanted(n, asked int) bool { return asked > 1 || n > cvTlMinMsgs }

// cvTimeline is ConversationTimeline: one marker per turn on a rail at
// the pane's right, the current turn darker, a preview card on hover,
// click to scroll there.
func (a *App) cvTimelineView(c *ui.Context, p *theme.Palette, ts *threadState, pane ui.Element) {
	if ts.data == nil {
		return
	}
	a.ltTurnsFetch(ts) // lt_window.go: every prompt, while some are not held
	if !t2TimelineShown(ts) {
		return
	}
	turns := a.cvTurns(ts)
	if len(turns) == 0 {
		return
	}
	tl := &a.cv.tl
	pb := pane.Bounds()
	if pb.H <= 0 {
		c.After(0)
		return
	}
	// The current turn: the last at the end, the first at the top, else
	// the row a quarter of the way down the viewport.
	cur := len(turns) - 1
	if !ts.list.AtEnd() {
		first, last := ts.list.Visible()
		if last >= first {
			row := first + (last-first)/4
			if first == 0 && ts.list.Offset() <= 4 {
				row = 0
			}
			if row < len(tl.ofMsg) {
				cur = tl.ofMsg[row]
			}
		}
	}
	if r := a.czJumpPinned(ts); r >= 0 && r < len(tl.ofMsg) {
		cur = tl.ofMsg[r] // the jump's target while it glides (cz_jump.go)
	}
	if j := tl.jump; j != nil && j.thread == ts.id {
		for i, id := range tl.ids {
			if id == j.id {
				cur = i // the turn a click is reading back to
				break
			}
		}
	}
	// The band between the title bar and the composer; the bar's
	// measurement falls back to 256px in the Electron build too.
	_ = a.cvTlRail(c, p, cvTlSrc{
		id: ts.id, turns: turns, cur: cur, ts: ts,
		zoneStart: float32(cvTlBarBottom + 16), zoneEnd: pb.Y + pb.H - 12 - rgTlInputLead,
		scrollTo: func(i int) { a.cvScrollToTurn(ts, i) },
	}, pane)
}

// cvTlSrc is what the rail shows: an Alma thread's turns, or an agent's
// chat's (hdc_timeline.go; ts nil: no multi-select, no file chips).
type cvTlSrc struct {
	id        string
	turns     []cvTurn
	cur       int
	ts        *threadState
	zoneStart float32 // the band it may take, on screen
	zoneEnd   float32
	scrollTo  func(i int)
}

// cvTlRail draws the rail for src in pane, centred on its band; nothing
// (false) when the band is too short for it.
func (a *App) cvTlRail(c *ui.Context, p *theme.Palette, src cvTlSrc, pane ui.Element) bool {
	tl := &a.cv.tl
	ts, turns, cur := src.ts, src.turns, src.cur
	pb := pane.Bounds()
	if len(turns) == 0 {
		return false
	}
	if pb.H <= 0 {
		c.After(0)
		return false
	}
	zoneStart, zoneEnd := src.zoneStart, src.zoneEnd
	room := zoneEnd - zoneStart
	trackCap := max(0, min(cvTlMaxH, room-2*8-8))
	spacing := float32(cvTlSpacing)
	total := float32(len(turns)-1) * spacing
	scrollable := false
	if total > trackCap {
		if s := trackCap / float32(len(turns)-1); s >= cvTlDense {
			spacing, total = s, trackCap
		} else {
			// Dense: the track scrolls (w5_timeline.go: wheel at 0.5×, held
			// while hovered; otherwise it follows the current turn).
			spacing, total, scrollable = cvTlDense, trackCap, true
		}
	}
	trackH := total + 8
	if trackH+16 > room {
		return false
	}
	center := float32(int((zoneStart+zoneEnd)/2+0.5)) - pb.Y
	maxScroll := float32(0)
	if scrollable {
		maxScroll = float32(len(turns)-1)*spacing - total
	}
	scroll := a.w5TlScroll(src.id, cur, spacing, total, maxScroll) // w5_timeline.go: held while hovered, wheel

	track := ui.Box(c.Key("cv-timeline")).Absolute().Right(cvTlRight).Top(center-trackH/2).Size(cvTlTrackW, trackH).Cursor(ui.CursorPointer)
	a.w5TlWheel(track, maxScroll) // w5_timeline.go
	hov := track.Hovered()
	pointer, pointerY := -1, float32(0)
	if hov {
		if _, y, ok := track.PointerPosition(); ok {
			pointerY = y + track.Bounds().Y
			pointer = max(0, min(len(turns)-1, int((y-4+scroll)/spacing+0.5)))
			tl.pointer = pointer
		}
	}
	// CLOSE_DELAY: leaving keeps the card for 140ms (crossing to it).
	now := c.Now()
	switch {
	case hov:
		tl.hovered, tl.leftAt = true, time.Time{}
	case tl.hovered:
		if tl.leftAt.IsZero() {
			tl.leftAt = now
		}
		if d := now.Sub(tl.leftAt); d >= cvTlClose {
			tl.hovered = false
		} else {
			c.After(cvTlClose - d)
		}
	}
	a.c4TimelineHaptic(pointer, pointerY, tl.hovered, len(turns), now) // c4_haptics.go: rail detents
	active := -1
	if tl.hovered {
		active = max(0, min(len(turns)-1, tl.pointer))
	}
	if track.Clicked() && pointer >= 0 {
		src.scrollTo(pointer)
	}
	track.Children(func() {
		lo := max(0, int((scroll-4)/spacing))
		hi := min(len(turns)-1, int((scroll+trackH+4)/spacing)+1)
		ui.Box(c).Absolute().Left(0).Right(0).Top(0).Bottom(0).Clip().PassThrough().Children(func() {
			for i := lo; i <= hi; i++ {
				y := float32(i)*spacing + 4 - scroll
				w := turns[i].width
				h := float32(1.5)
				col := p.MutedForeground.Alpha(0.3)
				switch {
				case i == active || i == pointer:
					h, col = 2, p.Foreground
				case i == cur:
					h, col = 2, p.Foreground.Alpha(0.7)
				default:
					w *= 0.55
				}
				if ts != nil && a.polTlSelected(ts, turns, i) {
					h, col = 2.5, p.Primary
				}
				m := ui.Box(c.Key(cvTlKey{i})).Absolute().Right(0).Top(y - h/2).Height(h).Radius(1).PassThrough()
				m.Opacity(w5TlFade(y, trackH, scroll, maxScroll)) // w5_timeline.go: the scrolled ends' mask
				w = m.AnimateWith(cvTlKey{}, w, hoverDuration, twEaseOut)
				m.Width(w).Background(m.AnimateColor(fgKey{}, col, ui.Animation{Duration: hoverDuration, Ease: twEaseOut}))
			}
		})
		if active >= 0 {
			a.cvTimelineCard(c, p, src, active, float32(active)*spacing+4-scroll, trackH)
		}
	})
	if ts != nil {
		a.polTlBar(c, p, ts, turns, center+trackH/2)
	}
	return true
}

// cvTimelineCard is the hover preview: w-80 rounded-2xl border bg-popover
// p-3.5 shadow-xl, the prompt (2 lines) over the reply (3 lines).
func (a *App) cvTimelineCard(c *ui.Context, p *theme.Palette, src cvTlSrc, i int, y, trackH float32) {
	ts, turns := src.ts, src.turns
	t := &turns[i]
	rgTlCardText(t) // rg_timeline.go: toPreview, capped; once a turn
	wrap := ui.Box(c.Key("cv-tl-card")).Absolute().Right(cvTlTrackW).PaddingEnd(6.5)
	h := wrap.Bounds().H
	if h <= 0 {
		h = 96
		c.After(0)
	}
	y = min(max(4, min(trackH-4, y)), trackH-h/2)
	wrap.Top(y - h/2)
	if wrap.Hovered() {
		a.cv.tl.leftAt = time.Time{}
		a.cv.tl.hovered = true
	}
	selClick := false
	var card ui.Element
	wrap.Children(func() {
		// Built inside wrap, so wrap lays it out (pol_timeline.go).
		card = popShadow(ui.Column(c).Width(cvTlCardW).Padding(11.375).Radius(13).Background(p.Popover).Border(1, p.Border), p).Clip().Cursor(ui.CursorPointer)
		card.Children(func() {
			if ts != nil {
				selClick = a.polTlSelectBtn(c, p, ts, turns, i)
			}
			ui.Text(c, t.title).FontSize(textBody).LineHeight(1.375).FontWeight(600).TextColor(p.Foreground).MaxLines(2).Ellipsis("…").PaddingEnd(19.5)
			if t.body != "" {
				ui.Text(c, t.body).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).MaxLines(3).Ellipsis("…").Margin(4.875, 0, 0, 0)
			}
			if ts != nil {
				a.w5TlChips(c, p, ts, turns, i) // w5_timeline.go
			}
		})
	})
	if card.Clicked() && !selClick {
		src.scrollTo(i)
	}
}

// cvScrollToTurn is scrollToMessage: the turn's prompt at the top, and the
// list stops following the bottom. A prompt further back than the messages
// held is read back to first (cvTlJumpTick).
func (a *App) cvScrollToTurn(ts *threadState, i int) {
	tl := &a.cv.tl
	turns := tl.turns
	if i < 0 || i >= len(turns) {
		return
	}
	if turns[i].msg >= 0 {
		tl.jump = nil
		a.czScrollToRow(ts, turns[i].msg) // behavior 'smooth' (cz_jump.go)
		if msgs := a.shownMsgs(ts); turns[i].msg < len(msgs) {
			a.n3aFlashImpact(ts.id, msgs[turns[i].msg].ID)
		}
		return
	}
	if i < len(tl.ids) {
		tl.jump = &cvTlJump{thread: ts.id, id: tl.ids[i], deadline: time.Now().Add(time.Minute)}
		a.update(func() {})
	}
}

// cvTlJumpTick reads earlier pages, one at a time, until the clicked
// turn's prompt is held, then goes to it; at most cvTlMaxPages, and not
// past the start of the path.
func (a *App) cvTlJumpTick(c *ui.Context, ts *threadState) {
	tl := &a.cv.tl
	j := tl.jump
	if j == nil {
		return
	}
	if j.thread != ts.id || time.Now().After(j.deadline) {
		tl.jump = nil
		return
	}
	msgs := a.shownMsgs(ts)
	if k := indexOf(msgs, j.id); k >= 0 {
		tl.jump = nil
		a.czScrollToRow(ts, k) // cz_jump.go
		a.n3aFlashImpact(ts.id, j.id)
		return
	}
	switch {
	case ts.lt.loading:
	case ts.lt.earlier > 0 && j.pages < cvTlMaxPages && len(msgs) > 0 && a.client != nil:
		if wait := time.Until(ts.lt.retryAt); wait > 0 {
			c.After(wait)
			return
		}
		j.pages++
		a.ltFetchEarlier(ts, msgs[0].ID) // lt_window.go
	default:
		tl.jump = nil // not on the path any more, or too far back
		return
	}
	c.After(50 * time.Millisecond)
}
