package turns

// go-bridge(turnpresend), request build R7a: prepareTurnRequest's pre-send
// compaction in the runner. Node's prepare hands a Go-driven turn whose
// history (R4) and system prompt tail (R5) are Go's the decision's inputs
// (presendInGo: the active path's rows, the overheads, the window and the
// wire ratio and thrash phase from Node's tables), the summary model Go
// builds and the archive; the messages are the history's (HistoryInGo).
// Before the history is converted the runner decides
// (DecideTurnStartCompaction), compacts (the C5 plan and its emergency
// fallback), persists the marks and the indicator in one transaction
// (threadshttp.PersistCompactionBody) and sends what Node sends, in Node's
// order: context_compaction_started, the rows' broadcasts (Node's, pushed:
// they are enriched there), context_compacted, then the isGenerating/model
// write and its thread_generating. The state Node keeps in memory rides
// back on the turn's first frame to Node (Presend: a row op, a trace, the
// history conversion or the finish), as R5's systemHash rides on the step
// trace: Node's tables stay the only place it is read, and it costs no call.
//
// Anything the runner would not do the same before a side effect (a value
// the decision reads differently, a summary model it cannot build) hands
// the whole block to Node (pushed call "presend", op "node"), which runs
// its own and answers the messages it left.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// PresendCompactInRunnerEnv tells the Node child the runner compacts before the send.
const PresendCompactInRunnerEnv = "ALMA_GO_TURN_PRESEND_COMPACT_IN_RUNNER"

// PresendReadEnv (G215) tells the Node child the runner also compacts a
// history that replays Read results: the decision, the compaction and the
// conversion after it read such a history as Node's do. Kill switch
// ALMA_NODE_TURN_PRESEND_READ=1.
const PresendReadEnv = "ALMA_GO_TURN_PRESEND_READ"

// PresendCompactInRunnerEnabled: R7a's kill switch is
// ALMA_NODE_GEN_PRESEND_COMPACT=1 (and ALMA_NODE_GEN_OWNER /
// ALMA_NODE_GEN_REGISTRY, which keep the whole generation Node's).
func PresendCompactInRunnerEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_PRESEND_COMPACT") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// PresendCompactInRunnerChildEnv sets PresendCompactInRunnerEnv=1 when Go
// streams turns and R7a is on, and PresendReadEnv=1 with it unless G215 is
// off.
func PresendCompactInRunnerChildEnv(env []string, goTurns bool) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, PresendCompactInRunnerEnv+"=") && !strings.HasPrefix(kv, PresendReadEnv+"=") {
			out = append(out, kv)
		}
	}
	if goTurns && PresendCompactInRunnerEnabled() {
		out = append(out, PresendCompactInRunnerEnv+"=1")
		if os.Getenv("ALMA_NODE_TURN_PRESEND_READ") != "1" {
			out = append(out, PresendReadEnv+"=1")
		}
	}
	return out
}

// presendWire is prepare's presendInGo.
type presendWire struct {
	// Decide is decideTurnStartCompaction's input but its messages.
	Decide  json.RawMessage              `json:"decide"`
	Summary TurnStartSummaryModel        `json:"summary"`
	Archive nodebridge.CompactionArchive `json:"archive"`
	// Model is the turn's model string (updateThread's model).
	Model string `json:"model"`
}

// keepSummaryModel keeps presendInGo's summary model for the turn's mid-turn
// compaction (nodeLessSummarizer).
func (t *turn) keepSummaryModel(raw json.RawMessage) {
	var w presendWire
	if json.Unmarshal(raw, &w) == nil && w.Summary.ProviderID != "" {
		t.summaryModel = &w.Summary
		t.keepRecoveryPrep(&w)
	}
}

// errPresendNode: the block is Node's (nothing was sent or written).
var errPresendNode = errors.New("presend: Node's")

// presend runs the pre-send compaction of a turn that left it to Go.
func (t *turn) presend() error {
	p := t.p
	raw := p.PresendInGo
	p.PresendInGo = nil
	t.keepSummaryModel(raw)
	if t.isAborted() {
		// Stopped during prepare: the stop already wrote the thread idle,
		// which prepare's isGenerating write (Node's, made before the stop)
		// never outlives. Nothing to compact for a turn that sends nothing.
		log.Printf("[turns] go turn %s: pre-send compaction skipped (stopped during prepare)", p.TurnID)
		return nil
	}
	err := t.presendInGo(raw)
	if !errors.Is(err, errPresendNode) {
		return err
	}
	if t.nodeLess() {
		// Node never prepared a Node-less turn and may be idle/disconnected, so
		// presendInNode would fail with "wshub: upstream is not connected" or
		// "unknown turn" (Discord: 南京最清纯).
		log.Printf("[turns] go turn %s: skipping Node pre-send compaction for Node-less turn (%v)", p.TurnID, err)
		return nil
	}
	log.Printf("[turns] go turn %s: pre-send compaction in Node (%v)", p.TurnID, err)
	return t.presendInNode()
}

func (t *turn) presendInGo(raw json.RawMessage) error {
	p := t.p
	if len(p.HistoryInGo) == 0 || t.r.DB == nil || t.r.DB() == nil || t.r.Threads == nil || (!t.nodeLess() && t.r.PushCall == nil) {
		return errPresendNode
	}
	releaseCompact, waited, waitErr := AcquireThreadCompaction(t.ctx, p.ThreadID)
	if waitErr != nil {
		return waitErr
	}
	defer releaseCompact()
	if waited {
		// Another compaction ran while we waited, so the pre-wait history/rows
		// snapshot is stale; re-run through Node which reads fresh DB rows.
		log.Printf("[AutoCompact] thread %s: waited for in-flight compaction; refreshing history", p.ThreadID)
		return errPresendNode
	}
	var w presendWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return errPresendNode
	}
	hv, err := jsonx.Parse(p.HistoryInGo)
	if err != nil {
		return errPresendNode
	}
	hist, ok := jsonx.AsObject(hv)
	if !ok {
		return errPresendNode
	}
	msgs, ok := hist.Val("messages").([]any)
	if !ok {
		return errPresendNode
	}
	dv, err := jsonx.Parse(w.Decide)
	if err != nil {
		return errPresendNode
	}
	in, ok := jsonx.AsObject(dv)
	if !ok {
		return errPresendNode
	}
	in.Set("messages", msgs)
	d, err := DecideTurnStartCompaction(in)
	if err != nil {
		return errPresendNode
	}
	// The same line as ServeCompactDecide's (C7's count of Go decisions).
	log.Printf("[compactdecide] turn-start compaction decided in Go: %v", d.ShouldCompact)
	threadID := p.ThreadID
	var plan *uiPlanRun
	if d.ShouldCompact {
		// Planned before anything is sent: a plan Go cannot make is Node's whole block.
		if plan, err = t.r.planPresend(threadID, in, msgs, d.WireRatio, &w); err != nil {
			return errPresendNode
		}
	}
	for _, l := range d.Logs {
		log.Print(l.text)
	}
	state := jsonx.NewObject()
	state.Set("wireRatio", d.WireRatio)
	state.Set("rememberWireRatio", d.RememberWireRatio)
	thrashAfter := d.Thrash
	thrashSuspendedAt := d.ThrashSuspendedAtTokens
	state.Set("thrash", thrashAfter)
	if thrashAfter == "suspended" && thrashSuspendedAt > 0 {
		state.Set("thrashSuspendedAtTokens", thrashSuspendedAt)
	}
	ctx := t.ctx
	var compacted []any
	if d.ShouldCompact {
		log.Printf("[AutoCompact] Context overflow detected, initiating compaction...")
		started := jsonx.NewObject()
		started.Set("threadId", threadID)
		started.Set("messageCount", len(msgs))
		if err := t.r.Threads.Broadcast(ctx, "context_compaction_started", broadcastData(started), nil); err != nil {
			return err
		}
		// Every way out from here closes it, or the clients keep
		// "Compacting…" up (Discord: tangcuyu).
		closed := false
		closeCompaction := func(orig, comp float64, count int, success bool) error {
			closed = true
			done := jsonx.NewObject()
			done.Set("threadId", threadID)
			done.Set("originalTokens", orig)
			done.Set("compactedTokens", comp)
			done.Set("compactedMessageCount", count)
			done.Set("success", success)
			bctx, cancel := pastStop(ctx)
			defer cancel()
			return t.r.Threads.Broadcast(bctx, "context_compacted", broadcastData(done), nil)
		}
		defer func() {
			if !closed {
				_ = closeCompaction(0, 0, 0, false)
			}
		}()
		res := plan.plan.run(ctx, plan.sum)
		if ctx.Err() != nil && !res.Success {
			// Stopped: the summary failed because the user ended the turn,
			// which says nothing about the next one. The thread's
			// auto-compaction stays on.
			log.Printf("[AutoCompact] Compaction stopped with its turn (thread %s)", threadID)
			return ctx.Err()
		}
		res = turnStartOutcome(res, plan.fallback)
		if res != nil && res.Success && res.CompactedMessageCount > 0 {
			if compacted, err = rebuildCompacted(msgs, res); err != nil {
				return err
			}
		} else if res != nil && !res.Success {
			log.Printf("[AutoCompact] Compaction returned unsuccessful: %s", orUnknown(res.Error))
		}
		orig, comp, count, success := 0.0, 0.0, 0, false
		failedOrig := 0.0
		persisted := false
		if res != nil && res.CompactedMessageCount > 0 && res.Success {
			rows, _ := in.Val("rows").([]any)
			orig = presendOriginalTokens(float64(res.OriginalTokenCount), rows)
			if orig-float64(res.CompactedTokenCount) > 0 {
				// A summary that made it before a stop is kept.
				pctx, cancel := pastStop(ctx)
				err := t.presendPersist(pctx, threadID, res, orig, rows)
				cancel()
				if err != nil {
					return err
				}
				state.Set("signatures", uiThinkingSignatures(compacted))
				persisted = true
			} else {
				failedOrig = orig
				res, orig, compacted = nil, 0, nil
				log.Printf("[AutoCompact] Skipping persistence for ineffective compaction")
			}
		}
		if persisted {
			// Arm post-compaction verification so the next turn's real usage
			// checks convergence and suspends auto-compact if still over threshold.
			thrashAfter = "verify"
			thrashSuspendedAt = 0
		} else {
			thrashAfter = "suspended"
			thrashSuspendedAt = math.Max(failedOrig, d.EffectiveTokens)
			if res != nil && float64(res.OriginalTokenCount) > thrashSuspendedAt {
				thrashSuspendedAt = float64(res.OriginalTokenCount)
			}
			log.Printf("[AutoCompact] Compaction failed or ineffective — suspending usage-triggered auto-compaction for thread %s", threadID)
		}
		state.Set("thrash", thrashAfter)
		if thrashAfter == "suspended" && thrashSuspendedAt > 0 {
			state.Set("thrashSuspendedAtTokens", thrashSuspendedAt)
		}
		if res != nil {
			if res.CompactedMessageCount == 0 || !res.Success {
				orig = float64(res.OriginalTokenCount)
			} // else: the usage-anchored count persisted with it
			comp, count, success = float64(res.CompactedTokenCount), res.CompactedMessageCount, res.Success
		}
		if err := closeCompaction(orig, comp, count, success); err != nil {
			return err
		}
	}
	if err := t.presendGenerating(ctx, w.Model); err != nil {
		return err
	}
	var sigs []string
	if compacted != nil {
		sigs = uiThinkingSignatures(compacted)
		state.Set("messages", compacted)
		if err := t.presendMessages(hist, compacted, sigs); err != nil {
			return err
		}
	}
	// Node's tables ride on the turn's first frame to Node (a row op, a
	// trace, the history conversion Node makes — which reads the compacted
	// messages — or the finish): nothing in Node reads them before.
	t.setPresendState(json.RawMessage(jsonx.Marshal(state)))
	// G7 4.3 step 3: Node applies this state (applyPresendFromGo); Go's copy follows.
	turnprep.RecordPresendStateWithBaseline(threadID, d.WireRatio, d.RememberWireRatio, thrashAfter, thrashSuspendedAt)
	log.Printf("[turns] go turn %s: pre-send compaction in Go (compact=%v)", p.TurnID, d.ShouldCompact)
	return nil
}

// pastStop is ctx for what a compaction still owes once its turn was
// stopped, which cancelled ctx: the write of a finished summary and the
// context_compacted that closes it.
func pastStop(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), bridgeCallTimeout)
}

// uiPlanRun is a planned compaction: the summary plan, its emergency
// fallback and the summary model.
type uiPlanRun struct {
	plan     *uiPlan
	fallback *uiFallback
	sum      uiSummarizer
}

// planPresend plans prepare's compactContext call: the target from the
// window, the overhead and the wire ratio, the keep from compactableKeepTurns.
func (r *Runner) planPresend(threadID string, in *jsonx.Object, msgs []any, wireRatio float64, w *presendWire) (*uiPlanRun, error) {
	if os.Getenv("ALMA_NODE_COMPACT_TURNSTART") == "1" || os.Getenv("ALMA_NODE_COMPACT") == "1" {
		return nil, errPresendNode
	}
	cw, err := decideNum(in, "contextWindow")
	if err != nil {
		return nil, errPresendNode
	}
	fixed, err := decideNum(in, "fixedOverheadTokens")
	if err != nil {
		return nil, errPresendNode
	}
	threshold, err := decideNum(in, "threshold")
	if err != nil {
		return nil, errPresendNode
	}
	keepCfg, err := decideNum(in, "configuredKeepRecentMessages")
	if err != nil {
		return nil, errPresendNode
	}
	system, err := decideStr(in, "systemPrompt")
	if err != nil {
		return nil, errPresendNode
	}
	keep, err := compactableKeepTurns(msgs, keepCfg)
	if err != nil {
		return nil, errPresendNode
	}
	ti := &TurnStartInput{
		SystemPrompt: system, TargetTokenLimit: compactionTargetTokenLimitWithThreshold(cw, fixed, wireRatio, threshold), KeepRecentMessages: keep,
		Summary: w.Summary, Archive: w.Archive,
	}
	ui, sum, ok := r.planCompactFrom(threadID, ti, msgs, "[AutoCompact]")
	if !ok {
		return nil, errPresendNode
	}
	plan, err := planUICompaction(ui)
	if err != nil {
		return nil, errPresendNode
	}
	fallback, err := planUIFallback(ui, 1)
	if err != nil {
		return nil, errPresendNode
	}
	return &uiPlanRun{plan: plan, fallback: fallback, sum: sum}, nil
}

// compactableKeepTurns is context-compactor's: the configured turns, at
// least one, and never every turn there is.
func compactableKeepTurns(msgs []any, configured float64) (float64, error) {
	turns := 0
	for _, m := range msgs {
		ok, err := isTurnStart(m)
		if err != nil {
			return 0, err
		}
		if ok {
			turns++
		}
	}
	return math.Min(math.Max(configured, 1), math.Max(float64(turns-1), 1)), nil
}

// rebuildCompacted is rebuildGoCompactResult's compactedMessages.
func rebuildCompacted(msgs []any, res *UICompactResult) ([]any, error) {
	out := make([]any, 0, len(res.Head)+len(msgs))
	for _, h := range res.Head {
		v, err := jsonx.Parse(h)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	k := res.Keep
	if k.TurnUser != nil {
		if *k.TurnUser < 0 || *k.TurnUser >= len(msgs) {
			return nil, errors.New("presend: keep index")
		}
		out = append(out, msgs[*k.TurnUser])
	}
	if s := k.Split; s != nil {
		if s.Index < 0 || s.Index >= len(msgs) {
			return nil, errors.New("presend: split index")
		}
		o, ok := jsonx.AsObject(msgs[s.Index])
		if !ok {
			return nil, errors.New("presend: split message")
		}
		parts, _ := o.Val("parts").([]any)
		from := min(max(s.FromPart, 0), len(parts))
		c := o.Clone()
		c.Set("parts", append([]any{}, parts[from:]...))
		out = append(out, c)
	}
	if k.From < 0 || k.From > len(msgs) {
		return nil, errors.New("presend: keep from")
	}
	out = append(out, msgs[k.From:]...)
	if res.ToolOutputsClearedThrough != "" {
		out = clearedMessages(out, res.ToolOutputsClearedThrough)
	}
	return out, nil
}

// clearedMessages is applyToolOutputsCleared over UIMessages.
func clearedMessages(msgs []any, through string) []any {
	parts := make([][]any, len(msgs))
	for i, m := range msgs {
		if o, ok := jsonx.AsObject(m); ok {
			parts[i], _ = o.Val("parts").([]any)
		}
	}
	cleared := compaction.ApplyToolOutputsCleared(parts, through)
	out := append([]any(nil), msgs...)
	for i := range msgs {
		if len(cleared[i]) > 0 && len(parts[i]) > 0 && &cleared[i][0] != &parts[i][0] {
			c, _ := jsonx.AsObject(msgs[i])
			c = c.Clone()
			c.Set("parts", cleared[i])
			out[i] = c
		}
	}
	return out
}

// uiThinkingSignatures is signaturesInUIMessages (turnprep's, which the
// compose shadow reads for the thinking ledger too).
func uiThinkingSignatures(msgs []any) []string { return turnprep.UIThinkingSignatures(msgs) }

// presendOriginalTokens raises the estimate to the last assistant row's
// measured context (its usage), as prepare does before persisting.
func presendOriginalTokens(orig float64, rows []any) float64 {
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
		if usage == nil || !jsonx.Truthy(usage.Val("inputTokens")) {
			continue
		}
		num := func(k string) float64 {
			f, _ := usage.Val(k).(float64)
			return f
		}
		if ct := num("contextTokens"); ct > 0 {
			return math.Max(orig, ct)
		}
		return math.Max(orig, computeTotalContextTokens(num("inputTokens"), num("outputTokens"), num("cachedInputTokens")))
	}
	return orig
}

// presendMarks is compaction-view.ts's planCompactionMarks: whole rows
// (isCompacted), split rows (compactedPartsBefore), and both as the
// indicator's compactedMessageIds.
func presendMarks(threadID string, res *UICompactResult, rows []any) (marks []any, dbIDs []string) {
	uiIDOf := func(id string) string { return strings.Replace(id, threadID+"--", "", 1) }
	whole := map[string]bool{}
	for _, id := range res.CompactedMessageIDs {
		whole[id] = true
	}
	partial := map[string]int{}
	for _, pc := range res.PartialCompactions {
		partial[pc.MessageID] = pc.KeepFromPart
	}
	var ids []string
	for _, r := range rows {
		o, _ := jsonx.AsObject(r)
		id, _ := o.Val("id").(string)
		if o != nil && whole[uiIDOf(id)] {
			ids = append(ids, id)
		}
	}
	var pids []string
	var pfrom []int
	for _, r := range rows {
		o, _ := jsonx.AsObject(r)
		id, _ := o.Val("id").(string)
		if o == nil {
			continue
		}
		if k, ok := partial[uiIDOf(id)]; ok {
			pids = append(pids, id)
			pfrom = append(pfrom, k)
		}
	}
	for _, id := range ids {
		patch := jsonx.NewObject()
		patch.Set("isCompacted", true)
		mark := jsonx.NewObject()
		mark.Set("id", id)
		mark.Set("patch", patch)
		marks = append(marks, mark)
	}
	for i, id := range pids {
		patch := jsonx.NewObject()
		patch.Set("compactedPartsBefore", pfrom[i])
		mark := jsonx.NewObject()
		mark.Set("id", id)
		mark.Set("patch", patch)
		marks = append(marks, mark)
	}
	return marks, append(ids, pids...)
}

// localeNumber is Number.prototype.toLocaleString() (en-US).
func localeNumber(f float64) string {
	neg := f < 0
	if neg {
		f = -f
	}
	r := math.Round(f*1000) / 1000
	ip := math.Floor(r)
	frac := strings.TrimRight(strings.TrimPrefix(strconv.FormatFloat(r-ip, 'f', 3, 64), "0"), "0")
	if frac == "." {
		frac = ""
	}
	s := strconv.FormatFloat(ip, 'f', 0, 64)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String() + frac
	if neg && out != "0" {
		out = "-" + out
	}
	return out
}

// presendPersist is persistCompactionResult: the marks and the indicator
// in one transaction, then Node's post-commit indexing and the rows'
// broadcasts (enriched in Node). A write Go would not make the same is
// Node's, with its broadcasts.
func (t *turn) presendPersist(ctx context.Context, threadID string, res *UICompactResult, orig float64, rows []any) error {
	w := newCompactionWrite(threadID, res, orig, float64(res.CompactedTokenCount), rows)
	rowID, dbIDs, idsAny, marks, indicator, meta := w.rowID, w.dbIDs, w.idsAny, w.marks, w.indicator, w.meta
	call := jsonx.NewObject()
	call.Set("turnId", t.p.TurnID)
	call.Set("threadId", threadID)
	call.Set("compactedDbIds", idsAny)
	call.Set("compactedMessageCount", res.CompactedMessageCount)
	call.Set("originalTokens", orig)
	call.Set("compactedTokens", w.comp)
	clues, err := t.r.persistCompaction(ctx, jsonx.Marshal(w.body))
	if t.nodeLess() {
		// Node holds no side of the turn to take the call: the post-commit
		// indexing and the broadcasts are Go's (the idle driver's turns).
		if err != nil {
			return errors.New("presend persist (Node-less turn): " + err.Error())
		}
		if t.r.PresendPersisted != nil {
			t.r.PresendPersisted(ctx, threadID, rowID, dbIDs, clues)
		} else {
			log.Printf("[turns] go turn %s: gap: no broadcasts for the Node-less turn's compaction", t.p.TurnID)
		}
		return nil
	}
	if err == nil {
		cl := make([]any, len(clues))
		for i, id := range clues {
			cl[i] = id
		}
		call.Set("op", "persisted")
		call.Set("indicatorId", rowID)
		call.Set("clues", cl)
	} else {
		log.Printf("[turns] go turn %s: compaction persist is Node's (%v)", t.p.TurnID, err)
		call.Set("op", "persist")
		call.Set("marks", marks)
		call.Set("indicator", indicator)
		call.Set("indicatorMetadata", meta)
	}
	var out json.RawMessage
	if err := t.r.PushCall(ctx, "presend", call, &out); err != nil {
		return errors.New("presend persist: " + err.Error())
	}
	return nil
}

// persistCompaction is PersistCompaction, or Node's when unset.
func (r *Runner) persistCompaction(ctx context.Context, body []byte) ([]string, error) {
	if r.PersistCompaction == nil {
		return nil, errPresendNode
	}
	return r.PersistCompaction(ctx, r.DB(), body)
}

// presendGenerating is prepare's updateThread({isGenerating: true, model})
// and its thread_generating, after the compaction's broadcasts.
func (t *turn) presendGenerating(ctx context.Context, model string) error {
	threadID := t.p.ThreadID
	if t.isAborted() {
		return nil // the stop wrote the thread idle (see presend)
	}
	// A backup model (fallback.go) or a stand-in answers this turn only: the
	// thread keeps the model it was given, and its next turn tries that first.
	once := t.backupModel() != "" || t.p.GoEntered != nil && t.p.GoEntered.StandIn
	set, args := "model = ?, ", []any{model, jsISO(time.Now()), threadID}
	if once {
		set, args = "", args[1:]
	}
	if _, err := t.r.DB().ExecContext(ctx, `UPDATE chat_threads SET is_generating = 1, `+set+`updated_at = ? WHERE id = ?`, args...); err != nil {
		return errors.New("presend: generating: " + err.Error())
	}
	ev := jsonx.NewObject()
	ev.Set("id", threadID)
	ev.Set("isGenerating", true)
	ev.Set("model", model)
	if once {
		ev.Set("ephemeralModel", true)
	}
	if t.p.RetryOf != "" {
		ev.Set("replacesMessageId", t.p.RetryOf)
	}
	if err := t.r.Threads.Broadcast(ctx, "thread_generating", broadcastData(ev), nil); err != nil {
		return err
	}
	t.r.fence()
	return nil
}

// presendMessages puts the compacted messages where prepare's later steps
// read messagesWithMemory: the history to convert, the messages a mid-turn
// compaction marks, the turn contexts' user ids, and the thinking blocks
// the compaction unbound.
func (t *turn) presendMessages(hist *jsonx.Object, msgs []any, sigs []string) error {
	p := t.p
	// G7 step 5: Node's uiMessagesForCompaction is now these (presendRefresh).
	t.presendUIIDs = []string{}
	for _, m := range msgs {
		id, _ := jsonx.AsObject(m)
		if id == nil {
			continue
		}
		if s, ok := id.Val("id").(string); ok {
			t.presendUIIDs = append(t.presendUIIDs, s)
		}
	}
	hist.Set("messages", msgs)
	p.HistoryInGo = json.RawMessage(jsonx.Marshal(hist))
	p.UIMessagesForCompaction = json.RawMessage(jsonx.Marshal(msgs))
	if p.TurnContexts != nil {
		ids := []string{}
		for _, m := range msgs {
			o, ok := jsonx.AsObject(m)
			if !ok || o.Val("role") != "user" || !jsonx.Truthy(o.Val("parts")) {
				continue
			}
			id, ok := o.Val("id").(string)
			if !ok {
				return errors.New("presend: a user message without a string id")
			}
			ids = append(ids, id)
		}
		p.TurnContexts.UserIDs = ids
	}
	seen := make(map[string]bool, len(p.StaleThinkingSignatures))
	for _, s := range p.StaleThinkingSignatures {
		seen[s] = true
	}
	for _, s := range sigs {
		if !seen[s] {
			seen[s] = true
			p.StaleThinkingSignatures = append(p.StaleThinkingSignatures, s)
		}
	}
	return nil
}

// presendInNode hands the block to Node: it runs its own (its broadcasts,
// its writes, its tables) and answers the messages it left.
func (t *turn) presendInNode() error {
	if t.r.PushCall == nil {
		return errors.New("presend: no push call to Node")
	}
	call := jsonx.NewObject()
	call.Set("turnId", t.p.TurnID)
	call.Set("op", "node")
	var out json.RawMessage
	if err := t.r.PushCall(t.ctx, "presend", call, &out); err != nil {
		return errors.New("presend in Node: " + err.Error())
	}
	v, err := jsonx.Parse(out)
	if err != nil {
		return errors.New("presend in Node: " + err.Error())
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return errors.New("presend in Node: bad answer")
	}
	msgs, ok := o.Val("messages").([]any)
	if !ok {
		return nil // nothing compacted
	}
	hv, err := jsonx.Parse(t.p.HistoryInGo)
	if err != nil {
		return errors.New("presend in Node: " + err.Error())
	}
	hist, _ := jsonx.AsObject(hv)
	if hist == nil {
		return errors.New("presend in Node: history")
	}
	var sigs []string
	if raw, ok := o.Val("signatures").([]any); ok {
		for _, s := range raw {
			if str, ok := s.(string); ok && str != "" {
				sigs = append(sigs, str)
			}
		}
	}
	return t.presendMessages(hist, msgs, sigs)
}

// setPresendState keeps the state for the turn's next frame to Node.
func (t *turn) setPresendState(state json.RawMessage) {
	t.presendMu.Lock()
	t.presendState = state
	t.presendMu.Unlock()
}

// takePresendState is the state, once: the frame that takes it carries it.
func (t *turn) takePresendState() json.RawMessage {
	t.presendMu.Lock()
	defer t.presendMu.Unlock()
	s := t.presendState
	t.presendState = nil
	return s
}

// restorePresendState puts back the state of a frame that did not reach Node.
func (t *turn) restorePresendState(state json.RawMessage) {
	if len(state) == 0 {
		return
	}
	t.presendMu.Lock()
	if t.presendState == nil {
		t.presendState = state
	}
	t.presendMu.Unlock()
}

// presendCarrier hands Node the pre-send state with the history
// conversion it makes (applyHistoryInGo's fallback).
type presendCarrier struct {
	Bridge
	t *turn
}

func (c presendCarrier) TurnHistoryNode(ctx context.Context, req nodebridge.TurnHistoryNodeRequest) (*nodebridge.TurnHistoryNodeResponse, error) {
	hb, ok := c.Bridge.(historyNodeBridge)
	if !ok {
		return nil, errors.New("no Node conversion")
	}
	req.Presend = c.t.takePresendState()
	resp, err := hb.TurnHistoryNode(ctx, req)
	if err != nil {
		c.t.restorePresendState(req.Presend)
	}
	return resp, err
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown error"
	}
	return s
}

// broadcastData is a jsonx value as Broadcast's data: its envelope is a
// struct (encoding/json), which would write a *jsonx.Object as {}.
func broadcastData(o *jsonx.Object) json.RawMessage { return json.RawMessage(jsonx.Marshal(o)) }

// isTruncationResult is compaction-truncation.ts's: the result dropped
// messages without an AI summary (fallbackCompaction's notice row, or a
// deterministic fallback's summary). The divider says so (X: @Xezn_w).
func isTruncationResult(res *UICompactResult) bool {
	if len(res.Head) > 0 {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(res.Head[0], &head) == nil && strings.HasPrefix(head.ID, "truncation-notice-") {
			return true
		}
	}
	return isTruncationSummary(res.Summary)
}

func isTruncationSummary(summary string) bool {
	return strings.Contains(summary, "were removed without an AI summary") || strings.Contains(summary, "Automatic AI summarization failed")
}

// compactionIndicatorText is compaction-truncation.ts's divider text.
func compactionIndicatorText(count int, orig, comp float64, truncated bool) string {
	what := strconv.Itoa(count) + " earlier messages were summarized to save context space."
	if truncated {
		what = strconv.Itoa(count) + " earlier messages were removed without an AI summary to save context space."
	}
	return "---\n\n🗜️ **Context Compacted**\n\n" + what + "\nTokens: " + localeNumber(orig) + " → " + localeNumber(comp) +
		" (saved ~" + localeNumber(orig-comp) + ")\n\n---"
}

// compactionWrite is persistCompactionResult's write: the body Go's
// PersistCompaction takes (the marks and the indicator in one
// transaction), the indicator row's id, the compacted rows' ids, and the
// marks, indicator and metadata Node's own write takes.
type compactionWrite struct {
	body, indicator, meta *jsonx.Object
	rowID                 string
	dbIDs                 []string
	idsAny, marks         []any
	comp                  float64
}

func newCompactionWrite(threadID string, res *UICompactResult, orig, comp float64, rows []any) *compactionWrite {
	return newCompactionWriteWithLive(threadID, res, orig, comp, rows, "")
}

func newCompactionWriteWithLive(threadID string, res *UICompactResult, orig, comp float64, rows []any, liveTurnMessageID string) *compactionWrite {
	marks, dbIDs := presendMarks(threadID, res, rows)
	truncated := isTruncationResult(res)
	text := compactionIndicatorText(res.CompactedMessageCount, orig, comp, truncated)
	indicator := uiTextMessage("compaction-"+strconv.FormatInt(time.Now().UnixMilli(), 10), "assistant", text)
	idsAny := make([]any, len(dbIDs))
	for i, id := range dbIDs {
		idsAny[i] = id
	}
	meta := jsonx.NewObject()
	meta.Set("isCompactionIndicator", true)
	meta.Set("compactedMessageCount", res.CompactedMessageCount)
	meta.Set("compactedMessageIds", idsAny)
	meta.Set("compactionSummary", res.Summary)
	meta.Set("originalTokens", orig)
	meta.Set("compactedTokens", comp)
	if truncated {
		meta.Set("compactionTruncated", true)
	}
	if res.ToolOutputsClearedThrough != "" {
		meta.Set(compaction.ToolOutputsClearedKey, res.ToolOutputsClearedThrough)
	}
	if liveTurnMessageID != "" {
		meta.Set("liveTurnMessageId", liveTurnMessageID)
	}
	indicatorID, _ := indicator.Val("id").(string)
	rowID := threadID + "--" + indicatorID
	row := jsonx.NewObject()
	row.Set("id", rowID)
	row.Set("message", jsonx.MarshalString(indicator))
	row.Set("metadata", jsonx.MarshalString(meta))
	row.Set("parentId", nil)
	row.Set("slotId", rowID)
	row.Set("depth", 0)
	row.Set("parentToolCallId", nil)
	req := jsonx.NewObject()
	req.Set("threadId", threadID)
	req.Set("role", "assistant")
	req.Set("row", row)
	req.Set("appendToActivePath", true)
	req.Set("userParticipation", false)
	if marks == nil {
		marks = []any{}
	}
	body := jsonx.NewObject()
	body.Set("threadId", threadID)
	body.Set("marks", marks)
	body.Set("indicator", req)
	return &compactionWrite{body: body, indicator: indicator, meta: meta, rowID: rowID, dbIDs: dbIDs, idsAny: idsAny, marks: marks, comp: comp}
}
