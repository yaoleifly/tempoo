package turns

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// compactBridge is the bridge's /turn/compact call (*nodebridge.Client).
type compactBridge interface {
	TurnCompact(ctx context.Context, req nodebridge.TurnCompactRequest) (*nodebridge.TurnCompactResponse, error)
}

// minStepsBetweenCompactions is streamTurn's MIN_STEPS_BETWEEN_COMPACTIONS.
const minStepsBetweenCompactions = 2

// compactionHeartbeatEvery is streamTurn's compactionHeartbeat interval: the
// summary call streams nothing, so the watchdog is held open while it runs.
var compactionHeartbeatEvery = 5 * time.Second

// midTurnCompaction is streamTurn's prepareStep compaction for a Go turn
// (B6). Node runs the decision and the summary (prepareStepCompaction via
// POST /turn/compact) so it stays the only writer of compaction rows and
// broadcasts; Go holds the per-turn state Node's closure variables held.
type midTurnCompaction struct {
	bridge   compactBridge
	turnID   string
	threadID string
	enabled  bool
	onThrash func(phase string, suspendedAt float64)
	// wireSafe (go-bridge(turnaimodel)) goes with each step request when
	// prepare left the model to Go.
	wireSafe *bool
	// historyCount (go-bridge(turnhistory)) is the model-message count of a
	// history the runner converted; it goes with each step request.
	historyCount *int
	// systemPrompt (go-bridge(turnsystemtail)) is the prompt the runner
	// completed, sent for Node's estimate.
	systemPrompt *string
	// systemSent is called once a step request carrying systemPrompt got an
	// answer: Node's bridge takes that prompt into bt.prepared then.
	systemSent func()

	// gate answers `none` locally (compact_gate.go); nil = Node decides.
	gate *compactGate

	mu                  sync.Mutex
	state               nodebridge.TurnCompactState
	stepsInPreviousCall int
	// previousCallLast is the last step of the turn's latest streamText call
	// that ran one. A continuation call (auto-continue, steering, the
	// Gemini completion retry) re-sends that step's request plus its
	// output and tool results as its own step 0, so its usage anchors
	// step 0's check the way the previous step's usage anchors any other.
	previousCallLast *ai.StepResult
	// rememberedTools: the active tool set of the last non-quiet Node call,
	// whose fixed overhead Node has remembered (nil until one is made).
	rememberedTools *[]string

	// overhead prices the fixed overhead for any active tool set (nil:
	// prepare sent no compactOverhead; the gate above then needs Node's
	// calls). rememberedOverhead is the value Node last remembered for
	// the thread (nil: unknown).
	overhead           *overheadModel
	rememberedOverhead *float64

	// summarize (C3) makes the summary call Node asks for with
	// "summarize" (compaction_summary.go); nil: Node makes it.
	summarize compactSummarizer

	// remember (G4c) remembers the fixed overhead in Go
	// (compact_overhead.go); nil: a quiet Node call remembers it.
	remember func(ctx context.Context, tokens float64) bool

	// apply (C4) lets Go apply the step's compaction (compaction_apply.go);
	// nil: Node applies it.
	apply *compactApply

	// nodeLess: Node holds no side of the turn (an idle-Node turn), so no
	// /turn/compact call can be answered — Node is not running, or does not
	// know the turn. Go remembers, decides, summarises and applies every
	// step itself; a step it cannot is logged as a gap, never sent to Node.
	nodeLess bool
}

// newCompaction is the turn's mid-turn compaction as the runner builds it.
func (t *turn) newCompaction(sink SSEDebugSink, statelessKeys []string) *midTurnCompaction {
	p := t.p
	c := newMidTurnCompaction(t.r.Bridge, p)
	c.nodeLess = t.nodeLess()
	c.summarize = t.compactionSummarizer(sink)
	c.remember = t.overheadRememberer()
	c.systemSent = func() { t.tailAdopted.Store(true) }
	c.onThrash = t.noteThrashUpdate
	if p.ThreadID != "" && turnprep.ThrashFor(p.ThreadID) == "suspended" {
		c.state.Suspended = true
		c.state.SuspendedAtTokens = turnprep.ThrashSuspendedAtFor(p.ThreadID)
	}
	if c.gate != nil && c.overhead != nil && c.summarize != nil {
		ap := p
		if c.nodeLess && (p.CompactionArchive == nil || p.CompactionArchive.Enabled && p.CompactionArchive.Root == "") {
			// Nowhere to keep the archive: compact without one rather than
			// let the context grow past the window.
			q := *p
			q.CompactionArchive = &nodebridge.CompactionArchive{}
			ap = &q
		}
		c.apply = newCompactApply(ap, t.r.Threads, func(m []ai.ModelMessage) []ai.ModelMessage {
			return stripUnpersistedResponseItemIDs(m, statelessKeys)
		})
		if c.apply != nil {
			c.apply.persist = t.persistMidTurnCompaction
		}
	}
	if c.nodeLess && c.enabled && (c.gate == nil || c.overhead == nil || c.summarize == nil || c.apply == nil) {
		log.Printf("[AutoCompact:prepareStep] go turn %s: gap: the Node-less turn cannot compact mid-turn (gate %v, overhead %v, summary %v, apply %v)",
			c.turnID, c.gate != nil, c.overhead != nil, c.summarize != nil, c.apply != nil)
	}
	return c
}

// newMidTurnCompaction pre-gates what prepareStepCompaction would refuse on
// every step anyway (auto-compact off, no context window, no summary model),
// plus provider-native context management (streamTurn skips the client
// summarizer for it), so those turns make no bridge calls.
func newMidTurnCompaction(b Bridge, p *nodebridge.TurnPrepareResponse) *midTurnCompaction {
	c := &midTurnCompaction{turnID: p.TurnID, threadID: p.ThreadID, state: nodebridge.TurnCompactState{StreamCallIndex: -1}}
	// G7 step 2: the tool definitions priced in Go, when it can price them all.
	goTools := goToolOverhead(p)
	c.historyCount = p.HistoryModelCount
	if p.SystemHashInGo != "" {
		// R5: Node's prepared prompt stops before the tail the runner appended.
		sp := p.SystemPrompt
		c.systemPrompt = &sp
	}
	if p.AIModelInGo {
		// go-bridge(turnaimodel): Node's compaction prices binary with the flag the runner worked out.
		ws := p.UseWireSafeBinaryCompactionEstimate
		c.wireSafe = &ws
	}
	cb, ok := b.(compactBridge)
	if !ok {
		return c
	}
	c.bridge = cb
	var settings struct {
		Enabled bool `json:"enabled"`
	}
	if len(p.AutoCompactSettings) > 0 {
		_ = json.Unmarshal(p.AutoCompactSettings, &settings)
	}
	c.enabled = settings.Enabled && p.ContextWindow != nil && *p.ContextWindow > 0 && p.HasSummaryModel && !p.UsesNativeContextManagement
	if c.enabled && os.Getenv("ALMA_NODE_STEP_COMPACT_GATE") != "1" && os.Getenv("ALMA_NODE_COMPACT") != "1" {
		c.gate = newCompactGate(p.AutoCompactSettings, p.ContextWindow, p.CompactOutputLimit, p.UseWireSafeBinaryCompactionEstimate)
		if c.gate != nil {
			if c.overhead = newOverheadModel(p.CompactOverhead); c.overhead != nil && c.overhead.hasTools && goTools != nil {
				c.overhead.tools = goTools
			}
			if c.overhead != nil && p.CompactOverhead.Remembered != nil {
				r := *p.CompactOverhead.Remembered
				c.rememberedOverhead = &r
			}
		}
	}
	return c
}

// startCall is streamTurn's per-call reset before each streamText call.
func (c *midTurnCompaction) startCall() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state.LastCompactionStep = nil
	c.state.AllowOneExtraStep = false
	c.state.StreamCallIndex++
	c.state.TurnStepsBeforeThisCall += c.stepsInPreviousCall
	c.stepsInPreviousCall = 0
}

// endCall records the finished call's step count (stepsInPreviousCall) and
// its last step, the anchor of the next call's step 0.
func (c *midTurnCompaction) endCall(steps []*ai.StepResult) {
	if len(steps) == 0 {
		return
	}
	c.mu.Lock()
	c.stepsInPreviousCall = len(steps)
	c.previousCallLast = steps[len(steps)-1]
	c.mu.Unlock()
}

// extraStep is allowOneExtraStepAfterCompaction for the step-limit stop.
func (c *midTurnCompaction) extraStep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.AllowOneExtraStep {
		return 1
	}
	return 0
}

// liveCompaction is the outcome's liveCompaction (nil = none).
func (c *midTurnCompaction) liveCompaction() json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.state.LiveCompaction) == 0 || string(c.state.LiveCompaction) == "null" {
		return nil
	}
	return c.state.LiveCompaction
}

// due is the spacing gate prepareStepCompaction applies first. Step 0 of
// the turn's first call was checked before streamText (the turn-start
// decision); step 0 of a continuation call was not — it carries the
// previous call's last tool results, which no check has priced, so it is
// checked against that call's last step.
func (c *midTurnCompaction) due(stepNumber int) bool {
	if c == nil || !c.enabled {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state.Suspended {
		return false
	}
	if stepNumber == 0 && (c.state.StreamCallIndex <= 0 || c.previousCallLast == nil) {
		return false
	}
	return c.state.LastCompactionStep == nil || float64(stepNumber)-*c.state.LastCompactionStep >= minStepsBetweenCompactions
}

// shouldCheckStep reports whether the runner should invoke step() for this
// step: true whenever compaction is due, when post-compaction verification is
// pending (even during the 2-step cooldown), or when mid-turn compaction is
// suspended past the 2-step cooldown so growth past the suspended baseline can
// re-arm it.
func (c *midTurnCompaction) shouldCheckStep(stepNumber int) bool {
	if c == nil || !c.enabled {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if stepNumber == 0 && (c.state.StreamCallIndex <= 0 || c.previousCallLast == nil) {
		return false
	}
	if c.state.VerifyAfterCompaction {
		return true
	}
	return c.state.LastCompactionStep == nil || float64(stepNumber)-*c.state.LastCompactionStep >= minStepsBetweenCompactions
}

// spacingMet reports whether stepNumber is past step-0 gating and the 2-step
// cooldown (caller must not hold c.mu).
func (c *midTurnCompaction) spacingMet(stepNumber int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stepNumber == 0 && (c.state.StreamCallIndex <= 0 || c.previousCallLast == nil) {
		return false
	}
	return c.state.LastCompactionStep == nil || float64(stepNumber)-*c.state.LastCompactionStep >= minStepsBetweenCompactions
}

// threadIDForState returns the thread ID for thread-level thrash persistence.
func (c *midTurnCompaction) threadIDForState() string {
	if c.threadID != "" {
		return c.threadID
	}
	if c.apply != nil {
		return c.apply.threadID
	}
	return ""
}

// recordThrash updates Go's thread-level thrash copy and queues the change for
// Node's compactionThrashState at turn finish.
func (c *midTurnCompaction) recordThrash(phase string, suspendedAt float64) {
	if tid := c.threadIDForState(); tid != "" {
		turnprep.RecordPresendStateWithBaseline(tid, 0, false, phase, suspendedAt)
	}
	if c.onThrash != nil {
		c.onThrash(phase, suspendedAt)
	}
}

// noteThrashUpdate queues a mid-turn thrash state update for TurnFinish so
// Node's compactionThrashState matches Go's on the next turn.
func (t *turn) noteThrashUpdate(phase string, suspendedAt float64) {
	if t == nil || t.nodeLess() {
		return
	}
	if phase != "suspended" && phase != "delete" {
		return
	}
	upd := &nodebridge.TurnThrashUpdate{Phase: phase}
	if phase == "suspended" && !math.IsNaN(suspendedAt) && !math.IsInf(suspendedAt, 0) && suspendedAt > 0 {
		upd.SuspendedAtTokens = suspendedAt
	}
	t.presendMu.Lock()
	t.compactionThrash = upd
	t.presendMu.Unlock()
}

func (t *turn) takeThrashUpdate() *nodebridge.TurnThrashUpdate {
	t.presendMu.Lock()
	defer t.presendMu.Unlock()
	u := t.compactionThrash
	t.compactionThrash = nil
	return u
}

// tryReArmSuspended checks whether a suspended mid-turn compaction should
// re-arm because context dropped structurally, grew meaningfully above its
// suspended baseline, or hit the 90% baseline-less safety ceiling
// (Discord: Fragile Heart).
func (c *midTurnCompaction) tryReArmSuspended(stepNumber int, currentTokens float64) bool {
	if c.gate == nil || c.gate.contextWindow <= 0 {
		return false
	}
	c.mu.Lock()
	if !c.state.Suspended {
		c.mu.Unlock()
		return true
	}
	suspendedAt := c.state.SuspendedAtTokens
	c.mu.Unlock()

	cw := c.gate.contextWindow
	thresholdPct := math.Max(1, math.Min(c.gate.threshold, 95))
	usagePct := (currentTokens / cw) * 100
	reArmAt := thrashReArmThresholdTokens(cw, suspendedAt)

	reArmed := false
	switch {
	case usagePct < thresholdPct-10:
		reArmed = true
	case reArmAt > 0 && currentTokens >= reArmAt:
		reArmed = true
		log.Printf("[AutoCompact:prepareStep] Step %d: context grew to %s tokens (suspended at %s, re-arm at %s); re-arming mid-turn auto-compaction",
			stepNumber, jsonx.FormatNumber(jsRound(currentTokens)), jsonx.FormatNumber(jsRound(suspendedAt)), jsonx.FormatNumber(jsRound(reArmAt)))
	case suspendedAt <= 0 && usagePct >= 90 && usagePct >= thresholdPct+10:
		reArmed = true
		log.Printf("[AutoCompact:prepareStep] Step %d: usage reached %s%% (>= 90%% safety ceiling); re-arming suspended mid-turn auto-compaction",
			stepNumber, jsToFixed(usagePct, 1))
	}
	if !reArmed {
		return false
	}
	c.mu.Lock()
	c.state.Suspended = false
	c.state.SuspendedAtTokens = 0
	c.mu.Unlock()
	c.recordThrash("delete", 0)
	return true
}

// compactionStep returns the usage for context decisions only. Magpie's
// agy-tui hands off further calls of one generation with a single cached
// token. The SDK can strip its tool_handoff label, so require the exact
// counts and a tool response. Never change the step's accounting usage.
func compactionStep(last *ai.StepResult) (ai.Usage, []ai.ModelMessage, bool) {
	var usage ai.Usage
	tools := []ai.ModelMessage{}
	if last != nil {
		usage = last.Usage
		for _, m := range last.Response.Messages {
			if m.Role == "tool" {
				tools = append(tools, m)
			}
		}
	}
	cache := usage.InputTokenDetails.CacheReadTokens
	if len(tools) > 0 && usage.InputTokens != nil && *usage.InputTokens == 1 &&
		usage.OutputTokens != nil && *usage.OutputTokens == 0 && cache != nil && *cache == 1 {
		return ai.Usage{}, tools, true
	}
	return usage, tools, false
}

// step runs prepareStep's compaction for one step. messages are what the step
// would be sent with; the result is the replacement list and the thinking
// signatures it unbound, or nil when nothing was compacted. heartbeat keeps
// the watchdog open while Node summarises.
func (c *midTurnCompaction) step(ctx context.Context, o ai.PrepareStepOptions, messages []ai.ModelMessage, activeTools []string, heartbeat func()) ([]ai.ModelMessage, []string) {
	if c == nil || !c.enabled {
		return nil, nil
	}
	var last *ai.StepResult
	if n := len(o.Steps); n > 0 {
		last = o.Steps[n-1]
	} else if o.StepNumber == 0 {
		c.mu.Lock()
		last = c.previousCallLast
		c.mu.Unlock()
	}
	usage, tools, handoff := compactionStep(last)
	usageKnown := usage.InputTokens != nil && *usage.InputTokens != 0
	// Mid-turn anti-thrash / convergence breaker (Discord: iamguantik):
	// verify against the very next real provider measurement (even during the
	// 2-step cooldown, which is the exact step carrying the post-compaction
	// request's actual usage). If usage is still >= trigger, steady-state
	// context exceeds the threshold — suspend mid-turn auto-compaction instead
	// of re-compacting every 2 steps and invalidating prompt cache.
	if usageKnown && c.gate != nil {
		c.mu.Lock()
		verify := c.state.VerifyAfterCompaction
		c.mu.Unlock()
		if verify {
			inTok := float64(*usage.InputTokens)
			outTok, cacheTok := 0.0, 0.0
			if usage.OutputTokens != nil {
				outTok = float64(*usage.OutputTokens)
			}
			if usage.InputTokenDetails.CacheReadTokens != nil {
				cacheTok = float64(*usage.InputTokenDetails.CacheReadTokens)
			}
			measured := computeTotalContextTokens(inTok, outTok, cacheTok)
			trigger := c.gate.trigger()
			c.mu.Lock()
			c.state.VerifyAfterCompaction = false
			suspendedNow := measured >= trigger
			if suspendedNow {
				c.state.Suspended = true
				c.state.SuspendedAtTokens = measured
			}
			c.mu.Unlock()
			if suspendedNow {
				c.recordThrash("suspended", measured)
				log.Printf("[AutoCompact:prepareStep] Step %d: post-compaction usage is still %s of %s (>= trigger %s) — suspending mid-turn auto-compaction to prevent thrashing",
					o.StepNumber, jsonx.FormatNumber(measured), jsonx.FormatNumber(c.gate.contextWindow), jsonx.FormatNumber(trigger))
				return nil, nil
			}
			c.recordThrash("delete", 0)
		}
	}
	c.mu.Lock()
	suspended := c.state.Suspended
	c.mu.Unlock()
	if c.gate != nil {
		if !c.spacingMet(o.StepNumber) {
			return nil, nil
		}
		// A handoff cannot re-arm on a low projection. Still check the full
		// history against the normal trigger below, including the Node path.
		if suspended && !handoff {
			if usageKnown {
				inTok := float64(*usage.InputTokens)
				outTok, cacheTok := 0.0, 0.0
				if usage.OutputTokens != nil {
					outTok = float64(*usage.OutputTokens)
				}
				if usage.InputTokenDetails.CacheReadTokens != nil {
					cacheTok = float64(*usage.InputTokenDetails.CacheReadTokens)
				}
				current := computeTotalContextTokens(inTok, outTok, cacheTok)
				if toolTok, err := estimateToolMessagesTokens(tools, c.gate.wireSafe); err == nil {
					current += float64(toolTok) + 50
				}
				if !c.tryReArmSuspended(o.StepNumber, current) {
					return nil, nil
				}
			} else if c.overhead != nil {
				if v, ok := c.gate.decideFull(usage, tools, messages, c.overhead.tokens(activeTools)); ok {
					if !c.tryReArmSuspended(o.StepNumber, v.current) {
						return nil, nil
					}
				} else {
					return nil, nil
				}
			} else if c.nodeLess {
				return nil, nil
			}
		}
	} else if !c.shouldCheckStep(o.StepNumber) {
		return nil, nil
	}
	in := nodebridge.TurnCompactInput{StepNumber: o.StepNumber, StepCount: len(o.Steps), ActiveToolNames: activeTools}
	if last != nil {
		in.Usage = last.Usage
	}
	in.LastStepToolMessages = tools
	// With the provider's own count the trigger needs no messages: send them
	// only when Node asks (need-messages = compaction triggers).
	if !usageKnown {
		in.Messages = messages
	}
	var rememberAs *float64
	wouldCompact := false
	if c.overhead != nil {
		// Go decides the step: Node is asked only to compact, or to
		// remember an overhead that moved (ToolSearch widened the tools).
		overhead := c.overhead.tokens(activeTools)
		if v, ok := c.gate.decideFull(usage, tools, messages, overhead); ok {
			if v.known {
				c.logMeasured(o.StepNumber, v)
			}
			c.mu.Lock()
			remember := c.rememberedOverhead == nil || *c.rememberedOverhead != overhead
			c.mu.Unlock()
			if remember && c.remember != nil && c.remember(ctx, overhead) {
				c.mu.Lock()
				r := overhead
				c.rememberedOverhead = &r
				c.mu.Unlock()
				remember = false
			}
			if !v.compact && !remember {
				return nil, nil
			}
			if out, stale, handled := c.applyInGo(ctx, o, in, messages, tools, v, overhead, remember, heartbeat); handled {
				return out, stale
			}
			in.Quiet = true
			in.RememberOverhead = remember
			if remember {
				rememberAs = &overhead
			}
			if v.compact {
				in.Messages = messages
				wouldCompact = true
			}
		}
	}
	if !in.Quiet && c.localNone(o.StepNumber, usage, tools, activeTools) {
		return nil, nil
	}
	if c.nodeLess {
		// Nothing would answer the call (before: "Node server is not
		// running" on every step, so the context grew unchecked).
		if wouldCompact || !in.Quiet && c.overhead != nil {
			log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: gap: the Node-less turn's compaction is not Go's (decided %v, usage known %v); not compacted",
				c.turnID, o.StepNumber, in.Quiet, usageKnown)
		}
		return nil, nil
	}

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(compactionHeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				heartbeat()
			}
		}
	}()

	resp, err := c.call(ctx, in)
	if err == nil && resp.Kind == "need-messages" && in.Messages == nil {
		// Node's trigger fired where Go's did not (or Go left it to Node).
		in.Messages = messages
		in.Quiet = true
		resp, err = c.call(ctx, in)
	}
	if err != nil {
		log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: compaction bridge call failed: %v", c.turnID, o.StepNumber, err)
		return nil, nil
	}
	c.mu.Lock()
	wasSuspended := c.state.Suspended
	wasBaseline := c.state.SuspendedAtTokens
	wasVerify := c.state.VerifyAfterCompaction
	c.state = resp.State
	if rememberAs != nil {
		c.rememberedOverhead = rememberAs
	} else if !in.Quiet {
		// The first call was non-quiet: Node remembered this tool set's overhead.
		at := append([]string(nil), activeTools...)
		c.rememberedTools = &at
		if c.overhead != nil {
			r := c.overhead.tokens(activeTools)
			c.rememberedOverhead = &r
		}
	}
	c.mu.Unlock()
	if tid := c.threadIDForState(); tid != "" {
		switch {
		case resp.State.Suspended && (!wasSuspended || resp.State.SuspendedAtTokens != wasBaseline):
			turnprep.RecordPresendStateWithBaseline(tid, 0, false, "suspended", resp.State.SuspendedAtTokens)
		case !resp.State.Suspended && (wasSuspended || (wasVerify && !resp.State.VerifyAfterCompaction)):
			turnprep.RecordPresendState(tid, 0, false, "delete")
		}
	}
	if resp.Kind != "compacted" {
		return nil, nil
	}
	var out []ai.ModelMessage
	if err := json.Unmarshal(resp.Messages, &out); err != nil {
		log.Printf("[AutoCompact:prepareStep] go turn %s: bad compacted messages: %v", c.turnID, err)
		return nil, nil
	}
	return out, resp.StaleSignatures
}

// localNone is the gate: true when prepareStepCompaction would answer
// `none` with no effect left to have (its step line is logged here).
func (c *midTurnCompaction) localNone(stepNumber int, usage ai.Usage, tools []ai.ModelMessage, activeTools []string) bool {
	if c.gate == nil {
		return false
	}
	c.mu.Lock()
	remembered := c.rememberedTools != nil && sameToolSet(*c.rememberedTools, activeTools)
	c.mu.Unlock()
	if !remembered {
		return false
	}
	v := c.gate.decide(usage, tools)
	if !v.local {
		return false
	}
	c.logMeasured(stepNumber, v)
	return true
}

// logMeasured is prepareStepCompaction's per-step line with the provider's
// own numbers (Node's quiet calls leave it to Go).
func (c *midTurnCompaction) logMeasured(stepNumber int, v gateVerdict) {
	log.Printf("[AutoCompact:prepareStep] Step %d: previous request measured %s tokens (in=%s, cacheRead=%s, out=%s) of %s",
		stepNumber, jsonx.FormatNumber(v.measured), jsonx.FormatNumber(v.in), jsonx.FormatNumber(v.cacheRead), jsonx.FormatNumber(v.out), jsonx.FormatNumber(c.gate.contextWindow))
}

func (c *midTurnCompaction) call(ctx context.Context, in nodebridge.TurnCompactInput) (*nodebridge.TurnCompactResponse, error) {
	c.mu.Lock()
	st := c.state
	c.mu.Unlock()
	resp, err := c.bridge.TurnCompact(ctx, nodebridge.TurnCompactRequest{TurnID: c.turnID, State: st, Input: in, GoSummary: c.summarize != nil, WireSafe: c.wireSafe,
		TurnHistoryModelCount: c.historyCount, SystemPrompt: c.systemPrompt})
	if err == nil && c.systemPrompt != nil && c.systemSent != nil {
		c.systemSent()
	}
	if err != nil || resp.Kind != "summarize" {
		return resp, err
	}
	if c.summarize == nil {
		// Node asked for a call this turn did not offer: let it make it.
		return c.bridge.TurnCompact(context.WithoutCancel(ctx), nodebridge.TurnCompactRequest{TurnID: c.turnID, State: st,
			Summary: &nodebridge.TurnCompactSummary{ID: resp.SummaryID, Node: true}})
	}
	// Node's compaction waits on the answer whatever happens to the turn.
	return c.bridge.TurnCompact(context.WithoutCancel(ctx), nodebridge.TurnCompactRequest{TurnID: c.turnID, State: st, Summary: c.answerSummary(ctx, resp)})
}
