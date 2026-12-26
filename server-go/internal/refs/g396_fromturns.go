package refs

// G396: POST /api/refs/snippets/from-turns — createSnippetFromTurns
// (electron/references/extraction.ts) in Go: the selected turns on the
// active path, rendered with their sources, an optional AI title and
// summary from the tool model (s.Small), the snippet row and its
// reference_snippet_created broadcast. Where Go would not write what Node
// writes (a value Node would coerce or throw on, a cut through a surrogate
// pair, a model call Go does not make) the request is Node's, before
// anything is written. Kill switch ALMA_NODE_REFS_FROM_TURNS=1.

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const (
	maxTurnSnippetChars = 19000 // storage guard is 20000
	maxToolIOChars      = 400
	turnTitleSystem     = "You name saved conversation excerpts. Reply with ONLY a short title (max 12 Chinese characters or 6 English words), no quotes, in the same language as the content."
	turnSummarySystem   = "Summarize the following saved conversation excerpt in 2-3 sentences, same language as the content. Reply with ONLY the summary."
)

var (
	turnAppshotRe  = lazyre.New(jsSpaceClass + `*<appshot\b[^>]*>[\s\S]*?</appshot>` + jsSpaceClass + `*`)
	turnPickedRe   = lazyre.New(jsSpaceClass + `*<picked-element\b[^>]*>[\s\S]*?</picked-element>` + jsSpaceClass + `*`)
	turnReminderRe = lazyre.New(`<system-reminder>[\s\S]*?</system-reminder>`)
)

// turnFail is an Error createSnippetFromTurns throws: the route answers it
// as 400 with its message.
type turnFail string

func (e turnFail) Error() string { return string(e) }

// turnRow is one chat message of a turn.
type turnRow struct {
	id, slot, role string
	msg            *jsonx.Object
}

type turnExtract struct{ rows []turnRow }

// turnVisibleText is visibleText: the message text without the renderer's
// hidden blocks.
func turnVisibleText(msg *jsonx.Object) (string, bool) {
	text, ok := uiMessageText(msg)
	if !ok {
		return "", false
	}
	text = turnAppshotRe.ReplaceAllLiteralString(text, "\n")
	text = turnPickedRe.ReplaceAllLiteralString(text, "\n")
	text = turnReminderRe.ReplaceAllLiteralString(text, "")
	return jsonx.TrimJS(text), true
}

// collectTurnRows is collectTurns over the read thread's messages: each
// wanted user message starts a turn that takes the assistant rows up to
// the next user message.
func collectTurnRows(thread *jsonx.Object, wanted map[string]bool) ([]*turnExtract, error) {
	list, _ := thread.Val("messages").([]any)
	var turns []*turnExtract
	var cur *turnExtract
	for _, v := range list {
		m, ok := jsonx.AsObject(v)
		if !ok {
			return nil, errDefer
		}
		msg, ok := jsonx.AsObject(m.Val("message"))
		if !ok {
			return nil, errDefer
		}
		id, ok := m.Val("id").(string)
		if !ok {
			return nil, errDefer
		}
		slot := id
		if sv := m.Val("slotId"); jsonx.Truthy(sv) {
			if slot, ok = sv.(string); !ok {
				return nil, errDefer
			}
		}
		role, _ := msg.Val("role").(string)
		row := turnRow{id: id, slot: slot, role: role, msg: msg}
		switch {
		case role == "user":
			cur = nil
			if wanted[id] {
				cur = &turnExtract{rows: []turnRow{row}}
				turns = append(turns, cur)
			}
		case cur != nil && role == "assistant":
			cur.rows = append(cur.rows, row)
		}
	}
	return turns, nil
}

type turnTool struct {
	id, name, input, output string
	errored                 bool
}

// turnToolCalls is toolCallsOf.
func turnToolCalls(msg *jsonx.Object) ([]turnTool, error) {
	var parts []any
	switch p := msg.Val("parts").(type) {
	case []any:
		parts = p
	default:
		if jsonx.Truthy(p) {
			return nil, errDefer // for..of over a string or an object
		}
	}
	var out []turnTool
	for _, v := range parts {
		part, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		typ, _ := part.Val("type").(string)
		if !strings.HasPrefix(typ, "tool-") && typ != "dynamic-tool" {
			continue
		}
		id, _ := part.Val("toolCallId").(string)
		if id == "" {
			continue
		}
		name := strings.TrimPrefix(typ, "tool-")
		if typ == "dynamic-tool" {
			switch n := part.Val("toolName").(type) {
			case nil:
				name = "tool"
			case string:
				name = n
			default:
				return nil, errDefer // String() of a non-string
			}
		}
		io := func(v any) string {
			if str, isStr := v.(string); isStr {
				return str
			}
			return string(jsonx.Marshal(v))
		}
		et, _ := part.Val("errorText").(string)
		out = append(out, turnTool{id: id, name: name, input: io(part.Val("input")), output: io(part.Val("output")), errored: et != ""})
	}
	return out, nil
}

// turnSource is one Sources line: `- @[label](uri) — tail`, the label
// clipped and sanitized as Node's.
func turnSource(label string, max int, uri, tail string) (string, error) {
	if max > 0 {
		c, ok := clip(label, max)
		if !ok {
			return "", errDefer
		}
		label = c
	}
	l, ok := sanitizeReferenceLabel(label)
	if !ok {
		return "", errDefer
	}
	return "- @[" + l + "](" + uri + ") — " + tail, nil
}

// renderTurnRows is renderTurn.
func renderTurnRows(threadID string, turn *turnExtract, index int) (string, []string, error) {
	lines := []string{"## 回合 " + jsonx.FormatNumber(float64(index+1))}
	var sources []string
	for _, m := range turn.rows {
		text, ok := turnVisibleText(m.msg)
		if !ok {
			return "", nil, errDefer
		}
		label := StripInline(text)
		uri := FormatURI("thread", threadID, "message", m.slot)
		if m.role == "user" {
			shown := text
			if shown == "" {
				shown = "(无文本)"
			}
			lines = append(lines, "", "### 用户", shown)
			if label == "" {
				label = "用户消息"
			}
			src, err := turnSource(label, 40, uri, "用户")
			if err != nil {
				return "", nil, err
			}
			sources = append(sources, src)
			continue
		}
		if text != "" {
			lines = append(lines, "", "### Alma", text)
		}
		if label == "" {
			label = "助手回复"
		}
		src, err := turnSource(label, 40, uri, "助手")
		if err != nil {
			return "", nil, err
		}
		sources = append(sources, src)
		tools, err := turnToolCalls(m.msg)
		if err != nil {
			return "", nil, err
		}
		if len(tools) > 0 {
			lines = append(lines, "", "### 工具调用")
		}
		for _, t := range tools {
			in, ok := clip(t.input, maxToolIOChars)
			if !ok {
				return "", nil, errDefer
			}
			res := "错误"
			if !t.errored {
				if res, ok = clip(t.output, maxToolIOChars); !ok {
					return "", nil, errDefer
				}
			}
			lines = append(lines, "- "+t.name+"("+in+") → "+res)
			src, err := turnSource(t.name, 0, FormatURI("tool", threadID, t.id), "工具调用")
			if err != nil {
				return "", nil, err
			}
			sources = append(sources, src)
		}
	}
	return strings.Join(lines, "\n"), sources, nil
}

// fromTurnsInGo answers the route past its validation (G396).
func (s *Service) fromTurnsInGo(w http.ResponseWriter, r *http.Request, b *jsonx.Object, body []byte, ids []any) error {
	if os.Getenv("ALMA_NODE_REFS_FROM_TURNS") == "1" || hasSurrogateEscape(body) {
		return errDefer
	}
	threadID, isStr := b.Val("threadId").(string)
	if !isStr {
		return errDefer
	}
	title := ""
	switch t := b.Val("title").(type) {
	case string:
		title = jsonx.TrimJS(t)
	default:
		if jsonx.Truthy(t) {
			return errDefer // .trim() of a non-string
		}
	}
	aiTitle := b.Val("aiTitle") != false
	aiSummary := jsonx.Truthy(b.Val("aiSummary"))
	if len(ids) > 40 {
		ids = ids[:40]
	}
	wanted := map[string]bool{}
	for _, v := range ids {
		if id, ok := v.(string); ok {
			wanted[id] = true
		}
	}
	db := s.db("reference_snippets", "reference_links", "chat_messages", "chat_threads")
	if db == nil {
		return errDefer
	}
	res, err := s.snippetFromTurns(r, threadID, wanted, title, aiTitle, aiSummary)
	var fail turnFail
	switch {
	case errors.As(err, &fail):
		httpx.Error(w, r, 400, string(fail))
		return nil
	case err != nil:
		return err
	}
	s.effect(nil, "reference_snippet_created", obj("uri", res.Val("uri"), "id", res.Val("id"), "threadId", threadID))
	httpx.JSON(w, r, 200, res)
	return nil
}

// snippetFromTurns is createSnippetFromTurns: its result, a turnFail where
// Node throws, errDefer (or a DeferBecause) where the request is Node's.
func (s *Service) snippetFromTurns(r *http.Request, threadID string, wanted map[string]bool, title string, aiTitle, aiSummary bool) (*jsonx.Object, error) {
	ctx := r.Context()
	db := s.db()
	thread, err := threadshttp.ReadThreadRepaired(ctx, db, threadID)
	if err != nil {
		return nil, err
	}
	if thread == nil {
		return nil, turnFail("Thread not found")
	}
	turns, err := collectTurnRows(thread, wanted)
	if err != nil {
		return nil, err
	}
	if len(turns) == 0 {
		return nil, turnFail("No matching turns — pass the ids of user messages on the active path")
	}
	bodies := make([]string, len(turns))
	var sources []string
	seen := map[string]bool{}
	for i, t := range turns {
		text, src, err := renderTurnRows(threadID, t, i)
		if err != nil {
			return nil, err
		}
		bodies[i] = text
		for _, line := range src {
			if !seen[line] {
				seen[line] = true
				sources = append(sources, line)
			}
		}
	}
	body := strings.Join(bodies, "\n\n")
	if len16(body) > maxTurnSnippetChars {
		head, cut := slice16(body, maxTurnSnippetChars)
		if cut {
			return nil, errDefer
		}
		body = head + "\n\n> (内容过长，已截断)"
	}

	// ask is generate(system, clip(body, max)) with its .catch(() => null).
	ask := func(system string, max int) (string, error) {
		if s.Small == nil {
			return "", errDefer
		}
		prompt, ok := clip(body, max)
		if !ok {
			return "", errDefer
		}
		text, ok, inGo := s.Small(ctx, system, prompt)
		if !inGo {
			return "", httpx.DeferBecause("snippet model")
		}
		if !ok {
			return "", nil
		}
		return text, nil
	}
	if title == "" && aiTitle {
		gen, err := ask(turnTitleSystem, 3000)
		if err != nil {
			return nil, err
		}
		if gen != "" {
			line, _, _ := strings.Cut(gen, "\n")
			l, ok := sanitizeReferenceLabel(line)
			if !ok {
				return nil, errDefer
			}
			if title, ok = slice16Whole(l, 40); !ok {
				return nil, errDefer
			}
		}
	}
	if title == "" {
		text, ok := turnVisibleText(turns[0].rows[0].msg)
		if !ok {
			return nil, errDefer
		}
		c, ok := clip(StripInline(text), 30)
		if !ok {
			return nil, errDefer
		}
		if title, ok = sanitizeReferenceLabel(c); !ok {
			return nil, errDefer
		}
	}
	summaryIncluded := false
	if aiSummary {
		sum, err := ask(turnSummarySystem, 6000)
		if err != nil {
			return nil, err
		}
		if sum != "" {
			body = "> **摘要（AI 生成，原文在下方）**: " + jsonx.TrimJS(collapseSpace(sum)) + "\n\n" + body
			summaryIncluded = true
		}
	}

	threadLabel := threadID
	switch t := thread.Val("title").(type) {
	case string:
		if t != "" {
			threadLabel = t
		}
	default:
		if jsonx.Truthy(t) {
			return nil, errDefer
		}
	}
	tl, ok := sanitizeReferenceLabel(threadLabel)
	if !ok {
		return nil, errDefer
	}
	text := body + "\n\n---\n来源 Sources（自动反向链接）:\n- 会话 @[" + tl + "](" + FormatURI("thread", threadID) + ")\n" + strings.Join(sources, "\n")
	// text.slice(0, 20000): a pair it cuts is stored as U+FFFD, as
	// better-sqlite3 stores the lone half (and sha1 hashes it).
	stored, _ := slice16(text, maxSnippetTextChars)
	first := turns[0].rows[0]
	id := newSnippetID()
	uri, err := insertSnippetRow(ctx, db, id, threadID, first.id, first.slot, stored, sha1Hex(text), title)
	if err != nil {
		return nil, turnFail(err.Error())
	}
	return obj("uri", uri, "id", id, "title", title, "summaryIncluded", summaryIncluded, "turnCount", len(turns)), nil
}

// slice16Whole is .slice(0, n) on UTF-16 units; ok=false for a cut
// through a surrogate pair.
func slice16Whole(s string, n int) (string, bool) {
	if len16(s) <= n {
		return s, true
	}
	head, cut := slice16(s, n)
	return head, !cut
}
