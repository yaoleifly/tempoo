package screenlive

import (
	"fmt"
	"math"
	"sort"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The heartbeat, diagnostics and the session's end.

// summaryLocked is the session's one-line account (summary()).
func (s *Session) summaryLocked() string {
	f := s.flow.Snapshot()
	line := fmt.Sprintf("[screen-live] %s: jpeg %d sent/%d drawn/%d skipped, %dpx, delivery %dms, worst gap %dms",
		s.mode(), f.Sent, f.Acked, f.Skipped, f.MaxWidth, f.DeliveryMs, f.WorstGapMs)
	line += s.videoSummary()
	if s.captureFailures > 0 {
		line += fmt.Sprintf("; %d capture failures", s.captureFailures)
	}
	if s.viewer != nil {
		line += fmt.Sprintf("; viewer %s fps, %s freezes", jsonx.FormatNumber(num(s.viewer.Val("fps"))), jsonx.FormatNumber(s.viewerFreezes))
	}
	return line
}

// pulseTick runs every second: the phone hears the session is alive, and
// a phone that went silent is taken for gone.
func (s *Session) pulseTick() {
	if s.closed {
		return
	}
	s.noteDisplayModeLocked()
	now := s.now()
	p := obj("type", "pulse", "mode", s.mode(), "seq", s.seq, "inputSeq", s.lastSeq)
	if s.rtcConnected && s.lastLive != nil {
		if f, ok := s.lastLive.Val("frames").(float64); ok {
			p.Set("frames", f)
		}
		if a, ok := s.lastLive.Val("captureAgeMs").(float64); ok {
			p.Set("captureAgeMs", a)
		}
	}
	s.sendLocked(p)
	s.rtcWatchdogLocked(now)
	if now.Sub(s.summaryAt) >= summaryLogEvery {
		s.summaryAt = now
		s.d.Logf("%s", s.summaryLocked())
	}
	// The phone went silent: it is gone, whatever the socket says.
	if s.heardAt != nil && now.Sub(*s.heardAt) > PhoneSilent {
		ms := now.Sub(*s.heardAt).Milliseconds()
		s.d.Logf("[screen-live] the phone has said nothing for %dms: ending its session", ms)
		s.hub.noteDiag(fmt.Sprintf("phone silent %dms, session ended", ms), s.id)
		s.endLocked(true)
		s.conn.Terminate()
	}
}

// noteDisplayModeLocked: the shown display took another mode (a new
// resolution) while the phone watched; its size and taps follow.
func (s *Session) noteDisplayModeLocked() {
	if s.windowID != nil && !s.locked {
		return
	}
	if s.phoneShown != nil && s.display.HasID && s.phoneShown.ID == s.display.ID {
		return
	}
	var id *int64
	if s.display.HasID {
		v := s.display.ID
		id = &v
	}
	next := s.displayInfo(id)
	if next.HasID != s.display.HasID || next.ID != s.display.ID {
		return // gone: the next capture says
	}
	if s.ownGrabs {
		// The computer's own list may know a finer scale than the
		// display feed (a fractional one): the larger is kept.
		for _, d := range s.displays {
			if !s.display.HasID || d.ID != s.display.ID {
				continue
			}
			nowScale := next.Scale
			if nowScale == 0 {
				nowScale = 1
			}
			if d.Scale > nowScale {
				next.Scale = d.Scale
			}
			break
		}
	}
	if next.Width == s.display.Width && next.Height == s.display.Height && next.Scale == s.display.Scale {
		return
	}
	s.display = next
	s.sendStatusLocked(nil)
	s.refitVideoLocked(true)
}

// Diag is the session's entry in GET /api/screen-live/diag.
func (s *Session) Diag() *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := obj("id", s.id, "openedSecondsAgo", jsRound(s.now().Sub(s.openedAt).Seconds()), "mode", s.mode(), "ack", s.opts.Ack)
	if s.displayID != nil {
		o.Set("display", *s.displayID)
	}
	if s.windowMode() {
		w := obj("app", s.window.App, "title", s.window.Title)
		if s.window.HasBundleID {
			w.Set("bundleId", s.window.BundleID)
		}
		w.Set("width", s.window.Width)
		w.Set("height", s.window.Height)
		w.Set("displayId", s.window.DisplayID)
		o.Set("window", w)
	}
	o.Set("locked", s.locked)
	o.Set("helper", s.helper)
	o.Set("captureFailures", s.captureFailures)
	o.Set("bufferedAmount", s.conn.Buffered())
	jpeg := obj("seq", s.seq)
	snap := s.flow.Snapshot().JSON()
	for _, k := range snap.Keys() {
		jpeg.Set(k, snap.Val(k))
	}
	o.Set("jpeg", jpeg)
	if s.rtc != nil {
		age := int64(-1)
		if !s.lastLiveAt.IsZero() {
			age = s.now().Sub(s.lastLiveAt).Milliseconds()
		}
		var stats any
		if s.lastLive != nil {
			stats = s.lastLive
		}
		o.Set("video", obj("connected", s.rtcConnected, "native", s.rtcNative, "statsAgeMs", age, "stats", stats, "rebuilds", s.rtcRebuilds))
	} else {
		o.Set("video", obj("rebuilds", s.rtcRebuilds))
	}
	if s.viewer != nil {
		o.Set("viewer", s.viewer)
	}
	o.Set("summary", s.summaryLocked())
	return o
}

// Diagnostics is GET /api/screen-live/diag without the helper's ping and
// the process's numbers (the server adds those).
func (h *Hub) Diagnostics() *jsonx.Object {
	h.mu.Lock()
	ids := make([]int, 0, len(h.sessions))
	for id := range h.sessions {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	sessions := make([]*Session, len(ids))
	for i, id := range ids {
		sessions[i] = h.sessions[id]
	}
	events := h.events
	if len(events) > 40 {
		events = events[len(events)-40:]
	}
	ev := make([]any, len(events))
	for i, e := range events {
		o := obj("at", e.At)
		if e.Session != 0 {
			o.Set("session", e.Session)
		}
		o.Set("event", e.Event)
		ev[i] = o
	}
	h.mu.Unlock()
	list := make([]any, len(sessions))
	for i, s := range sessions {
		list[i] = s.Diag()
	}
	return obj("at", h.d.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "sessions", list, "events", ev)
}

// LiveSockets is how many phones watch now.
func (h *Hub) LiveSockets() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.liveSockets
}

// Close ends the session: its socket closed.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endLocked(false)
}

// endLocked is end(): runs once; gone, the phone went silent.
func (s *Session) endLocked(gone bool) {
	if s.closed {
		return
	}
	s.closed = true
	s.heardAt = nil
	// Gone silent counts as having left: no socket is coming back for what it held.
	if gone {
		s.leaving = true
	}
	s.stop()
	s.pulse.cancel()
	s.pump.cancel()
	s.pump = nil
	for _, t := range s.timers {
		t.cancel()
	}
	s.timers = nil
	for i := range s.focusFollowups {
		s.focusFollowups[i].cancel()
		s.focusFollowups[i] = nil
	}
	s.scrollStopLocked()
	if s.d.HelperAvailable() {
		s.hub.watchCursorShape(s.id, nil)
	}
	s.d.Logf("%s", s.summaryLocked())
	h := s.hub
	h.mu.Lock()
	delete(h.sessions, s.id)
	h.liveSockets = int(math.Max(0, float64(h.liveSockets-1)))
	lastSocket := h.liveSockets == 0
	// A phone that unlocked the Mac and left while another socket was
	// still open (the phone back already, its old socket not yet given
	// up on): the re-lock is owed until the last socket goes, not dropped
	// with the timer that found a socket open (Discord: Axel Burks).
	relock := s.unlockedByPhone || h.owedRelock
	h.owedRelock = relock && !lastSocket
	relock = relock && lastSocket
	if lastSocket {
		h.letSleepLocked(s.leaving)
	}
	h.mu.Unlock()
	// A key or mouse button still held as the link dropped would stay stuck
	// down on the Mac and swallow subsequent clicks.
	if !s.d.DryRun && !s.ownGrabs && s.d.Helper != nil {
		for _, key := range s.heldOrder {
			a := obj("kind", "key", "key", key, "phase", "up")
			go func() { _, _ = s.inputCall("remote_input", a, remoteInputTimeout) }()
		}
		if s.heldButton != "" {
			a := obj("kind", "pointer", "action", "up", "x", s.heldButtonPos[0], "y", s.heldButtonPos[1], "button", s.heldButton)
			setTarget(a, s.heldButtonDisplayID, s.heldButtonWindowID)
			go func() { _, _ = s.inputCall("remote_input", a, remotePointerTimeout) }()
		}
	}
	s.heldKeys = map[string]bool{}
	s.heldOrder = nil
	s.heldButton = ""
	s.heldButtonDisplayID = nil
	s.heldButtonWindowID = nil
	// Unlocked from the phone and the phone has gone: lock it again.
	if relock {
		delay := relockGrace
		if s.leaving {
			delay = relockLeave
		}
		h.scheduleRelock(delay, s.opts.RelockWhenPhoneLeaves)
	}
	if own := s.own; own != nil {
		go ownClose(own)
	}
	s.stopRtcLocked("closed", nil)
	s.endPhoneLocked()
	s.endPhoneDisplayLocked(lastSocket)
	h.macChromeRestoreLater(s.leaving)
	path := s.tmpPath
	go func() { _ = s.d.RemoveFile(path) }()
}
