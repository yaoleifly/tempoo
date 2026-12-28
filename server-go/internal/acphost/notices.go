package acphost

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const acpBackgroundNoticePrefix = "[Background update posted in this thread while idle — not typed by the user]"

// What a kept session missed while another model answered (the person switched
// models, or a backup stood in: chat.fallbackModels) is told under these.
const (
	acpMissedUserPrefix  = "[Earlier in this conversation: the user wrote this and another model answered it — for your information, not a new request]"
	acpMissedReplyPrefix = "[Earlier in this conversation: the reply another model gave]"
)

// The latest of what was missed is enough; the oldest is left out.
const (
	acpMissedRows      = 40
	acpMissedBytes     = 48_000
	acpMissedTextBytes = 16_000
)

type noticeRow struct {
	id       string
	uiID     string
	role     string
	text     string
	personal bool
	threadN  bool
	skip     bool
}

// notice reports whether the row was put into the thread by Alma.
func (r *noticeRow) notice() bool {
	return r.role == "assistant" && (r.personal || r.threadN)
}

// trailingNoticesForACP reads what a reused session has not seen, right before
// the current trailing user turn on the thread's active path: out-of-band
// notices (pn-* personal / herdr completion reports, cron notices, or thread
// notices sitting before a personal notice), and the turns another provider's
// model answered since providerID's agent last did.
//
// A reused session is sent the trailing user messages only
// (ConvertMessagesToACP), so everything else has to be told to it here.
//
// Why trailing threadNotices after the last personal notice are omitted here:
// noticesForModel turns them into user messages, and Go's ConvertMessagesToACP
// already includes consecutive trailing user messages on reused sessions.
// Personal notices stay role:"assistant", which breaks that trailing-user slice
// and caused reused ACP sessions to miss pn-* completion reports (Discord: lantian_x).
func trailingNoticesForACP(ctx context.Context, db *sql.DB, threadID, providerID string) []acp.PendingNotice {
	if db == nil || threadID == "" {
		return nil
	}
	var rev []noticeRow
	current, missed, size := true, false, 0
	eachActiveRowBack(ctx, db, threadID, func(r noticeRow) bool {
		if r.role == "user" {
			// The current user turn, including any folded steers.
			if current {
				return true
			}
			// One the session was sent itself, unless another model answered.
			if !missed {
				return false
			}
		}
		current = false
		if r.role != "user" && !r.notice() {
			if r.role != "assistant" || !answeredByAnother(ctx, db, r.id, providerID) {
				return false
			}
			missed = true
		}
		if r.skip || r.text == "" {
			return true
		}
		if !r.notice() {
			r.text = clipText(r.text, acpMissedTextBytes)
		}
		size += len(r.text)
		if missed && (len(rev) >= acpMissedRows || size > acpMissedBytes) {
			return false
		}
		rev = append(rev, r)
		return true
	})
	slices.Reverse(rev)

	// Trim trailing threadNotice items that sit strictly after the last personal
	// notice or reply (or when there is none at all): ConvertMessagesToACP
	// already carries trailing consecutive user messages (including converted
	// threadNotice rows) on reused Go ACP sessions.
	end := len(rev)
	for end > 0 && rev[end-1].threadN && !rev[end-1].personal {
		end--
	}
	rev = rev[:end]
	if len(rev) == 0 {
		return nil
	}

	out := make([]acp.PendingNotice, 0, len(rev))
	for _, r := range rev {
		prefix := acpBackgroundNoticePrefix
		switch {
		case r.role == "user":
			prefix = acpMissedUserPrefix
		case !r.notice():
			prefix = acpMissedReplyPrefix
		case r.threadN && !r.personal:
			prefix = threadshttp.ThreadNoticePrefix
		}
		out = append(out, acp.PendingNotice{
			ID:   r.id,
			Text: prefix + "\n\n" + r.text,
		})
	}
	return out
}

// answeredByAnother reports whether another provider's model wrote the reply,
// as its usage row says. A reply with no usage row counts as the agent's own:
// better to tell too little than to repeat what it said itself.
func answeredByAnother(ctx context.Context, db *sql.DB, messageID, providerID string) bool {
	var by sql.NullString
	if db.QueryRowContext(ctx, `SELECT provider_id FROM usage_records WHERE message_id = ? ORDER BY timestamp DESC LIMIT 1`, messageID).Scan(&by) != nil {
		return false
	}
	// usage_records keeps an id up to its first colon ("plugin:x" → "plugin").
	own, _, _ := strings.Cut(providerID, ":")
	return by.String != "" && own != "" && by.String != own
}

// clipText is s cut to n bytes, at a whole character.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "\n[… cut]"
}

// eachActiveRowBack calls yield with the rows of the thread's active path from
// the last one back, until yield returns false. The rows are read one by one,
// so a long thread is not scanned for its end.
func eachActiveRowBack(ctx context.Context, db *sql.DB, threadID string, yield func(noticeRow) bool) {
	var metaRaw sql.NullString
	var activePath []string
	if err := db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&metaRaw); err == nil && metaRaw.Valid && metaRaw.String != "" {
		if v, err := jsonx.Parse([]byte(metaRaw.String)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				if arr, ok := o.Val("activePath").([]any); ok {
					for _, x := range arr {
						if s, ok := x.(string); ok && s != "" {
							activePath = append(activePath, s)
						}
					}
				}
			}
		}
	}

	if len(activePath) > 0 {
		for _, id := range slices.Backward(activePath) {
			var msgRaw, rowMeta sql.NullString
			if db.QueryRowContext(ctx, `SELECT message, metadata FROM chat_messages WHERE id = ?`, id).Scan(&msgRaw, &rowMeta) != nil {
				continue
			}
			if !yield(parseNoticeRow(threadID, id, msgRaw.String, rowMeta.String)) {
				return
			}
		}
		return
	}

	// Fallback when activePath is absent: read the latest messages in order.
	rows, err := db.QueryContext(ctx, `SELECT id, message, metadata FROM chat_messages WHERE thread_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 32`, threadID)
	if err != nil {
		return
	}
	var list []noticeRow
	for rows.Next() {
		var id string
		var msgRaw, rowMeta sql.NullString
		if rows.Scan(&id, &msgRaw, &rowMeta) != nil {
			continue
		}
		list = append(list, parseNoticeRow(threadID, id, msgRaw.String, rowMeta.String))
	}
	// Closed before yield, which may query on the same connection.
	rows.Close()
	for _, r := range list {
		if !yield(r) {
			return
		}
	}
}

func parseNoticeRow(threadID, rowID, msgRaw, metaRaw string) noticeRow {
	r := noticeRow{id: rowID}
	var msgMeta *jsonx.Object
	if msgRaw != "" {
		if v, err := jsonx.Parse([]byte(msgRaw)); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				r.uiID, _ = o.Val("id").(string)
				r.role, _ = o.Val("role").(string)
				msgMeta, _ = jsonx.AsObject(o.Val("metadata"))
				if parts, ok := o.Val("parts").([]any); ok {
					var texts []string
					for _, p := range parts {
						if po, ok := jsonx.AsObject(p); ok && po.Val("type") == "text" {
							if s, ok := po.Val("text").(string); ok && strings.TrimSpace(s) != "" {
								texts = append(texts, s)
							}
						}
					}
					r.text = strings.Join(texts, "\n\n")
				}
			}
		}
	}
	var rowMeta *jsonx.Object
	if metaRaw != "" {
		if v, err := jsonx.Parse([]byte(metaRaw)); err == nil {
			rowMeta, _ = jsonx.AsObject(v)
		}
	}
	metaVal := func(k string) any {
		if rowMeta != nil && rowMeta.Has(k) {
			return rowMeta.Val(k)
		}
		if msgMeta != nil && msgMeta.Has(k) {
			return msgMeta.Val(k)
		}
		return nil
	}
	if metaVal("personal") != nil || strings.HasPrefix(r.uiID, "pn-") || strings.HasPrefix(rowID, threadID+"--pn-") {
		r.personal = true
	}
	if metaVal("threadNotice") == true {
		r.threadN = true
	}
	if jsonx.Truthy(metaVal("personalDuplicateOf")) {
		r.skip = true
	}
	if r.threadN && !r.personal && metaVal("noContext") == true {
		r.skip = true
	}
	return r
}
