package turns

// G7 (d) step 4 (PLAN.md "(d) handoff", "Step 4, the turn's tail without
// Node"), part 1: the finish and the end state of a Node-less turn
// (TurnPrepareResponse.NodeLess) in Go. Node's go-turn-bridge finishTurn
// and finalizeTurn, past the row update Go already writes (finalize.go),
// are answered here from Go's state:
//
//   - the rearview: the turn's chain (Begin at the start of run, the direct
//     MCP calls' visits, the provider mark and End), on Go's ledger;
//   - message_updated for the finalized row (TurnAssistantForBroadcast);
//   - recordAcceptance (context-limits.json, turnprep.RecordAcceptance);
//   - generation_completed and the turn-end context usage
//     (buildFinishAnswer; with no inputTokens the estimate over the
//     thread's effective messages, EstimateContext), quiet for a heartbeat
//     all-clear or a routine's side thread;
//   - the background reply notification (ReplyNotify) unless quiet or
//     channel-mapped;
//   - the title and the after-turn steps due (with the memory step, Node's
//     host zone and toLocaleTimeString samples as this process's Node would
//     write them);
//   - the end state (EndState "local:<turn>"), and settleTurnEnd's Node
//     half: with a follow-up, Go drops the steering queue (SteerDrop) and
//     starts the follow-up on the turn's model.
//
// Part 2, done: the captured error's formatGenerationError text
// (formaterror.go) and the automated turn's failure notice (cron,
// background-resume, steering-followup, team: writeFailureNotice, between
// the end state and generation_error on the error path, after the captured
// branch's generation_error on the other).
//
// G25 (localretry.go): the retry shell — finalizeTurnError's cleanup of
// the attempt's row, the rethrow of a retryable error (and of finalizeTurn's
// retryable captured error), the backoff and the next attempt.
//
// Part 2, left (logged "[local-finish] gap: …", nothing is sent in its place):
// a row with images (no message_updated) and a row Go's finalize declined.
// The token-limit retry is G281's, the image / thinking rejection retries
// G282's.
//
// Kill switch ALMA_NODE_GEN_LOCAL_FINISH=1 (also ALMA_NODE_GEN_LOCAL_BRIDGE
// and what implies it): TurnFinish is ErrNodeLess, as before.

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/rearview"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// localFinishInGo: G7 (d) step 4 part 1 is on.
func localFinishInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_LOCAL_FINISH") != "1" && localBridgeInGo()
}

// localFinish: this Node-less turn's finish and end state are Go's.
func (t *turn) localFinish() bool {
	return t.nodeLess() && localFinishInGo() && t.r.Threads != nil && t.r.DB != nil && t.r.DB() != nil
}

// RearviewLedger is the rearview ledger's turn chain (rearview.Ledger).
type RearviewLedger interface {
	Begin(key, root, threadID string)
	Visit(key, waypoint, mark string)
	End(key, mark string)
}

func (t *turn) rearviewKey() string { return "turn:" + t.p.ThreadID }

// beginLocalRearview is generateChatResponse's rearview.begin.
func (t *turn) beginLocalRearview() {
	if t.r.Rearview != nil && t.localFinish() {
		t.r.Rearview.Begin(t.rearviewKey(), "turn", t.p.ThreadID)
	}
}

// localToolVisits is visitRearviewForTools.
func (t *turn) localToolVisits(visits []nodebridge.RearviewVisit) {
	if t.r.Rearview == nil {
		return
	}
	for _, v := range visits {
		if v.Mark != rearviewOK && v.Mark != rearviewFail {
			continue
		}
		if w := rearview.ToolWaypoint(v.Tool); w != "" {
			t.r.Rearview.Visit(t.rearviewKey(), w, v.Mark)
		}
	}
}

// localProviderMark is finalizeTurn's provider boundary: a real finish
// reason ✓, an error finish !, none at all ?.
func (t *turn) localProviderMark(o *nodebridge.TurnOutcome) {
	if t.r.Rearview == nil {
		return
	}
	mark := rearviewOK
	switch {
	case o.TurnEndReason == nil:
		mark = "?"
	case lastStepFinishReason(o.AllSteps) == "error":
		mark = rearviewFail
	}
	if mark != rearviewOK {
		t.r.Rearview.Visit(t.rearviewKey(), "provider", mark)
	}
	t.r.Rearview.End(t.rearviewKey(), mark)
}

func lastStepFinishReason(raw []byte) string {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return ""
	}
	steps, ok := v.([]any)
	if !ok || len(steps) == 0 {
		return ""
	}
	s, ok := jsonx.AsObject(steps[len(steps)-1])
	if !ok {
		return ""
	}
	r, _ := s.Val("finishReason").(string)
	return r
}

// localTakenOver is threadTakenOverByAnotherGeneration: the registry holds
// the thread for a generation other than this turn's.
func (t *turn) localTakenOver() bool {
	g := t.r.GenEntry
	if g == nil {
		return false
	}
	owner, turnID, held := g(t.p.ThreadID)
	return held && (owner != genreg.OwnerGo || turnID != t.p.TurnID)
}

func (t *turn) localEndStateID() string { return "local:" + t.p.TurnID }

func localGap(t *turn, what string) {
	log.Printf("[local-finish] gap: turn %s thread %s: %s", t.p.TurnID, t.p.ThreadID, what)
}

func (t *turn) localTurnFinish(ctx context.Context, b localBridge, req nodebridge.TurnFinishRequest) *nodebridge.TurnFinishResponse {
	resp := t.localTurnEnd(ctx, b, req)
	t.keepCutShortCompaction(ctx, req, resp) // cutshort_compaction.go
	return resp
}

func (t *turn) localTurnEnd(ctx context.Context, b localBridge, req nodebridge.TurnFinishRequest) *nodebridge.TurnFinishResponse {
	b.dropPresend(req.Presend)
	if req.ContextRejection > 0 {
		t.recordRejectionLocal(req.ContextRejection)
	}
	t.localToolVisits(req.Rearview)
	if t.isAborted() {
		t.mu.Lock()
		watchdog := t.localAbortReason != ""
		t.mu.Unlock()
		if !watchdog {
			// A stop: its path wrote the end state (Node's { ok, aborted }).
			return &nodebridge.TurnFinishResponse{OK: true, Aborted: true}
		}
		// The watchdog: Node's cap aborts the controller without
		// stopGeneration. streamTurn's exit settles the stopped row (the
		// `stopped` op, in Go) and the trace (finishTrace, the reason);
		// finalize is skipped; generateChatResponse's settleTurnEnd then
		// resets the thread, which here is the end state (endGeneration,
		// isGenerating false, thread_generating) and Go's settle.
		log.Printf("Generation was aborted for thread: %s, skipping post-processing", t.p.ThreadID)
		if t.localTakenOver() {
			return &nodebridge.TurnFinishResponse{OK: true}
		}
		return &nodebridge.TurnFinishResponse{OK: true, EndState: t.localEndStateID()}
	}
	o := req.Outcome
	if o == nil {
		return t.localErrorEnd(ctx, req.Error, req.CapturedError)
	}
	t.localProviderMark(o)
	return t.localSuccess(ctx, o, req.CapturedError)
}

// localErrorEnd is finalizeTurnError, and for the error it rethrows the
// retry shell's catch (G25, localretry.go).
func (t *turn) localErrorEnd(ctx context.Context, e, captured *nodebridge.TurnError) *nodebridge.TurnFinishResponse {
	resp := &nodebridge.TurnFinishResponse{OK: true}
	t.localNotice, t.localNoticeLate = nil, false
	retry := t.localRetryOn()
	if retry {
		t.localAttemptCleanup(ctx, t.storageID, e)
	}
	// executeWithRetry's catch: the attempt that threw finalizes its op
	// (finalizeOpenOpsForThread) before any retry spins up a new one.
	// Without it a call that failed before the stream (a 4xx, a
	// RetryError) left its op 'running' for good. A stop or the
	// watchdog stamped it aborted first (finishTrace), and that wins.
	t.localFinalizeErrorOp(ctx, e)
	if t.localTakenOver() {
		return resp // the thread is a newer turn's: no error over it
	}
	if e != nil && e.Name != "AbortError" {
		if b := classifyRetry(e, time.Now()); b.Kind != "" {
			if retry {
				// Retried (t.localRetry), or the give-up resp carries.
				t.localShell(ctx, t.storageID, e, b, resp)
				return resp
			}
			localGap(t, "the error ends the turn without the retry shell")
		}
		// G281: errorToCheck = turn.capturedStreamError ?? error.
		check, technical := e, formatGenerationError(e)
		if captured != nil {
			check, technical = captured, formatCapturedError(captured)
		}
		if t.isTokenLimitOn(check) {
			log.Printf("[TokenLimit] Detected token limit error, throwing for retry with compaction")
			t.localTokenLimit(check, technical, resp)
			return resp
		}
		// G282: IMAGE_INPUT_REJECTED, retried with the images withheld;
		// THINKING_BINDING_REJECTED, without the stale thinking blocks.
		if t.imageRejected(check) {
			t.imageRejectedRetry(ctx, t.storageID, resp)
			return resp
		}
		if t.thinkingRejected(check) {
			t.thinkingRejectedRetry(ctx, t.storageID, resp)
			return resp
		}
		if t.localFallback(ctx, t.storageID, check, "") {
			return resp
		}
	}
	resp.EndState = t.localEndStateID()
	if e == nil || e.Name == "AbortError" {
		return resp
	}
	g, pub := t.localErrorPayload(e)
	resp.GenerationError = jsonx.Marshal(g)
	if src := t.localSource(); isAutomatedFailureNoticeSource(src) {
		// Node's end state, then the notice, then generation_error
		// (writeEndState).
		t.localNotice = failureNoticeText(src, valueJS16(pub.Val("message")))
	}
	return resp
}

// localErrorPayload is finalizeTurnError's generationError, and the
// public error it carries.
func (t *turn) localErrorPayload(e *nodebridge.TurnError) (*jsonx.Object, *jsonx.Object) {
	pub := publicGenerationError(e, time.Now())
	o := t.localErrorHead()
	o.Set("providerId", t.p.ProviderID)
	o.Set("error", pub.Val("message"))
	o.Set("details", pub)
	return o, pub
}

// localErrorHead is the generation_error fields both of Node's paths send
// first: threadId, source, cronRunId, cronAttemptId, model.
func (t *turn) localErrorHead() *jsonx.Object {
	p := t.p
	o := jsonx.NewObject()
	o.Set("threadId", p.ThreadID)
	if f := p.GoEntered; f != nil {
		if f.HasSource {
			o.Set("source", f.Source)
		}
		if f.HasCronRunID {
			o.Set("cronRunId", f.CronRunID)
		}
		if f.HasCronAttemptID {
			o.Set("cronAttemptId", f.CronAttemptID)
		}
	}
	o.Set("model", modelString(p))
	return o
}

// writeFailureNotice is persistGenerationFailureNoticeForAutomatedTurn
// past its source check: the notice row (genfail-<ms>, appended to the
// active path, metadata turnEndReason 'error'), the rearview's End '!',
// message_added.
func (t *turn) writeFailureNotice(ctx context.Context, text js16) {
	if t.r.FailureNotice == nil {
		localGap(t, "the automated turn's failure notice is not written")
		return
	}
	uiID := "genfail-" + strconv.FormatInt(time.Now().UnixMilli(), 10)
	if !t.r.FailureNotice(ctx, t.p.ThreadID, uiID, text.Value()) {
		return
	}
	if t.r.Rearview != nil {
		t.r.Rearview.End(t.rearviewKey(), rearviewFail)
	}
}

func (t *turn) localSource() string {
	if f := t.p.GoEntered; f != nil && f.HasSource {
		s, _ := f.Source.(string)
		return s
	}
	return ""
}

// localSuccess is finalizeTurn past the row update, for an outcome.
func (t *turn) localSuccess(ctx context.Context, o *nodebridge.TurnOutcome, captured *nodebridge.TurnError) *nodebridge.TurnFinishResponse {
	p := t.p
	resp := &nodebridge.TurnFinishResponse{OK: true}
	if captured == nil {
		t.imageAttemptSucceeded() // G282
	}

	// message_updated for the row Go's finalize wrote.
	switch {
	case o.FinalizeByGo == nil:
		localGap(t, "the row was not finalized in Go (no message_updated)")
	case !o.FinalizeByGo.Written:
	case t.r.BroadcastRow == nil:
		localGap(t, "no row broadcast")
	default:
		if row := t.r.BroadcastRow(ctx, o.MessageStorageID); row == nil {
			localGap(t, "the finalized row is not one Go broadcasts (images extractAndPersistImages rewrites)")
		} else if err := t.r.Threads.Broadcast(ctx, "message_updated", row, nil); err != nil {
			log.Printf("[local-finish] turn %s: message_updated: %v", p.TurnID, err)
		}
	}
	if len(o.LiveCompaction) > 0 && string(o.LiveCompaction) != "null" && o.MessageStorageID != "" && captured == nil && !t.isAborted() {
		t.persistLiveCompaction(ctx, o.LiveCompaction, o.MessageStorageID, false)
	}

	u, uwhy := readUsageNums(o.TotalUsage)
	// An ACP agent's turn usage adds up every request the turn made
	// (acp/stream.go promptUsage): a sum, not one request that went through.
	acp := t.p.Provider != nil && t.p.Provider.Type == "acp"
	if uwhy == "" && u.in != nil && *u.in != 0 && !acp {
		out, cache := 0.0, 0.0
		if u.out != nil {
			out = *u.out
		}
		if u.cacheRead != nil {
			cache = *u.cacheRead
		}
		total := computeTotalContextTokens(*u.in, out, cache)
		if _, err := turnprep.RecordAcceptance(t.r.DataDir, turnprep.LimitKey(p.ProviderID, p.ModelID), total, time.Now().UnixMilli()); err != nil {
			log.Printf("[local-finish] turn %s: context-limits.json: %v", p.TurnID, err)
		}
	}

	var facts *FinishFacts
	if f := t.r.FinishFacts; f != nil {
		facts = f(ctx, p)
	}
	src := t.localSource()
	hbQuiet := false
	if src == "heartbeat" && o.MessageStorageID != "" {
		hbQuiet = isHeartbeatOKText(t.localReplyText(ctx, o.MessageStorageID))
		if facts != nil {
			facts.HeartbeatQuiet = &hbQuiet
		}
	}
	a := t.buildFinishAnswer(o, captured != nil, facts)
	if a.completed != nil {
		resp.Completed = jsonx.Marshal(a.completed)
	} else if a.completedWhy != "" {
		localGap(t, "generation_completed: "+a.completedWhy)
	}
	switch {
	case a.usageUpdate != nil:
		cu := &nodebridge.TurnContextUsage{Update: jsonx.Marshal(a.usageUpdate)}
		if a.usageOverflow != nil {
			cu.Overflow = jsonx.Marshal(a.usageOverflow)
			out, cache := 0.0, 0.0
			if u.out != nil {
				out = *u.out
			}
			if u.cacheRead != nil {
				cache = *u.cacheRead
			}
			reserve := float64(outputTokenMax)
			if facts.MaxOut != nil {
				reserve = math.Min(*facts.MaxOut, outputTokenMax)
			}
			log.Printf("[AutoCompact] Post-response overflow detected: inputTokens=%s, outputTokens=%s, cacheRead=%s, contextWindow=%s, outputReserve=%s",
				jsjson.FormatNumber(*u.in), jsjson.FormatNumber(out), jsjson.FormatNumber(cache),
				jsjson.FormatNumber(facts.Window), jsjson.FormatNumber(reserve))
		}
		resp.ContextUsage = cu
	case uwhy == "" && u.in == nil && facts != nil && facts.WindowWhy == "" && t.r.EstimateContext != nil:
		tokens, err := t.r.EstimateContext(ctx, p.ThreadID, t.localSystemPrompt())
		if err != nil {
			log.Printf("[ContextUsage] Failed to calculate context usage: %v", err)
			break
		}
		resp.ContextUsage = &nodebridge.TurnContextUsage{Update: jsonx.Marshal(contextUsageUpdate(p.ThreadID, tokens, facts.Window))}
	default:
		localGap(t, "context usage: "+a.usageWhy)
	}

	// fireBackgroundReplyNotification, unless quiet.
	quiet := hbQuiet
	if src == "cron" || src == "recovery" {
		switch {
		case facts == nil:
			quiet = true
			localGap(t, "no facts for the routine thread's quiet completion")
		case facts.CronForWhy != "":
			quiet = true
			localGap(t, facts.CronForWhy)
		default:
			quiet = quiet || facts.CronFor
		}
	}
	if o.MessageStorageID != "" && !quiet && t.r.ReplyNotify != nil {
		switch {
		case facts == nil || facts.ChannelWhy != "":
			localGap(t, "the reply notification's channel check")
		case facts.ChannelMapped || isChannelSource(src):
			// A chat's turn (a /continue chat's on a desktop thread too) is answered in the chat.
		default:
			overview := ""
			if o.AlmaNotificationOverview != nil {
				overview = *o.AlmaNotificationOverview
			}
			t.r.ReplyNotify(p.ThreadID, o.MessageStorageID, overview)
		}
	}

	if captured == nil && o.TitleByGo {
		resp.TitleDue = true
	}
	if len(a.afterTurnSteps) > 0 && o.MessageStorageID != "" {
		at := &nodebridge.TurnAfterTurn{MessageID: o.MessageStorageID, Steps: a.afterTurnSteps}
		for _, s := range a.afterTurnSteps {
			if s == "memory" {
				if t.r.HostZone != nil {
					at.HostZone = t.r.HostZone()
				}
				at.TimeSamples = nodeTimeSamples()
			}
		}
		resp.AfterTurn = at
	}

	if captured != nil {
		// G281: a token-limit error first, for the compaction retry.
		if t.isTokenLimitOn(captured) {
			log.Printf("[TokenLimit] Captured stream error is a token limit error, throwing for retry with compaction")
			t.localAttemptCleanup(ctx, o.MessageStorageID, localCapturedCandidate(captured))
			t.localUsageNow(ctx, resp)
			resp.Completed = nil
			if !t.localTakenOver() {
				t.localTokenLimit(captured, formatCapturedError(captured), resp)
			}
			return resp
		}
		// G282: the image and thinking-binding refusals, before the
		// retryable check.
		if image := t.imageRejected(captured); image || t.thinkingRejected(captured) {
			t.localAttemptCleanup(ctx, o.MessageStorageID, localCapturedCandidate(captured))
			t.localUsageNow(ctx, resp)
			resp.Completed = nil
			if t.localTakenOver() {
				return resp
			}
			if image {
				t.imageRejectedRetry(ctx, o.MessageStorageID, resp)
			} else {
				t.thinkingRejectedRetry(ctx, o.MessageStorageID, resp)
			}
			return resp
		}
		// G25: a retryable captured error is thrown for the retry shell
		// (finalizeTurnError's cleanup, then its catch).
		cand := localCapturedCandidate(captured)
		if isRetryableTurnError(cand) {
			if b := classifyRetry(cand, time.Now()); b.Kind != "" && t.localRetryOn() {
				log.Printf("[Retry] Captured stream error is retryable, throwing for retry with backoff")
				t.localAttemptCleanup(ctx, o.MessageStorageID, cand)
				t.localUsageNow(ctx, resp)
				resp.Completed = nil
				if !t.localTakenOver() {
					t.localShell(ctx, o.MessageStorageID, cand, b, resp)
				}
				return resp
			}
			localGap(t, "the captured error ends the turn without the retry shell")
		}
		if to := t.fallbackTo(ctx, cand, ""); to != "" {
			t.localAttemptCleanup(ctx, o.MessageStorageID, cand)
			t.localUsageNow(ctx, resp)
			resp.Completed = nil
			t.fallBack(ctx, o.MessageStorageID, cand, "", to)
			return resp
		}
		// finalizeTurn's captured branch, before its takeover check: the
		// formatted error (no providerId, no details), then the notice.
		text := formatCapturedError(captured)
		g := t.localErrorHead()
		g.Set("error", text.Value())
		if err := t.r.Threads.Broadcast(ctx, "generation_error", jsonx.Marshal(g), nil); err != nil {
			log.Printf("[local-finish] turn %s: generation_error: %v", p.TurnID, err)
		}
		if src := t.localSource(); isAutomatedFailureNoticeSource(src) {
			t.writeFailureNotice(ctx, failureNoticeText(src, text))
		}
	}
	if !t.localTakenOver() {
		resp.EndState = t.localEndStateID()
	}
	return resp
}

// localUsageNow sends the turn-end context usage at once (a captured error
// thrown for the retry shell ends the attempt with no end state after it).
func (t *turn) localUsageNow(ctx context.Context, resp *nodebridge.TurnFinishResponse) {
	cu := resp.ContextUsage
	resp.ContextUsage = nil
	if cu == nil || len(cu.Update) == 0 {
		return
	}
	if err := t.r.Threads.Broadcast(ctx, "context_usage_update", cu.Update, nil); err != nil {
		log.Printf("[local-finish] turn %s: context_usage_update: %v", t.p.TurnID, err)
		return
	}
	if len(cu.Overflow) > 0 {
		if err := t.r.Threads.Broadcast(ctx, "context_overflow_detected", cu.Overflow, nil); err != nil {
			log.Printf("[local-finish] turn %s: context_overflow_detected: %v", t.p.TurnID, err)
		}
	}
}

func (t *turn) localSystemPrompt() string {
	if st := t.finishState(); st != nil {
		return st.SystemPrompt
	}
	return t.p.SystemPrompt
}

// contextUsageUpdate is the context_usage_update payload.
func contextUsageUpdate(threadID string, tokens, window float64) *jsonx.Object {
	pct := 0.0
	if window > 0 {
		pct = tokens / window * 100
	}
	up := jsonx.NewObject()
	up.Set("threadId", threadID)
	up.Set("usagePercent", mathRound(pct*10)/10)
	up.Set("totalTokens", tokens)
	up.Set("contextWindow", window)
	return up
}

// localReplyText is replyTextOf(getMessageById(id).message).
func (t *turn) localReplyText(ctx context.Context, id string) string {
	var msg string
	if err := t.r.DB().QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE id = ?`, id).Scan(&msg); err != nil {
		return ""
	}
	v, err := jsonx.Parse([]byte(msg))
	if err != nil {
		return ""
	}
	m, ok := jsonx.AsObject(v)
	if !ok {
		return ""
	}
	parts, _ := m.Val("parts").([]any)
	var texts []string
	for _, pv := range parts {
		po, ok := jsonx.AsObject(pv)
		if !ok {
			continue
		}
		if typ, _ := po.Val("type").(string); typ != "text" {
			continue
		}
		if s, ok := po.Val("text").(string); ok {
			texts = append(texts, s)
		}
	}
	return jsonx.TrimJS(strings.Join(texts, "\n"))
}

// isHeartbeatOKText is heartbeatReply.ts isHeartbeatOkText.
func isHeartbeatOKText(text string) bool {
	var b strings.Builder
	space := false
	for _, r := range jsonx.TrimJS(text) {
		if jsonx.IsJSSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	// /i without u folds only within ASCII for these letters.
	s := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, b.String())
	return strings.HasPrefix(s, "HEARTBEAT_OK") || strings.HasSuffix(s, "HEARTBEAT_OK")
}

// nodeTimeSamples is [04:05:06, 15:04:05].toLocaleTimeString() as Node
// writes them under this process's locale (ICU reads LC_ALL, LC_MESSAGES,
// LANG, the first set, even to ""); nil where Go does not know the format
// (the memory step then names its time samples as the reason it goes to
// Node). A C or empty locale over a later LANG is nil too: ICU takes the
// region from it (und-CN writes 15:04:05).
func nodeTimeSamples() []string {
	loc, ok := icuDefaultLocale()
	if !ok {
		return nil
	}
	if s, ok := icuTimeSamples[loc]; ok {
		return []string{s[0], s[1]}
	}
	return nil
}

// icuDefaultLocale is the locale Node's ICU starts in, as icuLocale writes
// it ("": none, en-US's clock); !ok: Go cannot tell. Windows' ICU reads the
// user's locale instead (localfinish_locale_windows.go).
var icuDefaultLocale = envICULocale

func envICULocale() (string, bool) {
	keys := []string{"LC_ALL", "LC_MESSAGES", "LANG"}
	for i, k := range keys {
		v, ok := os.LookupEnv(k)
		if !ok {
			continue
		}
		loc := icuLocale(v)
		if loc == "" || loc == "C" || loc == "POSIX" {
			for _, later := range keys[i+1:] {
				if os.Getenv(later) != "" {
					return "", false
				}
			}
		}
		return loc, true
	}
	return "", true
}

// icuLocale is a POSIX locale name without its encoding or modifier, in
// the underscore form (en_SG.UTF-8, en-SG: en_SG).
func icuLocale(v string) string {
	if i := strings.IndexAny(v, ".@"); i >= 0 {
		v = v[:i]
	}
	return strings.ReplaceAll(v, "-", "_")
}

// icuTimeSamples is what the bundled Node (ICU 78) writes for 04:05:06 and
// 15:04:05 under each LANG, as measured; a locale not here is Node's.
var icuTimeSamples = map[string][2]string{
	"": {"4:05:06 AM", "3:04:05 PM"}, "C": {"4:05:06 AM", "3:04:05 PM"}, "POSIX": {"4:05:06 AM", "3:04:05 PM"},
	"en": {"4:05:06 AM", "3:04:05 PM"}, "en_US_POSIX": {"4:05:06 AM", "3:04:05 PM"}, "en_US": {"4:05:06 AM", "3:04:05 PM"}, "en_PH": {"4:05:06 AM", "3:04:05 PM"},
	"en_SG": {"4:05:06 am", "3:04:05 pm"}, "en_AU": {"4:05:06 am", "3:04:05 pm"}, "en_IN": {"4:05:06 am", "3:04:05 pm"},
	"en_HK": {"4:05:06 am", "3:04:05 pm"}, "en_NZ": {"4:05:06 am", "3:04:05 pm"}, "en_MY": {"4:05:06 am", "3:04:05 pm"},
	"hi_IN": {"4:05:06 am", "3:04:05 pm"},
	"en_CA": {"4:05:06 a.m.", "3:04:05 p.m."}, "es_MX": {"4:05:06 a.m.", "3:04:05 p.m."},
	"zh_TW": {"上午4:05:06", "下午3:04:05"}, "zh_Hant_TW": {"上午4:05:06", "下午3:04:05"}, "zh_Hant_HK": {"上午4:05:06", "下午3:04:05"},
	"zh_Hans_SG": {"上午4:05:06", "下午3:04:05"}, "ko": {"오전 4:05:06", "오후 3:04:05"}, "ja": {"4:05:06", "15:04:05"}, "zh_HK": {"上午4:05:06", "下午3:04:05"}, "zh_SG": {"上午4:05:06", "下午3:04:05"},
	"ko_KR": {"오전 4:05:06", "오후 3:04:05"},
	"en_GB": {"04:05:06", "15:04:05"}, "en_IE": {"04:05:06", "15:04:05"}, "en_ZA": {"04:05:06", "15:04:05"},
	"zh": {"04:05:06", "15:04:05"}, "zh_CN": {"04:05:06", "15:04:05"}, "zh_Hans_CN": {"04:05:06", "15:04:05"}, "zh_Hans": {"04:05:06", "15:04:05"},
	"de": {"04:05:06", "15:04:05"}, "de_DE": {"04:05:06", "15:04:05"}, "fr_FR": {"04:05:06", "15:04:05"},
	"it_IT": {"04:05:06", "15:04:05"}, "pt_BR": {"04:05:06", "15:04:05"}, "pt_PT": {"04:05:06", "15:04:05"},
	"ru_RU": {"04:05:06", "15:04:05"}, "nl_NL": {"04:05:06", "15:04:05"}, "sv_SE": {"04:05:06", "15:04:05"},
	"pl_PL": {"04:05:06", "15:04:05"}, "tr_TR": {"04:05:06", "15:04:05"}, "vi_VN": {"04:05:06", "15:04:05"},
	"th_TH": {"04:05:06", "15:04:05"},
	"ja_JP": {"4:05:06", "15:04:05"}, "es_ES": {"4:05:06", "15:04:05"}, "he_IL": {"4:05:06", "15:04:05"},
	"id_ID": {"04.05.06", "15.04.05"},
}

// localEndState is /turn/end-state's answer for a Node-less turn: Node's
// in-memory half of settleTurnEnd, in Go.
func (t *turn) localEndState(req nodebridge.TurnEndStateRequest) *nodebridge.TurnEndStateResponse {
	if !req.Written {
		localGap(t, "the end state was not written")
	}
	s := req.Settle
	if s == nil {
		return &nodebridge.TurnEndStateResponse{OK: true, Settled: "node", Reason: "Node-less: no settle"}
	}
	out := &nodebridge.TurnEndStateResponse{OK: true, Settled: "go"}
	if s.FollowUp {
		if t.r.SteerDrop != nil {
			t.r.SteerDrop(t.p.ThreadID)
		}
		t.markSteeringDelivered(s.Steers)
		out.FollowUpModel = modelString(t.p)
	}
	return out
}

// persistLiveCompaction is finalizeTurn's persistLiveCompactionAtTurnEnd
// (threadshttp.PersistLiveCompaction): history is uiMessagesForCompaction's
// ids, the turn's start the one Node's finalize reads.
// cutShort: the turn was stopped or failed, and the thread may have gone on.
func (t *turn) persistLiveCompaction(ctx context.Context, raw json.RawMessage, bubbleID string, cutShort bool) {
	p := t.p
	v, err := jsonx.Parse(raw)
	live, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		localGap(t, "the live compaction is not an object")
		return
	}
	if t.r.PersistLiveCompaction == nil || p.TurnStartedAtMs <= 0 {
		localGap(t, "the live compaction is not persisted")
		return
	}
	// uiMessagesForCompaction's ids as finish reads them: a pre-send
	// compaction's survivors. The rows a steered turn added to them are read
	// off the path, from its earlier bubbles on (livecompact.go).
	t.mu.Lock()
	earlier := slices.DeleteFunc(slices.Clone(t.earlierBubbles), func(id string) bool { return id == bubbleID })
	t.mu.Unlock()
	history := nodebridge.FinishStateFrom(p).UIMessageIDs
	if t.presendUIIDs != nil {
		history = t.presendUIIDs
	}
	summary, _ := live.Val("summary").(string)
	truncated := isTruncationSummary(summary)
	orig, _ := live.Val("originalTokens").(float64)
	comp, _ := live.Val("compactedTokens").(float64)
	t.r.PersistLiveCompaction(ctx, LiveCompactionWrite{
		ThreadID: p.ThreadID, BubbleID: bubbleID, EarlierBubbleIDs: earlier, Live: live, HistoryUIIDs: history,
		TurnStartedAtMs: p.TurnStartedAtMs, Truncated: truncated, OnlyIfLast: cutShort,
		Text: func(count int) string { return compactionIndicatorText(count, orig, comp, truncated) },
	})
}

// LiveCompactionWrite is what threadshttp.PersistLiveCompaction writes (its
// fields, see there).
type LiveCompactionWrite struct {
	ThreadID, BubbleID string
	EarlierBubbleIDs   []string // a steered turn's, oldest first
	Live               *jsonx.Object
	HistoryUIIDs       []string
	TurnStartedAtMs    float64
	Truncated          bool
	OnlyIfLast         bool // the turn was cut short: only while the thread ends with it
	Text               func(count int) string
}

// localFinalizeErrorOp is the shell catch's finalizeOpenOpsForThread for
// a Node-less turn's op: status error, the error's name and
// formatGenerationError.
func (t *turn) localFinalizeErrorOp(ctx context.Context, e *nodebridge.TurnError) {
	op := t.trace
	if op == nil || e == nil {
		return
	}
	name := e.Name
	if name == "" {
		name = "Error"
	}
	finalizeTrace(ctx, op.db, op, t.storageID, traceFinal{
		status:         "error",
		fallbackSource: "error",
		errorName:      name,
		errorMessage:   formatGenerationError(e).String(),
	})
}
