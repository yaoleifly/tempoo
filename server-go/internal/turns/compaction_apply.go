package turns

// go-bridge(compaction) C4: a Go turn applies its mid-turn compaction
// itself. Where Go has decided the step compacts (the usage-anchored gate),
// it runs prepareStepCompaction's compaction half — compactModelMessages
// (the kept tail, the archive, the summary or its fallback, the fitted
// list), the state, the logs and the context_compaction_started /
// context_compacted / context_usage_update broadcasts — and one more
// /turn/compact call ("apply") leaves Node the thinking-binding ledger and,
// when the compaction is not live-only, persistCompactionResult (rows,
// indicator, message broadcasts). Everything that could make Go's result
// differ from Node's is checked before the first side effect; such a step
// goes to Node as before. ALMA_NODE_COMPACT_APPLY=1 (or ALMA_NODE_COMPACT=1)
// leaves every step to Node.

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// compactApply is what applying a step in Go needs from the turn.
type compactApply struct {
	threads    Broadcaster
	threadID   string
	archive    nodebridge.CompactionArchive
	keepRecent float64 // Math.max(keepRecentMessages || 4, 2)
	// turnHistoryModelCount is bt.prepared.modelMessages.length.
	turnHistoryModelCount int
	uiMessages            json.RawMessage
	// strip is sanitizeStatelessResponseMessages.
	strip func([]ai.ModelMessage) []ai.ModelMessage
	// persist writes a non-live-only mid-turn compaction for a Node-less turn.
	persist func(context.Context, *nodebridge.TurnCompactPersist)
}

// newCompactApply is nil (Node applies every step) without the kill
// switches off, Node's apply support, a broadcaster or a plain setting.
func newCompactApply(p *nodebridge.TurnPrepareResponse, threads Broadcaster, strip func([]ai.ModelMessage) []ai.ModelMessage) *compactApply {
	if p.CompactionArchive == nil || threads == nil || os.Getenv("ALMA_NODE_COMPACT_APPLY") == "1" || os.Getenv("ALMA_NODE_COMPACT") == "1" {
		return nil
	}
	if p.CompactionArchive.Enabled && p.CompactionArchive.Root == "" {
		return nil
	}
	v, err := jsonx.Parse(p.AutoCompactSettings)
	if err != nil {
		return nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	keep := 4.0
	switch k := o.Val("keepRecentMessages").(type) {
	case float64:
		if k != 0 {
			keep = k
		}
	default:
		if jsonx.Truthy(k) {
			return nil
		}
	}
	if math.IsNaN(keep) {
		return nil
	}
	keep = math.Max(keep, 2)
	var history []any
	if len(p.ModelMessages) > 0 {
		hv, err := jsonx.Parse(p.ModelMessages)
		if err != nil {
			return nil
		}
		history, _ = hv.([]any)
	}
	return &compactApply{threads: threads, threadID: p.ThreadID, archive: *p.CompactionArchive, keepRecent: keep,
		turnHistoryModelCount: len(history), uiMessages: p.UIMessagesForCompaction, strip: strip}
}

// compactPlan is everything compactModelMessages and the persist half
// compute before their first side effect.
type compactPlan struct {
	all, toKeep, toCompact []any
	tokens                 []int
	splitWithinTurn        bool
	objective              string
	originalTokenCount     int
	previousRefs           []compaction.ArchiveRef
	archiveBody            *compaction.ArchiveBody
	cleared                string // old tool outputs in toKeep cleared through this call
	clearedSaved           int
	previousSummary        string // "" = null
	formatted              string
	fullFormatted          string // uncapped, for completeActiveWork
	active                 compaction.ActiveWorkState
	request                *compaction.Request // nil: the previous summary is reused
	target                 float64
	ratio                  float64
	rawEstimate            float64
	totalTokens            float64
	persistIDs             []string
}

// compactSplit is compactModelMessages' split: the index the kept tail
// starts at (0 or less: nothing to compact, the function returns null) and
// whether it cut inside the active turn. tokens are the messages' estimates.
//
// clear is the kept tail's tool-output clearing (nil: none) and est the
// per-message estimate it is priced with (clearingAwareKeepIndex).
func compactSplit(all []any, tokens []int, keepRecent, target float64, est func(any) (int, error), clear func([]any) ([]any, bool)) (int, bool, error) {
	keptBudget := keptBudgetOf(target)
	keepStart, clearedFits, err := clearingAwareKeepIndex(all, math.Max(keepRecent, 1), target, tokens, est, clear)
	if err != nil || clearedFits {
		return keepStart, false, err
	}
	tail := make([]int, len(all)+1) // tail[i] = Σ tokens[i:]
	for i := len(all) - 1; i >= 0; i-- {
		tail[i] = tail[i+1] + tokens[i]
	}
	within := false
	if keepStart < len(all) && float64(tail[keepStart]) > keptBudget {
		lastTurn, err := keepIndexByTurns(all, 1)
		if err != nil {
			return 0, false, err
		}
		best := -1
		for i := max(keepStart, lastTurn) + 1; i < len(all); i++ {
			if o, _ := jsonx.AsObject(all[i]); o == nil || o.Val("role") != "assistant" {
				continue
			}
			best = i
			if float64(tail[i]) <= keptBudget {
				break
			}
		}
		if best > keepStart {
			keepStart = best
			within = true
		}
	}
	return keepStart, within, nil
}

// plan prices and splits the step's messages as prepareStepCompaction and
// compactModelMessages would; ok false leaves the step to Node.
func (c *midTurnCompaction) plan(messages, tools []ai.ModelMessage, v gateVerdict, overhead float64) (*compactPlan, bool) {
	a := c.apply
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, false
	}
	parsed, err := jsonx.Parse(raw)
	if err != nil {
		return nil, false
	}
	all, ok := parsed.([]any)
	if !ok || len(all) == 0 {
		return nil, false
	}
	ws := c.gate.wireSafe
	pl := &compactPlan{all: all, tokens: make([]int, len(all))}
	sum := 0
	for i, m := range all {
		t, err := estimateModelMessageTokens(m, ws)
		if err != nil {
			return nil, false
		}
		pl.tokens[i] = t
		sum += t
	}
	pl.originalTokenCount = sum
	toolTokens, err := estimateToolMessagesTokens(tools, ws)
	if err != nil {
		return nil, false
	}
	pl.rawEstimate = float64(sum) + overhead + 50
	pl.ratio = wireToEstimateRatio(v.measured, pl.rawEstimate-float64(toolTokens))
	pl.totalTokens = math.Max(v.measured, v.current)
	pl.target = compactionTargetTokenLimitWithThreshold(c.gate.contextWindow, overhead, pl.ratio, c.gate.threshold)

	var clear func([]any) ([]any, bool)
	if a.archive.Enabled && a.threadID != "" {
		protect := compaction.ToolOutputProtectTokens(pl.target)
		clear = func(m []any) ([]any, bool) {
			c := compaction.ClearOldModelToolOutputs(m, protect, estimateTextTokens)
			return c.Messages, c.Through != ""
		}
	}
	keepStart, within, err := compactSplit(all, pl.tokens, a.keepRecent, pl.target, func(m any) (int, error) { return estimateModelMessageTokens(m, ws) }, clear)
	if err != nil {
		return nil, false
	}
	pl.splitWithinTurn = within
	if keepStart <= 0 {
		return nil, false // Node broadcasts the start, then answers none
	}
	pl.toKeep, pl.toCompact = all[keepStart:], all[:keepStart]
	// Old tool outputs in the kept tail become short notes, their originals
	// archived (compaction/toolclear.go).
	archived := pl.toCompact
	if a.archive.Enabled && a.threadID != "" {
		if c := compaction.ClearOldModelToolOutputs(pl.toKeep, compaction.ToolOutputProtectTokens(pl.target), estimateTextTokens); c.Through != "" {
			pl.toKeep, pl.cleared, pl.clearedSaved = c.Messages, c.Through, c.Saved
			archived = append(append([]any(nil), pl.toCompact...), c.Originals...)
		}
	}
	if pl.objective, err = latestUserObjective(all); err != nil {
		return nil, false
	}

	// archiveCompactedMessages.
	var texts []string
	for _, m := range pl.toCompact {
		o, _ := jsonx.AsObject(m)
		if o == nil {
			return nil, false
		}
		switch ct := o.Val("content").(type) {
		case string:
			texts = append(texts, ct)
		case []any:
			for _, part := range ct {
				p, ok := jsonx.AsObject(part)
				if !ok || p.Val("type") != "text" {
					if part == nil {
						return nil, false
					}
					continue
				}
				switch t := p.Val("text").(type) {
				case nil:
					texts = append(texts, "")
				case string:
					texts = append(texts, t)
				default:
					return nil, false
				}
			}
		}
	}
	joined := strings.Join(texts, "\n")
	if pl.previousRefs, ok = compaction.ParseArchiveRefs(joined); !ok {
		return nil, false
	}
	if a.archive.Enabled {
		if pl.archiveBody, err = compaction.RenderModelArchive(archived); err != nil {
			return nil, false
		}
	}

	// The summary's input.
	prev, rest, err := extractPreviousSummary(pl.toCompact, firstTextOfModelMessage)
	if err != nil {
		return nil, false
	}
	if prev != "" {
		prev = compaction.StripArchiveBlocks(prev)
	}
	pl.previousSummary = prev
	if pl.formatted, err = formatModelMessagesForSummary(rest, summaryInputTokenBudget(pl.target, prev)); err != nil {
		return nil, false
	}
	if pl.fullFormatted, err = formatModelMessagesForSummary(rest, 0); err != nil {
		return nil, false
	}
	pl.active = compaction.LoadActiveWorkState(compaction.ThreadsRoot(a.archive.Root), a.threadID)
	if prev == "" || jsonx.TrimJS(pl.formatted) != "" {
		req, ok := compaction.SummarizationRequest(pl.active.WithPersisted(pl.formatted), prev)
		if !ok {
			return nil, false
		}
		req.Source = pl.active.WithPersisted(pl.fullFormatted)
		pl.request = &req
	}

	// The rows persistCompactionResult would mark (only used when the
	// compaction is not live-only, but read up front all the same): those
	// of the turns this split leaves out.
	var ui []any
	if len(a.uiMessages) > 0 {
		uv, err := jsonx.Parse(a.uiMessages)
		if err != nil {
			return nil, false
		}
		if ui, ok = uv.([]any); !ok {
			return nil, false
		}
	}
	uiKeep, err := rowsKeepIndex(ui, all, keepStart, a.turnHistoryModelCount)
	if err != nil {
		return nil, false
	}
	pl.persistIDs = make([]string, 0, uiKeep)
	for _, m := range ui[:uiKeep] {
		o, _ := jsonx.AsObject(m)
		id, ok := o.Val("id").(string)
		if !ok {
			return nil, false
		}
		pl.persistIDs = append(pl.persistIDs, id)
	}
	return pl, true
}

// applyInGo compacts the step in Go (see the file comment). handled false:
// nothing was done and the caller goes on to Node's path.
func (c *midTurnCompaction) applyInGo(ctx context.Context, o ai.PrepareStepOptions, in nodebridge.TurnCompactInput, messages, tools []ai.ModelMessage,
	v gateVerdict, overhead float64, remember bool, heartbeat func()) ([]ai.ModelMessage, []string, bool) {
	// A Node-less turn has no fallback when only the full projection
	// (e.g. a tool handoff) established that the step needs compaction.
	if c.apply == nil || c.summarize == nil || (!v.known && !c.nodeLess) || !v.compact {
		return nil, nil, false
	}
	// A summary Go cannot request identically, or no request needed:
	// both are fine; a request Go could not build was refused in plan.
	pl, ok := c.plan(messages, tools, v, overhead)
	if !ok {
		return nil, nil, false
	}
	a := c.apply
	releaseCompact, _, waitErr := AcquireThreadCompaction(ctx, a.threadID)
	if waitErr != nil {
		return nil, nil, true
	}
	defer releaseCompact()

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

	if remember && !c.nodeLess {
		// prepareStepCompaction's rememberFixedOverhead: with usage and no
		// messages, Node remembers the overhead and answers need-messages
		// (its trigger is Go's).
		rin := in
		rin.Quiet, rin.RememberOverhead, rin.Messages = true, true, nil
		resp, err := c.call(ctx, rin)
		if err != nil {
			log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: compaction bridge call failed: %v", c.turnID, o.StepNumber, err)
			return nil, nil, true
		}
		c.mu.Lock()
		c.state = resp.State
		r := overhead
		c.rememberedOverhead = &r
		c.mu.Unlock()
		if resp.Kind != "need-messages" {
			log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: Node answered %s where Go compacts; following Node", c.turnID, o.StepNumber, resp.Kind)
			return nil, nil, true
		}
	}

	cw := c.gate.contextWindow
	f := jsonx.FormatNumber
	log.Printf("[AutoCompact:prepareStep] Step %d: current=%s (heuristic %s), previous=%s, wire/estimate=%s, trigger=%s, contextWindow=%s, outputReserve=%s; initiating compaction...",
		o.StepNumber, f(v.current), f(pl.rawEstimate), f(v.measured), strconv.FormatFloat(pl.ratio, 'f', 2, 64), f(v.trigger), f(cw), f(c.gate.reserve()))
	// The gauge shows the previous request as measured; the trigger also
	// prices the tool results that step returned. Those go along as
	// pendingTokens, so the popover can say why it compacts below the line
	// (Discord: tangcuyu), without passing an estimate off as the size.
	if cu, ok := pendingContextUsage(a.threadID, v.measured, v.current, cw); ok {
		c.broadcast("context_usage_update", cu)
	}
	c.broadcast("context_compaction_started", jsjson.Obj("threadId", a.threadID, "messageCount", len(pl.all), "duringMultiTurn", true))

	progress := func(stage, msg string) { log.Printf("[AutoCompact:prepareStep] %s: %s", stage, msg) }
	progress("preparing", "Preparing messages for summarization...")
	if pl.cleared != "" {
		progress("preparing", "Clearing old tool outputs in the kept messages (~"+strconv.Itoa(pl.clearedSaved)+" tokens)")
	}
	refs := pl.previousRefs
	if a.archive.Enabled {
		if ref := compaction.WriteArchive(a.archive.Root, a.threadID, pl.archiveBody, pl.previousRefs); ref != nil {
			refs = append(append([]compaction.ArchiveRef(nil), pl.previousRefs...), *ref)
		}
	}

	estimate := func(m any) (int, error) { return estimateModelMessageTokens(m, c.gate.wireSafe) }
	build := func(summary string) ([]any, int, int, error) {
		list := make([]any, 0, len(pl.toKeep)+2)
		list = append(list, summaryModelMessage(summary), continuationModelMessage(pl.objective, summary))
		list = append(list, pl.toKeep...)
		return fitToolResultImages(list, pl.target, estimate)
	}
	var (
		summary  string
		fitted   []any
		compactT int
	)
	failure := ""
	if pl.request == nil {
		summary = pl.previousSummary
	} else {
		// The call ends with the turn (Node's runs on): a stopped one kept
		// "Compacting…" up for as long as the summary took, and the next
		// message waited on the thread's compaction lock (Discord: tangcuyu).
		text, err := c.summarize(ctx, *pl.request)
		if err != nil && ctx.Err() != nil {
			c.stopCompaction(a.threadID, pl.totalTokens)
			return nil, nil, true
		}
		if err != nil {
			log.Printf("[AutoCompact:prepareStep] go turn %s: summary call failed: %v", c.turnID, err)
			failure = err.Error()
			if failure == "" {
				failure = "summary call failed"
			}
		}
		summary = text
	}
	if failure == "" && jsonx.TrimJS(summary) == "" {
		failure = "Generated summary is empty"
	}
	if failure == "" {
		trim, err := modelCheckpointTrimmer(pl.toKeep, refs, pl.objective, pl.originalTokenCount, pl.target, estimate)
		if err != nil {
			failure = "estimate"
		} else {
			summary = checkpointShape(summary, pl.previousSummary, pl.fullFormatted)
			summary = pl.active.CompleteWithTrim(summary, pl.previousSummary, pl.fullFormatted, trim)
			summary = compaction.WithArchiveBlock(summary, refs)
			list, omitted, total, err := build(summary)
			if err != nil {
				failure = "estimate"
			} else {
				fitted, compactT = list, total
				images := ""
				if omitted > 0 {
					images = " and omitted " + strconv.Itoa(omitted) + " oversized inline image(s)"
				}
				progress("completed", "Compacted "+strconv.Itoa(len(pl.toCompact))+" messages"+images)
			}
		}
	}
	if failure != "" {
		log.Printf("[ContextCompactor] ModelMessage compaction failed: %s", failure)
		progress("error", "AI summary failed; applying deterministic safety fallback: "+failure)
		summary = compaction.WithArchiveBlock(pl.active.Notice(compactionFallbackSummary, pl.previousSummary), refs)
		list, _, total, err := build(summary)
		if err != nil || total >= pl.originalTokenCount {
			// compactModelMessages returns null: Node answers none, and
			// closes the context_compaction_started above (Discord: tangcuyu).
			c.abandonCompaction(a.threadID, o.StepNumber, pl.totalTokens)
			return nil, nil, true
		}
		fitted, compactT = list, total
	}

	log.Printf("[AutoCompact:prepareStep] Compacted %d messages", len(pl.toCompact))
	stale := thinkingSignaturesOf(fitted)
	originalTokens := math.Max(pl.totalTokens, float64(pl.originalTokenCount))
	compactedTokens := float64(compactT)
	step := float64(o.StepNumber)

	c.mu.Lock()
	c.state.LastCompactionStep = &step
	c.state.AllowOneExtraStep = true
	c.state.VerifyAfterCompaction = true
	c.state.Suspended = false
	c.state.SuspendedAtTokens = 0
	split := pl.splitWithinTurn || c.state.RewroteModelList || len(pl.toCompact) >= a.turnHistoryModelCount
	c.state.RewroteModelList = true
	var live *jsonx.Object
	if split {
		keepFrom := max(0, c.state.TurnStepsBeforeThisCall+in.StepCount-keptAssistantStepCount(fitted))
		live = jsonx.NewRecord(6)
		live.Set("summary", summary)
		live.Set("originalTokens", originalTokens)
		live.Set("compactedTokens", compactedTokens)
		live.Set("compactedCount", float64(len(pl.toCompact)))
		live.Set("anchorToolCallId", firstToolCallIDOfKeptTail(fitted))
		live.Set("keepFromStep", float64(keepFrom))
		// An earlier compaction of this turn may have cleared tool outputs
		// this one kept as they were.
		if through := pl.cleared; through != "" {
			live.Set(compaction.ToolOutputsClearedKey, through)
		} else if through := previousClearedThrough(c.state.LiveCompaction); through != "" {
			live.Set(compaction.ToolOutputsClearedKey, through)
		}
		c.state.LiveCompaction = json.RawMessage(jsonx.Marshal(live))
	}
	callIndex := c.state.StreamCallIndex
	st := c.state
	c.mu.Unlock()

	c.broadcast("context_compacted", jsjson.Obj("threadId", a.threadID, "compactedMessageCount", len(pl.toCompact),
		"originalTokens", originalTokens, "compactedTokens", compactedTokens, "success", true, "duringMultiTurn", true))
	usagePercent := 0.0
	if cw > 0 {
		usagePercent = jsRound(compactedTokens/cw*100*10) / 10
	}
	c.broadcast("context_usage_update", jsjson.Obj("threadId", a.threadID, "usagePercent", usagePercent, "totalTokens", compactedTokens, "contextWindow", cw))

	apply := &nodebridge.TurnCompactApply{StaleSignatures: stale}
	if apply.StaleSignatures == nil {
		apply.StaleSignatures = []string{}
	}
	if split {
		anchor := "no tool call"
		if id, ok := live.Val("anchorToolCallId").(string); ok {
			anchor = id
		}
		log.Printf("[AutoCompact:prepareStep] Active-turn compaction is live-only (call %d, kept tail anchored at %s, step %s); persisting at turn end",
			callIndex, anchor, f(live.Val("keepFromStep").(float64)))
	} else {
		apply.Persist = &nodebridge.TurnCompactPersist{Summary: summary, CompactedMessageIDs: pl.persistIDs,
			OriginalTokenCount: originalTokens, CompactedTokenCount: compactedTokens, ToolOutputsClearedThrough: pl.cleared}
	}
	if c.nodeLess {
		// applyStepCompaction's ledger half is Go's; a live-only compaction
		// is persisted at the turn's end (persistLiveCompaction), while a
		// non-live compaction of earlier turns is persisted here directly.
		goThinkingLedger.invalidate(apply.StaleSignatures)
		if apply.Persist != nil && len(apply.Persist.CompactedMessageIDs) == 0 {
			log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: gap: %d message(s) were summarised but no row stands for them; the next turn reads them again",
				c.turnID, o.StepNumber, len(pl.toCompact))
		}
		if apply.Persist != nil && len(apply.Persist.CompactedMessageIDs) > 0 {
			if a.persist != nil {
				a.persist(ctx, apply.Persist)
			} else {
				log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: gap: the Node-less turn's compaction of %d earlier message(s) is not persisted (no Go persistence wired)",
					c.turnID, o.StepNumber, len(apply.Persist.CompactedMessageIDs))
			}
		}
	} else {
		// Node's ledger and rows follow the broadcasts above, as in its own order.
		if err := a.threads.Fence(ctx); err != nil {
			log.Printf("[turns] fence: %v", err)
		}
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bridgeCallTimeout)
		_, err := c.bridge.TurnCompact(bctx, nodebridge.TurnCompactRequest{TurnID: c.turnID, State: st, Apply: apply})
		cancel()
		if err != nil {
			log.Printf("[AutoCompact:prepareStep] go turn %s: step %d: compaction apply call failed: %v", c.turnID, o.StepNumber, err)
		}
	}

	var out []ai.ModelMessage
	if err := json.Unmarshal(jsonx.Marshal(fitted), &out); err != nil {
		log.Printf("[AutoCompact:prepareStep] go turn %s: bad compacted messages: %v", c.turnID, err)
		return nil, nil, true
	}
	if a.strip != nil {
		out = a.strip(out)
	}
	return out, stale, true
}

// persistMidTurnCompaction is Node's applyStepCompaction persist half for a
// Node-less Go turn: marks the compacted earlier active-path rows and appends
// the compaction indicator (carrying liveTurnMessageId when the streaming
// bubble is on the active path) in one SQLite transaction, then runs
// post-commit indexing and broadcasts via PresendPersisted.
func (t *turn) persistMidTurnCompaction(ctx context.Context, persist *nodebridge.TurnCompactPersist) {
	if persist == nil || len(persist.CompactedMessageIDs) == 0 {
		return
	}
	if t.r == nil || t.r.DB == nil || t.r.DB() == nil || t.r.PersistCompaction == nil {
		log.Printf("[AutoCompact:prepareStep] go turn %s: gap: cannot persist Node-less compaction of %d earlier message(s) (no DB or PersistCompaction wired)",
			t.p.TurnID, len(persist.CompactedMessageIDs))
		return
	}
	threadID := t.p.ThreadID
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bridgeCallTimeout)
	defer cancel()
	rows, liveBubbleID, err := activePathPersistRows(pctx, t.r.DB(), threadID, t.messageStorageID())
	if err != nil {
		log.Printf("[AutoCompact:prepareStep] Failed to persist compaction: active path: %v", err)
		return
	}
	res := &UICompactResult{
		Success:                   true,
		Summary:                   persist.Summary,
		CompactedMessageCount:     len(persist.CompactedMessageIDs),
		CompactedMessageIDs:       persist.CompactedMessageIDs,
		OriginalTokenCount:        int(math.Round(persist.OriginalTokenCount)),
		CompactedTokenCount:       int(math.Round(persist.CompactedTokenCount)),
		ToolOutputsClearedThrough: persist.ToolOutputsClearedThrough,
	}
	w := newCompactionWriteWithLive(threadID, res, persist.OriginalTokenCount, persist.CompactedTokenCount, rows, liveBubbleID)
	clues, err := t.r.persistCompaction(pctx, jsonx.Marshal(w.body))
	if err != nil {
		log.Printf("[AutoCompact:prepareStep] Failed to persist compaction: %v", err)
		return
	}
	if t.r.PresendPersisted != nil {
		t.r.PresendPersisted(pctx, threadID, w.rowID, w.dbIDs, clues)
	} else {
		log.Printf("[AutoCompact:prepareStep] go turn %s: gap: no broadcasts for the Node-less turn's compaction", t.p.TurnID)
	}
	log.Printf("[AutoCompact:prepareStep] Persisted compaction: %d messages marked", len(persist.CompactedMessageIDs))
}

// activePathPersistRows reads the thread's active-path row IDs (in path order,
// matching getActivePathMessages for presendMarks / planCompactionMarks) and
// checks whether bubbleID is the live streaming reply currently on the active
// path (Node's liveBubbleOnPath).
func activePathPersistRows(ctx context.Context, db *sql.DB, threadID, bubbleID string) (rows []any, liveTurnMessageID string, err error) {
	var metaRaw sql.NullString
	if err = db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&metaRaw); err != nil {
		return nil, "", err
	}
	var pathIDs []string
	hasActivePath := false
	if metaRaw.Valid && metaRaw.String != "" {
		if v, perr := jsonx.Parse([]byte(metaRaw.String)); perr == nil {
			if meta, ok := jsonx.AsObject(v); ok {
				if arr, ok := meta.Val("activePath").([]any); ok {
					hasActivePath = true
					pathIDs = make([]string, 0, len(arr))
					for _, x := range arr {
						if s, ok := x.(string); ok {
							pathIDs = append(pathIDs, s)
						}
					}
				}
			}
		}
	}

	qrows, err := db.QueryContext(ctx, `SELECT id, parent_tool_call_id FROM chat_messages WHERE thread_id = ? ORDER BY timestamp ASC`, threadID)
	if err != nil {
		return nil, "", err
	}
	defer qrows.Close()
	exists := map[string]bool{}
	var fallbackIDs []string
	for qrows.Next() {
		var id string
		var parentToolCallID sql.NullString
		if err = qrows.Scan(&id, &parentToolCallID); err != nil {
			return nil, "", err
		}
		exists[id] = true
		if !parentToolCallID.Valid || parentToolCallID.String == "" {
			fallbackIDs = append(fallbackIDs, id)
		}
	}
	if err = qrows.Err(); err != nil {
		return nil, "", err
	}

	var rowIDs []string
	if hasActivePath {
		rowIDs = make([]string, 0, len(pathIDs))
		for _, id := range pathIDs {
			if exists[id] {
				rowIDs = append(rowIDs, id)
			}
		}
	} else {
		rowIDs = fallbackIDs
	}

	if bubbleID != "" && exists[bubbleID] {
		if !hasActivePath || slices.Contains(rowIDs, bubbleID) {
			liveTurnMessageID = bubbleID
		}
	}

	rows = make([]any, len(rowIDs))
	for i, id := range rowIDs {
		o := jsonx.NewObject()
		o.Set("id", id)
		rows[i] = o
	}
	return rows, liveTurnMessageID, nil
}

func (c *midTurnCompaction) broadcast(typ string, data any) {
	ctx, cancel := context.WithTimeout(context.Background(), broadcastTimeout)
	defer cancel()
	if err := c.apply.threads.Broadcast(ctx, typ, data, nil); err != nil {
		log.Printf("[turns] turn %s: %s broadcast: %v", c.turnID, typ, err)
	}
}

// reserve is prepareStepCompaction's outputReserve.
func (g *compactGate) reserve() float64 {
	limit := float64(outputTokenMax)
	if g.outputLimit != nil {
		limit = *g.outputLimit
	}
	return math.Min(limit, outputTokenMax)
}

// previousClearedThrough is state.liveCompaction?.toolOutputsClearedThrough.
func previousClearedThrough(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return ""
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return ""
	}
	s, _ := o.Val(compaction.ToolOutputsClearedKey).(string)
	return s
}

// abandonCompaction is prepareStepCompaction's end when nothing was applied
// after context_compaction_started went out: the context_compacted that
// closes it (or every client keeps "Compacting…" up while the turn runs on,
// and Node keeps the thread in its compacting list), and the usual gap before
// the next try, each of which is another summary call (Discord: tangcuyu).
func (c *midTurnCompaction) abandonCompaction(threadID string, stepNumber int, totalTokens float64) {
	step := float64(stepNumber)
	c.mu.Lock()
	c.state.LastCompactionStep = &step
	c.state.VerifyAfterCompaction = false
	c.state.Suspended = true
	c.state.SuspendedAtTokens = totalTokens
	c.mu.Unlock()
	if threadID != "" {
		turnprep.RecordPresendStateWithBaseline(threadID, 0, false, "suspended", totalTokens)
	}
	if c.onThrash != nil {
		c.onThrash("suspended", totalTokens)
	}
	log.Printf("[AutoCompact:prepareStep] Step %d: compaction failed or produced no reduction — suspending mid-turn auto-compaction for thread %s", stepNumber, threadID)
	c.closeUnapplied(threadID, totalTokens)
}

// stopCompaction ends a compaction whose turn was stopped. Nothing failed,
// so the thread's auto-compaction stays on for the next message.
func (c *midTurnCompaction) stopCompaction(threadID string, totalTokens float64) {
	log.Printf("[AutoCompact:prepareStep] go turn %s: compaction stopped with its turn", c.turnID)
	c.closeUnapplied(threadID, totalTokens)
}

func (c *midTurnCompaction) closeUnapplied(threadID string, totalTokens float64) {
	c.broadcast("context_compacted", jsjson.Obj("threadId", threadID, "compactedMessageCount", 0,
		"originalTokens", totalTokens, "compactedTokens", totalTokens, "success", false, "duringMultiTurn", true))
}
