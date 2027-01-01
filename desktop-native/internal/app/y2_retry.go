package app

// y2_retry.go: what a retry or an edit is replacing. From the press on, the
// reply being replaced (and all that followed it) is off the screen and the
// typing row stands in for it, in every place that draws the thread: the main
// chat, a split pane, a side chat's dock, a bot's chat.
//
// It is the thread's own state (threadState.redo). It was the open chat's
// (a.y2.retrying), so a second visible chat, a thread switch or the end of
// the turn the press itself had stopped each brought the old reply back until
// the new one was written (postmortem/803).

import (
	"encoding/json"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	// redoSendFor is how long a press may take to reach the server: a side
	// chat of an agent reads the agent's session first.
	redoSendFor = 3 * time.Minute
	// redoBeginFor is how long the server may take to say the turn began.
	redoBeginFor = 30 * time.Second
)

// threadRedo is one retry or edit under way in a thread.
type threadRedo struct {
	id    string          // the message being replaced
	after bool            // an edit: the message stays, what follows it goes
	hides map[string]bool // what the press took off the screen; nil until the list is held
	stops int             // turns the press stopped whose end has not come yet
	sent  bool            // the server has it
	began bool            // its turn runs, or ran
	until time.Time       // while no turn runs: when to give up on one
}

// redoStart takes msgID (after: only what follows it) off the screen. It
// returns the press, for redoSent and redoFailed.
func (a *App) redoStart(threadID, msgID string, after bool) *threadRedo {
	if msgID == "" {
		return nil
	}
	ts := a.state(threadID)
	r := &threadRedo{id: msgID, after: after}
	if old := ts.redo; old != nil {
		r.stops = old.stops
		if old.id != msgID || old.after != after {
			a.redoEnd(ts)
		}
	}
	ts.redo = r
	r.hold(ts)
	if !after {
		ts.ledger.MarkPendingReplacement(msgID)
	}
	ts.lastError, ts.lastErrKey, ts.errDetailOpen = "", "", false
	a.redoWait(r, redoSendFor)
	if threadID == a.current {
		a.y2Sync()
		a.y2ClearStages()
	}
	return r
}

// hold notes the messages the press hides. Whatever comes later is shown,
// wherever it lands: hiding by position would hide the new reply too when its
// row comes without its slot.
func (r *threadRedo) hold(ts *threadState) {
	if r.hides != nil || ts.data == nil {
		return
	}
	msgs := ts.data.Messages
	i := indexOf(msgs, r.id)
	if i < 0 {
		return
	}
	if r.after {
		i++
	}
	r.hides = make(map[string]bool, len(msgs)-i)
	for ; i < len(msgs); i++ {
		r.hides[msgs[i].ID] = true
	}
}

// redoWait lets the press wait d for its turn, and draws again after that.
func (a *App) redoWait(r *threadRedo, d time.Duration) {
	r.until = time.Now().Add(d)
	time.AfterFunc(d+50*time.Millisecond, func() { a.update(func() {}) })
}

// redoSent: the server has the request.
func (a *App) redoSent(threadID string, r *threadRedo) {
	if ts := a.states[threadID]; ts != nil && r != nil && ts.redo == r {
		if r.sent = true; !r.began {
			a.redoWait(r, redoBeginFor)
		}
	}
}

// redoFailed: the request never left, so the old reply is still the reply.
func (a *App) redoFailed(threadID string, r *threadRedo) {
	if ts := a.states[threadID]; ts != nil && r != nil && ts.redo == r {
		a.redoEnd(ts)
	}
}

// redoEnd shows what is left of the old messages again, and arms the vanish
// guard for the one that was to be replaced. A message that was replaced is
// no longer in the list, so there this shows nothing.
func (a *App) redoEnd(ts *threadState) {
	r := ts.redo
	if r == nil {
		return
	}
	ts.redo = nil
	if !r.after && ts.data != nil && indexOf(ts.data.Messages, r.id) >= 0 {
		ts.ledger.ClearPendingReplacement(r.id)
	}
}

// redoOf is the retry or edit under way in ts, nil for none. A turn another
// device started is known by what the server says it replaces.
func (a *App) redoOf(ts *threadState) *threadRedo {
	if ts == nil {
		return nil
	}
	running := a.generating[ts.id]
	if ts.redo == nil && running {
		if id := a.replacing[ts.id]; id != "" {
			ts.redo = &threadRedo{id: id, sent: true, began: true}
			ts.ledger.MarkPendingReplacement(id)
		}
	}
	r := ts.redo
	if r == nil {
		return nil
	}
	// Whatever ended the turn, seen or missed, ends this: it can not hide a
	// reply for longer than a turn runs.
	if !running && (r.began && r.stops == 0 || time.Now().After(r.until)) {
		a.redoEnd(ts)
		return nil
	}
	r.hold(ts)
	return r
}

// redoTarget is the reply a retry under way is still to replace, "" for none:
// pressed again, Regenerate means the same reply, though it is off the screen.
func (a *App) redoTarget(ts *threadState) string {
	if r := a.redoOf(ts); r != nil && !r.after && ts.data != nil && indexOf(ts.data.Messages, r.id) >= 0 {
		return r.id
	}
	return ""
}

// redoWaiting reports whether something is off the screen for a reply that
// has not come: the typing row's cue.
func (a *App) redoWaiting(ts *threadState) bool {
	r := a.redoOf(ts)
	if r == nil || ts.data == nil {
		return false
	}
	return indexOf(ts.data.Messages, r.id) >= 0
}

// y2VisibleMsgs is msgs, all or a part of the thread's messages, without what
// is being replaced.
func (a *App) y2VisibleMsgs(ts *threadState, msgs []api.Message) []api.Message {
	r := a.redoOf(ts)
	if r == nil || len(r.hides) == 0 {
		return msgs
	}
	i := 0
	for i < len(msgs) && !r.hides[msgs[i].ID] {
		i++
	}
	if i == len(msgs) {
		return msgs
	}
	j := i
	for j < len(msgs) && r.hides[msgs[j].ID] {
		j++
	}
	if j == len(msgs) {
		return msgs[:i:i]
	}
	out := append([]api.Message(nil), msgs[:i]...)
	for ; j < len(msgs); j++ {
		if !r.hides[msgs[j].ID] {
			out = append(out, msgs[j])
		}
	}
	return out
}

// shownMsgs is the thread's messages as its list draws them.
func (a *App) shownMsgs(ts *threadState) []api.Message {
	if ts == nil || ts.data == nil {
		return nil
	}
	return a.y2VisibleMsgs(ts, ts.data.Messages)
}

// redoOnEvent follows the turn. It runs before a.generating changes.
func (a *App) redoOnEvent(ev api.Event) {
	switch ev.Type {
	case "generating_snapshot":
		var d struct {
			IDs       []string          `json:"ids"`
			Replacing map[string]string `json:"replacing"`
		}
		if json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		if a.replacing = d.Replacing; a.replacing == nil {
			a.replacing = map[string]string{}
		}
		// A new connection: the end of a turn stopped on the old one is not
		// coming any more.
		for _, id := range d.IDs {
			if ts := a.states[id]; ts != nil && ts.redo != nil && ts.redo.sent {
				ts.redo.stops, ts.redo.began = 0, true
			}
		}
	case "thread_generating":
		var d struct {
			ID           string `json:"id"`
			IsGenerating bool   `json:"isGenerating"`
			Reason       string `json:"reason"`
			Replaces     string `json:"replacesMessageId"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.ID == "" {
			return
		}
		ts := a.states[d.ID]
		if d.IsGenerating {
			if d.Replaces != "" {
				if a.replacing == nil {
					a.replacing = map[string]string{}
				}
				a.replacing[d.ID] = d.Replaces
				// Another device's press takes over from what was under way.
				if ts != nil && ts.redo != nil && ts.redo.began && ts.redo.id != d.Replaces {
					a.redoEnd(ts)
				}
			} else if !a.generating[d.ID] {
				delete(a.replacing, d.ID)
			}
			// A turn still to be stopped is the one before the press.
			if ts != nil && ts.redo != nil && ts.redo.stops == 0 {
				ts.redo.began = true
			}
			return
		}
		delete(a.replacing, d.ID)
		if ts == nil || ts.redo == nil {
			return
		}
		switch r := ts.redo; {
		case r.stops > 0:
			// The turn the press stopped, not the press's own.
			r.stops--
			r.began = false
			if left := time.Until(r.until); left < redoBeginFor {
				a.redoWait(r, redoBeginFor)
			}
		case r.began && d.Reason != "reset":
			a.redoEnd(ts)
		}
	case "generation_error", "error":
		id := ev.ThreadID()
		if id != "" {
			delete(a.replacing, id)
			if ts := a.states[id]; ts != nil {
				a.redoEnd(ts)
			}
			return
		}
		// It names no chat: a request refused before its turn began.
		for _, ts := range a.states {
			if ts.redo != nil && !ts.redo.began {
				a.redoEnd(ts)
			}
		}
	}
}
