package threadshttp

import (
	"database/sql"
	"log"
	"net/http"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ownsLiveDelivery reports whether a generating thread is owned by a
// Node-less Go turn (streaming or already past its stream in genreg), so Go
// should resolve the delivery rather than deferring to Node before work like
// StoreVoiceNote runs.
func (s *Service) ownsLiveDelivery(threadID string) bool {
	if s.NodeLessTurn != nil {
		if storage, ok := s.NodeLessTurn(threadID); ok && storage != "" {
			return true
		}
	}
	return s.LocalGen != nil && s.LocalGen(threadID)
}

// resolveLiveDelivery resolves target message ownership while threadID is
// generating (exact parity with electron/threadFileDelivery.ts
// resolveThreadFileMessage):
//   - streaming Node-less Go turn: matches requested (or attaches when
//     requested is empty), or writes 409 "File delivery turn is no longer active";
//   - non-streaming Node-less Go turn (finalizing/stopping/retry backoff):
//     writes 409 "File delivery turn is no longer active" (with requested) or
//     409 "Assistant message is not ready for delivery" (without requested);
//   - any other live turn (Node or Node-prepared Go turn): awaits the live
//     row if requested matches an active Go turn, then defers to Node.
//
// When handled is true and targetID is "", the 409 response was already written.
func (s *Service) resolveLiveDelivery(w http.ResponseWriter, r *http.Request, threadID, requested, label string) (targetID string, handled bool, err error) {
	if s.NodeLessTurn != nil {
		if storage, ok := s.NodeLessTurn(threadID); ok && storage != "" {
			if requested != "" && requested != storage {
				httpx.Error(w, r, http.StatusConflict, "File delivery turn is no longer active")
				return "", true, nil
			}
			return storage, true, nil
		}
	}
	if s.LocalGen != nil && s.LocalGen(threadID) {
		if requested != "" {
			httpx.Error(w, r, http.StatusConflict, "File delivery turn is no longer active")
		} else {
			httpx.Error(w, r, http.StatusConflict, "Assistant message is not ready for delivery")
		}
		return "", true, nil
	}
	if requested != "" && s.AwaitLiveRow != nil {
		s.AwaitLiveRow(r.Context(), threadID, requested)
	}
	return "", false, httpx.DeferBecause(label + ": live turn not Go's")
}

// attachLiveMetadata updates messageID's metadata inside a write transaction
// and broadcasts message_updated, matching Node's live-turn send-document and
// send-voice paths.
func (s *Service) attachLiveMetadata(
	w http.ResponseWriter,
	r *http.Request,
	threadID, messageID, unavailableMsg, label string,
	apply func(meta *jsonx.Object) error,
) error {
	if s.ThreadSync == nil {
		return httpx.DeferBecause(label + ": no thread sync")
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	if s.AwaitLiveRow != nil {
		s.AwaitLiveRow(ctx, threadID, messageID)
	}
	var out *jsonx.Object
	var unavailable bool
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		row, err := messagesTable.One(tx, `WHERE "id" = ?`, messageID)
		if err != nil {
			return errDefer
		}
		if row == nil {
			unavailable = true
			return nil
		}
		if rt, _ := row.Val("threadId").(string); rt != threadID {
			unavailable = true
			return nil
		}
		msg, ok := jsonx.AsObject(row.Val("message"))
		if !ok || msg.Val("role") != "assistant" {
			unavailable = true
			return nil
		}
		if bad, err := surrogateCols(tx, []string{messageID}); err != nil || bad {
			return errDefer
		}
		meta, ok := spreadBase(row.Val("metadata"))
		if !ok {
			return errDefer
		}
		if err := apply(meta); err != nil {
			return err
		}
		if u := meta.Val("usage"); jsonx.Truthy(u) {
			uo, ok := jsonx.AsObject(u)
			if !ok {
				return errDefer
			}
			meta.Set("usage", uo.Clone())
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "chat_messages" SET "metadata" = ?, "updated_at" = ? WHERE "chat_messages"."id" = ?`,
			string(jsonx.Marshal(meta)), dbrow.Now(), messageID); err != nil {
			return err
		}
		var rereadErr error
		out, _, rereadErr = rereadForBroadcast(tx, messageID)
		if rereadErr != nil {
			return rereadErr
		}
		if img, err := imageLike(out.Val("message")); err != nil {
			return errDefer
		} else if img && !s.imageRowForBroadcast(tx, out) {
			return errDefer
		}
		return nil
	})
	if err != nil {
		return err
	}
	if unavailable {
		httpx.Error(w, r, http.StatusConflict, unavailableMsg)
		return nil
	}
	log.Printf("[threads-live] %s thread %s: attached to live Go turn row %s", label, threadID, messageID)
	s.broadcast(ctx, "message_updated", out)
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", messageID)
	o.Set("injected", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// mergeEndResourcesMeta is electron/threadFileDelivery.ts
// deliverEndResource(current?.endResources, resource): preserves existing
// entries in order and deduplicates by type + path/target. A file sent again
// with a caption takes the new one, in its old place.
func mergeEndResourcesMeta(meta *jsonx.Object, resource *jsonx.Object) error {
	var existing []any
	if v, has := meta.Get("endResources"); has {
		switch x := v.(type) {
		case []any:
			existing = x
		case nil:
			return errDefer // [...null] throws in JS
		default:
			return errDefer
		}
	}
	all := make([]any, 0, len(existing)+1)
	all = append(all, existing...)
	all = append(all, resource)
	seen := map[string]int{}
	merged := make([]any, 0, len(all))
	for i, item := range all {
		ro, ok := jsonx.AsObject(item)
		if !ok {
			return errDefer
		}
		typ, ok := endResourceKeyPart(ro, "type")
		if !ok {
			return errDefer
		}
		field := "target"
		if ro.Val("type") == "file" {
			field = "path"
		}
		target, ok := endResourceKeyPart(ro, field)
		if !ok {
			return errDefer
		}
		key := typ + ":" + target
		if at, ok := seen[key]; ok {
			if i == len(existing) && jsonx.Truthy(resource.Val("description")) {
				merged[at] = item
			}
			continue
		}
		seen[key] = len(merged)
		merged = append(merged, item)
	}
	meta.Set("endResources", merged)
	return nil
}

func endResourceKeyPart(o *jsonx.Object, k string) (string, bool) {
	v, has := o.Get(k)
	if !has {
		return "undefined", true
	}
	switch x := v.(type) {
	case string:
		return x, true
	case nil:
		return "null", true
	default:
		return "", false
	}
}
