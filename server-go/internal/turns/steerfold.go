// G4b (PLAN.md "G4b: steering"): a Go turn's steering fold in Go.
//
// streamTurn's fold (goTurnTakeSteering, POST /__alma_go/turn/steering
// take) did, in Node:
//
//   - take the thread's queue (pendingSteeringMessages) and convert the
//     steers to model messages (steeringModelMessages);
//   - push the steers onto turn.messages;
//   - settle the bubble the fold leaves behind (settleSteeredBubble) and drop
//     its queued part injections (pendingMessagePartInjections);
//   - move the in-flight registration to a fresh assistant row
//     (inflightAssistantMessages, attempt.messageStorageId) placed at the
//     active path's end (insert options), and clear capturedStreamError.
//
// Go now owns the fold: the queue's bodies (genreg, B30), the conversion
// (ConvertHistory, the history port), the new row's ids, its insert options
// and the decision whether the old bubble needs settling. What other Node
// code still reads stays Node memory — its queue (late steers, stop,
// channels), turn.messages, the in-flight registration, the injections and
// the attempt's row — and Node receives the fold as a one-way steer_folded
// frame on the bridge socket, in order before the new row's first write,
// and applies it to that memory. The old bubble's settle write (rare: a
// provider that never ended a reasoning or text part) stays Node's
// updateMessageContent, run when the frame says so.
//
// Node's take still runs where Go would not reproduce it: a steer with a file
// part (the attachment pipeline) or one converting to images (the vision
// strip), a queue Go holds no bodies for, a conversion fallback, no socket.
// A Node-less turn has no such take: Go runs its files too, and a fold it
// refuses ends the turn (steerfold_local.go).
//
// Kill switch: ALMA_NODE_GEN_STEERING=1 (also ALMA_NODE_GEN_OWNER /
// ALMA_NODE_GEN_REGISTRY).
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SteeringInGoEnabled is G4b's switch.
func SteeringInGoEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_STEERING") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// SteerFoldPusher sends a steer_folded frame to Node on the bridge socket
// and waits until Node has applied it (*threads.Service).
type SteerFoldPusher interface {
	PushSteerFolded(ctx context.Context, frame []byte) error
}

// steerFold is a fold Go ran.
type steerFold struct {
	steers                 []ai.ModelMessage
	storageID, uiMessageID string
	insert                 []byte // the new bubble's insert options
}

// foldSteersInGo runs the fold, or answers why Node's take must run it.
// Nothing is changed (here or in Node) unless it returns a fold.
func (t *turn) foldSteersInGo() (*steerFold, string) {
	if !SteeringInGoEnabled() {
		return nil, "kill switch"
	}
	// G7 (d): a Node-less turn's fold is all Go's — Node holds neither the
	// queue nor the turn, so no frame goes out (steerfold_local.go).
	local := t.nodeLess()
	pusher, ok := t.r.Threads.(SteerFoldPusher)
	switch {
	case t.r.SteerBodies == nil || t.r.DB == nil || t.r.DB() == nil:
		return nil, "no socket"
	case local && t.r.SteerTake == nil:
		return nil, "no local take"
	case !local && !ok:
		return nil, "no socket"
	}
	threadID := t.p.ThreadID
	ids, bodies := t.r.SteerBodies(threadID)
	if len(ids) == 0 || len(bodies) != len(ids) {
		return nil, "bodies not in Go"
	}
	files := slices.ContainsFunc(bodies, steerHasFilePart)
	if files && !local {
		return nil, "file part"
	}
	steers, err := ConvertHistory(&TurnHistoryRequest{Messages: bodies})
	switch {
	case err != nil:
		return nil, err.Error()
	case files:
		var why string
		if steers, why = t.steerFilesLocal(steers); why != "" {
			return nil, why
		}
	case messagesContainImages(steers):
		return nil, "images"
	}
	db := t.r.DB()
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	prev := t.storageID
	settle := false
	if prev != "" {
		if settle, err = bubbleNeedsSettle(ctx, db, prev); err != nil {
			return nil, "bubble read: " + err.Error()
		}
	}
	path, err := threadActivePath(ctx, db, threadID)
	if err != nil {
		return nil, "thread read: " + err.Error()
	}
	uiID := dbrow.NewID()
	storageID := threadID + "--" + uiID

	ins := appendInsertOptions(path)
	if local {
		if settle {
			if why := t.settleSteeredLocal(ctx, db, prev); why != "" {
				return nil, why
			}
		}
		if files {
			t.recordSteerFiles(ctx)
		}
		t.r.SteerTake(threadID, ids)
		t.markSteeringDelivered(ids)
		log.Printf("[turns] turn %s: steering fold of %d message(s) run in Go (Node-less turn)", t.p.TurnID, len(ids))
		return &steerFold{steers: steers, storageID: storageID, uiMessageID: uiID, insert: jsonx.Marshal(ins)}, ""
	}
	idList := make([]any, len(ids))
	for i, id := range ids {
		idList[i] = id
	}
	env := jsonx.NewObject()
	env.Set("type", "__alma_go")
	env.Set("op", "steer_folded")
	env.Set("turnId", t.p.TurnID)
	env.Set("threadId", threadID)
	env.Set("ids", idList)
	env.Set("prevStorageId", prev)
	env.Set("settle", settle)
	env.Set("messageStorageId", storageID)
	env.Set("uiMessageId", uiID)
	env.Set("insertOptions", ins)
	if err := pusher.PushSteerFolded(ctx, jsonx.Marshal(env)); err != nil {
		return nil, "push: " + err.Error()
	}
	t.markSteeringDelivered(ids)
	log.Printf("[turns] turn %s: steering fold of %d message(s) run in Go", t.p.TurnID, len(ids))
	return &steerFold{steers: steers, storageID: storageID, uiMessageID: uiID, insert: jsonx.Marshal(ins)}, ""
}

const steerSkippedToolOutput = "Tool execution was skipped because the user sent a new steering message. Read the user's message first before deciding whether to run this tool."

// deferToolCallsForSteer returns StreamTextOptions.DeferToolCalls for standard
// (non-ACP) turns: if a steering message is already queued when the model
// finishes streaming tool calls, skip launching them so the steer is folded
// immediately instead of blocking behind a long tool call (e.g. alma lead wait).
func (t *turn) deferToolCallsForSteer(isACP bool) func(string) (bool, any) {
	if isACP {
		return nil
	}
	return func(toolName string) (bool, any) {
		if toolName == attemptCompletionTool || t.isAborted() || !t.steeringPending() {
			return false, nil
		}
		log.Printf("[turns] turn %s: skipping pending %s tool launch due to queued steering message", t.p.TurnID, toolName)
		return true, steerSkippedToolOutput
	}
}

func (t *turn) markSteeringDelivered(ids []string) {
	if len(ids) == 0 || t.r == nil || t.r.MarkSteeringState == nil || t.p == nil || t.p.ThreadID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeCallTimeout)
	defer cancel()
	t.r.MarkSteeringState(ctx, t.p.ThreadID, ids, "delivered")
}

// settleSteerInterruptedParts settles any streaming text/reasoning or unfinished
// tool parts left in latest when a soft ACP session/cancel interrupted the
// prompt for a mid-turn steer, so the bubble left above the steer never keeps a
// stuck spinner.
func settleSteerInterruptedParts(parts []ai.UIMessagePart) bool {
	changed := false
	for i := range parts {
		p := &parts[i]
		if (p.Type == "text" || p.Type == "reasoning") && p.State == "streaming" {
			p.State = "done"
			changed = true
		} else if (strings.HasPrefix(p.Type, "tool-") || p.Type == "dynamic-tool") && stoppableToolStates[p.State] {
			msg := "Interrupted by steering message"
			p.State = ai.ToolStateOutputError
			p.ErrorText = &msg
			changed = true
		}
	}
	return changed
}

// steerHasFilePart: steeringModelMessages' hasFileParts (a part of type
// "file"), the attachment pipeline: Go's for a Node-less turn
// (steerFilesLocal), else Node's.
func steerHasFilePart(body json.RawMessage) bool {
	var m struct {
		Parts []struct {
			Type string `json:"type"`
		} `json:"parts"`
	}
	if json.Unmarshal(body, &m) != nil {
		return true
	}
	for _, p := range m.Parts {
		if p.Type == "file" {
			return true
		}
	}
	return false
}

// bubbleNeedsSettle: settleFinishedStepParts of the row's parts is not null
// (a reasoning or text part still `streaming`). No row: nothing to settle.
func bubbleNeedsSettle(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || !raw.Valid {
		return false, err
	}
	var m struct {
		Parts []struct {
			Type  string `json:"type"`
			State any    `json:"state"`
		} `json:"parts"`
	}
	if err := json.Unmarshal([]byte(raw.String), &m); err != nil {
		return false, err
	}
	for _, p := range m.Parts {
		if (p.Type == "reasoning" || p.Type == "text") && p.State == "streaming" {
			return true, nil
		}
	}
	return false, nil
}

// threadActivePath is the thread metadata's activePath (Array.isArray, else
// empty), as the take read it.
func threadActivePath(ctx context.Context, db *sql.DB, threadID string) ([]string, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !raw.Valid) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return nil, nil
	}
	meta, ok := jsonx.AsObject(v)
	if !ok {
		return nil, nil
	}
	arr, ok := meta.Val("activePath").([]any)
	if !ok {
		return nil, nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			// The take's insert options use the last entry as is; a
			// non-string id is not a path Go writes.
			return nil, errors.New("non-string activePath entry")
		}
		out = append(out, s)
	}
	return out, nil
}
