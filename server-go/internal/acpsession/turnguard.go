package acpsession

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// acp-turn-guard.ts: Stop means stop. An aborted turn sends ACP
// session/cancel for its prompt in flight; an agent that has not ended the
// prompt within a grace is reported (the owner kills it); the owner learns
// when prompts start and settle (the idle reaper keys on it).

// DefaultCancelGrace is DEFAULT_CANCEL_GRACE_MS.
const DefaultCancelGrace = 10 * time.Second

// TurnHooks is AcpTurnHooks.
type TurnHooks struct {
	OnPromptStart   func()
	OnPromptSettled func()
	// OnCancel: Stop was pressed on a prompt in flight, after session/cancel
	// went out (the owner kills the running command).
	OnCancel func()
	// OnCancelIgnored: the agent kept the cancelled prompt open past the grace.
	OnCancelIgnored func()
	// EndAtReply, asked as a prompt goes out: end the turn at the agent's
	// reply rather than when its background tasks drain (NoteReply).
	EndAtReply func() bool
	Log        func(string)
}

type inflightPrompt struct {
	sessionID      string
	ctx            context.Context
	cancel         func(sessionID string)
	settled        bool
	settledCh      chan struct{} // closed as settled is set
	cancelled      bool
	steerCancelled bool
	// replied is closed at the agent's reply; nil when the turn waits for
	// the agent.
	replied chan struct{}
}

// ReplyEndGrace is REPLY_END_GRACE_MS: how long after its reply a turn may
// still end by itself. A turn with no background task ends at its reply;
// one the agent holds for its tasks does not.
var ReplyEndGrace = 2 * time.Second

// IsReplyUsageUpdate is isReplyUsageUpdate. Claude Code (acp-extension-claude)
// holds a prompt open after the reply until every background task the turn
// started has finished, and each task's notice wakes the model inside that
// prompt. A Monitor or a long sleep kept a personal run "running" for hours,
// the model answering every notice with "this is an old timer notice,
// nothing new" (Discord: Kotori0629). The reply is the turn's result: the
// one usage_update with a cost that is not a task-notification follow-up's.
func IsReplyUsageUpdate(update map[string]any) bool {
	if str(update["sessionUpdate"]) != "usage_update" {
		return false
	}
	if _, ok := update["cost"].(map[string]any); !ok {
		return false
	}
	return str(dig(update, "_meta", "_claude/origin", "kind")) != "task-notification"
}

// NoteReply is the reply of sessionID's prompt in flight: a turn that ends
// at its reply ends after ReplyEndGrace unless the agent ends it first.
func (g *TurnGuard) NoteReply(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.inflight
	if e == nil || e.settled || e.replied == nil {
		return
	}
	if sessionID != "" && e.sessionID != "" && sessionID != e.sessionID {
		return
	}
	select {
	case <-e.replied:
	default:
		close(e.replied)
	}
}

// TurnGuard is guardAcpModel's state for one language model.
type TurnGuard struct {
	mu              sync.Mutex
	hooks           TurnHooks
	grace           time.Duration
	inflight        *inflightPrompt
	turnContextUsed int
}

// NewTurnGuard: grace 0 means DefaultCancelGrace, negative means none.
func NewTurnGuard(hooks TurnHooks, grace time.Duration) *TurnGuard {
	g := &TurnGuard{}
	g.SetHooks(hooks, grace)
	return g
}

// SetHooks replaces the hooks (a later guardAcpModel call on the same model).
func (g *TurnGuard) SetHooks(hooks TurnHooks, grace time.Duration) {
	if grace == 0 {
		grace = DefaultCancelGrace
	}
	g.mu.Lock()
	g.hooks, g.grace = hooks, grace
	g.mu.Unlock()
}

// HasInflight is hasInflightAcpPrompt.
func (g *TurnGuard) HasInflight() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight != nil && !g.inflight.settled
}

// cancelledInflight cannot be reused by a new turn while its old prompt drains.
func (g *TurnGuard) cancelledInflight() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	in := g.inflight
	return in != nil && !in.settled && (in.cancelled || (in.ctx != nil && in.ctx.Err() != nil))
}

// waitCancelled gives a stopped prompt up to d to end, so that the agent, with
// all it knows, can take the next turn. Most end within moments of
// session/cancel. It returns at once when no stopped prompt is in flight.
func (g *TurnGuard) waitCancelled(d time.Duration) {
	if !g.cancelledInflight() {
		return
	}
	g.mu.Lock()
	in := g.inflight
	g.mu.Unlock()
	if in == nil {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-in.settledCh:
	case <-timer.C:
	}
}

// LiveContextUsed returns usage_update.used only when it belongs to the
// active in-flight prompt's session (never a child session or a settled turn).
func (g *TurnGuard) LiveContextUsed(sessionID string, update map[string]any) (int, bool) {
	if g == nil || sessionID == "" {
		return 0, false
	}
	used, ok := UsedOf(update)
	if !ok || used <= 0 {
		return 0, false
	}
	g.mu.Lock()
	in := g.inflight
	active := in != nil && !in.settled && in.sessionID != "" && sessionID == in.sessionID
	if active {
		g.turnContextUsed = used
	}
	g.mu.Unlock()
	if !active {
		return 0, false
	}
	return used, true
}

// TurnContextUsed returns the latest matching usage_update.used recorded during
// the guard's most recent prompt turn.
func (g *TurnGuard) TurnContextUsed() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.turnContextUsed
}

func safe(f func()) {
	if f == nil {
		return
	}
	defer func() { _ = recover() }()
	f()
}

// Cancel is cancelAcpPrompt: session/cancel for the prompt in flight, then
// the grace timer. False when nothing was in flight.
func (g *TurnGuard) Cancel() bool {
	g.mu.Lock()
	in := g.inflight
	hooks, grace := g.hooks, g.grace
	if in == nil || in.settled {
		g.mu.Unlock()
		return false
	}
	in.cancelled = true
	g.mu.Unlock()
	if in.sessionID != "" && in.cancel != nil {
		if hooks.Log != nil {
			hooks.Log("[ACP] Abort → session/cancel " + in.sessionID)
		}
		safe(func() { in.cancel(in.sessionID) })
	}
	safe(hooks.OnCancel)
	if grace > 0 {
		time.AfterFunc(grace, func() {
			g.mu.Lock()
			settled := in.settled
			g.mu.Unlock()
			if !settled {
				if hooks.Log != nil {
					hooks.Log(fmt.Sprintf("[ACP] Agent did not end the cancelled prompt within %dms", grace.Milliseconds()))
				}
				safe(hooks.OnCancelIgnored)
			}
		})
	}
	return true
}

// SoftCancel sends session/cancel once for the prompt in flight without
// firing OnCancel or arming OnCancelIgnored. Used when a mid-turn steering
// message arrives so cooperative ACP agents interrupt their long run and fold
// the steer promptly, while agents that ignore cancel finish normally instead
// of being disposed.
func (g *TurnGuard) SoftCancel() bool {
	g.mu.Lock()
	in := g.inflight
	hooks := g.hooks
	if in == nil || in.settled || in.steerCancelled || in.sessionID == "" || in.cancel == nil {
		g.mu.Unlock()
		return false
	}
	in.steerCancelled = true
	g.mu.Unlock()
	if hooks.Log != nil {
		hooks.Log("[ACP] Steer → session/cancel " + in.sessionID)
	}
	safe(func() { in.cancel(in.sessionID) })
	return true
}

// Prompt runs one session/prompt under the guard: ctx's end (the turn's
// abort) sends cancel(sessionID) while the prompt is in flight; an abort
// after it settled cancels nothing. prompt should itself return once the
// agent ends the turn, whatever ctx does.
func (g *TurnGuard) Prompt(ctx context.Context, sessionID string, cancel func(sessionID string), prompt func() (any, error)) (any, error) {
	entry := &inflightPrompt{sessionID: sessionID, ctx: ctx, cancel: cancel, settledCh: make(chan struct{})}
	g.mu.Lock()
	hooks := g.hooks
	g.mu.Unlock()
	endAtReply := false
	if hooks.EndAtReply != nil {
		func() {
			defer func() { _ = recover() }()
			endAtReply = hooks.EndAtReply()
		}()
	}
	if endAtReply {
		entry.replied = make(chan struct{})
	}
	g.mu.Lock()
	g.inflight = entry
	g.turnContextUsed = 0
	g.mu.Unlock()
	done := make(chan struct{})
	stopWatch := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			g.mu.Lock()
			mine := g.inflight == entry && !entry.settled
			g.mu.Unlock()
			if mine {
				g.Cancel()
			}
		case <-stopWatch:
		}
	}()
	safe(hooks.OnPromptStart)
	var res any
	var err error
	if entry.replied == nil {
		res, err = prompt()
	} else {
		res, err = promptUntilReply(entry.replied, prompt, hooks.Log)
	}
	g.mu.Lock()
	entry.settled = true
	close(entry.settledCh)
	if g.inflight == entry {
		g.inflight = nil
	}
	settledHook := g.hooks.OnPromptSettled
	g.mu.Unlock()
	close(stopWatch)
	<-done
	safe(settledHook)
	return res, err
}

type promptResult struct {
	res any
	err error
}

// promptUntilReply is the agent's prompt, or end_turn once the reply is in
// and the agent still holds the prompt past ReplyEndGrace. A later prompt
// goes to the agent's queue as usual; the follow-ups land in a closed stream.
func promptUntilReply(replied <-chan struct{}, prompt func() (any, error), log func(string)) (any, error) {
	out := make(chan promptResult, 1)
	go func() {
		res, err := prompt()
		out <- promptResult{res, err}
	}()
	select {
	case r := <-out:
		return r.res, r.err
	case <-replied:
	}
	timer := time.NewTimer(ReplyEndGrace)
	defer timer.Stop()
	select {
	case r := <-out:
		return r.res, r.err
	case <-timer.C:
		if log != nil {
			safe(func() { log("[ACP] Reply is in; ending the turn without waiting for the agent’s background tasks") })
		}
		return jsjson.Obj("stopReason", "end_turn"), nil
	}
}
