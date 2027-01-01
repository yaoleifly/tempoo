package app

// F5 runs a turn that was cut off again, as omp's does (X: @OipsAnthony):
// no Regenerate to find on the message, no "continue" to type. Work the
// turn already did is kept: a reply with finished steps is continued, one
// without them is answered again. A reply that ended well is left alone.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type retryTurnKind int

const (
	retryTurnNone     retryTurnKind = iota // nothing was cut off
	retryTurnAgain                         // answer the person's message again
	retryTurnContinue                      // go on from the steps already done
)

// retryTurnGap is how long the key rests after it ran a turn: until the
// server says the chat is answering, a held key would run it again.
const retryTurnGap = 3 * time.Second

// retryTurnState is the last turn the key ran, for retryTurnGap.
type retryTurnState struct {
	thread string
	at     time.Time
}

// retryTurnOf is what running ts's last turn again means, by the chat alone.
func retryTurnOf(ts *threadState, generating bool) retryTurnKind {
	if generating || ts == nil || ts.data == nil || len(ts.data.Messages) == 0 {
		return retryTurnNone
	}
	last := &ts.data.Messages[len(ts.data.Messages)-1]
	switch last.Role() {
	case "user":
		return retryTurnAgain // no answer came at all
	case "assistant":
	default:
		return retryTurnNone
	}
	if strings.HasPrefix(last.Message.ID, "genfail-") {
		return retryTurnAgain // the row is the error itself
	}
	switch end := metaString(last, "turnEndReason"); {
	case ts.lastError != "", end == "error", end == "abort", msgMetaBool(last, "stopped"):
	default:
		return retryTurnNone
	}
	if retryTurnDidWork(last) {
		return retryTurnContinue
	}
	return retryTurnAgain
}

// retryTurnDidWork reports whether a tool of the reply finished: answering
// again would do that work twice.
func retryTurnDidWork(m *api.Message) bool {
	for i := range m.Message.Parts {
		if pt := &m.Message.Parts[i]; pt.IsTool() && pt.State == "output-available" {
			return true
		}
	}
	return false
}

// retryTurnKind is what the key does in the thread now. A room has no turn
// to run again: whoever takes the floor speaks next.
func (a *App) retryTurnKind(threadID string) retryTurnKind {
	if threadID == "" || a.socket == nil || a.botRoomFor(threadID) != nil {
		return retryTurnNone
	}
	ts := a.states[threadID]
	k := retryTurnOf(ts, a.generating[threadID])
	if k == retryTurnNone || a.cmp.submitting || a.redoOf(ts) != nil || a.pickModelFor(threadID) == "" {
		return retryTurnNone
	}
	return k
}

// retryTurn runs the thread's cut-off turn again. What is typed in the
// composer stays there.
func (a *App) retryTurn(threadID string, now time.Time) {
	k := a.retryTurnKind(threadID)
	if k == retryTurnNone || a.retryLast.thread == threadID && now.Sub(a.retryLast.at) < retryTurnGap {
		return
	}
	a.retryLast = retryTurnState{thread: threadID, at: now}
	ts := a.state(threadID)
	ts.errDetailOpen = false
	if k == retryTurnContinue {
		ts.lastErrKey = ""
		a.sendTo(threadID, i18n.T("chat.continueTurnMessage", "Continue"))
		return
	}
	a.ux33Retry(ts)
}

// retryTurnShortcut takes the key only where there is a turn to run again,
// so F5 is otherwise whatever has the focus's.
func (a *App) retryTurnShortcut(c *ui.Context) {
	if !a.pal.open && a.retryTurnKind(a.current) != retryTurnNone && a.palKey(c, "retryTurn") {
		a.retryTurn(a.current, c.Now())
	}
}

// retryTurnFnKey is retryTurn's key when it is a function key alone: a
// focused terminal keeps it for its program (htop, mc and vim use them).
func (a *App) retryTurnFnKey() (ui.Key, bool) {
	v, ok := a.palBinding("retryTurn")
	if !ok {
		return 0, false
	}
	mods, key, ok := kbSParse(v)
	return key, ok && mods == 0 && isFnKey(key)
}

// isFnKey reports a key that types nothing, F1 to F12.
func isFnKey(k ui.Key) bool { return k >= ui.KeyF1 && k <= ui.KeyF12 }

// retryTurnKeys is the key a button that does k names inside itself, ""
// when the key does something else there.
func (a *App) retryTurnKeys(threadID string, k retryTurnKind) string {
	if k == retryTurnNone || threadID != a.current || a.retryTurnKind(threadID) != k {
		return ""
	}
	return a.kbTipKeys("retryTurn")
}
