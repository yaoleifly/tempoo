package screenlive

// The computer's display stays on while a phone looks at it. A computer
// left to itself turns its display off after the idle time in its settings
// (two minutes for a MacBook on its battery) and locks with it; a phone's
// taps count as someone at work there, reading does not, so the lock screen
// came up in the middle of a page (Discord: KzofWs).

// holdAwakeLocked: a screen socket opened. The caller holds h.mu.
func (h *Hub) holdAwakeLocked() {
	h.awakeEnd.cancel()
	h.awakeEnd = nil
	if h.awakeRelease == nil && h.d.KeepDisplayOn != nil {
		h.awakeRelease = h.d.KeepDisplayOn()
	}
}

// letSleepLocked: the last screen socket went. A phone that comes back on a
// new socket finds the computer as it was: the display is let go after the
// time a re-lock waits, at once when the phone said it leaves. The caller
// holds h.mu.
func (h *Hub) letSleepLocked(leaving bool) {
	if h.awakeRelease == nil {
		return
	}
	delay := relockGrace
	if leaving {
		delay = 0
	}
	h.awakeEnd.cancel()
	t := &timer{}
	h.awakeEnd = t
	t.stop = h.d.AfterFunc(delay, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.awakeEnd != t {
			return
		}
		h.awakeEnd = nil
		if release := h.awakeRelease; release != nil {
			h.awakeRelease = nil
			release()
		}
	})
}
