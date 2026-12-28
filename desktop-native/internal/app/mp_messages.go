package app

// Motion parity (d4): the message list's entry and exit motion as
// index.css plays it: a sent user message floats in with a sheen sweeping
// its bubble (userMessageFloatIn + userMessageSheen), and a deleted
// message lifts away in smoke (messageSmokeLift) before it leaves the list.

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/ledger"
)

// mpState is d4's motion bookkeeping (App.mp).
type mpState struct {
	entry map[string]*mpEntry   // a user message's send (ledger.SendKey) -> its entry motion
	smoke map[string]*mpSmoking // message id -> its delete smoke

	homeShown bool      // the new-chat hero drew since a thread pane did
	homeAt    time.Time // when it came in

	// The thread panes' fades, one per thread on screen: split panes
	// (chatview_split.go) draw several message panes a frame, and a single
	// "last pane" slot restarted the fade for each of them every frame, so
	// every pane of a split sat at opacity 0 (Discord: Lifesign, side chat).
	panes            map[string]*mpPaneFade
	frame, prevFrame time.Time // this frame's and the last frame's c.Now()
}

// mpPaneFade is one thread pane's fade: when it came in, and the last
// frame that drew it.
type mpPaneFade struct{ at, seen time.Time }

// mpEntryKind is ChatMessageCard's userEntryKind.
type mpEntryKind uint8

const (
	mpEntryNone  mpEntryKind = iota
	mpEntryFull              // message-user-entry: floatIn, sheen after .1s
	mpEntrySheen             // message-user-sheen-continue: sheen at once
)

// mpEntry is one send's entry motion. Only an event earns one (mpNoteWrite,
// mpNoteArrival); a message first drawn without one is latched still
// (mpEntryOf).
type mpEntry struct {
	kind  mpEntryKind
	noted time.Time // when the send or arrival that earned it happened
	at    time.Time // the first frame that drew it (zero until then)
}

type mpSmoking struct {
	thread string
	at     time.Time // the first frame that drew it (zero until then)
}

const (
	mpFloatDur     = 450 * time.Millisecond  // --user-message-entry-duration
	mpSheenDur     = 900 * time.Millisecond  // userMessageSheen 0.9s
	mpSheenDelay   = 100 * time.Millisecond  // ... ease-out 0.1s
	mpEntryWindow  = 4000 * time.Millisecond // a message newer than this enters
	mpSmokeDur     = 600 * time.Millisecond  // --message-smoke-duration
	mpSmokeFinal   = 750 * time.Millisecond  // MESSAGE_SMOKE_DURATION_MS
	mpSmokeLift    = 20                      // --message-smoke-lift
	mpSmokeBlur    = 8
	mpSmokeGrow    = .1
	mpSheenOpacity = .55
)

var (
	mpFloatCurve = ui.CubicBezier(.22, 1, .36, 1)
	mpSmokeCurve = cssEase
	mpCSSEaseOut = ui.CubicBezier(0, 0, .58, 1)
)

func (a *App) mpS() *mpState {
	s := &a.mp
	if s.entry == nil {
		s.entry = map[string]*mpEntry{}
		s.smoke = map[string]*mpSmoking{}
	}
	return s
}

// mpFloatIn is userMessageFloatIn at linear time fraction u: from (y 18,
// scale .95, transparent, shadow 0 24 36 .15) to (y -4, scale 1.02,
// opaque, shadow 0 16 24 .1) at 70%, then to rest, each interval on
// cubic-bezier(.22,1,.36,1).
func mpFloatIn(u float32) (op, y, sc, shY, shBlur, shA float32) {
	u = min(max(u, 0), 1)
	if u < .7 {
		e := mpFloatCurve(u / .7)
		return e, 18 + (-4-18)*e, .95 + (1.02-.95)*e, 24 - 8*e, 36 - 12*e, .15 - .05*e
	}
	e := mpFloatCurve((u - .7) / .3)
	// The 100% keyframe omits box-shadow: it eases toward none.
	return 1, -4 * (1 - e), 1.02 - .02*e, 16 * (1 - e), 24 * (1 - e), .1 * (1 - e)
}

// mpSheen is userMessageSheen at linear time fraction u: x as a fraction
// of the bubble's width (-1.2 to 1.4 over the whole run) and opacity (0 to
// .55 at 30%, back to 0), every interval on CSS ease-out.
func mpSheen(u float32) (x, op float32) {
	u = min(max(u, 0), 1)
	x = -1.2 + 2.6*mpCSSEaseOut(u)
	if u < .3 {
		return x, mpSheenOpacity * mpCSSEaseOut(u/.3)
	}
	return x, mpSheenOpacity * (1 - mpCSSEaseOut((u-.3)/.7))
}

// mpSmoke is messageSmokeLift at linear time fraction u.
func mpSmoke(u float32) (op, y, sc, blur float32) {
	k := mpSmokeCurve(min(max(u, 0), 1))
	return 1 - k, -mpSmokeLift * k, 1 + mpSmokeGrow*k, mpSmokeBlur * k
}

// mpEntryOf returns the entry motion of message m's send, starting it on
// the first frame that draws it.
//
// The sent bubble floated in twice, over and over through Electron and the
// native port (postmortem/364), because the motion was inferred at draw
// time: "a message drawn for the first time, created in the last 4s,
// floats in", keyed by its id. The id changes when the server's row takes
// the optimistic bubble's place, so that row was "drawn for the first
// time" again — as would be any row rebuilt under a new key. Now nothing
// is inferred from drawing: the motion is earned by an event (this
// client's send, a user message arriving live from elsewhere) and kept
// under the send's identity, which the swap does not change. A message
// drawn with no such event — the server's row of a send whose bubble was
// never drawn, a fetch, a thread opened, a row rebuilt — is latched still,
// so nothing that comes later can start it.
func (a *App) mpEntryOf(c *ui.Context, m *api.Message) *mpEntry {
	s := a.mpS()
	key := ledger.SendKey(m)
	e := s.entry[key]
	if e == nil {
		e = &mpEntry{}
		s.entry[key] = e
	}
	if e.at.IsZero() {
		e.at = c.Now()
		// Drawn long after it was sent (in a thread not on screen): no
		// motion, as ChatMessageCard's 4s window.
		if e.kind != mpEntryNone && time.Since(e.noted) > mpEntryWindow {
			e.kind = mpEntryNone
		}
	}
	return e
}

// mpNoteWrite runs on every change of a thread's list (setMessages), from
// prev to next. The optimistic placeholder of a send of ours earns the
// entry motion. A server's row put in a placeholder's place that does not
// echo its optimisticId (the ledger's positional claim) takes the
// placeholder's entry over: the row now at the placeholder's index, a
// user row that was not in prev. A row that echoes it shares the entry
// already through its SendKey.
func (a *App) mpNoteWrite(prev, next *api.ThreadWithMessages) {
	if next == nil {
		return
	}
	s := a.mpS()
	var was map[string]bool
	if prev != nil {
		for i := range prev.Messages {
			o := &prev.Messages[i]
			if !ledger.IsOptimistic(o.ID) || o.Role() != "user" {
				continue
			}
			e := s.entry[ledger.SendKey(o)]
			if e == nil || i >= len(next.Messages) {
				continue
			}
			n := &next.Messages[i]
			if n.ID == o.ID || n.Role() != "user" || ledger.IsOptimistic(n.ID) {
				continue
			}
			if was == nil {
				was = make(map[string]bool, len(prev.Messages))
				for j := range prev.Messages {
					was[prev.Messages[j].ID] = true
				}
			}
			if k := ledger.SendKey(n); !was[n.ID] && s.entry[k] == nil {
				s.entry[k] = e
			}
		}
	}
	for i := range next.Messages {
		m := &next.Messages[i]
		if !ledger.IsOptimistic(m.ID) || m.Role() != "user" {
			continue
		}
		if k := ledger.SendKey(m); s.entry[k] == nil {
			kind := mpEntryFull
			if msgMetaBool(m, "fromNewChatPreview") {
				kind = mpEntrySheen
			}
			s.entry[k] = &mpEntry{kind: kind, noted: time.Now()}
		}
	}
}

// mpNoteArrival runs for a message added live (message_added), after it
// was written: a user message that is no send of ours (another device, a
// channel, a routine) floats in when it is new. The echo of our own send
// has its entry already.
func (a *App) mpNoteArrival(m *api.Message) {
	if m.Role() != "user" {
		return
	}
	s := a.mpS()
	k := ledger.SendKey(m)
	if s.entry[k] != nil {
		return
	}
	if t, ok := msgSentAt(m); ok && time.Since(t) < mpEntryWindow && time.Since(t) > -mpEntryWindow {
		s.entry[k] = &mpEntry{kind: mpEntryFull, noted: time.Now()}
	}
}

// mpUserBubble plays the user bubble's entry on bubble b and returns it.
func (a *App) mpUserBubble(c *ui.Context, m *api.Message, b ui.Element) ui.Element {
	e := a.mpEntryOf(c, m)
	if e.kind == mpEntryNone {
		return b
	}
	el := c.Now().Sub(e.at)
	if e.kind == mpEntryFull && el < mpFloatDur {
		op, y, sc, shY, shBlur, shA := mpFloatIn(float32(el) / float32(mpFloatDur))
		b.Opacity(op).TransformOrigin(.5, .5).Scale(sc, sc).Translate(0, y)
		if shA > 0 {
			b.Shadow(0, shY, shBlur, 0, ui.RGBA(0, 0, 0, shA))
		}
		c.AnimationFrame()
	}
	return b
}

// mpUserSheen draws the sheen inside bubble b (a ::after over its
// padding box, clipped by it); call it last among b's children.
func (a *App) mpUserSheen(c *ui.Context, m *api.Message, b ui.Element) {
	e := a.mpS().entry[ledger.SendKey(m)]
	if e == nil || e.kind == mpEntryNone {
		return
	}
	delay := time.Duration(0)
	if e.kind == mpEntryFull {
		delay = mpSheenDelay
	}
	el := c.Now().Sub(e.at) - delay
	if el >= mpSheenDur {
		return
	}
	if el < 0 {
		c.After(-el) // nothing shows before the delay: no frames
		return
	}
	c.AnimationFrame()
	if el == 0 {
		return
	}
	x, op := mpSheen(float32(el) / float32(mpSheenDur))
	w := b.LayoutBounds().W
	ui.Box(c.Key(mpSheenKey{ledger.SendKey(m)})).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(24, 4, 24, 24).
		IgnoreInput(true).Opacity(op).
		LinearGradient(ui.LinearGradient{From: ui.RGBA(255, 255, 255, .35), To: ui.RGBA(255, 255, 255, 0), Angle: 120}).
		TransformOrigin(.5, .5).Translate(x*w, 0).Skew(-12, 0)
}

type mpSheenKey struct{ id string }

// mpDeleteMessage starts message id's smoke: the tombstone lands now
// (postmortem/011: a snapshot may not revive it), the row lifts away for
// 600ms, and the list drops it after 750ms (ChatLayout's
// finalizeMessageDeletion).
func (a *App) mpDeleteMessage(ts *threadState, id string) {
	ts.ledger.AddTombstone(id)
	s := a.mpS()
	s.smoke[id] = &mpSmoking{thread: ts.id}
	time.AfterFunc(mpSmokeFinal, func() {
		a.update(func() { a.mpFinishSmoke(id) })
	})
}

// mpFinishSmoke takes a smoking message out of its thread.
func (a *App) mpFinishSmoke(id string) {
	s := a.mpS()
	sm := s.smoke[id]
	if sm == nil {
		return
	}
	delete(s.smoke, id)
	if ts := a.states[sm.thread]; ts != nil {
		a.removeMessages(ts, []string{id}, "delete")
	}
}

// mpRollbackDeleteMessage undoes an optimistic delete the server refused:
// cancel the pending smoke so its timer does not drop the row (and re-add a
// tombstone) after the rollback, and lift the tombstone so a fetch restores
// the row even if the smoke already dropped it.
func (a *App) mpRollbackDeleteMessage(ts *threadState, id string) {
	delete(a.mpS().smoke, id)
	ts.ledger.RemoveTombstone(id)
}

// mpSmoking reports whether message id is mid-smoke: the server's
// message_deleted echo waits for it.
func (a *App) mpSmoking(id string) bool {
	return a.mp.smoke[id] != nil
}

// mpRowSmoke lifts row away while its message smokes; inert meanwhile.
func (a *App) mpRowSmoke(c *ui.Context, row ui.Element, id string) {
	sm := a.mp.smoke[id]
	if sm == nil {
		return
	}
	if sm.at.IsZero() {
		sm.at = c.Now()
	}
	u := float32(c.Now().Sub(sm.at)) / float32(mpSmokeDur)
	op, y, sc, blur := mpSmoke(u)
	row.IgnoreInput(true).Opacity(op).TransformOrigin(.5, .5).Scale(sc, sc).Translate(0, y)
	if blur > 0 {
		row.Blur(blur)
	}
	if u < 1 {
		c.AnimationFrame()
	}
}

// ---- the chat pane's entrances ----

const (
	mpHeroDur   = 250 * time.Millisecond // .hero-fade 0.25s ease-out
	mpThreadDur = 120 * time.Millisecond // Chat.tsx: opacity 120ms cubic-bezier(.25,.1,.25,1)
)

// mpHeroFade is the new-chat hero's hero-fade on e (logo, heading,
// subtitle, composer: all at --hero-delay 0), counted from the frame the
// hero came in.
func (a *App) mpHeroFade(c *ui.Context, e ui.Element) ui.Element {
	s := &a.mp
	if !s.homeShown {
		s.homeShown, s.homeAt = true, c.Now()
	}
	u := float32(c.Now().Sub(s.homeAt)) / float32(mpHeroDur)
	if u < 1 {
		e.Opacity(mpCSSEaseOut(max(u, 0)))
		c.AnimationFrame()
	}
	return e
}

// mpFrame starts a frame of the pane fades (view.go, every frame): a
// pane the last frame did not draw comes in with a fade.
func (a *App) mpFrame(c *ui.Context) { a.mp.tick(c.Now()) }

func (s *mpState) tick(now time.Time) {
	if now == s.frame {
		return
	}
	s.prevFrame, s.frame = s.frame, now
	for k, f := range s.panes {
		if f.seen.Before(s.prevFrame) {
			delete(s.panes, k) // off screen since before the last frame
		}
	}
}

// mpThreadFade fades a thread's message pane in over 120ms, as Chat.tsx
// shows the messages container once the thread's content is ready.
func (a *App) mpThreadFade(c *ui.Context, pane ui.Element, id string) {
	s := &a.mp
	s.homeShown = false
	now := c.Now()
	s.tick(now)
	if s.panes == nil {
		s.panes = map[string]*mpPaneFade{}
	}
	// A pane comes in when the last frame did not draw it: a thread opened,
	// or one shown again after the hero or another page.
	f := s.panes[id]
	if f == nil || (f.seen != s.frame && f.seen != s.prevFrame) {
		f = &mpPaneFade{at: now}
		s.panes[id] = f
	}
	f.seen = now
	u := float32(now.Sub(f.at)) / float32(mpThreadDur)
	if u < 1 {
		pane.Opacity(cssEase(max(u, 0)))
		c.AnimationFrame()
	}
}
