// go-bridge(turn-trace): a Go turn's agent_op_traces op is Go's own.
//
// Node's agentTracingService (electron/services/agentTracingService.ts) keeps
// an OpState per op in memory: start() creates the row 'running' /
// 'unrecorded' / 'pending', recordStep() writes a step row and advances the
// op's tallies and reason, recordError() writes the error, finalize() stamps
// the terminal state (first terminal hook wins) and getLiveTurnEndReason()
// feeds finalizeTurn's turnEndReason fallback. For a Go turn Node used to do
// all of it from Go's /turn/trace steps and /turn/finish; now, when the
// begin answer says traceByGo (ALMA_NODE_TURN_TRACE=1 keeps it in Node), the
// runner holds that OpState on the turn:
//   - start at the turn's start (beginStream's op: the begin answer's row id);
//   - recordStep at each step's end (the same step object Node read);
//   - the finalize of finalizeTurn (status completed, the turn-end reason as
//     fallback) and of the finish handler's watchdog abort (aborted, the
//     reason), both before /turn/finish, so they win as Node's did;
//   - the turnEndReason finalizeTurn reads (outcome.turnEndReason).
//
// recordError is Go's too (the error name and message with its cause chain,
// read off the wire TurnError the way Node read the JS error /turn/trace
// rebuilt; ALMA_NODE_TURN_ERROR_TRACE=1 leaves the row write to Node).
//
// Still Node's: the finalize of the paths Node drives (the error path, a
// stop, the retry shell's backstop). Node marks the op external and those finalizes read
// startedAt / errorName / the step reason from the row, which is the state
// Go keeps there. The rearview provider visit and end stay in finalizeTurn:
// the ledger is Node's memory and Node is its only line writer; the mark is
// read from the turnEndReason Go sends.
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const traceUnrecorded = "unrecorded"

// traceNow is replaced in tests.
var traceNow = time.Now

// opTrace is agentTracingService's OpState for the turn's op.
type opTrace struct {
	mu                 sync.Mutex
	db                 *sql.DB
	id, messageID      string
	threadID           string
	startedAtMs        int64
	lastTickMs         int64
	seq                float64
	errored            bool
	finalized          bool
	liveReason         string
	liveReasonNorm     string
	hasLiveReasonNorm  bool
	in, out, cached    float64
	cacheWrite, reason float64
	total, context     float64
	providerResponseID string
}

func traceOpID(messageID string) string { return "op_" + messageID }

func traceISO(ms int64) string { return jsISO(time.UnixMilli(ms)) }

// startTrace is agentTracingService.start for a chat op.
func startTrace(ctx context.Context, db *sql.DB, messageID, threadID, providerID, modelID string) *opTrace {
	var model any
	if modelID != "" {
		model = providerID + ":" + modelID
	}
	return startTraceOp(ctx, db, messageID, threadID, "chat", model, providerID)
}

// startTraceOp is agentTracingService.start: model is the row's model (nil
// for null), providerID is normalized.
func startTraceOp(ctx context.Context, db *sql.DB, messageID, threadID, surface string, model any, providerID string) *opTrace {
	id := traceOpID(messageID)
	now := traceNow().UnixMilli()
	op := &opTrace{db: db, id: id, messageID: messageID, threadID: threadID, startedAtMs: now, lastTickMs: now}
	// Re-attach: seed the counters from an existing row.
	var seq, in, out, cached, cw, rs, total, cx sql.NullFloat64
	if err := db.QueryRowContext(ctx, `SELECT step_count, input_tokens, output_tokens, cached_input_tokens,
		cache_write_input_tokens, reasoning_tokens, total_tokens, context_tokens FROM agent_op_traces WHERE id = ?`, id).
		Scan(&seq, &in, &out, &cached, &cw, &rs, &total, &cx); err == nil {
		op.seq, op.in, op.out, op.cached = seq.Float64, in.Float64, out.Float64, cached.Float64
		op.cacheWrite, op.reason, op.total, op.context = cw.Float64, rs.Float64, total.Float64, cx.Float64
	}
	var provider any
	if p := normalizeTraceProviderID(providerID); p != "" {
		provider = p
	}
	iso := traceISO(traceNow().UnixMilli())
	if _, err := db.ExecContext(ctx, `INSERT INTO agent_op_traces (id, message_id, thread_id, surface, model, provider_id,
		status, turn_end_reason, turn_end_reason_source, started_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'running', ?, 'pending', ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, messageID, threadID, surface, model, provider, traceUnrecorded, iso, iso, iso); err != nil {
		log.Printf("[Trace] createAgentOpTrace failed: %v", err)
	}
	return op
}

// jsNum is the service's num(): a finite number, else 0.
func jsNum(v any) float64 {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		o, ok := v.(*jsjson.Object)
		if !ok {
			return nil
		}
		v, _ = o.Get(k)
	}
	return v
}

// jsSlice16 is String.prototype.slice(0, n) (UTF-16 code units).
func jsSlice16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// recordStep is agentTracingService.recordStep over the step object Node
// read (traceStepWire's JSON).
func (op *opTrace) recordStep(ctx context.Context, raw json.RawMessage) {
	// Decoded in key order: a warning object is JSON.stringify'd as is.
	step, err := jsjson.Decode(raw)
	if err != nil {
		return
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	now := traceNow().UnixMilli()
	tickMs := now
	if endedAt := int64(jsNum(dig(step, "endedAtMs"))); endedAt > 0 && endedAt <= now {
		tickMs = endedAt
	}
	durationMs := max(0, tickMs-op.lastTickMs)
	if tickMs > op.lastTickMs {
		op.lastTickMs = tickMs
	}
	op.seq++

	usage := dig(step, "usage")
	if _, ok := usage.(*jsjson.Object); !ok {
		usage = jsjson.NewObject()
	}
	inputTokens := jsNum(dig(usage, "inputTokens"))
	outputTokens := jsNum(dig(usage, "outputTokens"))
	cachedInputTokens := jsNum(dig(usage, "cachedInputTokens"))
	if cachedInputTokens == 0 {
		cachedInputTokens = jsNum(dig(usage, "inputTokenDetails", "cacheReadTokens"))
	}
	reasoningTokens := jsNum(dig(usage, "reasoningTokens"))
	if reasoningTokens == 0 {
		reasoningTokens = jsNum(dig(usage, "outputTokenDetails", "reasoningTokens"))
	}
	totalTokens := jsNum(dig(usage, "totalTokens"))
	if totalTokens == 0 {
		totalTokens = inputTokens + outputTokens
	}
	cacheWriteInputTokens := jsNum(dig(step, "providerMetadata", "anthropic", "cacheCreationInputTokens"))
	if cacheWriteInputTokens == 0 {
		cacheWriteInputTokens = jsNum(dig(usage, "inputTokenDetails", "cacheWriteTokens"))
	}

	calls, _ := dig(step, "toolCalls").([]any)
	toolNames := []string{}
	for _, c := range calls {
		n, ok := dig(c, "toolName").(string)
		if !ok {
			continue
		}
		if n == acp.AgentDynamicToolName {
			in := dig(c, "input")
			if in == nil {
				in = dig(c, "args")
			}
			n = unwrapACPToolName(n, in)
		}
		if n == "" || n == acp.AgentDynamicToolName {
			continue
		}
		toolNames = append(toolNames, n)
	}
	stepType := "call_llm"
	if len(calls) > 0 {
		stepType = "call_tool"
	}
	rawFinish, hasRaw := dig(step, "rawFinishReason").(string)
	finish, hasFinish := dig(step, "finishReason").(string)
	responseID, hasResp := dig(step, "response", "id").(string)
	text, _ := dig(step, "text").(string)
	var warnings []string
	if ws, ok := dig(step, "warnings").([]any); ok {
		for _, w := range ws {
			var s string
			switch v := w.(type) {
			case string:
				s = v
			default:
				if m, ok := dig(v, "message").(string); ok {
					s = m
				} else if b, err := jsjson.Marshal(v); err == nil {
					s = string(b)
				}
			}
			if s != "" {
				warnings = append(warnings, s)
			}
		}
	}
	nullable := func(s string, ok bool) any {
		if !ok {
			return nil
		}
		return s
	}
	var toolNamesJSON, warningsJSON, textPreview any
	if len(toolNames) > 0 {
		b, _ := jsjson.Marshal(toolNames)
		toolNamesJSON = string(b)
	}
	if len(warnings) > 0 {
		b, _ := jsjson.Marshal(warnings)
		warningsJSON = string(b)
	}
	if text != "" {
		textPreview = jsSlice16(text, 200)
	}
	nowISO := traceISO(traceNow().UnixMilli())
	if _, err := op.db.ExecContext(ctx, `INSERT INTO agent_op_trace_steps (id, op_id, message_id, thread_id, seq, step_number,
		step_type, raw_finish_reason, finish_reason, input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens,
		reasoning_tokens, total_tokens, tool_call_count, tool_names, text_preview, warnings, provider_response_id, duration_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		op.id+"__"+jsNumString(op.seq), op.id, op.messageID, op.threadID, op.seq, jsNum(dig(step, "stepNumber")),
		stepType, nullable(rawFinish, hasRaw), nullable(finish, hasFinish), inputTokens, outputTokens, cachedInputTokens,
		cacheWriteInputTokens, reasoningTokens, totalTokens, len(calls), toolNamesJSON, textPreview, warningsJSON,
		nullable(responseID, hasResp), durationMs, nowISO); err != nil {
		log.Printf("[Trace] insertAgentOpTraceStep failed: %v", err)
	}

	op.in += inputTokens
	op.out += outputTokens
	op.cached += cachedInputTokens
	op.cacheWrite += cacheWriteInputTokens
	op.reason += reasoningTokens
	op.total += totalTokens
	if inputTokens != 0 {
		op.context = inputTokens
	}
	if hasResp && responseID != "" {
		op.providerResponseID = responseID
	}
	// rawFinishReason ?? finishReason; a step's reason is authoritative.
	reason, hasReason := rawFinish, hasRaw
	if !hasRaw {
		reason, hasReason = finish, hasFinish
	}
	if hasReason && reason != "" {
		op.liveReason = reason
		op.liveReasonNorm, op.hasLiveReasonNorm = finish, hasFinish
	} else {
		hasReason = false
	}
	var prid any
	if op.providerResponseID != "" {
		prid = op.providerResponseID
	}
	q := `UPDATE agent_op_traces SET step_count = ?, input_tokens = ?, output_tokens = ?, cached_input_tokens = ?,
		cache_write_input_tokens = ?, reasoning_tokens = ?, total_tokens = ?, context_tokens = ?, provider_response_id = ?,
		duration_ms = ?`
	args := []any{op.seq, op.in, op.out, op.cached, op.cacheWrite, op.reason, op.total, op.context, prid, max(0, now-op.startedAtMs)}
	if hasReason {
		// normalizeTurnEndReason(reason) ?? reason; normalizeTurnEndReason(finishReason) ?? finishReason ?? null
		end := normalizeTurnEndReason(reason)
		if end == "" {
			end = reason
		}
		var norm any
		if n := normalizeTurnEndReason(finish); n != "" {
			norm = n
		} else if hasFinish {
			norm = finish
		}
		q += `, turn_end_reason = ?, turn_end_reason_normalized = ?, turn_end_reason_source = 'step'`
		args = append(args, end, norm)
	}
	q += `, updated_at = ? WHERE id = ?`
	args = append(args, traceISO(traceNow().UnixMilli()), op.id)
	if _, err := op.db.ExecContext(ctx, q, args...); err != nil {
		log.Printf("[Trace] updateAgentOpTrace failed: %v", err)
	}
}

// jsNumString is String(n) for the step counter.
func jsNumString(f float64) string { return jsjson.FormatNumber(f) }

// noteError is recordError's in-memory half.
func (op *opTrace) noteError() {
	op.mu.Lock()
	op.errored = true
	op.mu.Unlock()
}

// turnErrorTraceInGo: ALMA_NODE_TURN_ERROR_TRACE=1 leaves recordError's row
// write to Node.
func turnErrorTraceInGo() bool { return os.Getenv("ALMA_NODE_TURN_ERROR_TRACE") != "1" }

// recordError is agentTracingService.recordError's row half over the error
// streamTurn's onError saw. A Go error is read off its wire TurnError, as
// Node read the JS error /turn/trace rebuilt (deserializeError): the name,
// else 'Error'; the message plus taskManager.ts's cause chain. A provider's
// in-stream error object (a plain JS object in Node) is the name it carries,
// else 'Object' (its constructor's), and its message, else JSON.stringify of
// it (unless '{}', then String(): '[object Object]'); no cause chain. Both
// are sliced to 2000. Any other value, and a message-less Error (Node
// JSON.stringify's the rebuilt Error), is left to Node. It reports whether
// it wrote the row.
func (op *opTrace) recordError(ctx context.Context, raw any, te *nodebridge.TurnError) bool {
	if op.db == nil || !turnErrorTraceInGo() {
		return false
	}
	var name, msg string
	switch e := raw.(type) {
	case *jsjson.Object:
		name, msg = e.GetString("name"), e.GetString("message")
		if name == "" {
			name = "Object"
		}
		if msg == "" {
			if msg = jsjson.MarshalString(e); msg == "{}" || msg == "" {
				msg = "[object Object]"
			}
		}
	case error:
		if te == nil || te.Message == "" {
			return false
		}
		name, msg = te.Name, te.Message+formatCauseChain(te)
		if name == "" {
			name = "Error"
		}
	default:
		return false
	}
	op.writeError(ctx, name, msg)
	return true
}

// writeError is recordError's row write.
func (op *opTrace) writeError(ctx context.Context, name, msg string) {
	if _, err := op.db.ExecContext(ctx, `UPDATE agent_op_traces SET error_name = ?, error_message = ?, updated_at = ? WHERE id = ?`,
		name, jsSlice16(msg, 2000), traceISO(traceNow().UnixMilli()), op.id); err != nil {
		log.Printf("[Trace] recordError failed: %v", err)
	} else {
		log.Printf("[Trace] op %s: error recorded in Go", op.id)
	}
}

// liveTurnEndReason is getLiveTurnEndReason: the step reason in memory,
// else a real reason on the row (never the 'unrecorded' sentinel).
func liveTurnEndReason(ctx context.Context, db *sql.DB, op *opTrace, messageID string) (string, bool) {
	if op != nil && op.messageID == messageID {
		op.mu.Lock()
		r := op.liveReason
		op.mu.Unlock()
		if r != "" {
			return r, true
		}
	}
	if db == nil {
		return "", false
	}
	var reason, source string
	if err := db.QueryRowContext(ctx, `SELECT turn_end_reason, turn_end_reason_source FROM agent_op_traces WHERE id = ?`,
		traceOpID(messageID)).Scan(&reason, &source); err != nil {
		return "", false
	}
	if source != "pending" && reason != traceUnrecorded {
		return reason, true
	}
	return "", false
}

// traceFinal is finalize's params.
type traceFinal struct {
	status         string
	fallbackReason string
	fallbackNorm   *string
	fallbackSource string
	// errorName and errorMessage are stamped when non-empty.
	errorName    string
	errorMessage string
}

// finalizeTrace is agentTracingService.finalize for an op id. op is the
// turn's OpState when it is this id's; otherwise (a row the turn moved to
// has no op) the update finds no row, as Node's did. A row another hook
// already stamped (status no longer 'running') is final.
func finalizeTrace(ctx context.Context, db *sql.DB, op *opTrace, messageID string, f traceFinal) {
	if db == nil {
		return
	}
	id := traceOpID(messageID)
	now := traceNow().UnixMilli()
	startedAtMs := now
	errored, hasStepReason := false, false
	if op != nil && op.id == id {
		op.mu.Lock()
		if op.finalized {
			op.mu.Unlock()
			return
		}
		op.finalized = true
		startedAtMs, errored, hasStepReason = op.startedAtMs, op.errored, op.liveReason != ""
		op.mu.Unlock()
		// Node's hooks for this op (a stop, the watchdog, the error path, the
		// retry backstop) finalize from the row: one that ran first made it
		// final, as the shared finalized set did.
		var status sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT status FROM agent_op_traces WHERE id = ?`, id).Scan(&status); err != nil {
			return
		}
		if status.String != "running" {
			return
		}
	}
	// Otherwise no OpState: Node updated whatever row has the id (none, for a
	// row the turn moved to), with no state.
	st := f.status
	if errored && st == "completed" {
		st = "error"
	}
	q := `UPDATE agent_op_traces SET status = ?, ended_at = ?, duration_ms = ?`
	args := []any{st, traceISO(now), max(0, now-startedAtMs)}
	switch {
	case hasStepReason:
	case f.fallbackReason != "":
		src := f.fallbackSource
		if src == "" {
			src = "finish"
		}
		var norm any
		if f.fallbackNorm != nil {
			norm = *f.fallbackNorm
		}
		q += `, turn_end_reason = ?, turn_end_reason_normalized = ?, turn_end_reason_source = ?`
		args = append(args, f.fallbackReason, norm, src)
	default:
		src := f.fallbackSource
		if src == "" {
			src = traceUnrecorded
		}
		q += `, turn_end_reason = ?, turn_end_reason_source = ?`
		args = append(args, traceUnrecorded, src)
	}
	if f.errorName != "" {
		q += `, error_name = ?`
		args = append(args, f.errorName)
	}
	if f.errorMessage != "" {
		q += `, error_message = ?`
		args = append(args, jsSlice16(f.errorMessage, 2000))
	}
	q += `, updated_at = ? WHERE id = ?`
	args = append(args, traceISO(traceNow().UnixMilli()), id)
	if _, err := db.ExecContext(ctx, q, args...); err != nil {
		log.Printf("[Trace] finalize failed: %v", err)
	}
}

var traceSDKSuffix = lazyre.New(`(?i)\.(chat|responses|completion|messages|embedding)$`)

// normalizeTraceProviderID is traceIdentity.ts's ("" for null).
func normalizeTraceProviderID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" {
		return ""
	}
	id = traceSDKSuffix.ReplaceAllString(id, "")
	for strings.HasPrefix(id, "plugin-") {
		id = id[len("plugin-"):]
	}
	return id
}

var traceReasonAliases = map[string]string{
	"function-call":     "tool-calls",
	"function-calls":    "tool-calls",
	"tool-call":         "tool-calls",
	"stopped":           "stop",
	"end":               "stop",
	"eos":               "stop",
	"max-tokens":        "length",
	"max-output-tokens": "length",
	"content-filter":    "content-filter",
	"content-filtered":  "content-filter",
}

// normalizeTurnEndReason is traceIdentity.ts's ("" for null).
func normalizeTurnEndReason(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return ""
	}
	c := strings.ReplaceAll(r, "_", "-")
	if a, ok := traceReasonAliases[c]; ok {
		return a
	}
	return c
}

// startTrace is beginStream's agentTracingService.start, for a turn whose
// begin answer said traceByGo.
func (t *turn) startTrace() {
	if !t.p.TraceByGo {
		return
	}
	var db *sql.DB
	if t.r.DB != nil {
		db = t.r.DB()
	}
	if db == nil {
		log.Printf("[turns] go turn %s: traceByGo without a database; the op is not written", t.p.TurnID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()
	t.trace = startTrace(ctx, db, t.storageID, t.p.ThreadID, t.p.ProviderID, t.p.ModelID)
}

// finishTrace runs before /turn/finish. With an outcome it is finalizeTurn's
// part: the turn-end reason (the last step's rawFinishReason, else
// getLiveTurnEndReason) goes in the outcome, and the op is stamped
// completed with it as fallback unless the turn was stopped (Node's stop
// path stamps it aborted, as streamText's onAbort did). With the watchdog's
// abort reason it is the finish handler's finalizeTraceAborted.
func (t *turn) finishTrace(o *nodebridge.TurnOutcome, abortReason string) {
	op := t.trace
	if op == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceTimeout)
	defer cancel()
	// The finish handler's finalizeTraceAborted runs before finalizeTurn;
	// a Node-less turn's user stop is releaseStoppedTurn's (no reason).
	if abortReason != "" || t.stoppedLocally() {
		finalizeTrace(ctx, op.db, op, t.storageID, traceFinal{status: "aborted", fallbackReason: abortReason, fallbackSource: "abort"})
	}
	if o == nil {
		return
	}
	o.TraceByGo = true
	var last struct {
		RawFinishReason *string `json:"rawFinishReason"`
		FinishReason    *string `json:"finishReason"`
	}
	var steps []json.RawMessage
	if json.Unmarshal(o.AllSteps, &steps) == nil && len(steps) > 0 {
		_ = json.Unmarshal(steps[len(steps)-1], &last)
	}
	reason, has := "", false
	if last.RawFinishReason != nil {
		reason, has = *last.RawFinishReason, true
	} else if r, ok := liveTurnEndReason(ctx, op.db, op, o.MessageStorageID); ok {
		reason, has = r, true
		o.TurnEndReasonTraced = true
	}
	if has {
		o.TurnEndReason = &reason
	}
	// A stopped turn never reaches finalizeTurn (the finish handler returns
	// on bt.aborted); Node's stop release stamps it aborted.
	if t.isAborted() {
		return
	}
	f := traceFinal{status: "completed"}
	if reason != "" {
		f.fallbackReason, f.fallbackNorm, f.fallbackSource = reason, last.FinishReason, "finish"
	}
	finalizeTrace(ctx, op.db, op, o.MessageStorageID, f)
	log.Printf("[turn-finish] thread %s: trace op %s finalized in Go", t.p.ThreadID, traceOpID(o.MessageStorageID))
}
