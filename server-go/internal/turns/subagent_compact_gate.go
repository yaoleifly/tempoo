package turns

// G3c: a Go-driven subagent's compaction trigger in Go. createSubagentCompactionStep
// (subagentCompaction.ts) checks on every step after the first whether the
// next request would cross the auto-compact threshold, and only then
// compacts. That check is arithmetic over what Go has — the last step's
// usage and tool results, or the heuristic estimate of the step's
// messages, plus the fixed overhead run-setup measured (the system
// prompt's and the tool definitions' tokens) — so Go makes it and asks
// Node's step (call "compact") only when a compact is due, or too near
// the trigger to be sure (localGateMargin), or the messages hold a value
// Go cannot price as Node would.
//
// Node sends the gate in run-setup's request (compactGate) unless
// ALMA_NODE_GEN_TASK_RUNTIME=1 (or _OWNER / _REGISTRY); without it every
// step asks Node, as before.

import (
	"encoding/json"
	"log"
	"math"
	"strconv"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// subagentCompactGate is run-setup's compactGate: the compaction step's
// config.
type subagentCompactGate struct {
	ContextWindow float64  `json:"contextWindow"`
	OutputLimit   *float64 `json:"outputLimit"`
	Threshold     float64  `json:"threshold"`
	// Overhead is estimateTokensFromText(systemPrompt) + toolDefinitionTokens.
	Overhead float64 `json:"overhead"`
	// KeepRecent is the settings' keepRecentMessages (absent: Node decides
	// whether a due compact has anything to compact).
	KeepRecent *float64 `json:"keepRecent"`
}

// gateNum is a JS number's String() for the integers these logs print.
func gateNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func (g *subagentCompactGate) toCompactGate() *compactGate {
	if g == nil || g.ContextWindow <= 0 || math.IsNaN(g.ContextWindow) {
		return nil
	}
	th := g.Threshold
	if th == 0 || math.IsNaN(th) {
		th = 80 // thresholdPercent || 80
	}
	return &compactGate{contextWindow: g.ContextWindow, threshold: th, outputLimit: g.OutputLimit, wireSafe: true}
}

func subagentStepUsage(o ai.PrepareStepOptions) (ai.Usage, []ai.ModelMessage, bool) {
	if len(o.Steps) == 0 {
		return compactionStep(nil)
	}
	return compactionStep(o.Steps[len(o.Steps)-1])
}

func subagentUsageMeasured(usage ai.Usage) (float64, bool) {
	if usage.InputTokens == nil || *usage.InputTokens == 0 {
		return 0, false
	}
	inTok := float64(*usage.InputTokens)
	outTok, cacheTok := 0.0, 0.0
	if usage.OutputTokens != nil {
		outTok = float64(*usage.OutputTokens)
	}
	if usage.InputTokenDetails.CacheReadTokens != nil {
		cacheTok = float64(*usage.InputTokenDetails.CacheReadTokens)
	}
	return computeTotalContextTokens(inTok, outTok, cacheTok), true
}

func subagentCompactTarget(g *subagentCompactGate, measured float64, msgTokens, toolTokens int) float64 {
	th := g.Threshold
	if th == 0 || math.IsNaN(th) {
		th = 80
	}
	rawEstimate := float64(msgTokens) + g.Overhead + 50
	ratio := wireToEstimateRatio(measured, rawEstimate-float64(toolTokens))
	return compactionTargetTokenLimitWithThreshold(g.ContextWindow, g.Overhead, ratio, th)
}

// subagentCompactThrash mirrors midTurnCompaction's post-compaction convergence
// circuit breaker (compaction.go) so a subagent whose measured context stays
// >= trigger after compaction does not re-compact every 2 steps and repeatedly
// paraphrase the same progress summary (Discord: xiaoyumuxi).
type subagentCompactThrash struct {
	verifyAfterCompaction bool
	suspended             bool
	suspendedAtTokens     float64
}

func (s *subagentCompactThrash) noteCompacted() {
	s.verifyAfterCompaction = true
}

// verify checks the first real provider measurement after a compaction
// (including during the 2-step cooldown). Returns true when it suspends.
func (s *subagentCompactThrash) verify(label string, gate *compactGate, stepNumber int, usage ai.Usage) bool {
	if !s.verifyAfterCompaction || gate == nil {
		return false
	}
	measured, ok := subagentUsageMeasured(usage)
	if !ok {
		return false
	}
	s.verifyAfterCompaction = false
	trigger := gate.trigger()
	if measured >= trigger {
		s.suspended = true
		s.suspendedAtTokens = measured
		log.Printf("[Agent:AutoCompact %s] Step %d: post-compaction usage is still %s of %s (>= trigger %s) — suspending subagent auto-compaction to prevent thrashing",
			label, stepNumber, jsonx.FormatNumber(measured), jsonx.FormatNumber(gate.contextWindow), jsonx.FormatNumber(trigger))
		return true
	}
	return false
}

// allow reports whether auto-compaction may run when suspended, re-arming on
// structural drop, meaningful growth above the baseline, or the 90% ceiling.
func (s *subagentCompactThrash) allow(label string, gate *compactGate, stepNumber int, currentTokens float64, known bool) bool {
	if !s.suspended {
		return true
	}
	if gate == nil || gate.contextWindow <= 0 || !known {
		return false
	}
	cw := gate.contextWindow
	thresholdPct := math.Max(1, math.Min(gate.threshold, 95))
	usagePct := (currentTokens / cw) * 100
	reArmAt := thrashReArmThresholdTokens(cw, s.suspendedAtTokens)
	reArmed := false
	switch {
	case usagePct < thresholdPct-10:
		reArmed = true
	case reArmAt > 0 && currentTokens >= reArmAt:
		reArmed = true
		log.Printf("[Agent:AutoCompact %s] Step %d: context grew to %s tokens (suspended at %s, re-arm at %s); re-arming subagent auto-compaction",
			label, stepNumber, jsonx.FormatNumber(jsRound(currentTokens)), jsonx.FormatNumber(jsRound(s.suspendedAtTokens)), jsonx.FormatNumber(jsRound(reArmAt)))
	case s.suspendedAtTokens <= 0 && usagePct >= 90 && usagePct >= thresholdPct+10:
		reArmed = true
		log.Printf("[Agent:AutoCompact %s] Step %d: usage reached %s%% (>= 90%% safety ceiling); re-arming suspended subagent auto-compaction",
			label, stepNumber, jsToFixed(usagePct, 1))
	}
	if !reArmed {
		return false
	}
	s.suspended = false
	s.suspendedAtTokens = 0
	return true
}

// subagentCompactDue is the compaction step's decision up to its first
// `return undefined`: false when Go knows Node's step would not compact
// (and has logged the line Node's would have); true asks Node.
func subagentCompactDue(label string, g *subagentCompactGate, o ai.PrepareStepOptions) bool {
	if g == nil || g.ContextWindow <= 0 || math.IsNaN(g.ContextWindow) {
		return true
	}
	th := g.Threshold
	if th == 0 || math.IsNaN(th) {
		th = 80 // thresholdPercent || 80
	}
	gate := &compactGate{contextWindow: g.ContextWindow, threshold: th, outputLimit: g.OutputLimit, wireSafe: true}
	usage, tools, _ := subagentStepUsage(o)
	v, ok := gate.decideFull(usage, tools, o.Messages, g.Overhead)
	if !ok || v.compact || v.current >= v.trigger*localGateMargin {
		return true
	}
	if v.known {
		log.Printf("[Agent:AutoCompact %s] Step %d: previous request measured %s tokens (in=%s, cacheRead=%s, out=%s) of %s",
			label, o.StepNumber, gateNum(v.measured), gateNum(v.in), gateNum(v.cacheRead), gateNum(v.out), gateNum(g.ContextWindow))
	}
	log.Printf("[task-run] subagent %s step %d: under the compaction trigger, decided in Go", label, o.StepNumber)
	return false
}

// subagentNothingToCompact is the compaction step past its trigger, up to
// compactModelMessages' null: when a compact is due and the split keeps
// every message (keepStart <= 0, typically a run still inside its first
// turn), Node's step only logs "nothing to compact" and sends the messages
// as they are. Go logs the same lines and skips the call; true means the
// step goes out uncompacted. Anything else (a real compact, an estimate Go
// cannot make) asks Node, whose step writes the summary.
func subagentNothingToCompact(label string, g *subagentCompactGate, o ai.PrepareStepOptions) bool {
	if g == nil || g.KeepRecent == nil || g.ContextWindow <= 0 || math.IsNaN(g.ContextWindow) || math.IsNaN(*g.KeepRecent) {
		return false
	}
	th := g.Threshold
	if th == 0 || math.IsNaN(th) {
		th = 80
	}
	gate := &compactGate{contextWindow: g.ContextWindow, threshold: th, outputLimit: g.OutputLimit, wireSafe: true}
	usage, tools, _ := subagentStepUsage(o)
	v, ok := gate.decideFull(usage, tools, o.Messages, g.Overhead)
	if !ok || !v.compact {
		return false
	}
	raw, err := json.Marshal(o.Messages)
	if err != nil {
		return false
	}
	parsed, err := jsonx.Parse(raw)
	if err != nil {
		return false
	}
	all, ok := parsed.([]any)
	if !ok {
		return false
	}
	tokens := make([]int, len(all))
	sum := 0
	for i, m := range all {
		t, err := estimateModelMessageTokens(m, true)
		if err != nil {
			return false
		}
		tokens[i], sum = t, sum+t
	}
	keep := *g.KeepRecent // Math.max(config.keepRecentMessages || 4, 2)
	if keep == 0 {
		keep = 4
	}
	keep = math.Max(keep, 2)
	toolTokens, err := estimateToolMessagesTokens(tools, true)
	if err != nil {
		return false
	}
	keepStart, _, err := compactSplit(all, tokens, keep, subagentCompactTarget(g, v.measured, sum, toolTokens), nil, nil)
	if err != nil || keepStart > 0 {
		return false
	}
	heuristic := float64(sum) + g.Overhead + 50
	previous := 0.0
	if v.known {
		previous = v.measured
		log.Printf("[Agent:AutoCompact %s] Step %d: previous request measured %s tokens (in=%s, cacheRead=%s, out=%s) of %s",
			label, o.StepNumber, gateNum(v.measured), gateNum(v.in), gateNum(v.cacheRead), gateNum(v.out), gateNum(g.ContextWindow))
	}
	log.Printf("[Agent:AutoCompact %s] Step %d: current=%s (heuristic %s), previous=%s, trigger=%s, contextWindow=%s; compacting %d messages...",
		label, o.StepNumber, gateNum(v.current), gateNum(heuristic), gateNum(previous), gateNum(v.trigger), gateNum(g.ContextWindow), len(all))
	log.Printf("[Agent:AutoCompact %s] Step %d: nothing to compact", label, o.StepNumber)
	return true
}
