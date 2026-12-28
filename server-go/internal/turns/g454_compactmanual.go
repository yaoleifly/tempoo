package turns

// G454: POST /api/threads/:id/compact (compactThread, electron/server.ts)
// in Go while the Node child is idle. The route's checks and inputs are
// the server's (the effective messages, the summary model, the window,
// the thread's fixed overhead and wire ratio); from its
// context_compaction_started broadcast on it is this: the compactContext
// call C6 already makes in Go, the counts on the wire scale, the
// usage-anchored "before", persistCompactionResult and its broadcasts,
// context_compacted and context_usage_update, and the answer.

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// ManualCompactInput is compactThread's inputs past its checks.
type ManualCompactInput struct {
	Messages       []any   // buildEffectiveMessages(dbMessages)
	Rows           []any   // dbMessages as threadshttp.PresendRows reads them
	Window         float64 // the conversation model's effective window
	Fixed          float64 // fixedOverheadFor(threadId)
	Ratio          float64 // wireRatioFor(threadId)
	Threshold      float64 // autoCompactSettings.threshold (0 = default 80)
	KeepConfigured float64 // autoCompactSettings.keepRecentMessages || 4
	Summary        TurnStartSummaryModel
	Archive        nodebridge.CompactionArchive
}

// ManualCompact is a planned manual compaction.
type ManualCompact struct {
	r        *Runner
	threadID string
	in       ManualCompactInput
	plan     *uiPlan
	sum      uiSummarizer
}

// PlanManualCompact plans compactThread's compaction, or says why it stays
// Node's (a fixed phrase).
func (r *Runner) PlanManualCompact(threadID string, in ManualCompactInput) (*ManualCompact, string) {
	switch {
	case !CompactManualEnabled():
		return nil, "compact: Go compaction off"
	case r.Threads == nil || r.PersistCompaction == nil || r.PresendPersisted == nil || r.DB == nil || r.DB() == nil:
		return nil, "compact: no Go write"
	}
	keep, err := compactableKeepTurns(in.Messages, in.KeepConfigured)
	if err != nil {
		return nil, "compact: messages"
	}
	ti := &TurnStartInput{
		TargetTokenLimit: compactionTargetTokenLimitWithThreshold(in.Window, in.Fixed, in.Ratio, in.Threshold), KeepRecentMessages: keep,
		Summary: in.Summary, Archive: in.Archive,
	}
	ui, sum, ok := r.planCompactFrom(threadID, ti, in.Messages, "[ManualCompact]")
	if !ok {
		return nil, "compact: summary model not Go's"
	}
	plan, err := planUICompaction(ui)
	if err != nil {
		return nil, "compact: plan"
	}
	return &ManualCompact{r: r, threadID: threadID, in: in, plan: plan, sum: sum}, ""
}

// Run is compactThread from its compaction_started broadcast on: the
// status and the answer.
func (m *ManualCompact) Run(ctx context.Context) (int, *jsonx.Object) {
	threadID, in := m.threadID, m.in
	broadcast := func(typ string, o *jsonx.Object) {
		if err := m.r.Threads.Broadcast(ctx, typ, broadcastData(o), nil); err != nil {
			log.Printf("[ManualCompact] thread %s: %s: %v", threadID, typ, err)
		}
	}
	compacted := func(orig, comp float64, count int, success bool) {
		o := jsonx.NewObject()
		o.Set("threadId", threadID)
		o.Set("originalTokens", orig)
		o.Set("compactedTokens", comp)
		o.Set("compactedMessageCount", count)
		o.Set("success", success)
		broadcast("context_compacted", o)
	}
	started := jsonx.NewObject()
	started.Set("threadId", threadID)
	started.Set("messageCount", len(in.Rows))
	broadcast("context_compaction_started", started)

	res := m.plan.run(ctx, m.sum)
	if res == nil {
		compacted(0, 0, 0, false)
		return http.StatusInternalServerError, manualFailure("Failed to compact thread")
	}
	// The wire scale (what the gauge shows): estimates + the fixed overhead.
	orig := jsRound((float64(res.OriginalTokenCount) + in.Fixed) * in.Ratio)
	comp := jsRound((float64(res.CompactedTokenCount) + in.Fixed) * in.Ratio)
	if res.Success && res.CompactedMessageCount == 0 {
		compacted(orig, orig, 0, false)
		return http.StatusOK, NothingToCompact()
	}
	if res.CompactedMessageCount > 0 {
		orig = manualOriginal(orig, in.Rows)
	} else {
		comp = orig
	}
	if res.Success && res.CompactedMessageCount > 0 {
		w := newCompactionWrite(threadID, res, orig, comp, in.Rows)
		clues, err := m.r.persistCompaction(ctx, jsonx.Marshal(w.body))
		if err != nil {
			log.Printf("[ManualCompact] thread %s: persist: %v", threadID, err)
			compacted(0, 0, 0, false)
			return http.StatusInternalServerError, manualFailure(err.Error())
		}
		m.r.PresendPersisted(ctx, threadID, w.rowID, w.dbIDs, clues)
		log.Printf("[Compaction] Persisted: %d messages marked, indicator added. Tokens: %v -> %v", res.CompactedMessageCount, orig, comp)
	}
	compacted(orig, comp, res.CompactedMessageCount, res.Success)
	pct := 0.0
	if in.Window > 0 {
		pct = comp / in.Window * 100
	}
	usage := jsonx.NewObject()
	usage.Set("threadId", threadID)
	usage.Set("usagePercent", jsRound(pct*10)/10)
	usage.Set("totalTokens", comp)
	usage.Set("contextWindow", in.Window)
	broadcast("context_usage_update", usage)
	if res.Success {
		turnprep.RecordPresendState(threadID, 0, false, "delete")
	}
	out := jsonx.NewObject()
	out.Set("success", res.Success)
	out.Set("compactedCount", res.CompactedMessageCount)
	out.Set("savedTokens", orig-comp)
	if res.Error != "" {
		out.Set("error", res.Error)
	}
	return http.StatusOK, out
}

// ManualCompactTimeout bounds a manual compaction Go runs (Node's has none;
// the summary calls carry their own).
const ManualCompactTimeout = 15 * time.Minute

// manualOriginal is compactThread's "before" with something folded: the
// last assistant row's usage (inputTokens + (outputTokens ?? 0)) when it
// has inputTokens, else the estimate.
func manualOriginal(est float64, rows []any) float64 {
	for i := len(rows) - 1; i >= 0; i-- {
		row, _ := jsonx.AsObject(rows[i])
		if row == nil || row.Val("role") != "assistant" {
			continue
		}
		meta, _ := jsonx.AsObject(row.Val("metadata"))
		var usage *jsonx.Object
		if meta != nil {
			usage, _ = jsonx.AsObject(meta.Val("usage"))
		}
		if usage == nil {
			continue
		}
		in, _ := usage.Val("inputTokens").(float64)
		if in == 0 {
			continue
		}
		if held, _ := usage.Val("contextTokens").(float64); held > 0 {
			return held
		}
		out, _ := usage.Val("outputTokens").(float64)
		return in + out
	}
	return est
}

// NothingToCompact is compactThread's answer when nothing was folded (or
// fewer than two effective messages).
func NothingToCompact() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("success", false)
	o.Set("compactedCount", 0)
	o.Set("savedTokens", 0)
	o.Set("code", "nothing_to_compact")
	o.Set("error", "Nothing to compact")
	return o
}

func manualFailure(msg string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("success", false)
	o.Set("error", msg)
	return o
}
