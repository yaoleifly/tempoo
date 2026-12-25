package screenlive

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	remotePointerTimeout = 6 * time.Second
	remoteInputTimeout   = 20 * time.Second
)

// inputSlot is the one pointer move waiting: a newer move replaces its args.
type inputSlot struct{ args *jsonx.Object }

// scrollStep is a scroll (or the mirrored bar's jump) waiting its turn.
type scrollStep struct {
	PendingScroll
	Value     float64
	DisplayID *int64
	WindowID  *int64
}

// enqueueLocked puts job on the input queue (inputQueue.then): jobs run
// one at a time, in order, without mu.
func (s *Session) enqueueLocked(job func()) {
	s.queue = append(s.queue, job)
	if s.queueBusy {
		return
	}
	s.queueBusy = true
	go func() {
		for {
			s.mu.Lock()
			if len(s.queue) == 0 {
				s.queueBusy = false
				s.mu.Unlock()
				return
			}
			next := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			next()
		}
	}()
}

// drainedLocked: a channel closed once everything queued so far has run.
func (s *Session) drainedLocked() <-chan struct{} {
	done := make(chan struct{})
	s.enqueueLocked(func() { close(done) })
	return done
}

// remoteLocked is remote(): input goes to the helper in the order the
// phone sent it. args runs when its turn comes (with mu held): nil, nothing
// is left to do.
func (s *Session) remoteLocked(args func() *jsonx.Object, isMove bool) {
	if !isMove {
		s.moveWaiting = nil
	}
	if s.d.DryRun {
		// A developer's own machine under test: log what the phone sent
		// instead of moving the mouse out from under them.
		if a := args(); a != nil {
			s.d.Logf("[screen-live] dry-run input %s", jsonx.MarshalString(a))
		}
		return
	}
	s.lastInputAt = s.now()
	s.enqueueLocked(func() {
		s.mu.Lock()
		a := args()
		own, ownGrabs := s.own, s.ownGrabs
		s.mu.Unlock()
		if a == nil {
			return
		}
		if ownGrabs {
			// The computer's own app: no scrollbar to drag here.
			if own == nil || own.Input == nil || a.Val("kind") == "scroll_to" {
				return
			}
			err := own.Input(context.Background(), a)
			s.mu.Lock()
			defer s.mu.Unlock()
			if err != nil {
				if IsWindowClosed(err) {
					s.windowGoneLocked()
				} else {
					s.sendErrorLocked(errMessage(err), false, "", false)
				}
			}
			return
		}
		timeout := remoteInputTimeout
		if k := a.Val("kind"); k == "pointer" || k == "scroll" {
			timeout = remotePointerTimeout
		}
		r, err := s.inputCall("remote_input", a, timeout)
		if err != nil && isInputConnRetryable(err) {
			// A stale/broken helper Unix socket fails before executing: retry
			// once on a freshly opened lane (never retry timeouts, which may
			// already have posted the click).
			r, err = s.inputCall("remote_input", a, timeout)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			if IsWindowClosed(err) {
				s.windowGoneLocked()
			} else {
				s.sendErrorLocked(errMessage(err), false, "", false)
			}
			return
		}
		if a.Val("kind") == "scroll_to" {
			o, _ := jsonx.AsObject(r)
			var scroll any
			if o != nil {
				scroll = o.Val("scroll")
			}
			s.scrollNoteLocked(scroll)
		}
	})
}

// inputCall is a call on the input lane, never cut short by the session's end.
// isInputConnRetryable reports whether err is a connection drop before execution
// (safe to replay once on a fresh helper socket), excluding timeouts.
func isInputConnRetryable(err error) bool {
	if err == nil {
		return false
	}
	var he *HelperError
	if ok := asHelperError(err, &he); ok {
		return he.Code == "connection_reset" || he.Code == "helper_disconnected"
	}
	return false
}

func asHelperError(err error, target **HelperError) bool {
	if err == nil {
		return false
	}
	if he, ok := err.(*HelperError); ok {
		*target = he
		return true
	}
	type unwrapper interface{ Unwrap() error }
	for err != nil {
		if he, ok := err.(*HelperError); ok {
			*target = he
			return true
		}
		u, ok := err.(unwrapper)
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return false
}

func (s *Session) inputCall(cmd string, args any, timeout time.Duration) (any, error) {
	if s.d.Helper == nil {
		return nil, &HelperError{Code: "helper_unreachable", Message: "The Alma Computer Use helper is not available"}
	}
	return s.d.Helper.Call(context.Background(), "input", cmd, args, timeout)
}

func (s *Session) remoteNowLocked(a *jsonx.Object) {
	s.remoteLocked(func() *jsonx.Object { return a }, false)
}

// queueMoveLocked: one move waits at a time and a newer one replaces it,
// so a finger faster than the helper never builds a backlog.
func (s *Session) queueMoveLocked(a *jsonx.Object) {
	if s.moveWaiting != nil {
		s.moveWaiting.args = a
		s.lastInputAt = s.now()
		return
	}
	slot := &inputSlot{args: a}
	s.moveWaiting = slot
	s.remoteLocked(func() *jsonx.Object {
		if s.moveWaiting == slot {
			s.moveWaiting = nil
		}
		return slot.args
	}, true)
}

func setTarget(o *jsonx.Object, displayID, windowID *int64) {
	if displayID != nil {
		o.Set("display_id", *displayID)
	}
	if windowID != nil {
		o.Set("window_id", *windowID)
	}
}

// queueScrollLocked: the next step adds to the one waiting.
func (s *Session) queueScrollLocked(step scrollStep) {
	if s.scrollWait != nil {
		s.scrollWait = &scrollStep{PendingScroll: FoldScroll(s.scrollWait.PendingScroll, step.PendingScroll), DisplayID: step.DisplayID, WindowID: step.WindowID}
		return
	}
	st := step
	s.scrollWait = &st
	s.remoteLocked(func() *jsonx.Object {
		w := s.scrollWait
		s.scrollWait = nil
		if w == nil {
			return nil
		}
		o := obj("kind", "scroll", "x", w.X, "y", w.Y, "dx", w.DX, "dy", w.DY)
		setTarget(o, w.DisplayID, w.WindowID)
		return o
	}, false)
}

// queueScrollToLocked: the mirrored bar's jump replaces the one waiting.
func (s *Session) queueScrollToLocked(to scrollStep) {
	queued := s.scrollTo != nil
	t := to
	s.scrollTo = &t
	if queued {
		return
	}
	s.remoteLocked(func() *jsonx.Object {
		w := s.scrollTo
		s.scrollTo = nil
		if w == nil {
			return nil
		}
		o := obj("kind", "scroll_to", "x", w.X, "y", w.Y, "value", w.Value)
		setTarget(o, w.DisplayID, w.WindowID)
		return o
	}, false)
}

// Message is what the phone sent (a text frame of JSON).
func (s *Session) Message(raw []byte) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return
	}
	msg, ok := jsonx.AsObject(v)
	if !ok || msg == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handleInputLocked(msg)
}

func (s *Session) handleViewerLocked(msg *jsonx.Object) {
	switch msg.Val("type") {
	case "frame_ack":
		// `frame` (the phones); `seq` from the first builds that sent it.
		f := msg.Val("frame")
		if f == nil {
			f = msg.Val("seq")
		}
		if gap := s.flow.Ack(int64(num(f))); gap > 0 {
			line := fmt.Sprintf("picture froze %dms (%s)", gap, s.mode())
			s.d.Logf("[screen-live] %s", line)
			s.hub.noteDiag(line, s.id)
		}
	case "viewer_stats":
		// The viewer's own numbers, as it gave them (plain values only).
		v := obj("at", float64(s.now().UnixMilli()))
		for i, k := range msg.Keys() {
			if i >= 24 {
				break
			}
			if k == "type" {
				continue
			}
			switch x := msg.Val(k).(type) {
			case float64, bool:
				v.Set(k, x)
			case string:
				if len([]rune(x)) <= 64 {
					v.Set(k, x)
				}
			}
		}
		s.viewer = v
		freezes := num(msg.Val("freezes"))
		if freezes > s.viewerFreezes {
			m := msg.Val("mode")
			if m == nil {
				m = s.mode()
			}
			s.d.Logf("[screen-live] viewer: picture froze (%s so far, +%s), worst %sms, %s fps (%s)",
				jsonx.FormatNumber(freezes), jsonx.FormatNumber(freezes-s.viewerFreezes), jsonx.FormatNumber(num(msg.Val("worstFreezeMs"))), jsonx.FormatNumber(num(msg.Val("fps"))), jsonx.ToString(m))
			s.hub.noteDiag(fmt.Sprintf("viewer froze (%s so far, worst %sms)", jsonx.FormatNumber(freezes), jsonx.FormatNumber(num(msg.Val("worstFreezeMs")))), s.id)
		}
		s.viewerFreezes = freezes
	case "viewer_log":
		// What the phone did about its picture (said frozen, rebuilt it),
		// kept in this log where a freeze in the wild can be read later.
		// One line of plain text each, twenty a minute at most.
		line, _ := msg.Val("line").(string)
		if line == "" {
			return
		}
		now := s.now()
		if now.Sub(s.viewerLogAt) >= time.Minute {
			s.viewerLogAt, s.viewerLogs = now, 0
		}
		if s.viewerLogs >= 20 {
			return
		}
		s.viewerLogs++
		if r := []rune(line); len(r) > 240 {
			line = string(r[:240])
		}
		line = strings.Map(func(c rune) rune {
			if c < 0x20 || c == 0x7f {
				return ' '
			}
			return c
		}, line)
		s.d.Logf("[screen-live] phone: %s", line)
	}
}

var (
	focusKey    = lazyre.New(`(?i)^(tab|shift\+tab|escape|esc|return|enter)$`)
	focusChord  = lazyre.New(`(?i)^(cmd|ctrl|super)\+`)
	pointerActs = map[string]bool{"move": true, "down": true, "up": true, "click": true, "double": true, "right": true, "middle": true}
)

func (s *Session) handleInputLocked(msg *jsonx.Object) {
	typ := msg.Val("type")
	// Heard from: a phone that reports its stats is watched for silence from then on.
	if !s.closed && (s.heardAt != nil || typ == "viewer_stats") {
		t := s.now()
		s.heardAt = &t
	}
	if typ == "frame_ack" || typ == "viewer_stats" || typ == "viewer_log" {
		s.handleViewerLocked(msg)
		return
	}
	var seqVal float64
	hasSeq := false
	if seq, ok := msg.Val("seq").(float64); ok && !isNaNInf(seq) {
		hasSeq = true
		seqVal = seq
		stale := seq <= s.lastSeq
		if stale && typ == "pointer" && msg.Val("action") == "move" {
			return
		}
		if !stale {
			s.lastSeq = seq
		}
	}
	if typ == "input_ping" {
		if hasSeq {
			s.sendLocked(obj("type", "input_ack", "seq", seqVal))
		}
		return
	}
	ackInput := hasSeq && (typ == "scroll" || typ == "scroll_to" || typ == "text" || typ == "key" ||
		(typ == "pointer" && msg.Val("action") != "move"))
	switch typ {
	case "pointer", "scroll", "scroll_to", "text", "key":
		if ackInput {
			s.sendLocked(obj("type", "input_ack", "seq", seqVal))
		}
		// Used again after another phone took its display: asked back.
		use := typ != "key" || msg.Val("phase") != "up"
		if typ == "pointer" {
			a := msg.Val("action")
			use = a != "move" && a != "up"
		}
		r := s.phoneReclaim.OnInput(use, s.now())
		if r == "ask" && s.phoneWant != nil && !s.closed {
			w := *s.phoneWant
			s.d.Logf("[screen-live] phone display: used again, asking back a %s×%s display", jsonx.FormatNumber(w.W), jsonx.FormatNumber(w.H))
			s.setPhoneDisplayLocked(&w, nil)
		}
		if r != "pass" {
			return
		}
	}
	var win, displayID *int64
	if s.windowID != nil && !s.locked {
		w := *s.windowID
		win = &w
		if s.window != nil {
			d := s.window.DisplayID
			displayID = &d
		}
	} else if s.displayID != nil {
		d := *s.displayID
		displayID = &d
	}
	switch typ {
	case "pointer":
		action := "click"
		if a := msg.Val("action"); jsonx.Truthy(a) {
			action = jsonx.ToString(a)
		}
		if !pointerActs[action] {
			return
		}
		button := "left"
		if b := msg.Val("button"); b == "right" || b == "middle" {
			button = b.(string)
		}
		s.pointerAt = [2]float64{frac(msg.Val("x")), frac(msg.Val("y"))}
		if action == "down" {
			s.heldButton = button
			s.heldButtonPos = s.pointerAt
			s.heldButtonDisplayID = copyID(displayID)
			s.heldButtonWindowID = copyID(win)
		} else if action != "move" {
			s.heldButton = ""
			s.heldButtonDisplayID = nil
			s.heldButtonWindowID = nil
		}
		a := obj("kind", "pointer", "action", action, "x", frac(msg.Val("x")), "y", frac(msg.Val("y")), "button", button)
		if msg.Val("fresh") == true && action == "down" {
			a.Set("fresh", true)
		}
		setTarget(a, displayID, win)
		if action == "move" {
			s.queueMoveLocked(a)
		} else {
			s.remoteNowLocked(a)
		}
		s.scrollMovedLocked()
		if action == "click" || action == "double" || action == "up" {
			s.followFocusLocked("click")
		}
	case "mouse_mode":
		// The phone draws its own pointer: the Mac's stays out of the picture.
		s.phonePointer = msg.Val("on") == true
		s.applyCursorPlanLocked()
		// …and draws it in the Mac's current shape.
		s.watchCursorShapeLocked(s.phonePointer)
		// …and its scrollbar mirrors the one under the pointer.
		if s.phonePointer && s.scrollMirrorAvailable() {
			s.scrollStartLocked()
		} else {
			s.scrollStopLocked()
		}
	case "scroll":
		s.pointerAt = [2]float64{frac(msg.Val("x")), frac(msg.Val("y"))}
		s.queueScrollLocked(scrollStep{PendingScroll: PendingScroll{X: s.pointerAt[0], Y: s.pointerAt[1], DX: num(msg.Val("dx")), DY: num(msg.Val("dy"))}, DisplayID: displayID, WindowID: win})
		s.scrollScrolledLocked()
	case "scroll_to":
		if !s.scrollMirrorAvailable() {
			break
		}
		s.pointerAt = [2]float64{frac(msg.Val("x")), frac(msg.Val("y"))}
		s.queueScrollToLocked(scrollStep{PendingScroll: PendingScroll{X: s.pointerAt[0], Y: s.pointerAt[1]}, Value: frac(msg.Val("value")), DisplayID: displayID, WindowID: win})
	case "text":
		if t, ok := msg.Val("text").(string); ok && t != "" {
			s.lastTextAt = s.now()
			a := obj("kind", "text", "text", t)
			setTarget(a, displayID, win)
			s.remoteNowLocked(a)
		}
	case "key":
		key, _ := msg.Val("key").(string)
		phase := msg.Val("phase")
		if key != "" && (phase == "down" || phase == "up") {
			// A key held for as long as a finger stays on it (the phone's game pad).
			if phase == "down" {
				if !s.heldKeys[key] {
					s.heldKeys[key] = true
					s.heldOrder = append(s.heldOrder, key)
				}
			} else {
				if !s.heldKeys[key] {
					break
				}
				delete(s.heldKeys, key)
				for i, k := range s.heldOrder {
					if k == key {
						s.heldOrder = append(s.heldOrder[:i:i], s.heldOrder[i+1:]...)
						break
					}
				}
			}
			if s.own != nil {
				// The app's own input has no halves: the way down is one press.
				if phase == "down" {
					a := obj("kind", "key", "key", key)
					setTarget(a, displayID, win)
					s.remoteNowLocked(a)
				}
				break
			}
			a := obj("kind", "key", "key", key, "phase", phase)
			setTarget(a, displayID, win)
			s.remoteNowLocked(a)
			break
		}
		if key != "" {
			a := obj("kind", "key", "key", key)
			setTarget(a, displayID, win)
			s.remoteNowLocked(a)
			// Tab, ⌘L, Esc and the like move the focus too.
			if focusKey.MatchString(key) || focusChord.MatchString(key) {
				s.followFocusLocked("key")
			}
		}
	case "leave":
		s.leaving = true
	case "windows":
		s.listWindowsLocked(msg.Val("light") == true, msg.Val("icons") != false, msg.Val("fresh") == true)
	case "workspace":
		if id, ok := msg.Val("id").(string); ok && id != "" {
			s.switchWorkspaceLocked(id)
		}
	case "focus_previous":
		if win != nil || s.d.DryRun {
			break
		}
		s.focusPreviousLocked()
	case "focus_window":
		// An app from the phone's dock, the whole desktop shown: its
		// window comes to the front (restored if minimised), as a click
		// on its Dock icon would bring it.
		wid, ok := intID(msg.Val("id"))
		if !ok || win != nil || s.d.DryRun {
			break
		}
		s.focusWindowLocked(wid)
	case "close_window":
		wid, ok := intID(msg.Val("id"))
		if !ok || s.d.DryRun {
			break
		}
		s.closeWindowLocked(wid)
	case "clipboard":
		s.acceptClipboardLocked(msg)
	case "unlock":
		if p, ok := msg.Val("password").(string); ok && p != "" {
			s.unlockLocked(p)
		}
	case "lock":
		s.lockLocked()
	case "phone_display":
		s.setPhoneDisplayLocked(ParsePhoneSize(msg.Val("size")), nil)
	case "mac_chrome":
		s.macChromeMessageLocked(msg)
	case "privacy_screen":
		s.privacyMessageLocked(msg)
	case "display_modes", "display_mode":
		s.displayModesMessageLocked(msg)
	default:
		s.rtcMessageLocked(msg)
	}
}

func isNaNInf(f float64) bool {
	return f != f || f > 1.7976931348623157e308 || f < -1.7976931348623157e308
}

// scrollMirrorAvailable: the phone's scrollbar can mirror the Mac's.
func (s *Session) scrollMirrorAvailable() bool { return s.macHelper() && !s.d.DryRun }
