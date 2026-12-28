package threadshttp

// G7 (d) step 2, part 1 (PLAN.md "(d) handoff"): the assistant row of a Go
// turn, written in Go — goTurnWriteRow's `first` and `stopped` ops
// (electron/server.ts) for a row none of Node's storage transforms touch
// (turns decides that: no image, no oversized tool output, no -0):
//
//   - first: addMessageForTurn (msgtree.Insert with the turn's insert
//     options: one transaction, CLAUDE.md rule 9), indexInsertedMessage (the
//     gallery sync of an image-less row and FTS; an assistant row has no time
//     clues), the reasoningDuration metadata when reasoning just ended, and
//     the row enrichMessageForBroadcast sends as message_added;
//   - stopped: addMessage's update path (the message, the gallery sync; no
//     FTS: skipFtsIndex), updateMessageMetadata(id, {stopped: true}), and
//     the row for message_updated.
//
// The caller broadcasts the row on the turn's socket (turns.Broadcaster), so
// it goes out where Node's did. A nil row means Node's op runs: nothing was
// written, or (written) the op's update path redoes the row idempotently —
// addMessage finds it and rewrites the message, the gallery rows and FTS.

import (
	"context"
	"database/sql"
	"log"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgtree"
)

// turnInsertRequest is addMessageForTurn's row_insert for insert options
// opts (TurnInsertOptions); ok=false for an option this port does not
// reproduce (metadata, parentToolCallId) or a value of the wrong type.
func turnInsertRequest(threadID, rowID string, stored []byte, opts []byte) (msgtree.Request, bool) {
	req := msgtree.Request{
		ThreadID: threadID,
		Row:      msgtree.Row{ID: rowID, Message: string(stored), Metadata: "{}", SlotID: rowID},
		Role:     "assistant",
	}
	v, err := jsonx.Parse(opts)
	o, isObj := jsonx.AsObject(v)
	if err != nil || !isObj {
		return req, false
	}
	for _, k := range o.Keys() {
		switch val := o.Val(k); k {
		case "parentId":
			switch p := val.(type) {
			case nil:
			case string:
				req.Row.ParentID = &p
			default:
				return req, false
			}
		case "slotId":
			switch sl := val.(type) {
			case nil:
			case string:
				req.Row.SlotID = sl
			default:
				return req, false
			}
		case "depth":
			switch d := val.(type) {
			case nil:
			case float64:
				req.Row.Depth = d
			default:
				return req, false
			}
		case "appendToActivePath":
			req.AppendToActivePath = val == true
		case "replaceAtMessageId":
			switch r := val.(type) {
			case nil:
			case string:
				req.ReplaceAt = r // `|| undefined`: "" is none
			default:
				return req, false
			}
		default:
			// metadata, parentToolCallId, skipFtsIndex: never in a turn's
			// insert options; Node's op handles one that is.
			return req, false
		}
	}
	return req, true
}

// InsertTurnAssistant is the `first` op: the row's insert, indexing and
// reasoningDuration, then the enriched row for message_added. written
// reports whether the row was committed (row nil: the rest is Node's op).
func (s *Service) InsertTurnAssistant(ctx context.Context, threadID, rowID string, stored, insertOptions []byte, reasoningSeconds *float64) (row *jsonx.Object, written bool) {
	db, err := s.db()
	if err != nil || s.Reindex == nil {
		return nil, false
	}
	req, ok := turnInsertRequest(threadID, rowID, stored, insertOptions)
	if !ok {
		log.Printf("[turn-row] thread %s: insert options Go does not reproduce; Node writes %s", threadID, rowID)
		return nil, false
	}
	if s.ThreadBotAuthor != nil {
		if ba := s.ThreadBotAuthor(ctx, threadID); ba != nil {
			md := jsonx.NewObject()
			md.Set("botAuthor", ba)
			req.Row.Metadata = jsonx.MarshalString(md)
		}
	}
	if err := msgtree.Insert(ctx, db, req); err != nil {
		return nil, false // ErrDefer (an existing row, …) or a failure: nothing written
	}
	// indexInsertedMessage: the gallery sync, FTS.
	if _, err := db.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, rowID); err != nil {
		log.Printf("[turn-row] thread %s: gallery sync of %s: %v — Node's op redoes it", threadID, rowID, err)
		return nil, true
	}
	handled, err := s.Reindex(ctx, db, rowID)
	if !handled {
		return nil, true
	}
	if err != nil {
		log.Printf("Error updating FTS for message: %v", err)
	}
	if reasoningSeconds != nil {
		patch := jsonx.NewObject()
		patch.Set("reasoningDuration", *reasoningSeconds)
		if _, _, missing, err := writeMessageMetadata(ctx, db, rowID, func(any) (*jsonx.Object, error) { return patch, nil }, false); err != nil || missing {
			return nil, true
		}
	}
	if row = s.turnRowForBroadcast(ctx, db, rowID); row == nil {
		return nil, true
	}
	return row, true
}

// StopTurnAssistant is the `stopped` op for the settled message stored:
// the row's update, {stopped: true}, and the enriched row for
// message_updated. nil: Node's op (a missing row is its insert path).
func (s *Service) StopTurnAssistant(ctx context.Context, rowID string, stored []byte) *jsonx.Object {
	db, err := s.db()
	if err != nil {
		return nil
	}
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE chat_messages SET message = ? WHERE id = ?`, string(stored), rowID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errDefer
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, rowID)
		return err
	})
	if err != nil {
		return nil
	}
	out, _, missing, err := writeMessageMetadata(ctx, db, rowID, func(cur any) (*jsonx.Object, error) {
		patch := jsonx.NewObject()
		patch.Set("stopped", true)
		if o, ok := jsonx.AsObject(cur); !ok || !jsonx.Truthy(o.Val("turnEndReason")) {
			patch.Set("turnEndReason", "abort")
		}
		return patch, nil
	}, true)
	if err != nil || missing {
		return nil
	}
	return out
}

// MarkReasoningDuration is the `stream` op's reasoning-end metadata write:
// updateMessageMetadata(rowID, {reasoningDuration: seconds}), not broadcast.
// false: nothing written (Node's op writes it).
func (s *Service) MarkReasoningDuration(ctx context.Context, rowID string, seconds float64) bool {
	db, err := s.db()
	if err != nil {
		return false
	}
	patch := jsonx.NewObject()
	patch.Set("reasoningDuration", seconds)
	_, _, missing, err := writeMessageMetadata(ctx, db, rowID, func(any) (*jsonx.Object, error) { return patch, nil }, false)
	return err == nil && !missing
}

// MarkLoadedTools writes the tools a reply still being written has active:
// updateMessageMetadata(rowID, {loadedTools: tools}), not broadcast. false:
// nothing written.
func (s *Service) MarkLoadedTools(ctx context.Context, rowID string, tools []string) bool {
	db, err := s.db()
	if err != nil {
		return false
	}
	list := make([]any, len(tools))
	for i, n := range tools {
		list[i] = n
	}
	patch := jsonx.NewObject()
	patch.Set("loadedTools", list)
	_, _, missing, err := writeMessageMetadata(ctx, db, rowID, func(any) (*jsonx.Object, error) { return patch, nil }, false)
	return err == nil && !missing
}

// turnRowForBroadcast is enrichMessageForBroadcast(extractAndPersistImages(
// getMessageById(id))): an image-less row, or one with images
// extractAndPersistImages leaves as it is (imageRowForBroadcast); nil for
// any other.
func (s *Service) turnRowForBroadcast(ctx context.Context, db *sql.DB, id string) *jsonx.Object {
	var out *jsonx.Object
	err := readTx(ctx, db, func(tx dbtx) error {
		row, err := messagesTable.One(tx, `WHERE "id" = ?`, id)
		if err != nil || row == nil {
			return errDefer
		}
		img, err := imageLike(row.Val("message"))
		if err != nil {
			return errDefer
		}
		if out, _, err = rereadForBroadcast(tx, id); err != nil {
			return err
		}
		if img && !s.imageRowForBroadcast(tx, out) {
			return errDefer
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}

// TurnAssistantForBroadcast (G7 (d) step 4) is finalizeTurn's
// message_updated row for a Node-less turn: the stored row as
// enrichMessageForBroadcast(extractAndPersistImages(...)) sends it, nil for
// a row whose images extractAndPersistImages would rewrite, or none.
func (s *Service) TurnAssistantForBroadcast(ctx context.Context, rowID string) *jsonx.Object {
	db, err := s.db()
	if err != nil {
		return nil
	}
	return s.turnRowForBroadcast(ctx, db, rowID)
}
