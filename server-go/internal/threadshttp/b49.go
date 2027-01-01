package threadshttp

// B49: GET /api/threads/:threadId/context-usage in Go (server.ts
// getThreadContextUsage): the active path (readThread, getThreadWithMessages'
// pure read), compaction-view.ts buildEffectiveMessages, token-counter.ts's
// estimator and the stored-usage scan. The window (resolveModelCapabilities
// clamped by effectiveContextWindow's observed rejections), the thread's
// fixed overhead and wire ratio (Node's memory first) and the host time
// zone come from one threads-rt op, `context-gauge`.
//
// A read whose only write is getThreadWithMessages' chronology refresh is
// written in Go, as GET /api/threads/:id does (without its broadcast).
// Node keeps any other read readThread defers, a part or field JavaScript
// would coerce or throw on, a time zone Go cannot read as ICU does, a reply
// excerpt Go cannot clean as JavaScript does (G455), and a usage that is
// not numbers.

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/compaction"
	"github.com/yetone/alma/server-go/internal/contextimages"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

func registerB49(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/threads/:threadId/context-usage", Group, false, s.contextUsage)
}

// effMsg is one effective (LLM-facing) message: its parts, or none
// (parts not an array: the estimator counts 0).
type effMsg struct {
	parts    []any
	hasParts bool
	// For EffectiveMessages: the UIMessage's role and id, its metadata
	// before pushRow's spread (nil: none), and what pushRow adds (sentAt,
	// "" for a summary; the row's sentAtTimeZone, "" for none).
	role, sentAt, zone string
	id, meta           any
	summary            bool
	// G7c (turnmsgs.go): the stored UIMessage the row read, and a split
	// row's compactedPartsBefore (0: not split).
	src    *jsonx.Object
	before float64
	notes  bool // pushRow put a dispatch or reply note first
	others bool // othersWords (memmsgs.go)
	// parts hold notes in place of old tool outputs: they, not the stored
	// message's, go to the model (uiMessage).
	cleared bool
}

// effRow is the part of a stored row buildEffectiveMessages reads.
type effRow struct {
	id, role, createdAt string
	meta                *jsonx.Object
	parts               []any
	hasParts            bool // an array (falsy parts read as none)
	msgID, msgMeta      any  // message.id, message.metadata
	msg                 *jsonx.Object
}

func textPart(text string) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("type", "text")
	p.Set("text", text)
	return p
}

// buildEffective is compaction-view.ts buildEffectiveMessages over rows.
// hostZone is formatSentAtLocal's default zone.
func buildEffective(rows []effRow, hostZone string) ([]*effMsg, error) {
	var messages []*effMsg
	slot := -1 // summarySlot (-1: null)
	openCovered := map[string]bool{}
	var lastSummary *effMsg
	var lastCovered map[string]bool
	// The latest summary while no assistant reply has followed its
	// indicator: the request being built is the first generation after that
	// compaction, which reads the resume hint. A live (mid-turn)
	// compaction's first generation was the rest of its own turn.
	var resume *effMsg
	resumeSummary, resumePending := "", false
	for _, row := range rows {
		meta := row.meta
		if jsonx.Truthy(meta.Val("isCompacted")) {
			if slot < 0 {
				slot = len(messages)
			}
			openCovered[row.id] = true
			continue
		}
		if jsonx.Truthy(meta.Val("isCompactionIndicator")) {
			summary := summaryOf(row)
			covered := openCovered
			openCovered = map[string]bool{}
			isRerun := false
			if ids, ok := meta.Val("compactedMessageIds").([]any); ok && slot < 0 && lastSummary != nil && len(ids) > 0 {
				isRerun = true
				for _, v := range ids {
					if s, ok := v.(string); !ok || !lastCovered[s] {
						isRerun = false
						break
					}
				}
			}
			pending := !jsonx.Truthy(meta.Val("liveTurnMessageId"))
			if isRerun {
				if summary != nil {
					*lastSummary = *summary // replaced in place
					resume, resumeSummary, resumePending = lastSummary, summaryText(row), pending
				}
				continue
			}
			if summary != nil {
				at := len(messages)
				if slot >= 0 {
					at = slot
				}
				messages = append(messages[:at], append([]*effMsg{summary}, messages[at:]...)...)
				lastSummary, lastCovered = summary, covered
				resume, resumeSummary, resumePending = summary, summaryText(row), pending
			}
			slot = -1
			continue
		}
		if resume != nil && row.role == "assistant" && row.hasParts && hasContentParts(row.parts) {
			resumePending = false
		}
		before, partial := partialOffset(meta)
		if !partial {
			m, err := pushRow(row, row.parts, row.hasParts, hostZone)
			if err != nil {
				return nil, err
			}
			messages = append(messages, m)
			continue
		}
		if slot < 0 {
			slot = len(messages)
		}
		openCovered[row.id] = true
		if before >= float64(len(row.parts)) {
			continue
		}
		tail := row.parts[int(before):]
		if row.role == "assistant" && !hasContentParts(tail) {
			continue
		}
		m, err := pushRow(row, tail, true, hostZone)
		if err != nil {
			return nil, err
		}
		m.before = before
		messages = append(messages, m)
	}
	if resume != nil && resumePending {
		for _, m := range messages {
			if m == resume {
				hint := compaction.ResumeHint(compaction.ActiveWorkBlockOf(resumeSummary), "")
				m.parts = append(append([]any(nil), m.parts...), textPart(hint))
				break
			}
		}
	}
	// Old tool outputs a compaction cleared (compaction/toolclear.go).
	var marks compaction.ClearingMarks
	for _, row := range rows {
		marks.Row(row.meta)
	}
	parts := make([][]any, len(messages))
	for i, m := range messages {
		parts[i] = m.parts
	}
	if through := marks.In(parts); through != "" {
		cleared := compaction.ApplyToolOutputsCleared(parts, through)
		for i, m := range messages {
			if len(cleared[i]) > 0 && len(parts[i]) > 0 && &cleared[i][0] != &parts[i][0] {
				c := *m
				c.parts, c.cleared = cleared[i], true
				messages[i] = &c
			}
		}
	}
	return messages, nil
}

// summaryText is the indicator's compactionSummary.
func summaryText(row effRow) string {
	s, _ := row.meta.Val("compactionSummary").(string)
	return s
}

func summaryOf(row effRow) *effMsg {
	s, ok := row.meta.Val("compactionSummary").(string)
	if !ok || jsonx.TrimJS(s) == "" {
		return nil
	}
	text := "<context_from_earlier_conversation>\n" + s + "\n</context_from_earlier_conversation>"
	return &effMsg{parts: []any{textPart(text)}, hasParts: true, role: "user", id: row.msgID, summary: true, src: row.msg}
}

// partialOffset is partialCompactionOffset: floor of a positive finite
// compactedPartsBefore on a non-indicator row (an indicator returned before).
func partialOffset(meta *jsonx.Object) (float64, bool) {
	raw, ok := meta.Val("compactedPartsBefore").(float64)
	if !ok || math.IsInf(raw, 0) || math.IsNaN(raw) || raw <= 0 {
		return 0, false
	}
	return math.Floor(raw), true
}

// hasContentParts is assistant-content.ts hasAssistantContentParts.
func hasContentParts(parts []any) bool {
	for _, p := range parts {
		o, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		typ, ok := o.Val("type").(string)
		if !ok {
			continue
		}
		switch {
		case typ == "text":
			if t, ok := o.Val("text").(string); ok && jsonx.TrimJS(t) != "" {
				return true
			}
		case typ == "file", typ == "dynamic-tool", strings.HasPrefix(typ, "tool-"):
			return true
		}
	}
	return false
}

var dispatchRunID = lazyre.New(`^[A-Za-z0-9_-]{1,64}$`)

const busyNote = "[This message arrived while you were busy with another turn. It was not part of that turn and is handled on its own, outside your turns: it gets a reply of its own and, if it asks for work, a background run whose result is posted in this conversation, quoting it. It is not missed — don't answer it or start it again. Asked about it, say it is being handled; `alma personal runs` lists the runs.]"

// busyDispatch is compaction-view.ts busyDispatchNote.
func busyDispatch(meta *jsonx.Object) string {
	runID, ok := meta.Val("personalDispatch").(string)
	if !ok || !dispatchRunID.MatchString(runID) {
		if meta.Val("personalBusy") != true {
			return ""
		}
		return busyNote
	}
	return "[This message arrived while you were busy with another turn. It was not part of that turn: it was handed to background run " + runID +
		", which works on it on its own and posts its result in this conversation, quoting this message. It is not missed — don't start it again. Asked about it before that result is in, say it is being worked on; `alma personal run " +
		runID + "` shows where it is.]"
}

// replyNote is replyContextText(normalizeReplyTo(v)), "" when there is no
// valid replyTo. An excerpt Go cannot clean as JavaScript does is errDefer.
func replyNote(v any) (string, error) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return "", nil // falsy, a primitive; an array has no messageId
	}
	str := func(k string) string {
		s, _ := o.Val(k).(string)
		return jsonx.TrimJS(s)
	}
	messageID, threadID := str("messageId"), str("threadId")
	if messageID == "" || utf16Len(messageID) > 200 || utf16Len(threadID) > 200 || strings.HasPrefix(messageID, "optimistic-") {
		return "", nil
	}
	raw, _ := o.Val("excerpt").(string)
	excerpt, ok := replyExcerpt(raw) // G455
	if !ok {
		return "", deferWhy("reply excerpt")
	}
	whose := "their own earlier message"
	if o.Val("role") != "user" {
		whose = "your (the assistant’s) earlier message"
	}
	body := excerpt
	if body == "" {
		body = "(no text — an attachment or tool output)"
	}
	return "[The user is replying to " + whose + " (message id " + messageID + "). Quoted excerpt:\n> " + body + "\n\"This\"/\"that\" in their message refers to the quoted message.]", nil
}

// citeNoteMax is CITE_NOTE_MAX: UTF-16 units of a cite's note kept.
const citeNoteMax = 4000

// replyOrCitesNote is replyOrCitesContextText(meta): when metadata.cites has
// more than one valid quote, formats all quoted passages; otherwise falls back
// to replyNote(meta.Val("replyTo")).
func replyOrCitesNote(meta *jsonx.Object) (string, error) {
	if meta == nil {
		return "", nil
	}
	fallbackRole := "assistant"
	if ro, ok := jsonx.AsObject(meta.Val("replyTo")); ok && ro.Val("role") == "user" {
		fallbackRole = "user"
	}
	if arr, ok := meta.Val("cites").([]any); ok && len(arr) > 0 {
		type citeEntry struct {
			messageID string
			role      string
			text      string
			note      string
		}
		var cites []citeEntry
		noted := false
		for _, item := range arr {
			o, ok := jsonx.AsObject(item)
			if !ok {
				continue
			}
			str := func(k string) string {
				s, _ := o.Val(k).(string)
				return jsonx.TrimJS(s)
			}
			messageID, threadID := str("messageId"), str("threadId")
			if messageID == "" || utf16Len(messageID) > 200 || utf16Len(threadID) > 200 || strings.HasPrefix(messageID, "optimistic-") {
				continue
			}
			raw, _ := o.Val("text").(string)
			excerpt, ok := replyExcerpt(raw)
			if !ok {
				return "", deferWhy("reply excerpt")
			}
			if excerpt == "" {
				continue
			}
			role := fallbackRole
			if r, _ := o.Val("role").(string); r == "user" || r == "assistant" {
				role = r
			}
			note, _ := o.Val("note").(string)
			note = jsonx.TrimJS(note)
			if u := utf16.Encode([]rune(note)); len(u) > citeNoteMax {
				note = string(utf16.Decode(u[:citeNoteMax]))
			}
			if note != "" {
				noted = true
			}
			cites = append(cites, citeEntry{messageID: messageID, role: role, text: excerpt, note: note})
		}
		if len(cites) > 1 || noted && len(cites) > 0 {
			var b strings.Builder
			b.WriteString("[The user is quoting ")
			if noted {
				if len(cites) == 1 {
					b.WriteString("a passage")
				} else {
					b.WriteString(strconv.Itoa(len(cites)))
					b.WriteString(" passages")
				}
				b.WriteString(" from earlier messages, with a reply under each one they answered:\n")
			} else {
				b.WriteString(strconv.Itoa(len(cites)))
				b.WriteString(" passages from earlier messages:\n")
			}
			for i, c := range cites {
				whose := "your (the assistant’s) earlier message"
				if c.role == "user" {
					whose = "their own earlier message"
				}
				b.WriteString(strconv.Itoa(i + 1))
				b.WriteString(". ")
				b.WriteString(whose)
				b.WriteString(" (message id ")
				b.WriteString(c.messageID)
				b.WriteString("):\n> ")
				b.WriteString(c.text)
				if c.note != "" {
					b.WriteString("\nThe user's reply to this passage: ")
					b.WriteString(c.note)
				}
				b.WriteByte('\n')
			}
			if noted {
				b.WriteString("Each reply is about the passage above it; answer them one by one. Their message may repeat the replies as numbered lines.]")
				return b.String(), nil
			}
			b.WriteString("\"This\"/\"that\" in their message refers to these quoted passages.]")
			return b.String(), nil
		}
	}
	return replyNote(meta.Val("replyTo"))
}

// pushRow is compaction-view.ts pushRow: the dispatch and reply notes and,
// on a user row, the sent-at line (readThread's rows have a strict-ISO
// createdAt).
func pushRow(row effRow, parts []any, hasParts bool, hostZone string) (*effMsg, error) {
	var notes []any
	if row.role == "user" {
		if n := busyDispatch(row.meta); n != "" {
			notes = append(notes, textPart(n))
		}
		n, err := replyOrCitesNote(row.meta)
		if err != nil {
			return nil, err
		}
		if n != "" {
			notes = append(notes, textPart(n))
		}
	}
	if len(notes) > 0 {
		parts = append(notes, parts...)
		hasParts = true
	}
	zone, _ := row.meta.Val("sentAtTimeZone").(string)
	if row.role != "user" {
		return &effMsg{parts: parts, hasParts: hasParts, role: row.role, id: row.msgID, meta: row.msgMeta, sentAt: row.createdAt, zone: zone, src: row.msg, others: othersWords(row)}, nil
	}
	local, err := sentAtLocal(row.createdAt, zone, hostZone)
	if err != nil {
		return nil, err
	}
	line := "[Message sent-at: " + local + " (= " + row.createdAt + "); message time is not event/due/completion time.]"
	return &effMsg{parts: append([]any{textPart(line)}, parts...), hasParts: true, role: row.role, id: row.msgID, meta: row.msgMeta, sentAt: row.createdAt, zone: zone, src: row.msg, others: othersWords(row), notes: len(notes) > 0}, nil
}

var zoneName = lazyre.New(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)

// localIn is formatSentAtLocal's tryFormat for one zone; ok=false when the
// zone is not one Go reads as ICU would.
func localIn(at time.Time, zone string) (string, bool) {
	if !zoneName.MatchString(zone) || zone == "Local" {
		return "", false
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return "", false
	}
	t := at.In(loc)
	_, off := t.Zone()
	if off%60 != 0 || t.Year() < 1000 || t.Year() > 9999 {
		return "", false // ICU writes seconds; a short or long year
	}
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	offset := fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
	return t.Format("2006-01-02 15:04:05 Mon") + " (" + zone + ", " + offset + ")", true
}

// sentAtLocal is formatSentAtLocal(iso, zone) with the host zone Node
// reported; a zone Go cannot read as ICU does is errDefer.
func sentAtLocal(iso, zone, hostZone string) (string, error) {
	at, err := time.Parse(isoLayout, iso)
	if err != nil {
		return "", deferWhy("createdAt not ISO")
	}
	// "unknown" (what a client that cannot tell its zone records) is no
	// zone ICU knows in any case: tryFormat throws and the host zone is used.
	if zone != "" && !strings.EqualFold(zone, "unknown") {
		local, ok := localIn(at, zone)
		if !ok {
			return "", deferWhy("sender zone Go cannot read") // ICU may still read it
		}
		return local + " sender local time", nil
	}
	local, ok := localIn(at, hostZone)
	if !ok {
		return "", deferWhy("host zone Go cannot read")
	}
	return local + " host local time; sender timezone not recorded", nil
}

// ---- the estimator (token-counter.ts) -------------------------------------

var imagePlaceholder = compaction.ImageTokenPlaceholder

// withPlaceholders is stringifyWithBinaryPlaceholders' replacer applied to
// a copy.
func withPlaceholders(v any, key string) any {
	return compaction.WithBinaryPlaceholders(key, v)
}

// jsText is `x || ""` for a value that is concatenated: a non-string truthy
// value is errDefer (String() coercion).
func jsText(v any) (string, bool, error) {
	if !jsonx.Truthy(v) {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", false, deferWhy("a text field not a string")
	}
	return s, true, nil
}

func orText(o *jsonx.Object, keys ...string) (string, error) {
	for _, k := range keys {
		s, ok, err := jsText(o.Val(k))
		if err != nil || ok {
			return s, err
		}
	}
	return "", nil
}

func nullish(v any, has bool) bool { return !has || v == nil }

// pick is `a ?? b ?? c`.
func pick(o *jsonx.Object, keys ...string) any {
	for _, k := range keys {
		if v, has := o.Get(k); !nullish(v, has) {
			return v
		}
	}
	return nil
}

// partText is extractTextFromPart; errDefer where Node throws or coerces.
func partText(p any) (string, error) {
	if !jsonx.Truthy(p) {
		return "", nil
	}
	o, ok := jsonx.AsObject(p)
	if !ok {
		return "", deferWhy("a part not an object") // part.type.startsWith throws
	}
	typ, ok := o.Val("type").(string)
	if !ok {
		return "", deferWhy("a part type not a string")
	}
	switch {
	case typ == "text":
		return orText(o, "text")
	case typ == "reasoning":
		return orText(o, "reasoning", "text")
	case strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool":
		callID, err := orText(o, "toolCallId", "toolInvocationId")
		if err != nil {
			return "", err
		}
		name, err := orText(o, "toolName")
		if err != nil {
			return "", err
		}
		args, result := "", ""
		switch a := pick(o, "args", "input", "rawInput").(type) {
		case nil:
		case string:
			args = compaction.SanitizeStringForTokenEstimate(a)
		default:
			args = compaction.StringifyWithBinaryPlaceholders(a)
		}
		switch r := pick(o, "result", "output", "errorText").(type) {
		case nil:
		case string:
			result = compaction.SanitizeStringForTokenEstimate(r)
		default:
			result = compaction.StringifyWithBinaryPlaceholders(r)
		}
		return callID + " " + name + " " + args + " " + result, nil
	case compaction.IsImagePartType(typ):
		return imagePlaceholder, nil
	case typ == "file":
		if compaction.IsImageFilePart(o) {
			return imagePlaceholder, nil
		}
		data := o.Val("file")
		if !jsonx.Truthy(data) {
			data = o.Val("data")
		}
		s, _ := data.(string)
		return strings.Repeat("F", (utf16Len(s)+3)/4), nil
	case strings.HasPrefix(typ, "source"):
		src, ok := jsonx.AsObject(o.Val("source"))
		if !ok {
			return "", nil // a primitive's .title is undefined
		}
		return orText(src, "title", "url")
	}
	return "", nil
}

// textTokens is estimateTokensFromText.
func textTokens(s string) int {
	return compaction.EstimateTokensFromText(s)
}

// estimate is estimateTotalContextTokens("", messages).
func estimate(messages []*effMsg) (int, error) {
	total := 50
	for _, m := range messages {
		if !m.hasParts {
			continue
		}
		var b strings.Builder
		for _, p := range m.parts {
			t, err := partText(p)
			if err != nil {
				return 0, err
			}
			b.WriteString(t)
			b.WriteByte(' ')
		}
		total += textTokens(b.String()) + 10
	}
	return total, nil
}

// usageNum is `v ?? 0` for a number; anything else is errDefer.
func usageNum(o *jsonx.Object, k string) (float64, error) {
	v, has := o.Get(k)
	if nullish(v, has) {
		return 0, nil
	}
	n, ok := v.(float64)
	if !ok {
		return 0, deferWhy("a usage count not a number")
	}
	return n, nil
}

// storedUsage is the scan for the last assistant row's usage: ok=false
// when there is none to use (the estimate follows). Also returns the
// winning assistant row's DB id.
func storedUsage(rows []effRow, msgs []any) (float64, string, bool, error) {
	lastIndicator := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if jsonx.Truthy(rows[i].meta.Val("isCompactionIndicator")) {
			lastIndicator = i
			break
		}
	}
	var liveTurn any
	if lastIndicator >= 0 {
		liveTurn = rows[lastIndicator].meta.Val("liveTurnMessageId")
	}
	for i := len(rows) - 1; i >= 0; i-- {
		meta := rows[i].meta
		if jsonx.Truthy(meta.Val("isCompacted")) || jsonx.Truthy(meta.Val("isCompactionIndicator")) {
			continue
		}
		usage, ok := jsonx.AsObject(meta.Val("usage"))
		if !ok || rows[i].role != "assistant" {
			continue
		}
		in := usage.Val("inputTokens")
		if !jsonx.Truthy(in) {
			// A finished turn without input tokens (an ACP agent records
			// only timings) is the newest context: the estimate follows,
			// not an older turn's frozen count (server.ts).
			return 0, "", false, nil
		}
		inN, ok := in.(float64)
		if !ok {
			return 0, "", false, deferWhy("input tokens not a number")
		}
		out, err := usageNum(usage, "outputTokens")
		if err != nil {
			return 0, "", false, err
		}
		cached, err := usageNum(usage, "cachedInputTokens")
		if err != nil {
			return 0, "", false, err
		}
		id := msgs[i].(*jsonx.Object).Val("id")
		idStr, _ := id.(string)
		if lastIndicator == -1 || i > lastIndicator || (liveTurn != nil && id == liveTurn) {
			if rawCtx, hasCtx := usage.Get("contextTokens"); hasCtx && rawCtx != nil {
				ctxTok, ok := rawCtx.(float64)
				if !ok {
					return 0, "", false, deferWhy("context tokens not a number")
				}
				if ctxTok > 0 {
					return ctxTok, idStr, true, nil
				}
			}
			if cached > 0 && cached > inN {
				return inN + cached + out, idStr, true, nil
			}
			return inN + out, idStr, true, nil
		}
		return 0, "", false, nil
	}
	return 0, "", false, nil
}

// latestUsageMessageID returns the DB row id of the latest valid stored-usage
// assistant row on rows (matching server.ts latestUsageMessageId).
func latestUsageMessageID(rows []effRow) string {
	lastIndicator := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if jsonx.Truthy(rows[i].meta.Val("isCompactionIndicator")) {
			lastIndicator = i
			break
		}
	}
	var liveTurn any
	if lastIndicator >= 0 {
		liveTurn = rows[lastIndicator].meta.Val("liveTurnMessageId")
	}
	for i := len(rows) - 1; i >= 0; i-- {
		meta := rows[i].meta
		if jsonx.Truthy(meta.Val("isCompacted")) || jsonx.Truthy(meta.Val("isCompactionIndicator")) {
			continue
		}
		usage, ok := jsonx.AsObject(meta.Val("usage"))
		if !ok || rows[i].role != "assistant" {
			continue
		}
		if !jsonx.Truthy(usage.Val("inputTokens")) {
			return ""
		}
		if lastIndicator == -1 || i > lastIndicator || (liveTurn != nil && rows[i].id == liveTurn) {
			return rows[i].id
		}
		return ""
	}
	return ""
}

// LatestUsageMessageIDFromPresendRows returns the DB row id of the latest
// valid stored-usage assistant row in PresendRows output.
func LatestUsageMessageIDFromPresendRows(rows []any) string {
	lastIndicator := -1
	for i := len(rows) - 1; i >= 0; i-- {
		o, ok := jsonx.AsObject(rows[i])
		if !ok {
			continue
		}
		if meta, ok := jsonx.AsObject(o.Val("metadata")); ok && jsonx.Truthy(meta.Val("isCompactionIndicator")) {
			lastIndicator = i
			break
		}
	}
	var liveTurn any
	if lastIndicator >= 0 {
		if o, ok := jsonx.AsObject(rows[lastIndicator]); ok {
			if meta, ok := jsonx.AsObject(o.Val("metadata")); ok {
				liveTurn = meta.Val("liveTurnMessageId")
			}
		}
	}
	for i := len(rows) - 1; i >= 0; i-- {
		o, ok := jsonx.AsObject(rows[i])
		if !ok {
			continue
		}
		meta, ok := jsonx.AsObject(o.Val("metadata"))
		if !ok {
			continue
		}
		if jsonx.Truthy(meta.Val("isCompacted")) || jsonx.Truthy(meta.Val("isCompactionIndicator")) {
			continue
		}
		role, _ := o.Val("role").(string)
		usage, ok := jsonx.AsObject(meta.Val("usage"))
		if !ok || role != "assistant" {
			continue
		}
		if !jsonx.Truthy(usage.Val("inputTokens")) {
			return ""
		}
		id, _ := o.Val("id").(string)
		if lastIndicator == -1 || i > lastIndicator || (liveTurn != nil && id == liveTurn) {
			return id
		}
		return ""
	}
	return ""
}

func withoutExcludedEff(msgs []*effMsg, excluded map[string]bool) []*effMsg {
	if len(excluded) == 0 {
		return msgs
	}
	out := make([]*effMsg, len(msgs))
	for i, m := range msgs {
		if !m.hasParts {
			out[i] = m
			continue
		}
		next := contextimages.WithoutParts(m.parts, excluded)
		if len(next) == 0 || &next[0] == &m.parts[0] {
			out[i] = m
			continue
		}
		c := *m
		c.parts = next
		out[i] = &c
	}
	return out
}

func effAsContextImageMsgs(msgs []*effMsg) []contextimages.Message {
	in := make([]contextimages.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.hasParts {
			in = append(in, contextimages.Message{ID: m.id, Role: m.role, Parts: m.parts})
		}
	}
	return in
}

// effRows reads readThread's messages as buildEffectiveMessages does;
// errDefer where it would throw (a message that is not an object, parts
// spread that are not an array).
func effRows(msgs []any) ([]effRow, error) {
	rows := make([]effRow, len(msgs))
	for i, v := range msgs {
		o := v.(*jsonx.Object)
		msg, ok := jsonx.AsObject(o.Val("message"))
		if !ok {
			return nil, deferWhy("message not an object")
		}
		meta, ok := jsonx.AsObject(o.Val("metadata"))
		if !ok {
			return nil, deferWhy("row metadata not an object")
		}
		at, ok := o.Val("createdAt").(string)
		if !ok || !strictISO.MatchString(at) {
			return nil, deferWhy("createdAt not strict ISO")
		}
		id, _ := o.Val("id").(string)
		row := effRow{id: id, createdAt: at, meta: meta, msgID: msg.Val("id"), msgMeta: msg.Val("metadata"), msg: msg}
		row.role, _ = msg.Val("role").(string)
		if raw := msg.Val("role"); raw != nil {
			if _, ok := raw.(string); !ok {
				return nil, deferWhy("role not a string")
			}
		}
		switch p := msg.Val("parts").(type) {
		case []any:
			row.parts, row.hasParts = p, true
		default:
			if jsonx.Truthy(p) {
				return nil, deferWhy("parts not an array")
			}
		}
		rows[i] = row
	}
	return rows, nil
}

// activePathThread is getActivePathMessages' read: the thread with its
// active path (nil: none). getThreadWithMessages' lazy repairs (G373: the
// one-time activePath migration, a dead path's) and its chronology refresh
// write (updateThread, skipUpdatedAt) as GET's do; only the GET route
// broadcasts, so nothing is sent here.
func (s *Service) activePathThread(r *http.Request, db *sql.DB, id string) (*jsonx.Object, error) {
	live := s.GoOwned != nil && s.GoOwned(id)
	if readRepairInGo() {
		if t, err := repairAndRead(r.Context(), db, id, live); err != nil || t != nil {
			return t, err
		}
	}
	var t *jsonx.Object
	stale, dead := false, false
	err := readTx(r.Context(), db, func(tx dbtx) error {
		var rerr error
		if readRepairInGo() {
			if _, _, dead, rerr = deadPath(tx, id); rerr != nil || dead {
				return rerr
			}
		}
		t, rerr = readThread(tx, id, live)
		var sc *staleChronology
		stale = errors.As(rerr, &sc) && ChronologyRefreshEnabled()
		return rerr
	})
	if err == nil && dead {
		err = writeTx(r.Context(), db, func(tx *sql.Tx) error {
			_, rerr := repairDeadPath(tx, id, true)
			if rerr == nil {
				t, rerr = readThreadWindowAt(tx, id, nil, true, live)
			}
			return rerr
		})
		return t, err
	}
	if err != nil && stale {
		err = writeTx(r.Context(), db, func(tx *sql.Tx) error {
			var rerr error
			t, _, rerr = refreshThreadChronology(tx, id, func() (*jsonx.Object, error) { return readThread(tx, id, live) })
			return rerr
		})
	}
	return t, err
}

func (s *Service) contextUsage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	q, ok := query(r)
	if !ok {
		return deferWhy("query string")
	}
	model := q["model"]
	if model == "" {
		httpx.Error(w, r, http.StatusBadRequest, "Model parameter is required")
		return nil
	}
	id := router.Param(r, "threadId")
	t, err := s.activePathThread(r, db, id)
	if err != nil {
		return err
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	msgs, _ := t.Val("messages").([]any)
	reserve, hasReserve := -1.0, false
	compact, hasCompact := 0.0, false
	own, hasOwn := 0.0, false
	reply := func(percent, total, window float64) {
		out := jsonx.NewObject()
		out.Set("threadId", id)
		out.Set("usagePercent", percent)
		out.Set("totalTokens", total)
		out.Set("contextWindow", window)
		if hasReserve { // Node's outputReserve: where mid-turn compaction really fires
			out.Set("outputReserve", reserve)
		}
		if hasCompact { // Node's compactWindow: where a Claude Code agent compacts on its own
			out.Set("compactWindow", compact)
		}
		if hasOwn { // the window set for this chat, over its model's
			out.Set("chatContextWindow", own)
		}
		httpx.Send(w, r, 200, "application/json; charset=utf-8", jsonx.Marshal(out))
	}
	if len(msgs) == 0 {
		reply(0, 0, 128000)
		return nil
	}
	providerID, modelID, ok := embeddings.ParseModelString(model)
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid model format")
		return nil
	}
	rows, err := effRows(msgs)
	if err != nil {
		return err
	}
	var gauge *jsonx.Object
	ctx := r.Context()
	gaugeWhy := ""
	if s.IdleGauge != nil {
		gauge, gaugeWhy = s.IdleGauge(ctx, id, providerID, modelID) // G23: Node idle
		ctx = httpx.WithDeferWhy(ctx, gaugeWhy)                     // G358: the wake says why
	}
	if gauge == nil {
		if gauge, err = s.threadsRT(ctx, "context-gauge", "threadId", id, "providerId", providerID, "modelId", modelID); err != nil || gauge == nil {
			if gaugeWhy == "" {
				gaugeWhy = "context gauge"
			}
			return deferWhy(gaugeWhy) // G420
		}
	}
	window, ok1 := gauge.Val("contextWindow").(float64)
	overhead, ok2 := gauge.Val("fixedOverhead").(float64)
	ratio, ok3 := gauge.Val("wireRatio").(float64)
	hostZone, ok4 := gauge.Val("hostZone").(string)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return deferWhy("context gauge fields")
	}
	reserve, hasReserve = gauge.Val("outputReserve").(float64)
	compact, hasCompact = gauge.Val("compactWindow").(float64)
	own, hasOwn = gauge.Val("chatContextWindow").(float64)
	rawEffective, err := buildEffective(rows, hostZone)
	if err != nil {
		return err
	}
	excluded := contextimages.Exclusions(t.Val("metadata"))
	effective := withoutExcludedEff(rawEffective, excluded)
	total, usageMsgID, found, err := storedUsage(rows, msgs)
	if err != nil {
		return err
	}
	var acpUsed float64
	var acpInflight, hasACPLive bool
	if s.ACPLiveContext != nil {
		if u, inf, ok := s.ACPLiveContext(id, providerID, modelID); ok && u > 0 {
			acpUsed, acpInflight, hasACPLive = float64(u), inf, true
		}
	}
	if !hasACPLive {
		if u, ok := gauge.Val("acpContextUsed").(float64); ok && u > 0 {
			acpUsed, acpInflight, hasACPLive = u, jsonx.Truthy(gauge.Val("acpContextInflight")), true
		}
	}
	if hasACPLive && (acpInflight || !found) {
		total, usageMsgID, found = acpUsed, "", true
	}
	if found && usageMsgID != "" {
		if baseID, baseEx, ok := contextimages.UsageBaseline(t.Val("metadata")); ok && baseID == usageMsgID {
			if delta := contextimages.Delta(effAsContextImageMsgs(rawEffective), baseEx, excluded); delta != 0 {
				total = math.Max(0, total+float64(delta*compaction.NativeImageTokenEstimate))
			}
		}
	}
	// Node estimates only without usage, but the estimator's throws are
	// read either way here: deferring more is safe, answering less is not.
	est, err := estimate(effective)
	if err != nil {
		return err
	}
	if !found {
		// An agent keeps its own context: what it compacted away is gone.
		if rest, ok := sinceAgentCompaction(effective); ok && agentProvider(r.Context(), db, providerID) {
			if est, err = estimate(rest); err != nil {
				return err
			}
		}
		total = jsRound((float64(est) + overhead) * ratio)
	}
	percent := 0.0
	if window > 0 {
		percent = jsRound(total/window*100*10) / 10
	}
	if _, seen := usageLogged.LoadOrStore(id, true); !seen {
		log.Printf("[threads-b49] context usage of %s in Go", id) // once per thread: the gauge polls
	}
	reply(percent, total, window)
	return nil
}

var usageLogged sync.Map
