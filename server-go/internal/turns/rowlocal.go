// G7 (d) step 2, part 1 (PLAN.md "(d) handoff"): a Go turn's assistant row
// `first` and `stopped` ops in Go, with their enriched message_added /
// message_updated on the turn's socket — the start of the local Bridge an
// idle-Node turn needs.
//
// first: Node's op gated the write on the turn's abort flag, touched it and
// answered its injected parts; a `touch` op asking for `insert` answers the
// same and the insert options Node's op would have used (bt.insertOptions:
// the prepare's, a pre-send compaction's recompute, a steering fold's). Go
// then inserts and indexes the row, stamps reasoningDuration and broadcasts
// message_added (threadshttp.InsertTurnAssistant), and answers the stored
// parts. Go also tracks the insert options itself (the prepare's, a Go
// fold's) and compares them with Node's: "[turn-row] insert options
// mismatch" — the options an idle turn will use alone.
//
// stopped: markPartsStopped, the row's update, {stopped: true} and
// message_updated (threadshttp.StopTurnAssistant). Node's op wrote nothing
// to its memory, so no Node call is left.
//
// Part 2: the `stream` op's reasoning-end write (streamrow.go, plus
// reasoningDuration: MarkReasoningDuration) and the `read` op (readRowGo:
// the same-bubble continuation's row). With Node pushing its aborts and
// injected parts (TouchPush), the only row op left in Node for a plain row
// is the touch.
//
// Node's op still runs for a row with images, an oversized tool output or a
// -0 (streamRowPlan), a row id that is not the turn's bubble, an older Node
// (no insert options in the answer), insert options Go does not reproduce,
// and any failure; after a commit its update path redoes the row.
//
// Kill switch: ALMA_NODE_GEN_LOCAL_ROW=1 (also ALMA_NODE_GEN_OWNER /
// ALMA_NODE_GEN_REGISTRY).
package turns

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// localRowInGo: G7 (d) step 2 part 1 is on.
func localRowInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_LOCAL_ROW") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// TurnRowStore writes a Go turn's assistant row (*threadshttp.Service).
type TurnRowStore interface {
	InsertTurnAssistant(ctx context.Context, threadID, rowID string, stored, insertOptions []byte, reasoningSeconds *float64) (row *jsonx.Object, written bool)
	StopTurnAssistant(ctx context.Context, rowID string, stored []byte) *jsonx.Object
	// MarkReasoningDuration is the stream op's updateMessageMetadata(row,
	// {reasoningDuration}) once reasoning ended; false: nothing written.
	MarkReasoningDuration(ctx context.Context, rowID string, seconds float64) bool
	// MarkLoadedTools is updateMessageMetadata(row, {loadedTools}) while the
	// reply is still being written; false: nothing written.
	MarkLoadedTools(ctx context.Context, rowID string, tools []string) bool
}

// localRows is the turn's row store, nil when Node writes its rows.
func (t *turn) localRows() TurnRowStore {
	if !localRowInGo() || t.r.TurnRows == nil || t.r.Threads == nil || t.r.DB == nil || t.r.DB() == nil {
		return nil
	}
	return t.r.TurnRows
}

// rowMessageID is the snapshot's message id.
func rowMessageID(body []byte) string {
	var head struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &head) != nil {
		return ""
	}
	return head.ID
}

// firstRowGo runs the `first` op in Go; ok=false: Node's op runs.
func (t *turn) firstRowGo(body []byte, ended bool) (resp *nodebridge.TurnRowResponse, ok bool) {
	rows := t.localRows()
	if rows == nil {
		return nil, false
	}
	id := rowMessageID(body)
	if id == "" || t.p.ThreadID+"--"+id != t.storageID {
		return nil, false
	}
	stored, images := t.rowPlan(body)
	if stored == nil || (images && !t.nodeLess()) {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	t.touching()
	gate, err := t.turnRow(ctx, nodebridge.TurnRowRequest{TurnID: t.p.TurnID, Op: RowTouch, Insert: true})
	if err != nil {
		t.mu.Lock()
		t.lastTouch = time.Time{}
		t.mu.Unlock()
		return nil, false
	}
	t.setInjected(gate.InjectedParts)
	if gate.Aborted {
		// Node's op answers the same without writing.
		return &nodebridge.TurnRowResponse{Aborted: true}, true
	}
	if len(gate.InsertOptions) == 0 {
		return nil, false // a Node without the insert answer
	}
	t.checkInsertOptions(gate.InsertOptions)
	var img *imageRow
	if images {
		if img = t.r.prepareImageRowFor(stored, true); img != nil {
			stored = img.stored
		}
	}
	var secs *float64
	if ended {
		secs = totalAnnotatedReasoningSeconds(body)
	}
	row, written := rows.InsertTurnAssistant(ctx, t.p.ThreadID, t.storageID, stored, gate.InsertOptions, secs)
	if img != nil && written {
		if db := t.r.DB(); db != nil {
			if tx, err := db.BeginTx(ctx, nil); err == nil {
				if err := img.syncGallery(ctx, tx, t.p.ThreadID, t.storageID); err == nil {
					_ = tx.Commit()
				} else {
					_ = tx.Rollback()
				}
			}
		}
		if row == nil && t.r.BroadcastRow != nil {
			row = t.r.BroadcastRow(ctx, t.storageID)
		}
	}
	if row == nil {
		if written {
			if t.nodeLess() {
				return &nodebridge.TurnRowResponse{Parts: storedMessageParts(stored)}, true
			}
			log.Printf("[turn-row] turn %s: row %s inserted in Go; Node's op finishes it", t.p.TurnID, t.storageID)
		}
		return nil, false
	}
	if err := t.r.Threads.Broadcast(ctx, "message_added", row, nil); err != nil {
		if t.nodeLess() {
			log.Printf("[turn-row] turn %s: message_added of %s: %v", t.p.TurnID, t.storageID, err)
			return &nodebridge.TurnRowResponse{Parts: storedMessageParts(stored)}, true
		}
		log.Printf("[turn-row] turn %s: message_added of %s: %v — Node's op sends it", t.p.TurnID, t.storageID, err)
		return nil, false
	}
	var parts any = []any{}
	if m, ok := jsonx.AsObject(row.Val("message")); ok {
		if ps, ok := m.Val("parts").([]any); ok {
			parts = ps
		}
	}
	if !t.firstRowLogged {
		t.firstRowLogged = true
		log.Printf("[turn-row] thread %s: assistant row %s written in Go", t.p.ThreadID, t.storageID)
	}
	return &nodebridge.TurnRowResponse{Parts: jsonx.Marshal(parts)}, true
}

// storedMessageParts returns the JSON-encoded parts array of a stored message
// object (or [] when absent).
func storedMessageParts(stored []byte) json.RawMessage {
	if v, err := jsonx.Parse(stored); err == nil {
		if m, ok := jsonx.AsObject(v); ok {
			if ps, ok := m.Val("parts").([]any); ok {
				return jsonx.Marshal(ps)
			}
		}
	}
	return json.RawMessage("[]")
}

// stoppedRowGo runs the `stopped` op in Go; false: Node's op runs.
func (t *turn) stoppedRowGo(body []byte) bool {
	rows := t.localRows()
	if rows == nil {
		return false
	}
	id := rowMessageID(body)
	if id == "" {
		return false
	}
	settled, ok := markPartsStopped(body, "Generation stopped")
	if !ok {
		return false
	}
	stored, images := t.rowPlan(settled)
	if stored == nil || (images && !t.nodeLess()) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	rowID := t.p.ThreadID + "--" + id
	if images {
		var img *imageRow
		if img = t.r.prepareImageRowFor(stored, true); img != nil {
			stored = img.stored
		}
		return t.stoppedImageRowGo(ctx, rowID, stored, img)
	}
	row := rows.StopTurnAssistant(ctx, rowID, stored)
	if row == nil {
		return false
	}
	if err := t.r.Threads.Broadcast(ctx, "message_updated", row, nil); err != nil {
		log.Printf("[turn-row] turn %s: message_updated of %s: %v — Node's op sends it", t.p.TurnID, rowID, err)
		return false
	}
	log.Printf("[turn-row] thread %s: stopped row %s settled in Go", t.p.ThreadID, rowID)
	return true
}

// stoppedImageRowGo persists a Node-less stopped row that carries images:
// updates chat_messages.message + metadata.stopped=true + gallery_images in
// one transaction and broadcasts message_updated when BroadcastRow produces it.
func (t *turn) stoppedImageRowGo(ctx context.Context, rowID string, stored []byte, img *imageRow) bool {
	db := t.r.DB()
	if db == nil {
		return false
	}
	err := func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var curMeta sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT metadata FROM chat_messages WHERE id = ?`, rowID).Scan(&curMeta); err != nil {
			return err
		}
		var curObj *jsonx.Object
		if curMeta.Valid && curMeta.String != "" {
			if v, err := jsonx.Parse([]byte(curMeta.String)); err == nil {
				curObj, _ = jsonx.AsObject(v)
			}
		}
		patch := jsonx.NewObject()
		patch.Set("stopped", true)
		if curObj == nil || !jsonx.Truthy(curObj.Val("turnEndReason")) {
			patch.Set("turnEndReason", "abort")
		}
		merged, err := mergeMessageMetadata(curObj, patch)
		if err != nil {
			merged = patch
		}
		res, err := tx.ExecContext(ctx, `UPDATE chat_messages SET message = ?, metadata = ?, updated_at = ? WHERE id = ?`,
			string(stored), string(jsonx.Marshal(merged)), dbrow.Now(), rowID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errRowNotWritten
		}
		if img != nil {
			if err := img.syncGallery(ctx, tx, t.p.ThreadID, rowID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, rowID); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return false
	}
	if t.r.BroadcastRow != nil && t.r.Threads != nil {
		if row := t.r.BroadcastRow(ctx, rowID); row != nil {
			if err := t.r.Threads.Broadcast(ctx, "message_updated", row, nil); err != nil {
				log.Printf("[turn-row] turn %s: stopped image message_updated of %s: %v", t.p.TurnID, rowID, err)
			}
		}
	}
	log.Printf("[turn-row] thread %s: stopped image row %s settled in Go", t.p.ThreadID, rowID)
	return true
}

// stoppableToolStates is server.ts STOPPABLE_TOOL_PART_STATES.
var stoppableToolStates = map[string]bool{"input-streaming": true, "input-available": true, "approval-requested": true, "approval-responded": true}

// markPartsStopped is `{...msg, parts: markPartsStopped(msg.parts, errorText)
// ?? msg.parts}` on the snapshot's JSON (key order kept). ok=false: not a
// message object.
func markPartsStopped(body []byte, errorText string) ([]byte, bool) {
	v, err := jsonx.Parse(body)
	msg, isObj := jsonx.AsObject(v)
	if err != nil || !isObj {
		return nil, false
	}
	parts, _ := msg.Val("parts").([]any)
	if len(parts) == 0 {
		return body, true
	}
	next := make([]any, len(parts))
	updated := false
	for i, part := range parts {
		next[i] = part
		p, ok := jsonx.AsObject(part)
		if !ok {
			continue
		}
		typ, _ := p.Val("type").(string)
		state := p.Val("state")
		if (typ == "reasoning" || typ == "text") && state == "streaming" {
			c := p.Clone()
			c.Set("state", "done")
			next[i], updated = c, true
			continue
		}
		st, _ := state.(string)
		if (strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool") && stoppableToolStates[st] {
			c := p.Clone()
			c.Set("state", "output-error")
			c.Set("errorText", errorText)
			next[i], updated = c, true
		}
	}
	if !updated {
		return body, true
	}
	out := msg.Clone()
	out.Set("parts", next)
	return jsonx.Marshal(out), true
}

// totalAnnotatedReasoningSeconds is server.ts's: the reasoning parts'
// reasoningDurationMs summed, in seconds; nil when none carries one.
func totalAnnotatedReasoningSeconds(body []byte) *float64 {
	var msg struct {
		Parts []json.RawMessage `json:"parts"`
	}
	if json.Unmarshal(body, &msg) != nil {
		return nil
	}
	ms, found := 0.0, false
	for _, raw := range msg.Parts {
		var p struct {
			Type string `json:"type"`
			D    any    `json:"reasoningDurationMs"`
		}
		if json.Unmarshal(raw, &p) != nil || p.Type != "reasoning" {
			continue
		}
		if d, ok := p.D.(float64); ok {
			ms += max(0, d)
			found = true
		}
	}
	if !found {
		return nil
	}
	s := ms / 1000
	return &s
}

// setInsertOptions records the insert options of the turn's next bubble
// as Go knows them (nil: unknown — a pre-send compaction or a fold Node
// ran recomputed them where Go did not look).
func (t *turn) setInsertOptions(opts []byte) {
	t.mu.Lock()
	t.insertOpts = opts
	t.mu.Unlock()
}

// checkInsertOptions compares Node's insert options with Go's.
func (t *turn) checkInsertOptions(node []byte) {
	t.mu.Lock()
	mine := t.insertOpts
	t.mu.Unlock()
	if mine == nil {
		return
	}
	if !sameJSON(mine, node) {
		log.Printf("[turn-row] turn %s: insert options mismatch: Go %s, Node %s", t.p.TurnID, mine, node)
	}
}

// sameJSON: a and b are the same JSON value (key order aside).
func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

// appendInsertOptions is computeInsertOptions' bubble at the active path's
// end (steerGoTurn's fold, a turn that is not a retry).
func appendInsertOptions(path []string) *jsonx.Object {
	ins := jsonx.NewObject()
	if len(path) > 0 {
		ins.Set("parentId", path[len(path)-1])
	} else {
		ins.Set("parentId", nil)
	}
	ins.Set("slotId", nil)
	ins.Set("depth", float64(len(path)))
	ins.Set("appendToActivePath", true)
	return ins
}

// recomputeInsertOptions follows Node's computeInsertOptions after a
// pre-send compaction (its rows moved the path's end): a retry keeps its
// options (the retried row does not move), any other turn takes the active
// path's end.
func (t *turn) recomputeInsertOptions() {
	t.mu.Lock()
	cur := t.insertOpts
	t.mu.Unlock()
	if cur == nil {
		return
	}
	var o map[string]any
	if json.Unmarshal(cur, &o) != nil {
		t.setInsertOptions(nil)
		return
	}
	if _, retry := o["replaceAtMessageId"]; retry {
		return
	}
	if t.r.DB == nil || t.r.DB() == nil {
		t.setInsertOptions(nil)
		return
	}
	db := t.r.DB()
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	path, err := threadActivePath(ctx, db, t.p.ThreadID)
	if err != nil {
		t.setInsertOptions(nil)
		return
	}
	t.setInsertOptions(jsonx.Marshal(appendInsertOptions(path)))
}

// readRowGo is the `read` op in Go (captureSameBubbleContinuation's row
// read): the stored assistant row of the turn's bubble, nil for none or
// another role. ok=false: Node's op reads it — the kill switch, or a Node
// that does not push its aborts and injected parts (the op's answer carries
// them otherwise).
func (t *turn) readRowGo() (m *ai.UIMessage, ok bool) {
	if t.localRows() == nil || !t.p.TouchPush || t.storageID == "" {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	var text sql.NullString
	err := t.r.DB().QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE id = ?`, t.storageID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, true
	}
	if err != nil || !text.Valid {
		return nil, false
	}
	var msg ai.UIMessage
	if json.Unmarshal([]byte(text.String), &msg) != nil {
		return nil, false
	}
	if !t.readRowLogged {
		t.readRowLogged = true
		log.Printf("[turn-row] thread %s: row %s read in Go", t.p.ThreadID, t.storageID)
	}
	if msg.Role != "assistant" {
		return nil, true
	}
	return &msg, true
}
