// G453: `alma send photo` inside a Node-less turn splices the photo into
// the message the turn is streaming, as Node's
// tryInjectImageIntoInflightMessage does for its own turns; it used to wake
// Node ("proxy POST /api/threads/:id/send-photo"), whose inflight map knows
// no Go turn, so the photo landed as a separate message.
package turns

import (
	"context"
	"encoding/json"
)

// NodeLessTurn is the message storage id of threadID's Node-less turn while
// it streams; ok=false: no turn of the thread, Node's, or one already past
// its stream (finalizing, stopped, aborted, or retrying).
func (r *Runner) NodeLessTurn(threadID string) (storageID string, ok bool) {
	_, id := r.nodeLessTurnOf(threadID)
	if id == "" {
		return "", false
	}
	return id, true
}

func (r *Runner) nodeLessTurnOf(threadID string) (*turn, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.turns {
		if !t.nodeLess() || t.p.ThreadID != threadID {
			continue
		}
		t.mu.Lock()
		streaming := !t.aborted && !t.stopClaimed && !t.streamDone && t.finWin == nil && t.retakenBy == ""
		id := t.storageID
		t.mu.Unlock()
		if streaming && id != "" {
			return t, id
		}
	}
	return nil, ""
}

// StreamingTurn: a turn run here is streaming threadID's reply, and saves the
// row itself. A turn that is stopping, has ended or was handed to Node isn't.
func (r *Runner) StreamingTurn(threadID string) bool {
	if r == nil || threadID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.turns {
		if t.p == nil || t.p.ThreadID != threadID {
			continue
		}
		t.mu.Lock()
		streaming := !t.aborted && !t.stopClaimed && !t.streamDone && t.finWin == nil && t.retakenBy == "" && t.storageID != ""
		t.mu.Unlock()
		if streaming {
			return true
		}
	}
	return false
}

// AwaitLiveRow waits until the active Go turn streaming storageID in threadID
// has committed its first assistant row to SQLite (or the stream ended / ctx
// cancelled). Works for both Node-less and Node-prepared Go turns.
func (r *Runner) AwaitLiveRow(ctx context.Context, threadID, storageID string) {
	if r == nil || threadID == "" || storageID == "" {
		return
	}
	var match *turn
	r.mu.Lock()
	for _, t := range r.turns {
		if t.p == nil || t.p.ThreadID != threadID {
			continue
		}
		t.mu.Lock()
		active := !t.aborted && !t.stopClaimed && !t.streamDone && t.finWin == nil && t.retakenBy == "" && t.storageID == storageID
		t.mu.Unlock()
		if active {
			match = t
			break
		}
	}
	r.mu.Unlock()
	if match != nil {
		match.awaitFirstRow(ctx)
	}
}

// InjectParts queues raw ([{afterToolCallId, part}], Node's
// pendingMessagePartInjections entries) for the Node-less turn writing
// storageID: the next streaming row merges them in (mergeInjectedParts).
// false: that turn is gone or past its stream.
func (r *Runner) InjectParts(threadID, storageID string, raw json.RawMessage) bool {
	add := decodeInjected(raw)
	if len(add) == 0 {
		return false
	}
	t, _ := r.nodeLessTurnOf(threadID)
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.aborted || t.stopClaimed || t.streamDone || t.finWin != nil || t.retakenBy != "" || t.storageID != storageID {
		return false
	}
	t.injected = append(append([]injectedPart(nil), t.injected...), add...)
	return true
}
