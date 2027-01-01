package threadshttp

// G4b (PLAN.md "G4b: steering"), the add half: the steering row of a steer
// Go serves for a live Go turn (threads/steeradd.go), as steerGoTurn
// (electron/server.ts) wrote it through appendAtPathEndViaGo:
//
//   - id `user-steer-${Date.now()}`, the message {id, role, parts} with its
//     images in the gallery cache (persistUIMessageImages);
//   - metadata {...messageOriginMetadata(withNormalizedReplyTo(meta)),
//     steering: true};
//   - the insert at the activePath's end, the indexing and the
//     message_added: SaveTurnUser, the same row write a turn's user row
//     takes (S4a).
//
// What Go does not reproduce falls back before a write: a role other than
// user, metadata that is not an object, a time zone Intl would rename, a
// replyTo excerpt Go cannot clean as JavaScript does (G455).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/tzcanon"
)

// steerNow is Date.now() (a var so tests can pin it).
var steerNow = func() int64 { return time.Now().UnixMilli() }

// SaveSteerUser writes the steering row. ok: written; out is SaveTurnUser's
// answer ({ok, id, broadcast}), msg the queue's copy of the message (the
// client's parts, as Node queues them), participation isUserParticipation of
// the row. !ok: nothing was written, why says what Node must do.
func (s *Service) SaveSteerUser(ctx context.Context, threadID string, userMessage, metadata json.RawMessage,
	push func(ctx context.Context, typ string, data any) error, committed func(threadID, rowID, message string),
) (out, msg *jsonx.Object, participation bool, why string) {
	return s.saveSteerUser(ctx, threadID, userMessage, metadata, push, committed, false)
}

// SavePersonalBusyUser (G249) is SaveSteerUser for forkBusyMainTurn's
// row: the message as sent, metadata {...messageOriginMetadata(meta),
// steering: true, personalBusy: true}, appended at the main path's end.
// A voice note (withNormalizedVoice) is Node's.
func (s *Service) SavePersonalBusyUser(ctx context.Context, threadID string, userMessage, metadata json.RawMessage,
	push func(ctx context.Context, typ string, data any) error, committed func(threadID, rowID, message string),
) (out, msg *jsonx.Object, participation bool, why string) {
	return s.saveSteerUser(ctx, threadID, userMessage, metadata, push, committed, true)
}

func (s *Service) saveSteerUser(ctx context.Context, threadID string, userMessage, metadata json.RawMessage,
	push func(ctx context.Context, typ string, data any) error, committed func(threadID, rowID, message string), busy bool,
) (out, msg *jsonx.Object, participation bool, why string) {
	v, err := jsonx.Parse(userMessage)
	um, isObj := jsonx.AsObject(v)
	if err != nil || !isObj {
		return nil, nil, false, "message"
	}
	if um.Val("role") != "user" {
		return nil, nil, false, "role"
	}
	parts, ok := um.Val("parts").([]any)
	if !ok {
		return nil, nil, false, "parts"
	}
	meta, why := steerMetadata(metadata)
	if why != "" {
		return nil, nil, false, why
	}
	if busy {
		if meta.Has("voice") {
			return nil, nil, false, "voice note"
		}
		meta.Set("personalBusy", true)
	}
	id := fmt.Sprintf("user-steer-%d", steerNow())
	msg = jsonx.NewObject()
	msg.Set("id", id)
	msg.Set("role", "user")
	msg.Set("parts", parts)
	participation = steerParticipation(parts, meta)

	in := jsonx.NewObject()
	in.Set("threadId", threadID)
	in.Set("message", string(jsonx.Marshal(msg)))
	in.Set("metadata", string(jsonx.Marshal(meta)))
	in.Set("userParticipation", participation)
	in.Set("parentFromPath", true)
	out = s.SaveTurnUser(ctx, in, push, committed)
	if out.Val("ok") != true {
		f, _ := out.Val("fallback").(string)
		return nil, nil, false, "save: " + f
	}
	if participation {
		s.listSteeredRun(ctx, threadID)
	}
	return out, msg, participation, ""
}

// steerMetadata is {...messageOriginMetadata(withNormalizedReplyTo(meta)),
// steering: true}; why != "" where Go would not write what Node does.
func steerMetadata(raw json.RawMessage) (*jsonx.Object, string) {
	meta := jsonx.NewObject()
	if len(raw) > 0 && string(raw) != "null" {
		v, err := jsonx.Parse(raw)
		o, ok := jsonx.AsObject(v)
		if err != nil || !ok {
			return nil, "metadata"
		}
		meta = o
	}
	if meta.Has("replyTo") {
		norm, why := normalizeReplyTo(meta.Val("replyTo"))
		if why != "" {
			return nil, why
		}
		meta.Delete("replyTo")
		if norm != nil {
			meta.Set("replyTo", norm)
		}
	}
	zone := "unknown"
	if tz, ok := meta.Val("sentAtTimeZone").(string); ok && utf16Len(tz) <= 100 && tz != "" {
		if !tzcanon.Canonical(tz) {
			return nil, "time zone"
		}
		zone = tz
	}
	meta.Set("source", "app")
	meta.Set("sentAtTimeZone", zone)
	meta.Set("steering", true)
	meta.Set("steeringState", "queued")
	return meta, ""
}

// normalizeReplyTo (shared/lib/messageReply.ts): nil for undefined; an excerpt
// replyExcerpt would change is Node's.
func normalizeReplyTo(v any) (*jsonx.Object, string) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, "" // falsy, a primitive; an array has no messageId
	}
	str := func(k string) string {
		s, _ := o.Val(k).(string)
		return jsonx.TrimJS(s)
	}
	messageID, threadID := str("messageId"), str("threadId")
	if messageID == "" || utf16Len(messageID) > 200 || utf16Len(threadID) > 200 || strings.HasPrefix(messageID, "optimistic-") {
		return nil, ""
	}
	raw, _ := o.Val("excerpt").(string)
	excerpt, ok := replyExcerpt(raw) // G455
	if !ok {
		return nil, "replyTo excerpt"
	}
	role := "assistant"
	if o.Val("role") == "user" {
		role = "user"
	}
	out := jsonx.NewObject()
	out.Set("messageId", messageID)
	out.Set("threadId", threadID)
	out.Set("role", role)
	out.Set("excerpt", excerpt)
	return out, ""
}

// steerParticipation is isUserParticipation(row) of a steering row: a user
// row, no parent tool call, source 'app'.
func steerParticipation(parts []any, meta *jsonx.Object) bool {
	if jsonx.Truthy(meta.Val("isCompactionIndicator")) || jsonx.Truthy(meta.Val("automated")) {
		return false
	}
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok || po.Val("type") != "text" {
			continue
		}
		first, isStr := po.Val("text").(string)
		return !isStr || !strings.HasPrefix(first, `[System Event - CronJob "`)
	}
	return true
}

// NormalizeReplyTo is normalizeReplyTo for a send's entry: nil when the
// replyTo is dropped; why != "" when the excerpt is Node's.
func NormalizeReplyTo(v any) (*jsonx.Object, string) { return normalizeReplyTo(v) }

var errSteerStateUnchanged = errors.New("steering state unchanged")

// MarkSteeringState sets metadata.steeringState ("delivered" or "dropped") on
// the specified steering message IDs in threadID and broadcasts message_updated
// for each updated row. Accepts raw UI IDs ("user-steer-...") or full storage
// row IDs ("<threadID>--user-steer-..."). Returns the updated row IDs.
func (s *Service) MarkSteeringState(
	ctx context.Context,
	threadID string,
	ids []string,
	state string,
	push func(ctx context.Context, typ string, data any) error,
) []string {
	if threadID == "" || len(ids) == 0 || (state != "delivered" && state != "dropped") {
		return nil
	}
	db, err := s.db()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	var updated []string
	prefix := threadID + "--"
	for _, rawID := range ids {
		if rawID == "" {
			continue
		}
		rowID := rawID
		if !strings.HasPrefix(rowID, prefix) {
			rowID = prefix + rawID
		}
		if seen[rowID] {
			continue
		}
		seen[rowID] = true
		out, _, missing, err := writeMessageMetadata(ctx, db, rowID, func(current any) (*jsonx.Object, error) {
			if curObj, ok := jsonx.AsObject(current); ok && curObj.Val("steeringState") == state {
				return nil, errSteerStateUnchanged
			}
			patch := jsonx.NewObject()
			patch.Set("steeringState", state)
			return patch, nil
		}, false)
		if err != nil || missing {
			continue
		}
		updated = append(updated, rowID)
		if push != nil && out != nil {
			_ = push(ctx, "message_updated", out)
		}
	}
	return updated
}
