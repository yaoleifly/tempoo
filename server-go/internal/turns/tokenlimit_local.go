package turns

// G281 (PLAN.md): the token-limit recovery of a Node-less turn. Node's
// finalizeTurnError (and finalizeTurn's captured stream error) throws
// TOKEN_LIMIT_ERROR for an error that says the request was too large — or
// an opaque refusal (an empty-body 400, a 413) of a request large enough
// that size is the likely cause — and executeWithRetry's catch compacts the
// turn's messages once, then retries; a second overflow, compaction off or
// a compaction that saves nothing ends the turn with the plain "too large"
// error (reportOversizedInputAndStop). Before this a Node-less turn ended
// with the raw provider error.
//
// Go runs, for a turn whose retry shell is Go's (localRetryOn):
//
//   - the classification (generation-error.ts isTokenLimitError over the
//     error and its cause / lastError, and isOpaqueRequestRejection paired
//     with the request's estimate, OPAQUE_REJECTION_MIN_TOKENS);
//   - the opaque refusal's recordRejection;
//   - the compaction: the window effectiveContextWindow clamps after the
//     rejection, the keep min(keepRecentMessages || 4, messages - 1), the
//     target from the turn's overhead and wire ratio, compactContext with
//     the turn's system prompt ([TokenLimit:Compact]), the effectiveness
//     gate and its fallback truncation, persistCompactionResult and the
//     context_compaction_started / context_compacted / context_usage_update
//     broadcasts;
//   - the retry after 500 ms on the thread's history as it is now (the
//     compaction is persisted, so the next attempt's build reads it), once
//     per send (TurnRetryState.TokenLimitTried);
//   - reportOversizedInputAndStop: the end state, describeContextOverflowError's
//     generation_error, then the automated turn's notice.
//
// Kill switch ALMA_NODE_LOCAL_TOKEN_LIMIT=1: the error ends the turn as
// before (the raw provider error).

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// localTokenLimitOn: G281 is on.
func localTokenLimitOn() bool { return os.Getenv("ALMA_NODE_LOCAL_TOKEN_LIMIT") != "1" }

// tokenLimitRetryDelay is the catch's pause before the compacted retry.
var tokenLimitRetryDelay = 500 * time.Millisecond

// tokenLimitCompactTimeout bounds the recovery's summary call (Node's
// compactContext has none; the finish's own context is a bridge call's).
const tokenLimitCompactTimeout = 15 * time.Minute

// opaqueRejectionMinTokens is contextLimits.ts OPAQUE_REJECTION_MIN_TOKENS.
const opaqueRejectionMinTokens = 100_000

// recoveryPrep is what the token-limit recovery reads off prepare's
// pre-send compaction block (turn.systemPromptForRecovery, the overhead
// fixedOverheadFor holds for the turn, the archive).
type recoveryPrep struct {
	system   string
	overhead float64
	archive  nodebridge.CompactionArchive
}

// keepRecoveryPrep keeps w's decide fields for the turn's token-limit
// recovery.
func (t *turn) keepRecoveryPrep(w *presendWire) {
	dv, err := jsonx.Parse(w.Decide)
	if err != nil {
		return
	}
	d, ok := jsonx.AsObject(dv)
	if !ok {
		return
	}
	sys, err := decideStr(d, "systemPrompt")
	if err != nil {
		return
	}
	over, _ := d.Val("fixedOverheadTokens").(float64)
	t.tokenRecovery = &recoveryPrep{system: sys, overhead: over, archive: w.Archive}
}

var tokenLimitPatterns = []string{
	"context length exceeded",
	"context_length_exceeded",
	"maximum context length",
	"max_context_length",
	"exceeds the context window",
	"exceeds the available context",
	"context window",
	"token limit",
	"tokens exceed",
	"too many tokens",
	"input is too long",
	"input_too_long",
	"prompt is too long",
	"exceeds the model",
	"reduce the length",
	"reduce your prompt",
	"request too large",
	"request_too_large",
	"content_too_large",
	"exceeds max length",
	"已超过该模型",
	"超过上下文",
	"上下文超限",
}

var tokenLimitRegexps = []*lazyre.Regexp{
	lazyre.New(`exceeds\s+(?:the\s+)?max(?:imum)?\s+(?:context\s+)?length`),
}

func isTokenLimitText(s string) bool {
	lower := strings.ToLower(s)
	for _, p := range tokenLimitPatterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	for _, re := range tokenLimitRegexps {
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}

// isTokenLimitErr reports whether a Go error from a model/summary call
// (including APICallError.ResponseBody, RetryError.LastError, and wrapped
// causes) indicates a prompt/context length limit refusal.
func isTokenLimitErr(err error) bool {
	if err == nil {
		return false
	}
	var parts []string
	var collect func(e error, depth int)
	collect = func(e error, depth int) {
		if e == nil || depth > 4 {
			return
		}
		if js, ok := e.(interface{ JSString() string }); ok {
			parts = append(parts, js.JSString())
		}
		parts = append(parts, e.Error())
		if api, ok := e.(*provider.APICallError); ok && api.ResponseBody != "" {
			parts = append(parts, api.ResponseBody)
		}
		if re, ok := e.(*ai.RetryError); ok && re.LastError != nil {
			collect(re.LastError, depth+1)
		}
		collect(errors.Unwrap(e), depth+1)
	}
	collect(err, 0)
	return isTokenLimitText(strings.Join(parts, "\n"))
}

// isTokenLimitNarrow is generation-error.ts isTokenLimitError: the error's
// message and response body (a plain value's JSON), its cause and lastError
// to depth 4 — never the formatted error, whose request body names "context
// window" in every prompt.
func isTokenLimitNarrow(e *nodebridge.TurnError) bool {
	var parts []string
	var collect func(v *nodebridge.TurnError, depth int)
	collect = func(v *nodebridge.TurnError, depth int) {
		if v == nil || depth > 4 {
			return
		}
		if len(v.Value) > 0 {
			parts = append(parts, plainValueJSON(v.Value))
			return
		}
		parts = append(parts, v.Message)
		if v.ResponseBody != "" {
			parts = append(parts, v.ResponseBody)
		}
		collect(v.Cause, depth+1)
		collect(v.LastError, depth+1)
	}
	collect(e, 0)
	return isTokenLimitText(strings.Join(parts, "\n"))
}

// plainValueJSON is JSON.stringify of a captured plain value.
func plainValueJSON(raw json.RawMessage) string {
	if v, err := jsonx.Parse(raw); err == nil {
		return string(jsonx.Marshal(v))
	}
	return string(raw)
}

var (
	opaqueTooLargeRE   = lazyre.New(`(?i)payload too large|request entity too large`)
	opaqueBadRequestRE = lazyre.New(`(?i)^(?:bad request|400(?: bad request)?)\.?$`)
)

// isOpaqueRejection is generation-error.ts isOpaqueRequestRejection over
// the error as Node holds it (originalError, cause, lastError and errors,
// twelve records at most).
func isOpaqueRejection(e *nodebridge.TurnError) bool {
	if e == nil {
		return false
	}
	var root any
	raw := []byte(e.Value)
	if len(raw) == 0 {
		var err error
		if raw, err = json.Marshal(e); err != nil {
			return false
		}
	}
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	queue := []any{root}
	seen := 0
	for len(queue) > 0 && seen < 12 {
		v := queue[0]
		queue = queue[1:]
		rec, ok := v.(map[string]any)
		if !ok {
			continue
		}
		seen++
		status, has := rec["statusCode"].(float64)
		if !has {
			status, has = rec["status"].(float64)
		}
		msg, _ := rec["message"].(string)
		msg = strings.TrimSpace(msg)
		if has && status == 413 || opaqueTooLargeRE.MatchString(msg) {
			return true
		}
		if has && status == 400 {
			body, present := rec["responseBody"]
			s, isStr := body.(string)
			empty := !present || body == nil || isStr && strings.TrimSpace(s) == ""
			if empty && (msg == "" || opaqueBadRequestRE.MatchString(msg)) {
				return true
			}
		}
		for _, k := range []string{"originalError", "cause", "lastError"} {
			if x, ok := rec[k]; ok && x != nil {
				queue = append(queue, x)
			}
		}
		if errs, ok := rec["errors"].([]any); ok {
			queue = append(queue, errs...)
		}
	}
	return false
}

// opaqueOversizeTokens is server.ts's: an opaque refusal of a request whose
// estimate (the turn's messages and system prompt) reaches the minimum, as
// that estimate; else 0.
func (t *turn) opaqueOversizeTokens(e *nodebridge.TurnError) float64 {
	if !isOpaqueRejection(e) {
		return 0
	}
	total := estimateTextTokens(t.recoverySystem())
	if msgs, ok := t.recoveryMessages(); ok {
		for _, m := range msgs {
			n, err := estimateUIMessageTokens(m)
			if err != nil {
				return 0
			}
			total += n
		}
	}
	if total < opaqueRejectionMinTokens {
		return 0
	}
	return float64(total)
}

// isTokenLimit is server.ts isTokenLimitError(error, turn).
func (t *turn) isTokenLimit(e *nodebridge.TurnError) bool {
	return isTokenLimitNarrow(e) || t.opaqueOversizeTokens(e) > 0
}

// isTokenLimitOn: e takes the token-limit recovery (G281 and the retry
// shell are on).
func (t *turn) isTokenLimitOn(e *nodebridge.TurnError) bool {
	return e != nil && localTokenLimitOn() && t.localRetryOn() && t.isTokenLimit(e)
}

func (t *turn) recoverySystem() string {
	if t.tokenRecovery != nil {
		return t.tokenRecovery.system
	}
	return t.p.SystemPrompt
}

// recoveryMessages is turn.messages: the UI messages prepare built, after
// its pre-send compaction.
func (t *turn) recoveryMessages() ([]any, bool) {
	if len(t.p.UIMessagesForCompaction) == 0 {
		return nil, false
	}
	v, err := jsonx.Parse(t.p.UIMessagesForCompaction)
	if err != nil {
		return nil, false
	}
	msgs, ok := v.([]any)
	return msgs, ok
}

// describeContextOverflow is generation-error.ts describeContextOverflowError
// (autoCompact nil: not known).
func describeContextOverflow(technical js16, model string, rejected float64, autoCompact *bool, inferred bool) js16 {
	name := model
	if i := strings.Index(model, ":"); i >= 0 {
		name = model[i+1:]
	}
	target := "the model's context window"
	if name != "" {
		target = name + "'s context window"
	}
	size := ""
	if rejected > 0 {
		size = " (about " + localeNumber(rejected) + " tokens)"
	}
	compaction := " Automatic compaction could not shrink it enough."
	if autoCompact != nil && !*autoCompact {
		compaction = " Automatic context compaction is turned off."
	}
	lead := "Your message is too large for " + target + size + "."
	if inferred {
		lead = "The provider refused the request without giving a reason" + size + "; at that size it is most likely too large for " + target + "."
	}
	lead += compaction + " " + "Shorten or split the pasted content, start a new thread, or switch to a model with a larger context window."
	detail := technical.trim()
	if len(detail) == 0 {
		return u16(lead)
	}
	return cat(u16(lead+"\n\nDetails: "), detail)
}

// localTokenLimit is executeWithRetry's catch for TOKEN_LIMIT_ERROR (orig
// passed isTokenLimitOn): the compacted retry (t.localRetry), or the
// oversized end in resp. technical is formatGenerationError(orig).
func (t *turn) localTokenLimit(orig *nodebridge.TurnError, technical js16, resp *nodebridge.TurnFinishResponse) {
	p := t.p
	narrow := isTokenLimitNarrow(orig)
	if !narrow {
		// Learned before the recovery reads the window (Discord: 0XF4).
		if opaque := t.opaqueOversizeTokens(orig); opaque > 0 {
			if _, err := turnprep.RecordRejection(t.r.DataDir, turnprep.LimitKey(p.ProviderID, p.ModelID), opaque, time.Now().UnixMilli()); err != nil {
				log.Printf("[local-bridge] turn %s: context-limits.json: %v", p.TurnID, err)
			}
			log.Printf("[AutoCompact] %s refused a ~%s-token request without a reason — treating it as the context limit and clamping below it", p.ModelID, jsjson.FormatNumber(opaque))
		}
	}
	st := t.retryState
	if st.TokenLimitTried {
		log.Printf("[TokenLimit] Input still exceeds the context window after compaction")
		t.localOversized(orig, technical, narrow, nil, resp)
		return
	}
	st.TokenLimitTried = true
	log.Printf("[TokenLimit] Attempting automatic compaction before retry...")
	ctx, cancel := context.WithTimeout(context.Background(), tokenLimitCompactTimeout)
	defer cancel()
	autoCompact, why := t.tokenLimitCompact(ctx)
	if why == "" {
		t.localRetry = &localRetryPlan{next: st, wait: tokenLimitRetryDelay, err: orig}
		return
	}
	log.Printf("[TokenLimit] Compaction failed: %s", why)
	if t.stoppedByUser() {
		return // the stop wrote the end state: no error over it
	}
	if t.localTakenOver() {
		return // the thread is a newer turn's: no error over it
	}
	t.localOversized(orig, technical, narrow, autoCompact, resp)
}

// tokenLimitCompact is the catch's compaction: "" when the turn's messages
// were compacted and persisted (the retry goes on), else why not.
func (t *turn) tokenLimitCompact(ctx context.Context) (*bool, string) {
	p := t.p
	threadID := p.ThreadID
	var settings *jsonx.Object
	if v, err := jsonx.Parse(p.AutoCompactSettings); err == nil {
		settings, _ = jsonx.AsObject(v)
	}
	enabled := settings != nil && jsonx.Truthy(settings.Val("enabled"))
	if !enabled {
		log.Printf("[TokenLimit] Auto compact is disabled, cannot recover from token limit error")
		return &enabled, "auto compact is disabled"
	}
	declared := 0.0
	if p.ContextWindow != nil {
		declared = *p.ContextWindow
	}
	observed := map[string]*jsonx.Object{}
	if t.r.DataDir != "" {
		observed = turnprep.ObservedLimits(t.r.DataDir)
	}
	cw, ok := turnprep.EffectiveContextWindow(observed, turnprep.LimitKey(p.ProviderID, p.ModelID), declared)
	if !ok || cw <= 0 {
		log.Printf("[TokenLimit] Cannot determine context window, cannot compact")
		return &enabled, "no context window"
	}
	msgs, ok := t.recoveryMessages()
	if !ok || t.summaryModel == nil || t.tokenRecovery == nil || t.r.DB == nil || t.r.DB() == nil || t.r.Threads == nil {
		localGap(t, "the token-limit compaction has no turn messages, summary model or database")
		return &enabled, "the turn's compaction inputs are not Go's"
	}
	keepCfg, _ := settings.Val("keepRecentMessages").(float64)
	if keepCfg == 0 || math.IsNaN(keepCfg) {
		keepCfg = 4
	}
	keep := math.Min(keepCfg, math.Max(float64(len(msgs)-1), 1))
	meta := t.threadMetadata(ctx)
	overhead := t.tokenRecovery.overhead
	var storedRatio any
	if meta != nil {
		storedRatio = meta.Val("wireTokenRatio")
	}
	threshold, _ := settings.Val("threshold").(float64)
	target := compactionTargetTokenLimitWithThreshold(cw, overhead, turnprep.WireRatioFor(threadID, storedRatio), threshold)
	sumModel := *t.summaryModel
	if sumModel.MaxOutputTokens == nil && sumModel.ProviderID == p.ProviderID && sumModel.ModelID == p.ModelID {
		sumModel.MaxOutputTokens = p.MaxOutputTokens
	}
	in := &TurnStartInput{
		SystemPrompt: t.tokenRecovery.system, TargetTokenLimit: target, KeepRecentMessages: keep,
		Summary: sumModel, Archive: t.tokenRecovery.archive,
	}
	ui, sum, ok := t.r.planCompactFrom(threadID, in, msgs, "[TokenLimit:Compact]")
	if !ok {
		log.Printf("[TokenLimit] Failed to create summary AI model, cannot compact")
		return &enabled, "no summary model"
	}
	plan, err := planUICompaction(ui)
	if err != nil {
		return &enabled, "compaction plan: " + err.Error()
	}
	fallback, err := planUIFallback(ui, 1)
	if err != nil {
		return &enabled, "fallback plan: " + err.Error()
	}
	started := jsonx.NewObject()
	started.Set("threadId", threadID)
	started.Set("messageCount", len(msgs))
	t.tokenLimitBroadcast(ctx, "context_compaction_started", started)
	// Every way out from here closes it, or the clients keep
	// "Compacting…" up (Discord: tangcuyu).
	closed := false
	closeCompaction := func(orig, comp float64, count int, success bool) {
		closed = true
		done := jsonx.NewObject()
		done.Set("threadId", threadID)
		done.Set("originalTokens", orig)
		done.Set("compactedTokens", comp)
		done.Set("compactedMessageCount", count)
		done.Set("success", success)
		bctx, cancel := pastStop(ctx)
		defer cancel()
		t.tokenLimitBroadcast(bctx, "context_compacted", done)
	}
	defer func() {
		if !closed {
			closeCompaction(0, 0, 0, false)
		}
	}()

	effective := func(r *UICompactResult) bool {
		return r != nil && r.Success && r.CompactedMessageCount > 0 &&
			r.OriginalTokenCount-r.CompactedTokenCount > 0 && float64(r.CompactedTokenCount) <= target
	}
	// ctx is not the turn's, so a stop ends the summary call by itself.
	sumCtx, endSummary := context.WithCancel(ctx)
	defer endSummary()
	if t.ctx != nil {
		defer context.AfterFunc(t.ctx, func() {
			if t.stoppedByUser() {
				endSummary()
			}
		})()
	}
	res := plan.run(sumCtx, sum)
	if sumCtx.Err() != nil && t.stoppedByUser() && !effective(res) {
		return &enabled, "stopped with its turn"
	}
	if !effective(res) {
		saved, o, c := 0, 0, 0
		if res != nil {
			saved, o, c = res.OriginalTokenCount-res.CompactedTokenCount, res.OriginalTokenCount, res.CompactedTokenCount
		}
		log.Printf("[TokenLimit] Primary compaction ineffective (saved=%d, tokens=%d -> %d, target=%s), trying fallback truncation", saved, o, c, jsjson.FormatNumber(target))
		res = fallback.run()
		if !effective(res) {
			res = nil
		}
	}
	if res == nil {
		closeCompaction(0, 0, 0, false)
		log.Printf("[TokenLimit] Compaction did not reduce messages enough, cannot recover")
		return &enabled, "the compaction did not reduce the messages enough"
	}
	compacted, err := rebuildCompacted(msgs, res)
	if err != nil {
		return &enabled, "compacted messages: " + err.Error()
	}
	rows, err := t.activePathRows(ctx)
	if err != nil {
		return &enabled, "active path: " + err.Error()
	}
	orig := float64(res.OriginalTokenCount)
	if err := t.presendPersist(ctx, threadID, res, orig, rows); err != nil {
		return &enabled, err.Error()
	}
	comp := float64(res.CompactedTokenCount)
	closeCompaction(orig, comp, res.CompactedMessageCount, true)
	usage := jsonx.NewObject()
	usage.Set("threadId", threadID)
	usage.Set("usagePercent", math.Round(comp/cw*100*10)/10)
	usage.Set("totalTokens", comp)
	usage.Set("contextWindow", cw)
	t.tokenLimitBroadcast(ctx, "context_usage_update", usage)
	turnprep.RecordPresendState(threadID, 0, false, "delete")
	t.noteThrashUpdate("delete", 0)
	log.Printf("[TokenLimit] Compaction successful, retrying with %d messages", len(compacted))
	return &enabled, ""
}

func (t *turn) tokenLimitBroadcast(ctx context.Context, typ string, o *jsonx.Object) {
	if err := t.r.Threads.Broadcast(ctx, typ, broadcastData(o), nil); err != nil {
		log.Printf("[TokenLimit] turn %s: %s: %v", t.p.TurnID, typ, err)
	}
}

// threadMetadata is the thread row's metadata (nil: none).
func (t *turn) threadMetadata(ctx context.Context) *jsonx.Object {
	var raw *string
	if err := t.r.DB().QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, t.p.ThreadID).Scan(&raw); err != nil || raw == nil {
		return nil
	}
	v, err := jsonx.Parse([]byte(*raw))
	if err != nil {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// activePathRows is getActivePathMessages' ids, as presendMarks reads rows:
// the thread's active path, else (a thread without one) its messages.
func (t *turn) activePathRows(ctx context.Context) ([]any, error) {
	db := t.r.DB()
	ids, err := threadActivePath(ctx, db, t.p.ThreadID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		rs, err := db.QueryContext(ctx, `SELECT id FROM chat_messages WHERE thread_id = ? ORDER BY created_at`, t.p.ThreadID)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	rows := make([]any, len(ids))
	for i, id := range ids {
		o := jsonx.NewObject()
		o.Set("id", id)
		rows[i] = o
	}
	return rows, nil
}

// localOversized is reportOversizedInputAndStop: the end state, the plain
// error (generation_error), then the automated turn's notice.
func (t *turn) localOversized(orig *nodebridge.TurnError, technical js16, narrow bool, autoCompact *bool, resp *nodebridge.TurnFinishResponse) {
	raw := orig.Message
	if len(orig.Value) > 0 {
		raw = "" // String(a plain object): no number to parse
	}
	parsed := parseRejectedTokens(raw)
	opaque := 0.0
	if parsed == 0 && !narrow {
		opaque = t.opaqueOversizeTokens(orig)
	}
	rejected := parsed
	if rejected == 0 {
		rejected = opaque
	}
	text := describeContextOverflow(technical, modelString(t.p), rejected, autoCompact, opaque > 0)
	head := t.localErrorHead()
	g := jsonx.NewObject()
	g.Set("threadId", t.p.ThreadID)
	g.Set("model", modelString(t.p))
	g.Set("error", text.Value())
	for _, k := range []string{"source", "cronRunId", "cronAttemptId"} {
		if v, ok := head.Get(k); ok {
			g.Set(k, v)
		}
	}
	resp.EndState = t.localEndStateID()
	resp.GenerationError = jsonx.Marshal(g)
	if src := t.localSource(); isAutomatedFailureNoticeSource(src) {
		t.localNotice = failureNoticeText(src, text)
		t.localNoticeLate = true
	}
}
