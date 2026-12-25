package cronops

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// ── response: the finished run's reply (assistantOutput.ts) ──

func (o *Ops) response(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	db := o.DB()
	if db == nil {
		return nil, errDefer
	}
	id, ok := b.Val("messageId").(string)
	if !ok {
		return nil, errDefer // String(b.messageId)
	}
	var threadID string
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "thread_id", "message" FROM "chat_messages" WHERE "id" = ?`, id).Scan(&threadID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return obj("found", false), nil
	}
	if err != nil {
		return nil, err
	}
	v, perr := jsonx.Parse([]byte(raw.String))
	msg, ok := jsonx.AsObject(v)
	if perr != nil || !ok {
		return nil, errDefer
	}
	parts, _ := msg.Val("parts").([]any)
	for _, p := range parts {
		if p == nil {
			return nil, errDefer // part.type of null throws
		}
	}
	responseText := AssistantResponseText(parts)
	finalText := FinalResponseText(parts)
	return obj(
		"found", true,
		"threadId", threadID,
		"role", msg.Val("role"),
		"responseText", responseText,
		"finalText", finalText,
		"partCount", float64(len(parts)),
		"cards", threadshttp.RoutineCardParts(parts),
		"quiet", personal.IsQuietRunReply(responseText),
		"quietFinal", personal.IsQuietRunReply(finalText),
	), nil
}

func nonEmpty(v any) bool {
	s, ok := v.(string)
	return ok && jsonx.TrimJS(s) != ""
}

// completionResult is an AttemptCompletion part's result (output, else
// input), "" when neither is a non-empty string.
func completionResult(p *jsonx.Object) string {
	var out, in any
	if o, ok := jsonx.AsObject(p.Val("output")); ok {
		out = o.Val("result")
	}
	if i, ok := jsonx.AsObject(p.Val("input")); ok {
		in = i.Val("result")
	}
	r := in
	if nonEmpty(out) {
		r = out
	}
	if nonEmpty(r) {
		return jsonx.TrimJS(r.(string))
	}
	return ""
}

// AssistantResponseText is getAssistantResponseText of a message's parts.
func AssistantResponseText(parts []any) string {
	var texts []string
	completion := ""
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		switch po.Val("type") {
		case "text":
			if s, ok := po.Val("text").(string); ok {
				texts = append(texts, s)
			}
		case "tool-AttemptCompletion":
			if r := completionResult(po); r != "" {
				completion = r
			}
		}
	}
	text := jsonx.TrimJS(strings.Join(texts, "\n"))
	if completion == "" || strings.Contains(text, completion) {
		return text
	}
	if text != "" {
		return text + "\n\n" + completion
	}
	return completion
}

// FinalResponseText is getFinalResponseText: the text after the last tool
// call (or its AttemptCompletion result), else the whole reply.
func FinalResponseText(parts []any) string {
	var after []string
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		t, _ := po.Val("type").(string)
		switch {
		case t == "text":
			if s, ok := po.Val("text").(string); ok {
				after = append(after, s)
			}
		case t == "tool-AttemptCompletion":
			if r := completionResult(po); r != "" {
				after = []string{r}
			} else {
				after = nil
			}
		case t == "dynamic-tool" || strings.HasPrefix(t, "tool-"):
			after = nil
		}
	}
	if s := jsonx.TrimJS(strings.Join(after, "\n")); s != "" {
		return s
	}
	return AssistantResponseText(parts)
}

// ── date: new Date(value).getTime() ──

var (
	dateOnlyRE  = lazyre.New(`^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$`)
	localTimeRE = lazyre.New(`^(\d{4})-(\d{2})-(\d{2})(?:T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?| (\d{2}):(\d{2})(?::(\d{2}))?)$`)
)

// Date answers the forms whose V8 result is certain (the scheduler parses
// those with an offset itself): null and booleans; ISO date-only forms
// (UTC); a date-time with no offset, after a T or a space (local time) —
// a real day and time, not in a DST gap or overlap. ok=false asks V8.
func Date(v any) (ms float64, ok bool) {
	switch x := v.(type) {
	case nil:
		return 0, true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
	default:
		return 0, false
	}
	s := v.(string)
	atoi := func(x string, def int) int {
		if x == "" {
			return def
		}
		n := 0
		for _, c := range x {
			n = n*10 + int(c-'0')
		}
		return n
	}
	var t time.Time
	if m := dateOnlyRE.FindStringSubmatch(s); m != nil {
		y, mo, d := atoi(m[1], 0), atoi(m[2], 1), atoi(m[3], 1)
		if mo < 1 || mo > 12 || d < 1 {
			return 0, false
		}
		t = time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d {
			return 0, false // past the month's end
		}
	} else if m := localTimeRE.FindStringSubmatch(s); m != nil {
		hh, mm, ss := m[4], m[5], m[6]
		if hh == "" {
			hh, mm, ss = m[8], m[9], m[10]
		}
		y, mo, d, h, mi, sec := atoi(m[1], 0), atoi(m[2], 0), atoi(m[3], 0), atoi(hh, 0), atoi(mm, 0), atoi(ss, 0)
		f := m[7]
		for f != "" && len(f) < 3 {
			f += "0"
		}
		milli := atoi(f, 0)
		if mo < 1 || mo > 12 || d < 1 || h > 23 || mi > 59 || sec > 59 {
			return 0, false // 24:00, the legacy parser's rollovers
		}
		t = time.Date(y, time.Month(mo), d, h, mi, sec, milli*1e6, time.Local)
		wall := t.Format("2006-01-02T15:04:05.000")
		if t.Year() != y || int(t.Month()) != mo || t.Day() != d || t.Hour() != h || t.Minute() != mi || t.Second() != sec {
			return 0, false // past the month's end, a DST gap
		}
		for _, dd := range []time.Duration{-2 * time.Hour, -time.Hour, -30 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour} {
			if t.Add(dd).Format("2006-01-02T15:04:05.000") == wall {
				return 0, false // a wall time that happens twice
			}
		}
	} else {
		return 0, false
	}
	r := float64(t.UnixMilli())
	if math.Abs(r) > 8.64e15 {
		return 0, false
	}
	return r, true
}

// ── reply-to: a routine's quote (personal/replyTarget.ts) ──

func (o *Ops) replyTo(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	if o.MainThread == nil {
		return nil, errDefer
	}
	main := o.MainThread(ctx)
	src, _ := b.Val("sourceThreadId").(string)
	if main == "" || src != main {
		return obj("replyTo", nil), nil
	}
	db := o.DB()
	if db == nil {
		return nil, errDefer
	}
	th, err := threadshttp.ReadThreadRepaired(ctx, db, main)
	if err != nil {
		return nil, errDefer
	}
	var path []any
	if th != nil {
		path, _ = th.Val("messages").([]any)
	}
	before, _ := b.Val("sourceMessageId").(string)
	r, err := PickReplyTarget(path, main, before, true)
	if err != nil {
		return nil, errDefer
	}
	if r == nil {
		return obj("replyTo", nil), nil
	}
	return obj("replyTo", r), nil
}

func rowText(row *jsonx.Object) string {
	var texts []string
	if m, ok := jsonx.AsObject(row.Val("message")); ok {
		parts, _ := m.Val("parts").([]any)
		for _, p := range parts {
			if po, ok := jsonx.AsObject(p); ok && po.Val("type") == "text" {
				if s, ok := po.Val("text").(string); ok {
					texts = append(texts, s)
				}
			}
		}
	}
	return jsonx.TrimJS(strings.Join(texts, "\n"))
}

var systemTurnRE = lazyre.New(`^\[(System|System Event - CronJob|The user approved request)\b`)

func rowMeta(row *jsonx.Object) *jsonx.Object {
	if m, ok := jsonx.AsObject(row.Val("metadata")); ok {
		return m
	}
	return jsonx.NewObject()
}

// isUserRequest is replyTarget.ts isUserRequest.
func isUserRequest(row *jsonx.Object) bool {
	m, ok := jsonx.AsObject(row.Val("message"))
	if !ok || m.Val("role") != "user" {
		return false
	}
	meta := rowMeta(row)
	if jsonx.Truthy(meta.Val("personalNudge")) || jsonx.Truthy(meta.Val("personalApprovalId")) || jsonx.Truthy(meta.Val("personalRunId")) {
		return false
	}
	text := rowText(row)
	if systemTurnRE.MatchString(text) {
		return false
	}
	parts, _ := m.Val("parts").([]any)
	return text != "" || len(parts) > 0
}

// IsUserRequest reports whether a message row is something the user wrote,
// not a nudge, an approval or a system turn in the user's place.
func IsUserRequest(row *jsonx.Object) bool { return isUserRequest(row) }

// RowText is the text parts of a message row, joined and trimmed.
func RowText(row *jsonx.Object) string { return rowText(row) }

// LatestUserText is latestUserText: the user's latest words on path ("" for
// none), ok=false where a row is not an object.
func LatestUserText(path []any) (string, bool) {
	rows, ok := pathRows(path)
	if !ok {
		return "", false
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if !isUserRequest(rows[i]) {
			continue
		}
		if text := rowText(rows[i]); text != "" {
			return text, true
		}
	}
	return "", true
}

func isHandledApart(row *jsonx.Object) bool {
	meta := rowMeta(row)
	_, dispatch := meta.Val("personalDispatch").(string)
	return dispatch || meta.Val("personalBusy") == true
}

// PickReplyTarget is pickReplyTarget(path, threadId, {before, always}) (no
// `to`): the replyTo object, or nil. errDefer where a row or excerpt is not
// one Go reads as Node does.
func PickReplyTarget(path []any, threadID, before string, always bool) (*jsonx.Object, error) {
	return PickReplyTargetTo(path, threadID, "", before, always)
}

// pathRows is the path's rows, ok=false where one is not an object.
func pathRows(path []any) ([]*jsonx.Object, bool) {
	rows := make([]*jsonx.Object, len(path))
	for i, r := range path {
		ro, ok := jsonx.AsObject(r)
		if !ok {
			return nil, false
		}
		rows[i] = ro
	}
	return rows, true
}

// PickReplyTargetTo is pickReplyTarget(path, threadId, {to, before,
// always}), "" standing for a missing option.
func PickReplyTargetTo(path []any, threadID, to, before string, always bool) (*jsonx.Object, error) {
	rows, ok := pathRows(path)
	if !ok {
		return nil, errDefer
	}
	at := len(rows)
	if before != "" {
		for i, r := range rows {
			if r.Val("id") == before {
				at = i
				break
			}
		}
	}
	target := -1
	if to != "" {
		for i, r := range rows {
			if r.Val("id") == to {
				target = i
				break
			}
		}
		// The answered message is gone (deleted, another branch): nothing to quote.
		if target < 0 || !isUserRequest(rows[target]) || (before != "" && target >= at) {
			return nil, nil
		}
	} else {
		for i := at - 1; i >= 0; i-- {
			if isUserRequest(rows[i]) && !isHandledApart(rows[i]) {
				target = i
				break
			}
		}
		if target < 0 {
			return nil, nil
		}
	}
	if !always && target == at-1 {
		return nil, nil
	}
	row := rows[target]
	id, _ := row.Val("id").(string)
	// buildReplyTo
	if id == "" || strings.HasPrefix(id, "optimistic-") {
		return nil, nil
	}
	excerpt, ok := ReplyExcerpt(rowText(row))
	if !ok {
		return nil, errDefer
	}
	return obj("messageId", id, "threadId", threadID, "role", "user", "excerpt", excerpt), nil
}

// ReplyExcerpt is shared/lib/messageReply.ts replyExcerpt(text) (max 280),
// threadshttp's (G455); ok=false for text Go cannot clean as JavaScript
// does.
func ReplyExcerpt(text string) (string, bool) { return threadshttp.ReplyExcerpt(text) }
