// go-bridge(turn-finalize): finalizeTurn's row update of a Go turn in Go.
//
// finalizeTurn (server.ts) reads the assistant row once, settles what the
// stream left open (a reasoning part still `streaming` becomes `done`; a
// tool part still `input-streaming`/`input-available` becomes what
// settleUnfinishedToolPart makes of it, with getSideChannelToolResult),
// builds postGenMetadata (usage and timing, the auto-selected tools and
// skills, the used memories, the loaded tools, turnEndReason) and writes it all in one update:
// updateMessageContentAndMetadata, updateMessageContent or
// updateMessageMetadata (persistUIMessageImages first for a content write;
// then syncGalleryImagesForMessage and the FTS/reference index).
//
// Go now does that read, settle and write before /turn/finish, through a
// window Node opens (/turn/finalize): Node answers the ingredients only it
// holds (its performance.now() base, the selections, the side-channel tool
// results) and defers every stop of the thread until the finish has
// returned, so a stop can no longer land between Go's write and Node's
// broadcasts: it lands where a stop just after the finish would (the idle
// reset). The finish carries finalizeByGo {written}; finalizeTurn then reads
// the row back for message_updated and keeps everything after the write in
// its one tick: message_updated, the live compaction, generation_completed.
//
// Node keeps the whole finalize (Go writes nothing) for: a stopped turn, an
// abort reason, Node's trace (ALMA_NODE_TURN_TRACE), a row Go cannot
// reproduce byte for byte (a lone UTF-16 surrogate, -0, a tool output over
// 50,000 bytes, images rowimages.go declines, a malformed usage or
// metadata Node would throw on), a Node without /turn/finalize, and
// ALMA_NODE_TURN_FINALIZE=1.
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// finalizeInGo reports whether Go writes finalizeTurn's row update (kill
// switch ALMA_NODE_TURN_FINALIZE=1).
func finalizeInGo() bool { return os.Getenv("ALMA_NODE_TURN_FINALIZE") != "1" }

// finalizeBridge is the bridge's /turn/finalize (nodebridge.Client).
type finalizeBridge interface {
	TurnFinalize(ctx context.Context, req nodebridge.TurnFinalizeRequest) (*nodebridge.TurnFinalizeResponse, error)
}

// noToolResultRecorded is toolPartSettlement.ts NO_TOOL_RESULT_RECORDED.
const noToolResultRecorded = "No result was recorded for this tool call (the turn ended before its output reached Alma)."

var errFinalizeDecline = errors.New("finalize stays in Node")

// finalizeGo runs finalizeTurn's read, settle and write for o, and marks o
// (FinalizeByGo) when it did. It leaves o alone whenever Node must do it.
func (t *turn) finalizeGo(o *nodebridge.TurnOutcome, abortReason string) {
	if o == nil || !o.TraceByGo || abortReason != "" || !finalizeInGo() || t.isAborted() || o.MessageStorageID == "" {
		return
	}
	var fb finalizeBridge // nil: a Node-less turn (G7 (d) step 4), the begin's ingredients only
	if t.nodeLess() {
		if !t.localFinish() || t.p.FinalizeWindow == nil {
			localGap(t, "finalize: no finalize window")
			return
		}
	} else {
		var ok bool
		if fb, ok = t.r.Bridge.(finalizeBridge); !ok {
			return
		}
	}
	if t.r.DB == nil {
		return
	}
	db := t.r.DB()
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	id := o.MessageStorageID
	var (
		row  *finalizeRow
		resp *nodebridge.TurnFinalizeResponse
		err  error
	)
	if t.p.FinalizeWindow != nil {
		// Lifecycle slice C: the window is Go's (finwindow.go).
		if !t.openFinalizeWindow() {
			return // a stop claimed the turn first: Node finalizes in its one tick
		}
		ctFinalizeHold(t.p)
		if row, err = readFinalizeRowFor(ctx, db, id, t.nodeLess()); err != nil {
			return
		}
		t.overlayDirtySnapshot(row, id)
		if resp, err = t.finalizeIngredients(ctx, fb, row); err != nil || resp == nil {
			return
		}
	} else {
		if row, err = readFinalizeRowFor(ctx, db, id, t.nodeLess()); err != nil {
			return
		}
		t.overlayDirtySnapshot(row, id)
		resp, err = fb.TurnFinalize(ctx, nodebridge.TurnFinalizeRequest{TurnID: t.p.TurnID, ToolCallIDs: row.toolCallIDs, State: t.finishState()})
		if err != nil {
			log.Printf("[turns] turn %s: finalize window: %v (Node finalizes)", t.p.TurnID, err)
			return
		}
		if resp.Aborted {
			return // stopped: Node's finish answers aborted and finalizes nothing
		}
		ctFinalizeHold(t.p)
		// Re-read inside the window: nothing writes the row now but this.
		if row, err = readFinalizeRowFor(ctx, db, id, t.nodeLess()); err != nil {
			return
		}
		t.overlayDirtySnapshot(row, id)
	}
	t.finIngredients = resp
	written, err := t.finalizeWrite(ctx, db, o, row, resp)
	if err != nil {
		if !errors.Is(err, errFinalizeDecline) {
			log.Printf("[turns] turn %s: finalize in Go: %v (Node finalizes)", t.p.TurnID, err)
		}
		return
	}
	o.FinalizeByGo = &nodebridge.TurnFinalizeByGo{Written: written}
	log.Printf("[turn-finish] thread %s: finalize of %s written in Go", t.p.ThreadID, id)
}

// finalizeIngredients (lifecycle slice C) is the begin's ingredients, or
// Node's answer to /turn/finalize (IngredientsOnly) when the row needs a
// side-channel result, a Node tool changed the selections, or the begin
// carried none. nil: the turn was stopped (Node finalizes nothing).
func (t *turn) finalizeIngredients(ctx context.Context, fb finalizeBridge, row *finalizeRow) (*nodebridge.TurnFinalizeResponse, error) {
	fw := t.p.FinalizeWindow
	t.mu.Lock()
	stale := t.selectionsChanged
	t.mu.Unlock()
	stale = stale || ctStaleSelections(t.p)
	if len(row.toolCallIDs) == 0 && !stale && fw.PerfOffsetMs != nil && fw.GenerationRequestedAt != nil {
		r := *fw
		return &r, nil
	}
	if fb == nil {
		r, why := t.localIngredients(row, stale)
		if why != "" {
			localGap(t, "finalize: "+why)
			return nil, errFinalizeDecline
		}
		return r, nil
	}
	log.Printf("[turns] turn %s: finalize ingredients from Node (tool parts %d, selections changed %v)", t.p.TurnID, len(row.toolCallIDs), stale)
	resp, err := fb.TurnFinalize(ctx, nodebridge.TurnFinalizeRequest{TurnID: t.p.TurnID, ToolCallIDs: row.toolCallIDs, IngredientsOnly: true, State: t.finishState()})
	if err != nil {
		log.Printf("[turns] turn %s: finalize ingredients: %v (Node finalizes)", t.p.TurnID, err)
		return nil, err
	}
	if resp.Aborted {
		return nil, nil
	}
	return resp, nil
}

// localIngredients is finalizeIngredients for a Node-less turn (G7 (d)
// step 4): the begin's, with getSideChannelToolResult per unfinished tool
// part from Go's store (Runner.SideChannel), as Node's answer carries it
// ({output, isError} per id that has one). why: Node's (selections a Node
// tool changed, no timing base, no store, an output whose key order Go's
// ACP parse lost).
func (t *turn) localIngredients(row *finalizeRow, stale bool) (*nodebridge.TurnFinalizeResponse, string) {
	fw := t.p.FinalizeWindow
	switch {
	case stale:
		return nil, "ingredients are Node's (selections changed)"
	case fw.PerfOffsetMs == nil || fw.GenerationRequestedAt == nil:
		return nil, "ingredients are Node's (no timing base)"
	case len(row.toolCallIDs) > 0 && t.r.SideChannel == nil:
		return nil, fmt.Sprintf("ingredients are Node's (tool parts %d, no side channel)", len(row.toolCallIDs))
	}
	r := *fw
	if len(row.toolCallIDs) == 0 {
		return &r, ""
	}
	side := jsonx.NewObject()
	for _, id := range row.toolCallIDs {
		out, isErr, ok := t.r.SideChannel(id)
		if !ok {
			continue
		}
		if keyOrderLost(out) {
			return nil, "a side-channel output whose key order Go lost"
		}
		res := jsonx.NewObject()
		if out != nil {
			b, err := jsjson.Marshal(out)
			if err != nil {
				return nil, "a side-channel output that is not JSON"
			}
			v, err := jsonx.Parse(b)
			if err != nil {
				return nil, "a side-channel output that is not JSON"
			}
			res.Set("output", v)
		}
		res.Set("isError", isErr)
		side.Set(id, res)
	}
	r.SideChannel = jsonx.Marshal(side)
	return &r, ""
}

// keyOrderLost: v holds a Go map of 2+ keys (JSON.parse's order is gone).
func keyOrderLost(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if len(x) > 1 {
			return true
		}
		for _, e := range x {
			if keyOrderLost(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if keyOrderLost(e) {
				return true
			}
		}
	}
	return false
}

// finalizeRow is the assistant row as finalizeTurn's getMessageById reads it.
type finalizeRow struct {
	message     *jsonx.Object
	parts       []any
	metadata    *jsonx.Object // nil: none (existing.metadata || {})
	toolCallIDs []string
	fromMemory  bool // true when overlaid from t.latestSnap after a failed stream write
}

func readFinalizeRow(ctx context.Context, db *sql.DB, id string) (*finalizeRow, error) {
	return readFinalizeRowFor(ctx, db, id, false)
}

func readFinalizeRowFor(ctx context.Context, db *sql.DB, id string, nodeLess bool) (*finalizeRow, error) {
	var msg, meta sql.NullString
	err := db.QueryRowContext(ctx, `SELECT message, metadata FROM chat_messages WHERE id = ?`, id).Scan(&msg, &meta)
	if err != nil {
		return nil, err // no row: updateMessage* answers undefined; Node keeps it
	}
	if !msg.Valid || (!nodeLess && (loneSurrogate.MatchString(msg.String) || (meta.Valid && loneSurrogate.MatchString(meta.String)))) {
		return nil, errFinalizeDecline
	}
	v, err := jsonx.Parse([]byte(msg.String))
	if err != nil {
		return nil, errFinalizeDecline
	}
	m, ok := jsonx.AsObject(v)
	if !ok {
		return nil, errFinalizeDecline // preUpdateMessage.message.parts throws on null
	}
	r := &finalizeRow{message: m}
	if meta.Valid {
		mv, err := jsonx.Parse([]byte(meta.String))
		if err != nil {
			return nil, errFinalizeDecline
		}
		if mv != nil {
			mo, ok := jsonx.AsObject(mv)
			if !ok {
				return nil, errFinalizeDecline
			}
			r.metadata = mo
		}
	}
	parts, ids, err := parseFinalizeParts(m)
	if err != nil {
		return nil, err
	}
	r.parts = parts
	r.toolCallIDs = ids
	return r, nil
}

func parseFinalizeParts(m *jsonx.Object) (parts []any, toolCallIDs []string, err error) {
	pv := m.Val("parts")
	if !jsonx.Truthy(pv) {
		return nil, nil, nil // `if (preUpdateMessage?.message.parts)`
	}
	parts, ok := pv.([]any)
	if !ok {
		return nil, nil, errFinalizeDecline // .map on a non-array throws
	}
	for _, p := range parts {
		if p == nil {
			return nil, nil, errFinalizeDecline // part.type on null throws
		}
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		typ, has := po.Get("type")
		ts, isStr := typ.(string)
		if has && typ != nil && !isStr {
			return nil, nil, errFinalizeDecline // part.type?.startsWith on a non-string throws
		}
		if !unfinishedToolPart(ts, po.Val("state")) {
			continue
		}
		switch id := po.Val("toolCallId").(type) {
		case string:
			if id != "" {
				toolCallIDs = append(toolCallIDs, id)
			}
		default:
			if jsonx.Truthy(id) {
				return nil, nil, errFinalizeDecline
			}
		}
	}
	return parts, toolCallIDs, nil
}

// overlayDirtySnapshot replaces row's message/parts with the latest in-memory
// streaming snapshot when the last stream row write did not reach SQLite, so
// finalize never overwrites a completed multi-step reply with an earlier DB row.
func (t *turn) overlayDirtySnapshot(row *finalizeRow, id string) {
	if row == nil || (row.metadata != nil && row.metadata.Val("stopped") == true) {
		return
	}
	snap := t.dirtySnapshotFor(id)
	if snap == nil {
		return
	}
	body, err := json.Marshal(snap)
	if err != nil {
		return
	}
	planned, _ := t.rowPlan(body)
	if planned == nil {
		if !t.nodeLess() {
			return
		}
		planned = body
	}
	v, err := jsonx.Parse(planned)
	if err != nil {
		return
	}
	m, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	parts, ids, err := parseFinalizeParts(m)
	if err != nil {
		return
	}
	row.message = m
	row.parts = parts
	row.toolCallIDs = ids
	row.fromMemory = true
	log.Printf("[turns] turn %s: finalize adopting in-memory snapshot for %s (last stream write had failed)", t.p.TurnID, id)
}
func unfinishedToolPart(typ string, state any) bool {
	return (strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool") && (state == "input-streaming" || state == "input-available")
}

// finalizeWrite settles the parts, builds and merges postGenMetadata and
// writes the row as finalizeTurn's update does. written: there was
// something to write.
func (t *turn) finalizeWrite(ctx context.Context, db *sql.DB, o *nodebridge.TurnOutcome, row *finalizeRow, resp *nodebridge.TurnFinalizeResponse) (bool, error) {
	if resp.PerfOffsetMs == nil || resp.GenerationRequestedAt == nil {
		return false, errFinalizeDecline
	}
	if !t.nodeLess() && (loneSurrogate.Match(resp.Selections) || loneSurrogate.Match(resp.SideChannel)) {
		return false, errFinalizeDecline
	}
	side := jsonx.NewObject()
	if len(resp.SideChannel) > 0 && string(resp.SideChannel) != "null" {
		v, err := jsonx.Parse(resp.SideChannel)
		s, ok := jsonx.AsObject(v)
		if err != nil || !ok {
			return false, errFinalizeDecline
		}
		side = s
	}
	selections := jsonx.NewObject()
	if len(resp.Selections) > 0 && string(resp.Selections) != "null" {
		v, err := jsonx.Parse(resp.Selections)
		s, ok := jsonx.AsObject(v)
		if err != nil || !ok {
			return false, errFinalizeDecline
		}
		selections = s
	}

	// The settle pass.
	var fixed []any
	changed := false
	if row.parts != nil {
		fixed = make([]any, len(row.parts))
		for i, p := range row.parts {
			fixed[i] = p
			po, ok := jsonx.AsObject(p)
			if !ok {
				continue
			}
			typ, _ := po.Val("type").(string)
			state := po.Val("state")
			if (typ == "reasoning" || typ == "text") && state == "streaming" {
				n := po.Clone()
				n.Set("state", "done")
				fixed[i], changed = n, true
				continue
			}
			if !unfinishedToolPart(typ, state) {
				continue
			}
			id, _ := po.Val("toolCallId").(string)
			var sc *jsonx.Object
			if id != "" {
				sc = sideChannelResult(side, id)
			}
			n := settleToolPart(po, sc)
			log.Printf("[PostGen] Settled stuck tool: %s from %v to %v", id, state, n.Val("state"))
			fixed[i], changed = n, true
		}
	}

	post, err := t.postGenMetadata(o, resp, selections)
	if err != nil {
		return false, err
	}
	hasContent := changed || row.fromMemory
	hasMeta := post.Len() > 0
	if !hasContent && !hasMeta {
		return false, nil
	}

	var stored []byte
	var img *imageRow
	if hasContent {
		msg := row.message.Clone()
		if row.parts != nil {
			msg.Set("parts", fixed)
		}
		norm, images := t.rowPlan(jsonx.Marshal(msg))
		if norm == nil {
			return false, errFinalizeDecline
		}
		stored = norm
		if images {
			if !rowImagesInGo() {
				return false, errFinalizeDecline
			}
			img = t.r.prepareImageRowFor(norm, t.nodeLess())
			if img == nil {
				if !t.nodeLess() {
					return false, errFinalizeDecline
				}
			} else {
				stored = img.stored
			}
		}
	}
	var metaText []byte
	if hasMeta {
		merged, err := mergeMessageMetadata(row.metadata, post)
		if err != nil {
			return false, err
		}
		metaText = jsonx.Marshal(merged)
	}

	id := o.MessageStorageID
	now := dbrow.Now()
	err = func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var res sql.Result
		switch {
		case hasContent && hasMeta:
			res, err = tx.ExecContext(ctx, `UPDATE chat_messages SET message = ?, metadata = ?, updated_at = ? WHERE id = ?`, string(stored), string(metaText), now, id)
		case hasContent:
			res, err = tx.ExecContext(ctx, `UPDATE chat_messages SET message = ?, updated_at = ? WHERE id = ?`, string(stored), now, id)
		default:
			res, err = tx.ExecContext(ctx, `UPDATE chat_messages SET metadata = ?, updated_at = ? WHERE id = ?`, string(metaText), now, id)
		}
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errFinalizeDecline
		}
		if hasContent {
			// syncGalleryImagesForMessage.
			if img != nil {
				if err := img.syncGallery(ctx, tx, t.p.ThreadID, id); err != nil {
					return err
				}
			} else if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		return false, err
	}
	if hasContent {
		// updateFtsForMessage, from the row just written.
		t.reindex("finalize", id)
	}
	return true, nil
}

// sideChannelResult is getSideChannelToolResult(id) from Node's answer
// (keyed by the ids Go asked for).
func sideChannelResult(side *jsonx.Object, id string) *jsonx.Object {
	v, ok := side.Get(id)
	if !ok {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// settleToolPart is settleUnfinishedToolPart for an unfinished part.
func settleToolPart(part, sc *jsonx.Object) *jsonx.Object {
	n := part.Clone()
	if sc != nil {
		out, _ := sc.Get("output")
		if jsonx.Truthy(sc.Val("isError")) {
			errorText := "Tool execution failed"
			if s, ok := out.(string); ok && s != "" {
				errorText = s
			}
			n.Set("state", "output-error")
			n.Set("errorText", errorText)
			return n
		}
		if out == nil {
			out = "" // output ?? ''
		}
		n.Set("state", "output-available")
		n.Set("output", out)
		return n
	}
	if out, ok := part.Get("output"); ok && out != nil && out != "" {
		n.Set("state", "output-available")
		return n
	}
	n.Delete("output")
	n.Set("state", "output-error")
	n.Set("errorText", noToolResultRecorded)
	return n
}

// usageField is one of postGenMetadata.usage's keys; a nil val is
// undefined (it removes the key from a merged usage).
type usageField struct {
	key string
	val any
}

// postGenMetadata is finalizeTurn's postGenMetadata, keys in its order.
func (t *turn) postGenMetadata(o *nodebridge.TurnOutcome, resp *nodebridge.TurnFinalizeResponse, selections *jsonx.Object) (*jsonx.Object, error) {
	// totalUsage as deserializeOutcome hands it over (raw JSON; null is undefined).
	var usage *jsonx.Object
	if len(o.TotalUsage) > 0 && string(o.TotalUsage) != "null" {
		v, err := jsonx.Parse(o.TotalUsage)
		if err != nil {
			return nil, errFinalizeDecline
		}
		u, ok := jsonx.AsObject(v)
		if !ok {
			return nil, errFinalizeDecline
		}
		usage = u
	}
	num := func(o *jsonx.Object, k string) (any, error) {
		if o == nil {
			return nil, nil
		}
		v, ok := o.Get(k)
		if !ok {
			return nil, nil
		}
		f, isNum := v.(float64)
		if !isNum {
			return nil, errFinalizeDecline // typeof checks and != null differ from here on
		}
		return f, nil
	}
	var in, out, total, reasoning, cached any
	if usage != nil {
		otd, ok1 := jsonx.AsObject(usage.Val("outputTokenDetails"))
		itd, ok2 := jsonx.AsObject(usage.Val("inputTokenDetails"))
		if !ok1 || !ok2 {
			return nil, errFinalizeDecline // totalUsage?.outputTokenDetails.reasoningTokens throws
		}
		var err error
		for _, f := range []struct {
			dst *any
			o   *jsonx.Object
			k   string
		}{{&in, usage, "inputTokens"}, {&out, usage, "outputTokens"}, {&total, usage, "totalTokens"}, {&reasoning, otd, "reasoningTokens"}, {&cached, itd, "cacheReadTokens"}} {
			if *f.dst, err = num(f.o, f.k); err != nil {
				return nil, err
			}
		}
	}
	var cacheWrite any
	if o.CacheWriteInputTokens != nil {
		cacheWrite = *o.CacheWriteInputTokens
	}

	// The timing, on Node's performance.now() base (deserializeOutcome's toPerf).
	off, g := *resp.PerfOffsetMs, *resp.GenerationRequestedAt
	var first, last *float64
	if o.FirstTokenAtMs != nil {
		v := *o.FirstTokenAtMs - off
		first = &v
	}
	if o.LastStreamAtMs != nil {
		v := *o.LastStreamAtMs - off
		last = &v
	}
	var ttft, overall, streaming *float64
	if first != nil {
		v := *first - g
		ttft = &v
	}
	if last != nil {
		v := *last - g
		overall = &v
	}
	if first != nil && last != nil {
		v := *last - *first
		streaming = &v
	} else {
		streaming = overall
	}
	var tps any
	var tpsVal float64
	if tokens, ms := stepsOutputTiming(o.AllSteps); tokens > 0 && ms > 0 {
		f, err := strconv.ParseFloat(jsToFixed(tokens/(ms/1000), 2), 64)
		if err != nil {
			return nil, errFinalizeDecline
		}
		tps, tpsVal = f, f
	} else if out != nil && streaming != nil && *streaming != 0 && *streaming > 0 {
		// No step timings: the window from the first token to the end, less
		// the time tools ran in it. A tool-heavy turn read 1.5 tok/s, its
		// Bash and Read runs counted as the model writing (Discord: xinmm).
		window := *streaming
		if first != nil && last != nil {
			if busy := toolBusyMs(o.ToolTimingTracker, *o.FirstTokenAtMs, *o.LastStreamAtMs); busy > 0 && window-busy >= 250 {
				window -= busy
			}
		}
		f, err := strconv.ParseFloat(jsToFixed(out.(float64)/(window/1000), 2), 64)
		if err != nil {
			return nil, errFinalizeDecline
		}
		tps, tpsVal = f, f
	}
	var peakTps any
	if p := stepsPeakTokensPerSecond(o.AllSteps); p > 0 {
		if tpsVal > p {
			p = tpsVal
		}
		f, err := strconv.ParseFloat(jsToFixed(p, 2), 64)
		if err != nil {
			return nil, errFinalizeDecline
		}
		peakTps = f
	}

	post := jsonx.NewObject()
	hasNumbers := in != nil || out != nil || total != nil || reasoning != nil || cached != nil || cacheWrite != nil
	if hasNumbers || ttft != nil || streaming != nil || tps != nil || peakTps != nil {
		roundMs := func(p *float64) any {
			if p == nil {
				return nil
			}
			r := mathRound(*p)
			if !(r > 0) {
				r = 0 // Math.max(0, …), -0 included
			}
			return r
		}
		usageFields := []usageField{
			{"inputTokens", in},
			{"outputTokens", out},
			{"totalTokens", total},
			{"reasoningTokens", reasoning},
			{"cachedInputTokens", cached},
			{"cacheWriteInputTokens", cacheWrite},
			{"timeToFirstTokenMs", roundMs(ttft)},
			{"streamingDurationMs", roundMs(streaming)},
			{"tokensPerSecond", tps},
			{"peakTokensPerSecond", peakTps},
		}
		if o.ACPContextTokens > 0 {
			usageFields = append(usageFields, usageField{"contextTokens", float64(o.ACPContextTokens)})
		}
		post.Set("usage", usageFields)
	}
	for _, k := range []string{"autoSelectedTools", "autoSelectedSkills", "autoSelectedSkillNames", "usedMemories", "autoSelection"} {
		if v, ok := selections.Get(k); ok {
			post.Set(k, v)
		}
	}
	// The tools the turn ended with active (runner.go turnLoadedTools).
	if len(o.LoadedTools) > 0 {
		l := make([]any, len(o.LoadedTools))
		for i, n := range o.LoadedTools {
			l[i] = n
		}
		post.Set("loadedTools", l)
	}
	if o.TurnEndReason != nil {
		post.Set("turnEndReason", *o.TurnEndReason)
	}
	// Not Node's: the reply says so when a backup model wrote it (fallback.go).
	if m := t.backupModel(); m != "" {
		post.Set("fallbackModel", m)
	}
	return post, nil
}

// mergeMessageMetadata is updateMessage*'s merge: {...current, ...metadata},
// and the two usages spread together when either is truthy (an undefined
// usage value drops that key).
func mergeMessageMetadata(cur, post *jsonx.Object) (*jsonx.Object, error) {
	merged := jsonx.NewObject()
	if cur != nil {
		merged = cur.Clone()
	}
	var newUsage []usageField
	hasNewUsage := false
	for _, k := range post.Keys() {
		v := post.Val(k)
		if fs, ok := v.([]usageField); ok {
			newUsage, hasNewUsage = fs, true
			// Its place: the spread sets it (the plain object), then the
			// usage merge below replaces the value in that place.
			merged.Set(k, nil)
			continue
		}
		merged.Set(k, v)
	}
	var curUsage any
	if cur != nil {
		curUsage = cur.Val("usage")
	}
	if !jsonx.Truthy(curUsage) && !hasNewUsage {
		return merged, nil
	}
	u := jsonx.NewObject()
	if jsonx.Truthy(curUsage) {
		cu, ok := jsonx.AsObject(curUsage)
		if !ok {
			return nil, errFinalizeDecline // a spread of a string or an array
		}
		u = cu.Clone()
	}
	for _, f := range newUsage {
		if f.val == nil {
			u.Delete(f.key)
			continue
		}
		u.Set(f.key, f.val)
	}
	merged.Set("usage", u)
	return merged, nil
}

// mathRound is Math.round: the nearest integer, ties toward +∞.
func mathRound(x float64) float64 {
	// float64(x): once inlined, a caller's mathRound(a*b) could become a
	// fused multiply-subtract (a*b - r) on arm64, which skips the
	// product's rounding JS does (19008/128000*100*10 gave 148.4… not
	// 148.5); the conversion forbids the fusion.
	x = float64(x)
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r
}

// stepsOutputTiming is turnTokensPerSecond's sums (electron/turnSpeed.ts):
// every step's output tokens and the time the model spent writing them,
// steps without both skipped. totalUsage is the last step's only, so it over
// the whole turn read far too low (Discord: G). A step's time is its decode
// window, from its first output to its end: the wait for the first token
// (prefill, queue) is not output speed and pulled a short answer far down
// (Discord: xinmm). A step whose output came in one burst keeps its whole
// response time, or a gateway that buffers read thousands of tok/s.
func stepsOutputTiming(raw json.RawMessage) (tokens, ms float64) {
	var steps []struct {
		Usage *struct {
			OutputTokens *float64 `json:"outputTokens"`
		} `json:"usage"`
		Performance *struct {
			ResponseTimeMs      *float64 `json:"responseTimeMs"`
			TimeToFirstOutputMs *float64 `json:"timeToFirstOutputMs"`
		} `json:"performance"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &steps) != nil {
		return 0, 0
	}
	for _, s := range steps {
		if s.Usage == nil || s.Usage.OutputTokens == nil || s.Performance == nil || s.Performance.ResponseTimeMs == nil {
			continue
		}
		out, rt := *s.Usage.OutputTokens, *s.Performance.ResponseTimeMs
		if math.IsNaN(out) || math.IsInf(out, 0) || out < 0 || math.IsNaN(rt) || math.IsInf(rt, 0) || rt <= 0 {
			continue
		}
		tokens += out
		ms += ai.DecodeWindowMs(rt, s.Performance.TimeToFirstOutputMs)
	}
	return tokens, ms
}

// toolBusyMs is how much of [first, last] (epoch ms) a tool was running: the
// union of the tools' runs, so parallel calls count once.
func toolBusyMs(tt nodebridge.TurnToolTiming, first, last float64) float64 {
	type span struct{ a, b float64 }
	var spans []span
	for id, start := range tt.StartTimestamps {
		d, ok := tt.Durations[id]
		if !ok || !(d > 0) || math.IsNaN(start) || math.IsInf(start, 0) {
			continue
		}
		a, b := max(start, first), min(start+d, last)
		if b > a {
			spans = append(spans, span{a, b})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
	var busy, end float64
	end = math.Inf(-1)
	for _, sp := range spans {
		if sp.a > end {
			busy += sp.b - sp.a
			end = sp.b
		} else if sp.b > end {
			busy += sp.b - end
			end = sp.b
		}
	}
	return busy
}

// stepsPeakTokensPerSecond returns the highest per-step 1s sliding-window peak
// tok/s recorded in allSteps (0 when no step streamed long enough to measure one).
func stepsPeakTokensPerSecond(raw json.RawMessage) float64 {
	var steps []struct {
		Performance *struct {
			PeakOutputTokensPerSecond *float64 `json:"peakOutputTokensPerSecond"`
		} `json:"performance"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &steps) != nil {
		return 0
	}
	var best float64
	for _, s := range steps {
		if s.Performance == nil || s.Performance.PeakOutputTokensPerSecond == nil {
			continue
		}
		p := *s.Performance.PeakOutputTokensPerSecond
		if math.IsNaN(p) || math.IsInf(p, 0) || p <= 0 {
			continue
		}
		if p > best {
			best = p
		}
	}
	return best
}

// jsToFixed is Number.prototype.toFixed(digits): the n nearest x·10^f,
// the larger on a tie, of the exact binary value (threadshttp's).
func jsToFixed(x float64, f int) string {
	if math.IsNaN(x) {
		return "NaN"
	}
	if math.Abs(x) >= 1e21 || math.IsInf(x, 0) {
		return jsonx.ToString(x)
	}
	sign := ""
	if x < 0 {
		sign = "-"
	}
	x = math.Abs(x)
	exact := strconv.FormatFloat(x, 'f', 1100, 64)
	dot := strings.IndexByte(exact, '.')
	digits := []byte(exact[:dot] + exact[dot+1:dot+1+f])
	if exact[dot+1+f] >= '5' {
		i := len(digits) - 1
		for ; i >= 0; i-- {
			if digits[i] == '9' {
				digits[i] = '0'
				continue
			}
			digits[i]++
			break
		}
		if i < 0 {
			digits = append([]byte{'1'}, digits...)
		}
	}
	intLen := len(digits) - f
	s := string(digits[:intLen])
	if f > 0 {
		s += "." + string(digits[intLen:])
	}
	return sign + s
}
