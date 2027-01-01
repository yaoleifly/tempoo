package app

// The conversation timeline in an agent's chat: Alma's chat's rail
// (chatview_list.go, cvTlRail), one marker per turn, the turn in view
// darker, the preview card on hover, a click to go there. The turns are
// the session's: each message you sent opens one, the agent's replies are
// its body. The chat builds only a window of a long session
// (hdc_window.go), so where each turn is comes from the turns built in the
// last frame (hdc_turnjump.go, hdcTurnSeen), and a click on one outside
// the window has the window reach out to it first, as a cite's jump does.

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type hdcTlSt struct {
	n       int
	lastID  string
	lastLen int
	ver     int    // srvVer the turns were built with
	sendN   int    // the messages on their way they were built with
	sendID  string // and the last of them
	srvOn   bool   // and whether with the computer's list
	turns   []cvTurn
	ids     []string       // turn -> the item that opens it
	of      map[string]int // that item -> its turn
	where   []int8         // turn -> where its item is (hdcTlRead, …)
	top     int            // the turn the first item read is part of
	bottom  int            // the turn at the end of the chat
	// jump is the item a click goes to until it is built and the view
	// moves there; pin, 1 + the turn shown current while it glides.
	jump    string
	tries   int
	pages   int // older pages read for the jump
	pin     int
	glided  bool
	leading bool       // turn 0 is what came before the first message sent
	cur     int        // the turn shown current in the last frame
	shown   bool       // the rail was drawn in the last frame
	band    [2]float32 // the band it was given, on screen

	// The session's every message sent, as the computer lists them
	// (herdr.ChatStore.Turns): the chat holds only the pages read, and the
	// rail built from those alone left out every earlier message and
	// numbered the rest from there. nil when it can't say (an older
	// computer): the turns read are the rail, as before.
	srv    []herdr.ChatTurn
	srvGen int    // the history (the store's generation) srv is from
	srvKey string // what srv answers: the store, its history, its last message sent
	srvAsk string // the key a request is on its way for
	srvVer int    // bumped when srv changes
}

// Where a turn's message is.
const (
	hdcTlRead    int8 = iota // read: in the chat's items
	hdcTlOlder               // before the pages read: a click reads back to it
	hdcTlNewer               // listed past what is read: it is on its way
	hdcTlGone                // listed amid what is read, but not in it
	hdcTlSending             // sent from here, not in the transcript yet
)

// hdcTlMaxPages is how many older pages a click reads back for its turn.
const hdcTlMaxPages = 40

// hdcTlStarts is whether it opens a turn: a message you sent.
func hdcTlStarts(it *herdr.ChatItem) bool { return it.Kind == herdr.KindUser && !it.Queued }

// hdcTlLastSent is the last message sent among the items read.
func hdcTlLastSent(all []herdr.ChatItem) string {
	for i := len(all) - 1; i >= 0; i-- {
		if hdcTlStarts(&all[i]) {
			return all[i].ID
		}
	}
	return ""
}

// hdcTlFetch asks the computer for the session's list of messages sent,
// in the background, while there are pages not read: for a new history,
// and again when a new message comes in.
func (a *App) hdcTlFetch(store *herdr.ChatStore, ps *hdcPaneSt, st *herdr.ChatState, all []herdr.ChatItem) {
	t := &ps.tl
	if store == nil || !st.HasOlder || st.Phase.Kind != "ready" {
		return
	}
	gen := st.Generation
	key := fmt.Sprintf("%p|%d|%s", store, gen, hdcTlLastSent(all))
	if key == t.srvKey || key == t.srvAsk {
		return
	}
	t.srvAsk = key
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		turns, ok := store.Turns(ctx)
		a.update(func() {
			if t.srvAsk != key {
				return // asked again since
			}
			t.srvAsk, t.srvKey = "", key
			switch {
			case ok:
				t.srv, t.srvGen = turns, gen
			case t.srvGen != gen:
				t.srv = nil
			default:
				return // the list from before stands
			}
			t.srvVer++
		})
	}()
}

// hdcTlTurns is the session's turns, built again only when they change (a
// new item, the last one growing, the list from the computer, a message
// on its way).
func hdcTlTurns(ps *hdcPaneSt, all []herdr.ChatItem, st *herdr.ChatState) []cvTurn {
	t := &ps.tl
	lastID, lastLen := "", 0
	if n := len(all); n > 0 {
		lastID, lastLen = all[n-1].ID, len(all[n-1].Text)
	}
	var srv []herdr.ChatTurn
	if st.HasOlder && t.srvGen == st.Generation {
		srv = t.srv
		if st.Redo != "" {
			// The list still has the turns a retry took away.
			for len(srv) > 0 && hdcItemIndex(all, srv[len(srv)-1].ID) < 0 {
				srv = srv[:len(srv)-1]
			}
		}
	}
	sendID := ""
	if n := len(st.Sending); n > 0 {
		sendID = st.Sending[n-1].ID
	}
	if t.turns != nil && t.n == len(all) && t.lastID == lastID && t.lastLen == lastLen &&
		t.ver == t.srvVer && t.sendN == len(st.Sending) && t.sendID == sendID && t.srvOn == (srv != nil) {
		return t.turns
	}
	t.n, t.lastID, t.lastLen, t.ver, t.sendN, t.sendID, t.srvOn = len(all), lastID, lastLen, t.srvVer, len(st.Sending), sendID, srv != nil
	hdcTlBuild(t, all, srv, st.Sending)
	return t.turns
}

// hdcTlBuild groups the session into turns: each message sent opens one,
// the agent's replies are its body. srv, when known, is every message
// sent in the session: those not read come in as a title alone, and the
// ones read that it lacks (a slash command the chat shows itself, one
// sent since it was asked for) go right after the nearest one before them
// that it has. A list that has none of those read is another session's
// (or its ids are not these): the turns read stand alone. sending, the
// messages on their way, come last.
func hdcTlBuild(t *hdcTlSt, all []herdr.ChatItem, srv []herdr.ChatTurn, sending []herdr.ChatItem) {
	var loc []cvTurn
	var locID []string
	lead := false // loc[0] is what came before the first message sent
	for i := range all {
		it := &all[i]
		if it.Kind != herdr.KindUser && it.Kind != herdr.KindAssistant || it.Queued {
			continue
		}
		text := strings.TrimSpace(it.Text)
		if hdcTlStarts(it) || len(loc) == 0 {
			tn := cvTurn{msg: i, length: len(text)}
			if it.Kind == herdr.KindUser {
				tn.title = relayShown(text) // relay_note.go
			} else {
				tn.body = text
				lead = true
			}
			loc = append(loc, tn)
			locID = append(locID, it.ID)
			continue
		}
		tn := &loc[len(loc)-1]
		if tn.body == "" {
			tn.body = text
		} else if text != "" {
			tn.body += " " + text
		}
		tn.length += len(text)
	}

	t.turns, t.ids, t.where, t.leading, t.top = t.turns[:0], t.ids[:0], t.where[:0], false, 0
	if t.of == nil {
		t.of = map[string]int{}
	}
	clear(t.of)
	add := func(tn cvTurn, id string, w int8) {
		t.of[id] = len(t.turns)
		t.turns = append(t.turns, tn)
		t.ids = append(t.ids, id)
		t.where = append(t.where, w)
	}

	pos := make(map[string]int, len(srv))
	for j, x := range srv {
		pos[x.ID] = j
	}
	// The list's turns read, by its index; the turns read it lacks, after
	// the listed one they follow (-1: before any).
	read := map[int]int{}
	after := map[int][]int{}
	first, last, prev := -1, -1, -1
	for k, id := range locID {
		if j, ok := pos[id]; ok && !(k == 0 && lead) {
			if _, dup := read[j]; !dup {
				read[j], prev = k, j
				if first < 0 {
					first = j
				}
				last = max(last, j)
				continue
			}
		}
		after[prev] = append(after[prev], k)
	}
	if first < 0 {
		for k := range loc {
			add(loc[k], locID[k], hdcTlRead)
		}
		t.leading = lead
	} else {
		for j := range srv {
			if j == first {
				for _, k := range after[-1] {
					if k == 0 && lead && len(t.turns) > 0 {
						// What came before the first message read ends
						// the turn before it.
						tn := &t.turns[len(t.turns)-1]
						tn.body, tn.length = loc[0].body, tn.length+loc[0].length
						t.of[locID[0]] = len(t.turns) - 1
						continue
					}
					add(loc[k], locID[k], hdcTlRead)
					t.leading = t.leading || k == 0 && lead
				}
			}
			if k, ok := read[j]; ok {
				add(loc[k], locID[k], hdcTlRead)
			} else {
				w := hdcTlGone
				if j < first {
					w = hdcTlOlder
				} else if j > last {
					w = hdcTlNewer
				}
				text := strings.TrimSpace(srv[j].Text)
				add(cvTurn{msg: -1, title: relayShown(text), length: len(text)}, srv[j].ID, w)
			}
			for _, k := range after[j] {
				add(loc[k], locID[k], hdcTlRead)
			}
		}
	}
	if len(locID) > 0 {
		t.top = t.of[locID[0]]
	}
	for i := range sending {
		text := strings.TrimSpace(sending[i].Text)
		add(cvTurn{msg: -1, title: relayShown(text), length: len(text)}, "sending:"+sending[i].ID, hdcTlSending)
	}
	t.bottom = len(t.turns) - 1
	for t.bottom > 0 && t.where[t.bottom] == hdcTlNewer {
		t.bottom--
	}

	minL, maxL := 0, 1
	for i, tn := range t.turns {
		if i == 0 || tn.length < minL {
			minL = tn.length
		}
		maxL = max(maxL, tn.length)
	}
	for i := range t.turns {
		tn := &t.turns[i]
		rgTlCardText(tn) // rg_timeline.go: toPreview, capped
		if maxL == minL {
			tn.width = (cvTlMinW + cvTlMaxW) / 2
			continue
		}
		r := float32(tn.length-minL) / float32(maxL-minL)
		tn.width = float32(int((cvTlMinW+r*(cvTlMaxW-cvTlMinW))*4+0.5)) / 4
	}
}

// hdcTlShown: whether the chat shows its rail (cvTlWanted).
func hdcTlShown(all []herdr.ChatItem) bool {
	n, asked := 0, 0
	for i := range all {
		if all[i].Queued {
			continue
		}
		switch all[i].Kind {
		case herdr.KindUser:
			n, asked = n+1, asked+1
		case herdr.KindAssistant:
			n++
		default:
			continue
		}
		if cvTlWanted(n, asked) {
			return true
		}
	}
	return false
}

// hdcTlCurrent is the turn in view: the last at the end, the first read
// at the top, else the one a quarter of the way down the view.
func hdcTlCurrent(ps *hdcPaneSt, view ui.Rect, n int) int {
	t := &ps.tl
	if t.pin > 0 && t.pin <= n {
		return t.pin - 1
	}
	if ps.atBottom || len(ps.turnIDs) == 0 {
		return max(0, min(n-1, t.bottom))
	}
	sc := &ps.scroll
	if ps.winTop && sc.Y <= 4 {
		return max(0, min(n-1, t.top))
	}
	line := view.Y + view.H/4
	cur := -1
	for _, id := range ps.turnIDs {
		if ps.turnY[id] > line {
			break
		}
		if i, ok := t.of[id]; ok {
			cur = i
		}
	}
	if cur < 0 {
		// Above the first turn built: that one, or what came before it
		// at the top of what is read.
		if i, ok := t.of[ps.turnIDs[0]]; ok {
			cur = i
			if ps.winTop && t.top < i {
				cur = t.top
			}
		} else {
			cur = t.bottom
		}
	}
	return max(0, min(n-1, cur))
}

// hdcTlGo starts the move to turn i: its message at the top of the view.
// One not read yet is read back to first (hdcTlReach); one on its way is
// at the end.
func (a *App) hdcTlGo(ps *hdcPaneSt, i int) {
	t := &ps.tl
	if i < 0 || i >= len(t.ids) {
		return
	}
	if w := t.where[i]; w == hdcTlNewer || w == hdcTlSending {
		t.jump, t.pin = "", 0
		ps.following, ps.wheelLeft = true, false
		ps.scroll.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: 240 * time.Millisecond, Ease: hdcEaseInOut})
		a.update(func() {})
		return
	}
	t.jump, t.tries, t.pages, t.pin, t.glided = t.ids[i], 0, 0, i+1, false
	if i == 0 && t.leading {
		ps.winTop = true // nothing marks where it starts: the top
	}
	ps.following = false
	a.update(func() {})
}

// hdcTlReach reads back, a page at a time, to the turn a click goes to
// while it is before the pages read: true while it waits for one. A turn
// still not read past hdcTlMaxPages pages, or once there are none left,
// is let go.
func hdcTlReach(t *hdcTlSt, st *herdr.ChatState, loadOlder func()) bool {
	i, ok := t.of[t.jump]
	if !ok || t.where[i] != hdcTlOlder {
		return false
	}
	t.tries = 0
	switch {
	case st.LoadingOlder:
	case st.HasOlder && t.pages < hdcTlMaxPages:
		t.pages++
		loadOlder()
	default:
		t.jump, t.pin = "", 0
		return false
	}
	return true
}

// hdcTlTick moves the view once the clicked turn is built, and lets the
// pin go when the move ends.
func (a *App) hdcTlTick(c *ui.Context, ps *hdcPaneSt, st *herdr.ChatState, loadOlder func()) {
	t := &ps.tl
	sc := &ps.scroll
	if t.jump != "" && hdcTlReach(t, st, loadOlder) {
		c.AnimationFrame()
		return
	}
	if t.jump != "" {
		y, ok := ps.turnY[t.jump]
		top := t.leading && len(t.ids) > 0 && t.jump == t.ids[0]
		if !ok && !top {
			if t.tries++; t.tries > 60 {
				t.jump, t.pin = "", 0 // it left the chat
				return
			}
			c.AnimationFrame()
			return
		}
		view := sc.Bounds(c)
		to := float32(0)
		if !top {
			to = min(max(0, min(sc.Y, sc.MaxY)+y-view.Y-13-a.hdcFindRoom(ps)), sc.MaxY)
		}
		ps.following = false
		if to >= sc.MaxY-1 {
			ps.following, ps.wheelLeft = true, false
			sc.ScrollTo(0, math.MaxFloat32, ui.Animation{Duration: 240 * time.Millisecond, Ease: hdcEaseInOut})
		} else {
			sc.ScrollTo(0, to, ui.Animation{Duration: 240 * time.Millisecond, Ease: hdcEaseInOut})
		}
		ps.jumpFlashID, ps.jumpFlashAt = t.jump, time.Now()
		t.jump, t.glided = "", true
		c.AnimationFrame()
		return
	}
	if t.pin > 0 && t.glided && !sc.Scrolling() {
		t.pin, t.glided = 0, false
	}
}

// hdcTimeline draws the rail in the chat's scroll area wrap, in the band
// from below its top to above the composer (wrap ends where the composer
// starts).
func (a *App) hdcTimeline(c *ui.Context, p *theme.Palette, store *herdr.ChatStore, st *herdr.ChatState, ps *hdcPaneSt, all []herdr.ChatItem, wrap ui.Element) {
	ps.tl.shown = false
	var turns []cvTurn
	if hdcTlShown(all) {
		a.hdcTlFetch(store, ps, st, all)
		turns = hdcTlTurns(ps, all, st) // before the tick: it reads where each turn is now
	}
	a.hdcTlTick(c, ps, st, func() {
		if store != nil {
			store.LoadOlder()
		}
	})
	if len(turns) == 0 {
		return
	}
	wb := wrap.Bounds()
	if wb.H <= 0 {
		c.After(0)
		return
	}
	cur := hdcTlCurrent(ps, ps.scroll.Bounds(c), len(turns))
	ps.tl.cur = cur
	ps.tl.band = [2]float32{wb.Y + 16 + a.hdcFindRoom(ps), wb.Y + wb.H - 12}
	ps.tl.shown = a.cvTlRail(c, p, cvTlSrc{
		id: "hd:" + ps.key, turns: turns, cur: cur,
		zoneStart: ps.tl.band[0], zoneEnd: ps.tl.band[1],
		scrollTo: func(i int) { a.hdcTlGo(ps, i) },
	}, wrap)
}
