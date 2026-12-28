package turns

// go-bridge(compactdecide): prepareTurnRequest's turn-start auto-compaction
// decision (electron/turn-compact-decide.ts decideTurnStartCompactionInNode):
// the last measured usage on the current context (the compaction indicator
// and its liveTurnMessageId), the usage-anchored estimate of what was
// appended since, the wire/estimate ratio it measures, the after-summary
// heuristic, the anti-thrash state machine, the heuristic shouldCompact when
// nothing was measured, and the churn guard (the budget-aware keep index and
// the within-turn part split). POST /__alma_go/turn/compact-decide answers
// {"result": {shouldCompact, wireRatio, rememberWireRatio, thrash, logs}} or
// {"fallback": reason}. The state stays Node's (wireRatioFor and
// compactionThrashState go in, their updates come back), as do the log
// lines' printing and everything after the decision.
// ALMA_NODE_COMPACT_DECIDE=1 (or ALMA_NODE_COMPACT=1) keeps it in Node.

import (
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

const (
	CompactDecidePath = "/__alma_go/turn/compact-decide"
	CompactDecideEnv  = "ALMA_GO_TURN_COMPACT_DECIDE_URL"
)

// CompactDecideChildEnv points the Node child at CompactDecidePath.
func CompactDecideChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, CompactDecideEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_COMPACT_DECIDE") != "1" && os.Getenv("ALMA_NODE_COMPACT") != "1" {
		out = append(out, CompactDecideEnv+"="+url)
	}
	return out
}

var errDecideFallback = errors.New("compactdecide")

type decideRow struct {
	id, uiID, role string
	meta           *jsonx.Object // nil: no metadata object
}

type decideLog struct {
	level, text string
}

// thrashReArmGrowthTokens mirrors turn-compact-decide.ts: 10% of the context
// window, capped at 50k tokens (floor 1), so a suspended thread stays quiet
// while steady-state is flat but re-arms as context grows (Discord: Fragile Heart).
func thrashReArmGrowthTokens(contextWindow float64) float64 {
	if math.IsNaN(contextWindow) || math.IsInf(contextWindow, 0) || contextWindow <= 0 {
		return 0
	}
	return math.Min(50_000, math.Max(1, floorF(contextWindow*0.1)))
}

// thrashReArmThresholdTokens mirrors turn-compact-decide.ts: normally
// suspendedAt + thrashReArmGrowthTokens, capped at 95% of the window while
// still requiring at least 25% of the growth margin above suspendedAt.
func thrashReArmThresholdTokens(contextWindow, suspendedAtTokens float64) float64 {
	growth := thrashReArmGrowthTokens(contextWindow)
	if growth <= 0 || math.IsNaN(suspendedAtTokens) || math.IsInf(suspendedAtTokens, 0) || suspendedAtTokens <= 0 {
		return 0
	}
	minGrowth := math.Max(1, floorF(growth*0.25))
	ceiling := floorF(contextWindow * 0.95)
	return math.Min(suspendedAtTokens+growth, math.Max(suspendedAtTokens+minGrowth, ceiling))
}

// CompactDecision is decideTurnStartCompactionInNode's answer.
type CompactDecision struct {
	ShouldCompact           bool
	WireRatio               float64
	RememberWireRatio       bool
	Thrash                  string  // keep | suspended | delete
	ThrashSuspendedAtTokens float64 // token baseline when Thrash == "suspended"
	// EffectiveTokens is the decision's current token estimate (not serialized
	// on the wire); presendInGo uses it as the suspension baseline if compaction
	// fails or yields no reduction.
	EffectiveTokens float64
	Logs            []decideLog
}

func decideNum(o *jsonx.Object, k string) (float64, error) {
	f, ok := o.Val(k).(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errDecideFallback
	}
	return f, nil
}

func decideStr(o *jsonx.Object, k string) (string, error) {
	s, ok := o.Val(k).(string)
	if !ok {
		return "", errDecideFallback
	}
	return s, nil
}

// nullishNum is `v ?? 0` for a value the arithmetic then uses.
func nullishNum(v any) (float64, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case float64:
		return x, nil
	}
	return 0, errDecideFallback
}

func estimateUIMessagesTotal(systemPrompt string, msgs []any) (int, error) {
	total := estimateTextTokens(systemPrompt)
	for _, m := range msgs {
		t, err := estimateUIMessageTokens(m)
		if err != nil {
			return 0, err
		}
		total += t
	}
	return total + 50, nil
}

// DecideTurnStartCompaction is decideTurnStartCompactionInNode over the
// bridge body (jsonx values, key order kept).
func DecideTurnStartCompaction(in *jsonx.Object) (*CompactDecision, error) {
	threadID, err := decideStr(in, "threadId")
	if err != nil {
		return nil, err
	}
	systemPrompt, err := decideStr(in, "systemPrompt")
	if err != nil {
		return nil, err
	}
	var nums [6]float64
	for i, k := range []string{"toolDefinitionTokens", "fixedOverheadTokens", "contextWindow", "threshold", "configuredKeepRecentMessages", "wireRatio"} {
		if nums[i], err = decideNum(in, k); err != nil {
			return nil, err
		}
	}
	toolDefinitionTokens, fixedOverheadTokens, contextWindow, threshold, keepTurns, wireRatio := nums[0], nums[1], nums[2], nums[3], nums[4], nums[5]
	if !(contextWindow > 0) {
		return nil, errDecideFallback // the caller only decides with a window
	}
	thrash := ""
	switch v := in.Val("thrash").(type) {
	case nil:
	case string:
		if v != "verify" && v != "suspended" {
			return nil, errDecideFallback
		}
		thrash = v
	default:
		return nil, errDecideFallback
	}
	suspendedAt := 0.0
	switch v := in.Val("thrashSuspendedAtTokens").(type) {
	case nil:
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errDecideFallback
		}
		if v > 0 {
			suspendedAt = v
		}
	default:
		return nil, errDecideFallback
	}
	msgs, ok := in.Val("messages").([]any)
	if !ok {
		return nil, errDecideFallback
	}
	rawRows, ok := in.Val("rows").([]any)
	if !ok {
		return nil, errDecideFallback
	}
	rows := make([]decideRow, len(rawRows))
	for i, rv := range rawRows {
		o, ok := jsonx.AsObject(rv)
		if !ok {
			return nil, errDecideFallback
		}
		r := decideRow{}
		if r.id, err = decideStr(o, "id"); err != nil {
			return nil, err
		}
		if r.uiID, err = decideStr(o, "uiId"); err != nil {
			return nil, err
		}
		if r.role, err = decideStr(o, "role"); err != nil {
			return nil, err
		}
		if r.meta, ok = jsonx.AsObject(o.Val("metadata")); !ok {
			return nil, errDecideFallback
		}
		rows[i] = r
	}

	d := &CompactDecision{Thrash: "keep"}
	logf := func(level, text string) { d.Logs = append(d.Logs, decideLog{level, text}) }

	lastCompactionIndex := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if jsonx.Truthy(rows[i].meta.Val("isCompactionIndicator")) {
			lastCompactionIndex = i
			break
		}
	}
	var liveTurnMessageID any
	if lastCompactionIndex >= 0 {
		liveTurnMessageID = rows[lastCompactionIndex].meta.Val("liveTurnMessageId")
	}
	isLiveTurn := func(id string) bool { s, ok := liveTurnMessageID.(string); return ok && s == id }

	var usageIn, usageOut, usageCache float64
	haveUsage := false
	usageUIID := ""
	lastAssistantIsSummary := false
	for i := len(rows) - 1; i >= 0; i-- {
		msg := rows[i]
		if jsonx.Truthy(msg.meta.Val("isCompacted")) {
			continue
		}
		if jsonx.Truthy(msg.meta.Val("isCompactionIndicator")) {
			if msg.id != rows[lastCompactionIndex].id || !jsonx.Truthy(liveTurnMessageID) {
				lastAssistantIsSummary = true
				break
			}
			continue
		}
		if msg.role == "assistant" {
			generatedOnCurrentContext := lastCompactionIndex == -1 || i > lastCompactionIndex || isLiveTurn(msg.id)
			if usage, ok := jsonx.AsObject(msg.meta.Val("usage")); ok && jsonx.Truthy(usage.Val("inputTokens")) && generatedOnCurrentContext {
				in, ok := usage.Val("inputTokens").(float64)
				if !ok {
					return nil, errDecideFallback
				}
				out, err := nullishNum(usage.Val("outputTokens"))
				if err != nil {
					return nil, err
				}
				cache, err := nullishNum(usage.Val("cachedInputTokens"))
				if err != nil {
					return nil, err
				}
				// An agent says how full its context is; its output count is
				// the whole turn's and is not in it.
				if held, _ := usage.Val("contextTokens").(float64); held > 0 {
					in, out, cache = held, 0, 0
				}
				usageIn, usageOut, usageCache, haveUsage = in, out, cache, true
				usageUIID = msg.uiID
			}
			break
		}
	}

	est, err := estimateUIMessagesTotal(systemPrompt, msgs)
	if err != nil {
		return nil, errDecideFallback
	}
	estimatedCurrentCount := float64(est) + toolDefinitionTokens
	thresholdText := jsonx.FormatNumber(threshold)
	shouldDoCompact := false

	switch {
	case lastAssistantIsSummary && !haveUsage:
		d.EffectiveTokens = estimatedCurrentCount * wireRatio
		usagePercent := ((estimatedCurrentCount * wireRatio) / contextWindow) * 100
		shouldDoCompact = usagePercent >= threshold
		if shouldDoCompact {
			logf("log", "[AutoCompact] Current request exceeds threshold after summary: "+jsToFixed(usagePercent, 1)+"% >= "+thresholdText+"%, "+
				"estimatedCurrentTokens="+jsonx.FormatNumber(estimatedCurrentCount)+", contextWindow="+jsonx.FormatNumber(contextWindow))
		} else {
			logf("log", "[AutoCompact] Skipping pre-request check: last assistant message is already a compaction summary")
		}
	case haveUsage:
		count := computeTotalContextTokens(usageIn, usageOut, usageCache)
		if delta, ok := in.Val("excludedImageTokenDelta").(float64); ok && !math.IsNaN(delta) && !math.IsInf(delta, 0) {
			count = math.Max(0, count+delta)
		}
		anchorIndex := -1
		if usageUIID != "" {
			for i, m := range msgs {
				o, ok := jsonx.AsObject(m)
				if !ok {
					return nil, errDecideFallback // message.id of a non-object
				}
				if id, ok := o.Val("id").(string); ok && id == usageUIID {
					anchorIndex = i
					break
				}
			}
		}
		crossModel := jsonx.Truthy(in.Val("crossModelFamily"))
		var appended []any
		if anchorIndex >= 0 {
			appended = msgs[anchorIndex+1:]
			if crossModel {
				// Previous usage came from another tokenizer family (e.g. Gemini -> Claude);
				// do not carry the old family's wire/estimate ratio into the new model.
				wireRatio = 1
			} else {
				atAnchor, err := estimateUIMessagesTotal("", msgs[:anchorIndex+1])
				if err != nil {
					return nil, errDecideFallback
				}
				wireRatio = wireToEstimateRatio(count, float64(atAnchor)+fixedOverheadTokens)
				d.RememberWireRatio = true
			}
		} else if crossModel {
			wireRatio = 1
		}
		var effectiveCount float64
		if anchorIndex >= 0 {
			tail, err := estimateUIMessagesTotal("", appended)
			if err != nil {
				return nil, errDecideFallback
			}
			effectiveCount = count + float64(tail) + 50
			if crossModel {
				// Switching to a denser tokenizer (e.g. Gemini -> Claude on CJK/logs)
				// can expand token counts ~1.5x; honor the heuristic estimate when it
				// exceeds the old model's stored count (Discord: iamguantik).
				effectiveCount = math.Max(effectiveCount, estimatedCurrentCount)
			}
		} else {
			effectiveCount = math.Max(count, estimatedCurrentCount)
		}
		d.EffectiveTokens = effectiveCount
		usagePercent := (effectiveCount / contextWindow) * 100
		shouldDoCompact = usagePercent >= threshold

		switch thrash {
		case "verify":
			if (count/contextWindow)*100 >= threshold {
				verifyReArmAt := thrashReArmThresholdTokens(contextWindow, count)
				if verifyReArmAt > 0 && effectiveCount >= verifyReArmAt {
					d.Thrash = "delete"
				} else {
					d.Thrash = "suspended"
					d.ThrashSuspendedAtTokens = count
					shouldDoCompact = false
					logf("warn", "[AutoCompact] Post-compaction usage is still "+jsToFixed((count/contextWindow)*100, 1)+"% >= "+thresholdText+"% — "+
						"steady-state context exceeds the threshold for this window; suspending usage-triggered auto-compaction for thread "+threadID)
				}
			} else {
				d.Thrash = "delete"
			}
		case "suspended":
			reArmAt := thrashReArmThresholdTokens(contextWindow, suspendedAt)
			switch {
			case usagePercent < threshold-10:
				d.Thrash = "delete"
			case crossModel:
				d.Thrash = "delete"
			case reArmAt > 0 && effectiveCount >= reArmAt:
				d.Thrash = "delete"
				logf("log", "[AutoCompact] Context grew to "+jsonx.FormatNumber(jsRound(effectiveCount))+" tokens "+
					"(suspended at "+jsonx.FormatNumber(jsRound(suspendedAt))+", re-arm at "+jsonx.FormatNumber(jsRound(reArmAt))+"); "+
					"re-arming auto-compaction for thread "+threadID)
			case suspendedAt <= 0 && usagePercent >= 90 && usagePercent >= threshold+10:
				d.Thrash = "delete"
				logf("log", "[AutoCompact] Usage reached "+jsToFixed(usagePercent, 1)+"% (>= 90% safety ceiling); "+
					"re-arming suspended auto-compaction for thread "+threadID)
			default:
				shouldDoCompact = false
			}
		}

		from := usageUIID // `?? 'last assistant'`: the id is always a string here
		anchorText := ", no anchor in this request"
		if anchorIndex >= 0 {
			anchorText = " + " + jsonx.FormatNumber(float64(len(appended))) + " appended message(s)"
		}
		exceeded := ""
		if shouldDoCompact {
			exceeded = " exceeded"
		}
		logf("log", "[AutoCompact] Pre-request check: "+jsToFixed(usagePercent, 1)+"% of "+jsonx.FormatNumber(contextWindow)+" "+
			"(measured "+jsonx.FormatNumber(count)+" from "+from+anchorText+
			"; heuristic "+jsonx.FormatNumber(estimatedCurrentCount)+", wire/estimate "+jsToFixed(wireRatio, 2)+"); threshold "+thresholdText+"%"+exceeded)
	default:
		// shouldCompact: calculateContextUsagePercent capped at 100.
		d.EffectiveTokens = float64(est)
		if len(msgs) > 0 {
			shouldDoCompact = math.Min(100, (float64(est)/contextWindow)*100) >= threshold
		}
	}

	if shouldDoCompact {
		target := compactionTargetTokenLimitWithThreshold(contextWindow, fixedOverheadTokens, wireRatio, threshold)
		tokens := make([]int, len(msgs))
		for i, m := range msgs {
			if tokens[i], err = estimateUIMessageTokens(m); err != nil {
				return nil, errDecideFallback
			}
		}
		keep, err := budgetAwareKeepIndex(msgs, keepTurns, target, tokens)
		if err != nil {
			return nil, errDecideFallback
		}
		if keep <= 0 {
			split, err := findWithinTurnPartSplit(msgs, tokens, keep, target)
			if err != nil {
				return nil, errDecideFallback
			}
			if split == nil {
				shouldDoCompact = false
				logf("log", "[AutoCompact] Skipping: nothing compactable before the keep boundary")
			}
		}
	}
	d.ShouldCompact = shouldDoCompact
	d.WireRatio = wireRatio
	return d, nil
}

// object is the decision as TurnCompactDecision, in its key order.
func (d *CompactDecision) object() *jsjson.Object {
	logs := make([]any, len(d.Logs))
	for i, l := range d.Logs {
		logs[i] = jsjson.Obj("level", l.level, "text", l.text)
	}
	o := jsjson.Obj(
		"shouldCompact", d.ShouldCompact,
		"wireRatio", d.WireRatio,
		"rememberWireRatio", d.RememberWireRatio,
		"thrash", d.Thrash,
	)
	if d.Thrash == "suspended" && d.ThrashSuspendedAtTokens > 0 {
		o.Set("thrashSuspendedAtTokens", d.ThrashSuspendedAtTokens)
	}
	o.Set("logs", logs)
	return o
}

func ServeCompactDecide(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var in *jsonx.Object
	if err == nil {
		var v any
		if v, err = jsonx.Parse(raw); err == nil {
			var ok bool
			if in, ok = jsonx.AsObject(v); !ok {
				err = errDecideFallback
			}
		}
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn compact-decide request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	d, err := DecideTurnStartCompaction(in)
	if err != nil {
		_, _ = w.Write([]byte(`{"fallback":"compactdecide: a value the decision does not read the same way in Go"}`))
		return
	}
	b, err := jsjson.Marshal(jsjson.Obj("result", d.object()))
	if err != nil {
		b, _ = jsjson.Marshal(jsjson.Obj("fallback", "compactdecide: marshal: "+err.Error()))
	}
	log.Printf("[compactdecide] turn-start compaction decided in Go: %v", d.ShouldCompact)
	// G7 4.3 step 3: Node applies this decision to its wire ratio and thrash
	// state (presendCompaction); Go's copy follows. When the decision keeps
	// Node's existing thrash phase, mirror what Node sent so Go's per-thread
	// map stays synced after any Node-side suspend/clear.
	if tid, ok := in.Val("threadId").(string); ok {
		thrash, baseline := d.Thrash, d.ThrashSuspendedAtTokens
		if thrash == "keep" {
			switch in.Val("thrash") {
			case "suspended":
				thrash = "suspended"
				if f, ok := in.Val("thrashSuspendedAtTokens").(float64); ok && f > 0 {
					baseline = f
				}
			case "verify":
				thrash = "verify"
			case nil:
				thrash = "delete"
			}
		}
		turnprep.RecordPresendStateWithBaseline(tid, d.WireRatio, d.RememberWireRatio, thrash, baseline)
	}
	_, _ = w.Write(b)
}

// The compose shadow decides Node's pre-send compaction as Node does
// (turnprep.composePresendRewrite).
func init() {
	turnprep.PresendDecide = func(in *jsonx.Object) (bool, error) {
		d, err := DecideTurnStartCompaction(in)
		if err != nil {
			return false, err
		}
		return d.ShouldCompact, nil
	}
}
