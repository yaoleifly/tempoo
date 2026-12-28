package turns

// G25 (PLAN.md): the retry shell of a Node-less turn (G7 (d)). Node's
// generateChatResponse runs each attempt as prepareTurnRequest, streamTurn
// and finalizeTurn / finalizeTurnError inside executeWithRetry; before this
// an error ended a Node-less turn ("[local-finish] gap: … without the retry
// shell"). Now Go runs, for a turn whose finish is Go's (localFinish):
//
//   - finalizeTurnError's head on every error: fixMessageStuckToolStates on
//     the attempt's row ("Stream timed out (…)" for the inactivity timeout,
//     else "Generation failed"; message_updated), and for an empty stream
//     discardFailedAssistantMessage (message_deleted, then thread_updated),
//     or for a retry's replacement rollbackFailedReplacement (G26);
//   - the rethrow of an empty stream, the inactivity timeout and a retryable
//     error, and finalizeTurn's captured stream error when it is retryable
//     (as an Error: a plain value's formatGenerationError text);
//   - the shell's catch: no retry for a stopped or taken-over turn; the
//     empty-stream count (3) and its 500 ms pause; the retry budget, the
//     backoff and Retry-After; the give-up (the end state, the give-up's
//     generation_error, then the automated turn's notice);
//   - after the wait, the stop check (a stop during the backoff is served
//     as a running Node-less turn's: localstop.go), and the next attempt:
//     the request built again in Go (Runner.LocalRetry: the server's
//     idleRequest, prepareTurnRequest's half of the idle build) on the
//     thread's history as it is now, run as a new turn that takes the
//     registry's entry over (Runner.RetakeGen: Node's one activeGenerations
//     entry across attempts).
//
// The token-limit compaction retry is G281's (tokenlimit_local.go), the
// image and thinking-binding rejection retries G282's (imagereject_local.go,
// thinkreject_local.go).
//
// Kill switch ALMA_NODE_LOCAL_RETRY=1 (also ALMA_NODE_TURN_RETRY=1 and
// ALMA_NODE_TURN_FINISH=1): an error ends the turn, as before.

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func localRetryInGo() bool { return os.Getenv("ALMA_NODE_LOCAL_RETRY") != "1" && retryInGo() }

// localRetryOn: this Node-less turn's retryable failure is retried in Go.
func (t *turn) localRetryOn() bool {
	return localRetryInGo() && t.r.LocalRetry != nil && t.r.RetakeGen != nil
}

// localRetryPlan is the retry the shell decided on: the counts the next
// attempt goes on from, the wait before it, and the failed attempt's error
// (a next attempt that cannot be built ends the turn with it).
type localRetryPlan struct {
	next        nodebridge.TurnRetryState
	wait        time.Duration
	err         *nodebridge.TurnError
	kind        string
	attempt     int
	maxAttempts int
	// switched: the next attempt is the first on another model
	// (next.Model: fallback.go).
	switched bool
}

// localAttemptCleanup is finalizeTurnError's head for the attempt's row.
func (t *turn) localAttemptCleanup(ctx context.Context, storageID string, e *nodebridge.TurnError) {
	if e == nil || storageID == "" {
		return
	}
	text := "Generation failed"
	if e.Message == "STREAM_INACTIVITY_TIMEOUT" {
		text = "Stream timed out (" + describeStreamTimeout(e) + ")"
	}
	if f := t.r.FixStuck; f != nil {
		if row := f(ctx, storageID, text); row != nil {
			if err := t.r.Threads.Broadcast(ctx, "message_updated", row, nil); err != nil {
				log.Printf("[local-retry] turn %s: message_updated: %v", t.p.TurnID, err)
			}
		}
	} else {
		localGap(t, "the attempt's stuck tool states are not fixed")
	}
	if e.Message != "LLM_EMPTY_STREAM" {
		return
	}
	t.localDiscardAttempt(ctx, storageID)
}

// localDiscardAttempt removes or rolls back a failed attempt's provisional
// assistant row and broadcasts message_deleted + thread_updated.
func (t *turn) localDiscardAttempt(ctx context.Context, storageID string) bool {
	if storageID == "" {
		return false
	}
	var th *jsonx.Object
	// A retry restores the row it replaced; a plain turn discards its own
	// active-tail row.
	if t.p.RetryReplacementStorageID != nil && t.p.RetryOf != "" {
		rb := t.r.RollbackReplacement
		if rb == nil {
			localGap(t, "the failed replacement is not rolled back")
			return false
		}
		th = rb(ctx, t.p.ThreadID, t.p.RetryOf, *t.p.RetryReplacementStorageID)
	} else if t.p.RetryReplacementStorageID != nil {
		localGap(t, "the failed replacement is not rolled back (no retried row)")
		return false
	} else {
		d := t.r.DiscardFailed
		if d == nil {
			localGap(t, "the empty attempt's row is not discarded")
			return false
		}
		th = d(ctx, t.p.ThreadID, storageID)
	}
	if th == nil {
		return false
	}
	del := jsonx.NewObject()
	del.Set("id", storageID)
	del.Set("threadId", t.p.ThreadID)
	if err := t.r.Threads.Broadcast(ctx, "message_deleted", del, nil); err != nil {
		log.Printf("[local-retry] turn %s: message_deleted: %v", t.p.TurnID, err)
	}
	if err := t.r.Threads.Broadcast(ctx, "thread_updated", th, nil); err != nil {
		log.Printf("[local-retry] turn %s: thread_updated: %v", t.p.TurnID, err)
	}
	return true
}

// localDiscardPartial discards an attempt's row that holds only an unfinished
// reply: nothing a tool did, no finished step.
func (t *turn) localDiscardPartial(ctx context.Context, storageID string) bool {
	if storageID == "" || t.wroteStep.Load() || t.rowHasTool.Load() {
		return false
	}
	return t.localDiscardAttempt(ctx, storageID)
}

// retryDiagSuffix formats concise diagnostic metadata appended to [RETRY] logs.
func retryDiagSuffix(e *nodebridge.TurnError, progressed, discarded, includeDiscarded bool) string {
	var b strings.Builder
	b.WriteString(" [progressed=")
	b.WriteString(strconv.FormatBool(progressed))
	if includeDiscarded {
		b.WriteString(" discardedPartial=")
		b.WriteString(strconv.FormatBool(discarded))
	}
	if e != nil && e.Message == "STREAM_INACTIVITY_TIMEOUT" {
		if e.ThresholdMs != nil {
			b.WriteString(" thresholdMs=")
			b.WriteString(jsMs(*e.ThresholdMs))
		}
		if e.DuringTool != nil {
			b.WriteString(" duringTool=")
			b.WriteString(strconv.FormatBool(*e.DuringTool))
		}
		if e.Reason != "" {
			b.WriteString(" reason=")
			b.WriteString(strconv.Quote(e.Reason))
		}
	}
	b.WriteByte(']')
	return b.String()
}

// localShell is executeWithRetry's catch for an error finalizeTurnError
// rethrew (b.Kind set), past its stop check: true = the turn is retried
// (t.localRetry); false = the shell gave up, and resp carries the end
// state, the give-up's generation_error and the automated turn's notice.
func (t *turn) localShell(ctx context.Context, storageID string, e *nodebridge.TurnError, b retryBranch, resp *nodebridge.TurnFinishResponse) bool {
	t.mu.Lock()
	st := t.retryState
	st.ThinkingDisabled = t.thinkingDisabled // G282: for the generation
	t.mu.Unlock()
	switch b.Kind {
	case nodebridge.RetryEmpty:
		st.Empty++
		log.Printf("[RETRY] LLM returned empty stream, retry attempt %d/%d", st.Empty, maxEmptyStreamRetries)
		if st.Empty >= maxEmptyStreamRetries {
			log.Printf("[RETRY] Max retries (%d) exceeded for empty stream", maxEmptyStreamRetries)
			if t.localFallback(ctx, storageID, e, b.Kind) {
				return true
			}
			t.localGiveUp(e, b.Kind, st.Attempt, resp)
			return false
		}
		t.localRetry = &localRetryPlan{
			next:        st,
			wait:        emptyRetryDelay,
			err:         e,
			kind:        nodebridge.RetryEmpty,
			attempt:     st.Empty + 1,
			maxAttempts: maxEmptyStreamRetries,
		}
		return true
	default:
		canRetry := budgetFail(&st)
		progressed := t.wroteStep.Load()
		// Another model is waiting (chat.fallbackModels): it takes over
		// after a few failures in a row, not after the whole budget.
		if (!canRetry || st.Attempt >= fallbackAfter) && t.localFallback(ctx, storageID, e, b.Kind) {
			return true
		}
		if !canRetry {
			log.Printf("[RETRY] %s, retry attempt %d/%d (%d failure(s) this turn)%s",
				b.ErrorType, st.Attempt, retryMax, st.Failures, retryDiagSuffix(e, progressed, false, true))
			log.Printf("[RETRY] Retries exhausted (%d in a row, %d this turn) for %s", st.Attempt, st.Failures, b.ErrorType)
			t.localGiveUp(e, b.Kind, st.Attempt, resp)
			return false
		}
		// Discard an unfulfilled partial assistant bubble (text/reasoning or
		// incomplete input-streaming args only, no executed or finished tools)
		// BEFORE retrying so repeated timeouts never stack duplicate preamble
		// bubbles in SQLite or the UI. Never discard on give-up or after tool
		// execution began.
		duringTool := e != nil && e.DuringTool != nil && *e.DuringTool
		discarded := false
		if !duringTool {
			discarded = t.localDiscardPartial(ctx, storageID)
		}
		log.Printf("[RETRY] %s, retry attempt %d/%d (%d failure(s) this turn)%s",
			b.ErrorType, st.Attempt, retryMax, st.Failures, retryDiagSuffix(e, progressed, discarded, true))
		delay := retryDelayMs(st, b.RetryAfterMs)
		suffix := ""
		if b.RetryAfterMs != nil {
			suffix = " (Retry-After: " + jsMs(*b.RetryAfterMs) + "ms)"
		}
		log.Printf("[RETRY] Waiting %sms before retry...%s", jsMs(delay), suffix)
		next := st
		// The attempt finished a tool step before it failed (the row the
		// next attempt resumes from moved the task on): a new streak.
		next.Progressed = progressed
		t.localRetry = &localRetryPlan{
			next:        next,
			wait:        time.Duration(delay * float64(time.Millisecond)),
			err:         e,
			kind:        nodebridge.RetryRetryable,
			attempt:     st.Attempt + 1,
			maxAttempts: retryMax,
		}
		return true
	}
}

// localGiveUp is the shell's give-up: the end state (activeGenerations
// delete, isGenerating false, thread_generating), generation_error, then
// the automated turn's notice (localNoticeLate).
func (t *turn) localGiveUp(e *nodebridge.TurnError, kind string, streak int, resp *nodebridge.TurnFinishResponse) {
	resp.EndState = t.localEndStateID()
	g, why := giveUpPayload(t.p, e, kind, streak)
	if g == nil {
		localGap(t, "the give-up's generation_error: "+why)
		g, _ = t.localErrorPayload(e)
	}
	resp.GenerationError = jsonx.Marshal(g)
	if src := t.localSource(); isAutomatedFailureNoticeSource(src) {
		text := u16(e.Message)
		if kind == nodebridge.RetryEmpty {
			text = u16("The model returned an empty response after multiple retries.")
		}
		t.localNotice = failureNoticeText(src, text)
		t.localNoticeLate = true
	}
}

// localCapturedCandidate is finalizeTurn's retryCandidate: the captured
// error itself, or a plain captured value as new Error(formatGenerationError(v)).
func localCapturedCandidate(captured *nodebridge.TurnError) *nodebridge.TurnError {
	if captured != nil && len(captured.Value) > 0 {
		return &nodebridge.TurnError{Name: "Error", Message: formatCapturedError(captured).String()}
	}
	return captured
}

// continueLocal runs the retry the turn's finish decided on (t.localRetry),
// after the failed attempt's finish and before it leaves the runner: a stop
// during the wait finds the turn running (StopLocal) and ends the shell.
func (r *Runner) continueLocal(t *turn) {
	plan := t.localRetry
	threadID, old := t.p.ThreadID, t.p.TurnID
	if !t.isAborted() && !t.localTakenOver() {
		code, msg := retryTurnErrorInfo(plan.err, plan.kind, "")
		attempt, maxAttempts := plan.attempt, plan.maxAttempts
		if attempt <= 0 {
			attempt = max(2, plan.next.Attempt+1)
		}
		if maxAttempts <= 0 {
			if plan.kind == nodebridge.RetryEmpty {
				maxAttempts = maxEmptyStreamRetries
			} else {
				maxAttempts = retryMax
			}
		}
		status := retryStatusPayload(
			threadID, attempt, maxAttempts, code, msg, plan.wait.Milliseconds(), time.Now(), retryLayerTurn,
		)
		if plan.switched {
			status.Set("model", plan.next.Model)
		}
		r.broadcastRetryStatus(threadID, status)
	}
	timer := time.NewTimer(plan.wait)
	select {
	case <-t.ctx.Done():
		timer.Stop()
		log.Printf("[RETRY] Generation stopped or superseded during backoff — not retrying (thread: %s)", threadID)
		return
	case <-timer.C:
	}
	if t.localTakenOver() {
		log.Printf("[RETRY] Generation stopped or superseded during backoff — not retrying (thread: %s)", threadID)
		return
	}
	np, why := r.LocalRetry(t.ctx, threadID, plan.next)
	for np == nil && !t.isAborted() && !t.localTakenOver() && r.skipFallback(t.ctx, threadID, plan, why) {
		np, why = r.LocalRetry(t.ctx, threadID, plan.next)
	}
	if np == nil {
		if t.isAborted() || t.localTakenOver() {
			log.Printf("[RETRY] Generation stopped or superseded during backoff — not retrying (thread: %s)", threadID)
			return
		}
		localGap(t, "the next attempt was not built in Go ("+why+"): the turn ends with its error")
		t.localEndAfterRetry(plan.err)
		return
	}
	started := r.startClaimed(np, func(newTurn string) bool { return r.claimFor(t, newTurn) })
	if started {
		log.Printf("[local-retry] thread %s: go turn %s retried as Node-less turn %s", threadID, old, np.TurnID)
	} else {
		log.Printf("[RETRY] Generation stopped or superseded during backoff — not retrying (thread: %s)", threadID)
	}
}

// claimFor hands t's generation to its next attempt newTurn, unless a stop
// aborted t first (under t.mu: a stop after it is newTurn's, StopLocal).
func (r *Runner) claimFor(t *turn, newTurn string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.aborted || !r.RetakeGen(t.p.ThreadID, t.p.TurnID, newTurn) {
		return false
	}
	t.retakenBy = newTurn
	return true
}

// localEndAfterRetry ends a turn whose next attempt could not be built:
// the error end of its failed attempt.
func (t *turn) localEndAfterRetry(e *nodebridge.TurnError) {
	resp := &nodebridge.TurnFinishResponse{OK: true, EndState: t.localEndStateID()}
	g, _ := t.localErrorPayload(e)
	resp.GenerationError = jsonx.Marshal(g)
	t.localNotice, t.localNoticeLate = nil, false
	t.endGeneration(t.genDeleteByGo())
	t.writeEndState(resp)
}
