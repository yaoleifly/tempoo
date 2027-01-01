package threadshttp

// G7 (d) step 7, the idle driver (server/idledrive.go): the pieces of
// handleGenerateResponse's user-message step a Node-less turn runs in Go,
// from electron/server.ts (the title kicked off from the user message,
// the archived chat's revive and the thread_updated after it).

import (
	"context"
	"database/sql"
	"log"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ScheduleSendTitle is scheduleThreadTitleGeneration(threadId,
// [uiMessage], { applyFallback: false }): the title from the user message
// alone. msg is the stored row's message (Node's goRow.message).
func (s *Service) ScheduleSendTitle(ctx context.Context, threadID string, msg any) string {
	if msg == nil {
		return ""
	}
	return s.scheduleTitle(ctx, threadID, []any{msg}, jsonx.Marshal(msg), true)
}

// ReviveOnSend is the step after a send's user message is saved: an
// archived chat comes back, and one marked Done is open again (revivePatch;
// metadata only, updated_at kept), then thread_updated with the row either
// way. byHand: the person wrote it, so a routine's run is listed from now
// on (followUpPatch). false: the thread could not be read or written.
func (s *Service) ReviveOnSend(ctx context.Context, threadID string, byHand bool) bool {
	db, err := s.db()
	if err != nil || threadID == "" {
		return false
	}
	_, err = patchMetadata(ctx, db, threadID, func(meta any) *jsonx.Object {
		patch := revivePatch(meta)
		if byHand {
			patch = followUpPatch(meta, patch)
		}
		return patch
	})
	if err != nil {
		log.Printf("[threads-http] thread %s: revive on send: %v", threadID, err)
	}
	row, err := threadsTable.One(db, `WHERE "id" = ?`, threadID)
	if err != nil || row == nil {
		return false
	}
	s.broadcast(ctx, "thread_updated", row)
	return true
}

// listSteeredRun is followUpPatch for a message that joins the turn at
// work: such a message is no send of its own, so nothing revives there.
func (s *Service) listSteeredRun(ctx context.Context, threadID string) {
	db, err := s.db()
	if err != nil {
		return
	}
	changed, err := patchMetadata(ctx, db, threadID, func(meta any) *jsonx.Object { return followUpPatch(meta, nil) })
	if err != nil {
		log.Printf("[threads-http] thread %s: list the steered run: %v", threadID, err)
	}
	if !changed {
		return
	}
	if row, err := threadsTable.One(db, `WHERE "id" = ?`, threadID); err == nil && row != nil {
		s.broadcast(ctx, "thread_updated", row)
	}
}

// patchMetadata merges patch's keys into the thread's metadata, updated_at
// kept; nothing is written for a nil patch or a thread that is gone.
func patchMetadata(ctx context.Context, db *sql.DB, threadID string, patch func(meta any) *jsonx.Object) (changed bool, err error) {
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		t, err := threadsTable.One(tx, `WHERE "id" = ?`, threadID)
		if err != nil || t == nil {
			return err
		}
		p := patch(t.Val("metadata"))
		if p == nil {
			return nil
		}
		upd := jsonx.NewObject()
		upd.Set("metadata", p)
		_, err = updateRow(tx, threadID, upd, true)
		changed = err == nil
		return err
	})
	return changed && err == nil, err
}

// followUpPatch is thread-auto-archive.ts followUpPatch: revive with
// cronFollowUp for a routine's run the person writes in for the first time.
func followUpPatch(metadata any, revive *jsonx.Object) *jsonx.Object {
	meta, ok := jsonx.AsObject(metadata)
	if !ok || !jsonx.Truthy(meta.Val("isCron")) || jsonx.Truthy(meta.Val("cronFollowUp")) {
		return revive
	}
	if revive == nil {
		revive = jsonx.NewObject()
	}
	revive.Set("cronFollowUp", true)
	return revive
}

// revivePatch is thread-auto-archive.ts revivePatch: nil when the thread
// is neither archived nor done.
func revivePatch(metadata any) *jsonx.Object {
	meta, ok := jsonx.AsObject(metadata)
	if !ok {
		return nil
	}
	p := jsonx.NewObject()
	st, _ := meta.Val("gtdStatus").(string)
	if st == "done" {
		p.Set("gtdStatus", "inbox")
		return p
	}
	if st != "archived" {
		return nil
	}
	from := "inbox"
	if f, ok := meta.Val("archivedFrom").(string); ok && f != "" && f != "archived" && f != "done" {
		from = f
	}
	p.Set("gtdStatus", from)
	p.Set("archivedFrom", nil)
	return p
}

// PresendPersisted is presendPersistCall's op persisted for a Node-less
// turn (Node holds no side of it to take the call): the clues' indexing
// and the indicator's (indexInsertedMessage), then
// broadcastCompactionPersisted — message_updated for each compacted row,
// message_added for the indicator.
func (s *Service) PresendPersisted(ctx context.Context, threadID, indicatorID string, compacted, clues []string) {
	db, err := s.db()
	if err != nil || s.ThreadSync == nil {
		log.Printf("[AutoCompact] thread %s: compaction persisted, but no database for its broadcasts", threadID)
		return
	}
	for _, id := range clues {
		s.timeClues(ctx, id, "AutoCompact")
	}
	for _, id := range compacted {
		row, ok := s.enrichedRow(ctx, db, id)
		if !ok {
			row = s.turnRowForBroadcast(ctx, db, id)
			ok = row != nil
		}
		if !ok {
			log.Printf("[AutoCompact] thread %s: gap: message_updated of the compacted row %s is not one Go broadcasts", threadID, id)
			continue
		}
		if err := s.ThreadSync(ctx, "message_updated", row); err != nil {
			log.Printf("[AutoCompact] thread %s: message_updated of %s: %v", threadID, id, err)
		}
	}
	if s.Reindex == nil || !s.cronPostIndexed(ctx, db, threadID, indicatorID, s.ThreadSync) {
		if _, err := s.threadsRT(ctx, "notice-added", "threadId", threadID, "messageId", indicatorID); err != nil {
			log.Printf("[AutoCompact] thread %s: Node's index and broadcast of %s did not answer: %v", threadID, indicatorID, err)
		}
	}
}
