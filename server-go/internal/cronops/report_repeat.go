package cronops

// A dispatch run's report notice (pn-…) is posted after the run ends. When
// the main conversation already answered the same thing while the run was
// going (it read the run's thread), the report lands as a second,
// near-identical bubble: the near-duplicate check of RepeatedReply ran when
// that reply finished, before the report existed, and the notice's own
// guard only catches byte-identical notices within 60s (yetone/alma#9).
// ReportRepeatsEarlier asks, once the report is posted, whether it restates
// the reply before it, by the same rule and the same 10-minute window.

import (
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// isPersonalNotice is a row the personal agent posted (a run's report, a
// progress line, an approval ask, a routed notification): its metadata
// carries `personal`.
func isPersonalNotice(row *jsonx.Object) bool {
	return jsonx.Truthy(rowMeta(row).Val("personal"))
}

// ReportRepeatsEarlier is the id of the earlier visible reply that the
// dispatch report notice messageID restates, "" for none. It walks back
// from the notice as RepeatedReply does: it stops at a user request, passes
// over rows nobody sees (marked repeats, "(no output)", compaction rows)
// and replies with no text, and compares with the first visible assistant
// reply left. The agent's own notices in between are passed over too: a
// progress line or an earlier report is not the main conversation's answer.
// ok=false where a row could not be read as RepeatedReply reads it.
func ReportRepeatsEarlier(path []any, messageID string) (string, bool) {
	rows := make([]*jsonx.Object, len(path))
	at := -1
	for i, r := range path {
		ro, ok := jsonx.AsObject(r)
		if !ok {
			return "", false
		}
		rows[i] = ro
		if at < 0 && ro.Val("id") == messageID {
			at = i
		}
	}
	if at < 0 || rowRole(rows[at]) != "assistant" {
		return "", true
	}
	if d, ok := rowMeta(rows[at]).Val("personalDuplicateOf").(string); ok && d != "" {
		return "", true // hidden already
	}
	text := rowText(rows[at])
	if text == "" {
		return "", true
	}
	for i := at - 1; i >= 0; i-- {
		row := rows[i]
		if isUserRequest(row) {
			return "", true
		}
		role := rowRole(row)
		if role == "user" {
			continue
		}
		if role != "assistant" || isUnseenReply(row) || isPersonalNotice(row) {
			continue
		}
		earlier := rowText(row)
		if earlier == "" {
			continue // tools only: nothing on screen to repeat
		}
		t0, f0, ok0 := isoTime(row.Val("createdAt"))
		t1, f1, ok1 := isoTime(rows[at].Val("createdAt"))
		if !ok0 || !ok1 {
			return "", false
		}
		if f0 && f1 && time.Duration(t1-t0)*time.Millisecond > DuplicateReplyWindow {
			return "", true
		}
		id, isStr := row.Val("id").(string)
		if !isStr {
			return "", false
		}
		dup, ok := IsNearDuplicateReply(earlier, text)
		if !ok {
			return "", false
		}
		if dup {
			return id, true
		}
		return "", true
	}
	return "", true
}
