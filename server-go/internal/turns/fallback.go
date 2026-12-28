package turns

// chat.fallbackModels (X: @0x0000001b): a model that fails for good hands
// the turn to the next one of the person's list instead of ending it with
// an error. The next attempt is the retry shell's (localretry.go): the same
// send, prepared again for the other model on the thread's history as it is
// now, so what tools already did is kept and a half-written reply is not.
// The thread keeps its own model: the next message tries that one first.
//
// An agent (ACP) can be on the list and can hand over like a model. What
// fails there is the agent itself (not installed, not signed in, crashed),
// told in its own words and without a status, so any failure of it counts.
//
// Not handed over: a stop, a turn another one replaced, the person's own
// turn limits, a request too long for the model (compaction's), and a
// request the provider calls wrong for a reason that is not the model.

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const (
	// fallbackAfter is the failures in a row a model gets when another one
	// is waiting (the whole budget, retryMax, takes about a minute).
	fallbackAfter = 3
	// fallbackDelay is the pause before the other model's first attempt.
	fallbackDelay = 200 * time.Millisecond
)

// fallbackModelRE is a 400 or 422 that is about the model: a name the
// provider does not know, retired, or not open to the account.
var fallbackModelRE = lazyre.New(`(?i)\bmodel\b[^\n]{0,120}\b(?:not (?:found|exist|supported|available|allowed|enabled)|(?:does|do) not (?:exist|support|have access)|unavailable|unsupported|deprecated|retired|decommissioned|no longer)|\b(?:unknown|invalid|unsupported|no such) model\b|model_not_found|no (?:available )?(?:channel|provider|account)s?\b[^\n]{0,80}\bmodel\b`)

// fallbackError reports whether e is a failure another model may not have.
// kind is the retry branch the shell gave up on ("" for an error it does not
// retry).
func fallbackError(e *nodebridge.TurnError, kind string) bool {
	if e == nil || e.Name == "AbortError" || e.Name == turnLimitErrorName {
		return false
	}
	if kind != "" {
		return true
	}
	fatal := fatalProviderError(e)
	if fatal == "unreachable" || fatal == "usage-limit" {
		return true
	}
	if ok, _ := isRetryableTurnErrorAt(e, time.Now()); ok || isRetryableTurnErrorMatch(e, e.Message) && fatal == "" {
		return true // a cooldown longer than the shell waits ends here too
	}
	for _, r := range errChain(e) {
		switch s := r.StatusCode; {
		case s == 401 || s == 402 || s == 403 || s == 404 || s == 429 || s >= 500:
			return true
		}
		if fallbackModelRE.MatchString(r.Message) || fallbackModelRE.MatchString(r.ResponseBody) {
			return true
		}
	}
	return false
}

// agentFailed reports whether e is the failure of an agent's (ACP) turn that
// is neither a stop nor the person's own turn limit.
func (t *turn) agentFailed(e *nodebridge.TurnError) bool {
	return t.p != nil && t.p.ACP != nil && e != nil && e.Name != "AbortError" && e.Name != turnLimitErrorName
}

// fallbackTo is the model the turn goes on with after e, "" when it ends
// here: no list, nothing left on it, or not a failure another model mends.
func (t *turn) fallbackTo(ctx context.Context, e *nodebridge.TurnError, kind string) string {
	if t.r.NextModel == nil || !t.localRetryOn() || !fallbackError(e, kind) && !t.agentFailed(e) || t.isAborted() || t.localTakenOver() {
		return ""
	}
	return t.r.NextModel(ctx, t.p.ThreadID, t.fallbackTried())
}

// backupModel is the backup model this attempt runs on, "" on the turn's own.
// The attempt is born with it: t.retryState is only filled at the finish.
func (t *turn) backupModel() string {
	if t.p == nil || t.p.Retry == nil {
		return ""
	}
	return t.p.Retry.Model
}

// fallbackTried are the generation's models so far, this turn's last.
func (t *turn) fallbackTried() []string {
	t.mu.Lock()
	tried := slices.Clone(t.retryState.Tried)
	t.mu.Unlock()
	return append(tried, modelString(t.p))
}

// fallBack plans the next attempt on model to: new counts, the thinking and
// compaction the other model had to give up are open again.
func (t *turn) fallBack(ctx context.Context, storageID string, e *nodebridge.TurnError, kind, to string) {
	tried := t.fallbackTried()
	progressed := t.wroteStep.Load()
	discarded := false
	// The cleanup already discarded an empty attempt's row.
	if e.Message != "LLM_EMPTY_STREAM" && !(e.DuringTool != nil && *e.DuringTool) {
		discarded = t.localDiscardPartial(ctx, storageID)
	}
	log.Printf("[Fallback] thread %s: %s failed, going on with %s%s", t.p.ThreadID, tried[len(tried)-1], to, retryDiagSuffix(e, progressed, discarded, true))
	t.localRetry = &localRetryPlan{
		next:        nodebridge.TurnRetryState{Progressed: progressed, Model: to, Tried: tried},
		wait:        fallbackDelay,
		err:         e,
		kind:        kind,
		attempt:     1,
		maxAttempts: 1,
		switched:    true,
	}
}

// localFallback is fallbackTo and fallBack: true = the turn goes on with
// another model (t.localRetry).
func (t *turn) localFallback(ctx context.Context, storageID string, e *nodebridge.TurnError, kind string) bool {
	to := t.fallbackTo(ctx, e, kind)
	if to == "" {
		return false
	}
	t.fallBack(ctx, storageID, e, kind, to)
	return true
}

// skipFallback moves plan past a fallback model whose attempt could not be
// built (why); false when it is not on one, or none is left.
func (r *Runner) skipFallback(ctx context.Context, threadID string, plan *localRetryPlan, why string) bool {
	if plan.next.Model == "" || r.NextModel == nil {
		return false
	}
	tried := append(slices.Clone(plan.next.Tried), plan.next.Model)
	to := r.NextModel(ctx, threadID, tried)
	if to == "" {
		return false
	}
	log.Printf("[Fallback] thread %s: %s could not be prepared (%s), going on with %s", threadID, plan.next.Model, why, to)
	plan.next.Model, plan.next.Tried = to, tried
	return true
}
