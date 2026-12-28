package turns

// G7 (d): the steering fold of a Node-less turn (steerfold.go's local
// branch). Node holds neither the queue (the registry's, genreg
// SteerAppend) nor the turn, so the fold sends no steer_folded frame: the
// folded ids leave the registry's queue (Runner.SteerTake) and the bubble
// the fold leaves behind is settled here — Node's settleSteeredBubble:
//
//	parts = settleFinishedStepParts(row.message.parts)  // reasoning/text
//	                                                     // streaming → done
//	updateMessageContent(id, {...row.message, parts})    // message, updatedAt,
//	                                                     // gallery sync, FTS
//	broadcast message_updated (enrich, extractAndPersistImages)
//
// A bubble Go would not write as Node's update does (images, a part Go's
// stream write transforms, a row that does not parse as Node's does)
// leaves the fold undone: the steers stay queued and the turn's end starts
// the follow-up turn with them. The runner ends the turn there: while a
// steer is queued every tool call is skipped for it, so going on would only
// tell the model to read a message it cannot see.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"path/filepath"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// steerFilesLocal is steeringModelMessages' steps after the conversion for
// steers with files: processFilePartsToText, then the strip for a model that
// does not see. why names a file Go does not process (a PDF, one not in the
// gallery cache, a remote workspace's copy).
func (t *turn) steerFilesLocal(steers []ai.ModelMessage) (out []ai.ModelMessage, why string) {
	switch {
	case t.r.DataDir == "":
		return nil, "file part: no data dir"
	case t.p.WorkspaceHostID != nil && *t.p.WorkspaceHostID != "":
		return nil, "file part: a remote workspace"
	}
	out, why = processFilePartsInGo(steers, filepath.Join(t.r.DataDir, "gallery_cache"), filepath.Join(t.r.DataDir, "attachments"))
	if why != "" {
		return nil, "file part: " + why
	}
	return stripImagesForNonVisionModel(out, t.p.TurnVisionInput), ""
}

// recordSteerFiles is steeringModelMessages' recordAttachments: a record that
// fails does not drop the steer.
func (t *turn) recordSteerFiles(ctx context.Context) {
	if !(presendCarrier{t: t}).RecordTurnFiles(ctx, t.p.ThreadID) {
		log.Printf("[turns] turn %s: the steering files were not recorded", t.p.TurnID)
	}
}

// settleSteeredLocal settles the bubble id, or answers why the fold must not
// run (nothing was written then).
func (t *turn) settleSteeredLocal(ctx context.Context, db *sql.DB, id string) string {
	row, err := readFinalizeRow(ctx, db, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "" // `if (!row) return`
	case err != nil:
		return "settle read: " + err.Error()
	}
	if !settleFinishedStepParts(row.parts) {
		return ""
	}
	stored, images := t.rowPlan(jsonx.Marshal(row.message))
	switch {
	case stored == nil:
		return "settle: a row Node writes"
	case images:
		return "settle: images"
	}
	err = func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `UPDATE chat_messages SET message = ?, updated_at = ? WHERE id = ?`, string(stored), dbrow.Now(), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return sql.ErrNoRows
		}
		// syncGalleryImagesForMessage of a row with no images.
		if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if errors.Is(err, sql.ErrNoRows) {
		return "" // gone meanwhile: updateMessageContent answers undefined
	}
	if err != nil {
		return "settle write: " + err.Error()
	}
	t.reindex("steer settle", id)
	log.Printf("[turns] turn %s: steered bubble %s settled in Go", t.p.TurnID, id)
	switch {
	case t.r.BroadcastRow == nil || t.r.Threads == nil:
		localGap(t, "the settled bubble is not broadcast (no row broadcast)")
	default:
		if b := t.r.BroadcastRow(ctx, id); b == nil {
			localGap(t, "the settled bubble is not one Go broadcasts")
		} else if err := t.r.Threads.Broadcast(ctx, "message_updated", b, nil); err != nil {
			log.Printf("[turns] turn %s: settled bubble message_updated: %v", t.p.TurnID, err)
		}
	}
	return ""
}

// settleFinishedStepParts sets every reasoning / text part still
// `streaming` to `done`, in place ({...part, state: 'done'} keeps the key's
// place); false: nothing changed (Node's null).
func settleFinishedStepParts(parts []any) bool {
	changed := false
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		if typ := po.Val("type"); (typ == "reasoning" || typ == "text") && po.Val("state") == "streaming" {
			po.Set("state", "done")
			changed = true
		}
	}
	return changed
}
