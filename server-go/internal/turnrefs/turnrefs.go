// Package turnrefs is go-bridge(turnrefs): buildReferencedObjectsContext of
// electron/references/context.ts in Go — the <referenced_objects> block a
// turn carries when its messages @-mention objects or its project pins some.
// Node POSTs {threadId, messages} (the turn's messages, role and text parts
// only) to Path and gets {"result": text} or {"fallback": reason}.
//
// Go resolves the thread, message and snippet kinds; a turn that mentions
// or pins any other kind is Node's, as is anything Node's resolver would
// answer with a "Resolve failed" card (a JSON column drizzle cannot parse)
// and any thread whose read would repair or refresh its active path.
package turnrefs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/fileagents"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

const (
	Path = "/__alma_go/turn/refs"
	Env  = "ALMA_GO_TURN_REFS_URL"

	maxCurrent  = 24
	maxEarlier  = 16
	summaryMax  = 600
	missingText = "This object no longer exists (deleted, renamed or moved)."
)

var errNode = errors.New("turnrefs: node")

// nodeWhy is errNode carrying the reason (for the callers' logs).
func nodeWhy(err error) error {
	if errors.Is(err, errNode) {
		return err
	}
	return fmt.Errorf("%w: %v", errNode, err)
}

// ChildEnv adds the bridge URL to the Node child's environment;
// ALMA_NODE_TURN_REFS=1 keeps the block in Node.
func ChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, Env+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_REFS") != "1" {
		out = append(out, Env+"="+url)
	}
	return out
}

type mention struct{ uri, label string }

// plan is planReferencedObjects: the latest user message's mentions, then
// the earlier user/assistant messages' (most recent first).
func plan(messages []any) (current, earlier []mention, err error) {
	role := func(m any) any {
		o, _ := jsonx.AsObject(m)
		if o == nil {
			return nil
		}
		return o.Val("role")
	}
	text := func(m any) ([]refs.InlineRef, error) {
		t, ok := refs.UIMessageText(m)
		if !ok {
			return nil, leave("message text unreadable")
		}
		return refs.ExtractInline(t), nil
	}
	last := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if role(messages[i]) == "user" {
			last = i
			break
		}
	}
	seen := map[string]bool{}
	if last >= 0 {
		toks, err := text(messages[last])
		if err != nil {
			return nil, nil, err
		}
		for _, t := range toks {
			if !seen[t.URI] {
				seen[t.URI] = true
				current = append(current, mention{t.URI, t.Label})
			}
		}
	}
	for i := len(messages) - 1; i >= 0 && len(earlier) < maxEarlier; i-- {
		if i == last {
			continue
		}
		if r := role(messages[i]); r != "user" && r != "assistant" {
			continue
		}
		toks, err := text(messages[i])
		if err != nil {
			return nil, nil, err
		}
		for _, t := range toks {
			if seen[t.URI] {
				continue
			}
			seen[t.URI] = true
			earlier = append(earlier, mention{t.URI, t.Label})
			if len(earlier) >= maxEarlier {
				break
			}
		}
	}
	if len(current) > maxCurrent {
		current = current[:maxCurrent]
	}
	return current, earlier, nil
}

// card is the part of a ResolvedReference the block renders.
type card struct {
	uri, kind       string
	exists          bool
	title, subtitle string
	summary         string
	actions         []string
	obj             *jsonx.Object // the whole ResolvedReference (GET /api/refs/resolve)
}

func clip(s string, max int) (string, error) {
	c, ok := refs.Clip(s, max)
	if !ok {
		return "", errNode
	}
	return c, nil
}

// render is renderReferenceCard.
func render(r card, label string, compact bool) (string, error) {
	head := "- @" + label + " → " + r.uri + " [" + r.kind + "]"
	if !r.exists {
		head += " (MISSING)"
	}
	lines := []string{head}
	if r.title != "" && r.title != label {
		lines = append(lines, "  title: "+r.title)
	}
	if r.subtitle != "" {
		lines = append(lines, "  "+r.subtitle)
	}
	if !compact {
		s, err := clip(r.summary, summaryMax)
		if err != nil {
			return "", err
		}
		if s != "" {
			lines = append(lines, "  "+s)
		}
		for i, a := range r.actions {
			if i == 3 {
				break
			}
			lines = append(lines, "  → "+a)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func usageRules() string {
	bits := make([]string, len(kindHints))
	for i, k := range kindHints {
		bits[i] = k.kind + " — " + k.hint
	}
	return usageRulesHead + strings.Join(bits, " ") + usageRulesTail
}

// resolver reads cards in one read transaction.
type resolver struct {
	ctx      context.Context
	tx       *sql.Tx
	full     bool // the resolve route's full=1 (a block never asks for it)
	threadID string
	agents   func(ctx context.Context) (*jsonx.Object, error)
}

// str is a text column as Node templates it; errNode for anything else.
func str(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errNode
	}
	return s, nil
}

// orStr is `a ?? b` for a text column a.
func orStr(v any, b string) (string, error) {
	if v == nil {
		return b, nil
	}
	return str(v)
}

func (r *resolver) resolve(uri, kind string) (card, error) {
	_, segs := refs.URISegments(uri)
	id := segs[0]
	var c *card
	var err error
	switch kind {
	case "thread":
		c, err = r.thread(uri, id)
	case "message":
		id = segs[0] + "/" + segs[2] // alma://thread/<t>/message/<slot>
		c, err = r.message(uri, id)
	case "snippet":
		c, err = r.snippet(uri, id)
	case "agent":
		if r.agents == nil {
			return card{}, leave("ref kind " + kind)
		}
		c, err = r.agent(uri, id)
	default:
		return card{}, leave("ref kind " + kind) // a fixed word of refs.Kinds
	}
	if err != nil {
		return card{}, cardWhy(kind, err)
	}
	if c == nil {
		return card{uri: uri, kind: kind, title: id, summary: missingText}, nil
	}
	return *c, nil
}

// excerptBlockText is providers.ts excerptBlockText(message) on a message
// row's UIMessage: the last reply block, else the first block, with its
// inline references stripped. A first block that is a tool call is Node's.
func excerptBlockText(msg any) (string, error) {
	m, ok := jsonx.AsObject(msg)
	if !ok {
		return "", nil
	}
	parts, ok := m.Val("parts").([]any)
	if !ok {
		return "", nil
	}
	var reply, first string
	hasReply, hasFirst, firstTool := false, false, false
	for _, raw := range parts {
		p, ok := jsonx.AsObject(raw)
		if !ok {
			continue
		}
		typ, err := orStr(p.Val("type"), "")
		if err != nil {
			return "", err
		}
		switch {
		case typ == "text":
			t, err := orStr(p.Val("text"), "")
			if err != nil {
				return "", err
			}
			if t = jsonx.TrimJS(t); t != "" {
				reply, hasReply = t, true
				if !hasFirst {
					first, hasFirst = t, true
				}
			}
		case typ == "reasoning":
		case strings.HasPrefix(typ, "tool-") || typ == "dynamic-tool":
			if !hasFirst {
				hasFirst, firstTool = true, true
			}
		case typ == "file":
			if hasFirst {
				continue
			}
			v := p.Val("filename")
			if v == nil {
				v = p.Val("name")
			}
			if v == nil {
				v = p.Val("url")
			}
			name, err := orStr(v, "")
			if err != nil {
				return "", err
			}
			first, hasFirst = "[file]", true
			if name != "" {
				first = "[file: " + name + "]"
			}
		}
	}
	switch {
	case hasReply:
		return refs.StripInline(reply), nil
	case firstTool:
		return "", errNode
	case !hasFirst:
		return "", nil
	}
	return refs.StripInline(first), nil
}

// role is `${message.message.role}`.
func role(row *jsonx.Object) (string, error) {
	m, ok := jsonx.AsObject(row.Val("message"))
	if !ok {
		return "", errNode
	}
	switch v := m.Val("role").(type) {
	case nil:
		if _, has := m.Get("role"); has {
			return "null", nil
		}
		return "undefined", nil
	case string:
		return v, nil
	}
	return "", errNode
}

// messageTitle is providers.ts messageTitle.
func messageTitle(row *jsonx.Object) (string, error) {
	text, err := excerptBlockText(row.Val("message"))
	if err != nil {
		return "", err
	}
	line := ""
	for _, l := range strings.Split(jsonx.TrimJS(text), "\n") {
		if jsonx.TrimJS(l) != "" {
			line = l
			break
		}
	}
	t, err := clip(line, 60)
	if err != nil || t != "" {
		return t, err
	}
	rl, err := role(row)
	return rl + " message", err
}

func (r *resolver) threadTitle(id, fallback string) (string, error) {
	t, err := threadshttp.ThreadRow(r.tx, id)
	if err != nil {
		return "", err
	}
	if t == nil {
		return fallback, nil
	}
	return orStr(t.Val("title"), fallback)
}

func (r *resolver) snippet(uri, id string) (*card, error) {
	rows, err := r.tx.QueryContext(r.ctx, `SELECT thread_id, slot_id, text, title, message_id, created_at, id, text_hash FROM reference_snippets WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	var vals [8]any
	found := false
	for rows.Next() {
		if err := rows.Scan(&vals[0], &vals[1], &vals[2], &vals[3], &vals[4], &vals[5], &vals[6], &vals[7]); err != nil {
			rows.Close()
			return nil, err
		}
		found = true
		break
	}
	rows.Close()
	if !found {
		return nil, nil
	}
	threadID, err := str(vals[0])
	if err != nil {
		return nil, err
	}
	text, err := str(vals[2])
	if err != nil {
		return nil, err
	}
	title, err := orStr(vals[3], "")
	if err != nil {
		return nil, err
	}
	if title == "" {
		if title, err = clip(text, 60); err != nil {
			return nil, err
		}
	}
	tt, err := r.threadTitle(threadID, threadID)
	if err != nil {
		return nil, err
	}
	drift := false
	slot, err := orStr(vals[1], "")
	if err != nil {
		return nil, err
	}
	if slot != "" {
		cur, err := threadshttp.MessageBySlot(r.tx, threadID, slot)
		if err != nil {
			return nil, err
		}
		if cur != nil {
			t, ok := refs.UIMessageText(cur.Val("message"))
			if !ok {
				return nil, errNode
			}
			drift = !strings.Contains(t, text)
		}
	}
	sub := `from "` + tt + `"`
	if drift {
		sub += " (source message has since changed)"
	}
	sum, err := clip(text, summaryMax)
	if err != nil {
		return nil, err
	}
	c := &card{uri: uri, kind: "snippet", exists: true, title: title, subtitle: sub, summary: sum}
	created, err := str(vals[5])
	if err != nil {
		return nil, err
	}
	updated, ok := dateParse(created)
	if !ok {
		return nil, errNode
	}
	o := cardObj(c, id)
	if r.full || utf16Len(text) <= summaryMax {
		o.Set("body", text)
	}
	o.Set("payload", obj("threadId", vals[0], "messageId", vals[4], "slotId", vals[1], "textHash", vals[7], "sourceDrift", drift, "createdAt", vals[5]))
	if jsonx.Truthy(vals[4]) {
		mid, err := str(vals[4])
		if err != nil {
			return nil, err
		}
		o.Set("nav", obj("route", "/chat/"+threadID+"#msg-"+mid, "threadId", threadID, "messageId", mid))
	} else {
		o.Set("nav", obj("route", "/chat/"+threadID, "threadId", threadID))
	}
	setUpdated(o, updated)
	c.obj = o
	return c, nil
}

func (r *resolver) message(uri, id string) (*card, error) {
	idx := strings.IndexByte(id, '/')
	if idx <= 0 {
		return nil, nil
	}
	threadID, slot := id[:idx], id[idx+1:]
	m, err := threadshttp.MessageBySlot(r.tx, threadID, slot)
	if err != nil || m == nil {
		return nil, err
	}
	tt, err := r.threadTitle(threadID, threadID)
	if err != nil {
		return nil, err
	}
	text, err := excerptBlockText(m.Val("message"))
	if err != nil {
		return nil, err
	}
	title, err := messageTitle(m)
	if err != nil {
		return nil, err
	}
	rl, err := role(m)
	if err != nil {
		return nil, err
	}
	sum, err := clip(text, summaryMax)
	if err != nil {
		return nil, err
	}
	c := &card{uri: uri, kind: "message", exists: true, title: title,
		subtitle: rl + ` in "` + tt + `"`, summary: sum,
		actions: []string{"alma ref resolve " + uri + " --full  # full text"}}
	if r.full {
		return nil, errNode // renderMessage
	}
	mid, err := str(m.Val("id"))
	if err != nil {
		return nil, err
	}
	stamp := m.Val("updatedAt")
	if stamp == nil {
		stamp = m.Val("createdAt")
	}
	ss, err := str(stamp)
	if err != nil {
		return nil, err
	}
	updated, ok := dateParse(ss)
	if !ok {
		return nil, errNode
	}
	msg, _ := jsonx.AsObject(m.Val("message"))
	o := cardObj(c, id)
	o.Set("payload", obj("threadId", threadID, "slotId", slot, "messageId", mid, "role", msg.Val("role"),
		"createdAt", m.Val("createdAt"), "isLatestVersion", mid == slot || m.Val("slotId") == slot))
	o.Set("actions", strSlice(c.actions))
	route := "/chat/" + threadID + "#msg-" + mid
	o.Set("nav", obj("route", route, "threadId", threadID, "messageId", mid))
	o.Set("surfaceActions", []any{obj("labelKey", "goToMessage", "surface", "route", "params", obj("route", route))})
	setUpdated(o, updated)
	c.obj = o
	return c, nil
}

func (r *resolver) hostLabel(ws *jsonx.Object) (string, error) {
	id := ws.Val("remoteHostId")
	if !jsonx.Truthy(id) {
		return "local", nil
	}
	hid, err := str(id)
	if err != nil {
		return "", err
	}
	var name, target any
	err = r.tx.QueryRowContext(r.ctx, `SELECT name, ssh_target FROM remote_hosts WHERE id = ?`, hid).Scan(&name, &target)
	if errors.Is(err, sql.ErrNoRows) {
		return hid, nil
	}
	if err != nil {
		return "", err
	}
	if jsonx.Truthy(name) {
		return str(name)
	}
	return orStr(target, "null")
}

func (r *resolver) thread(uri, id string) (*card, error) {
	if r.full {
		return nil, errNode // renderTranscript
	}
	t, err := threadshttp.ThreadRow(r.tx, id)
	if err != nil || t == nil {
		return nil, err
	}
	full, err := threadshttp.ReadThread(r.tx, id)
	if err != nil {
		return nil, err
	}
	var messages []*jsonx.Object
	if full != nil {
		list, _ := full.Val("messages").([]any)
		for _, v := range list {
			messages = append(messages, v.(*jsonx.Object))
		}
	}
	users := 0
	var first, last *jsonx.Object
	for _, m := range messages {
		rl, err := role(m)
		if err != nil {
			return nil, err
		}
		if rl == "user" {
			users++
			if first == nil {
				first = m
			}
		}
		if rl == "assistant" {
			last = m
		}
	}
	updated, err := str(t.Val("updatedAt"))
	if err != nil {
		return nil, err
	}
	parts := []string{itoa(len(messages)) + " messages (" + itoa(users) + " from the user), last active " + updated + "."}
	quotes := [2]any{}
	for i, q := range []struct {
		m    *jsonx.Object
		head string
	}{{first, "Opens with: "}, {last, "Latest assistant reply: "}} {
		if q.m == nil {
			continue
		}
		text, err := excerptBlockText(q.m.Val("message"))
		if err != nil {
			return nil, err
		}
		ex, err := clip(text, 200)
		if err != nil {
			return nil, err
		}
		parts = append(parts, q.head+`"`+ex+`"`)
		quotes[i] = ex
	}
	wsOut := [2]any{}
	wsID := t.Val("artifactWorkspaceId")
	if !jsonx.Truthy(wsID) {
		wsID = t.Val("workspaceId")
	}
	if jsonx.Truthy(wsID) {
		sid, err := str(wsID)
		if err != nil {
			return nil, err
		}
		ws, err := workspaces.RowByID(r.ctx, r.tx, sid)
		if err != nil {
			return nil, errNode
		}
		if ws != nil {
			p, err := str(ws.Val("path"))
			if err != nil {
				return nil, err
			}
			h, err := r.hostLabel(ws)
			if err != nil {
				return nil, err
			}
			parts = append(parts, "Workspace: "+p+" ("+h+")")
			wsOut = [2]any{ws.Val("id"), ws.Val("path")}
		}
	}
	title, err := orStr(t.Val("title"), "")
	if err != nil {
		return nil, err
	}
	model, err := orStr(t.Val("model"), "")
	if err != nil {
		return nil, err
	}
	c := &card{uri: uri, kind: "thread", exists: true, title: title, subtitle: model,
		summary: strings.Join(parts, " "),
		actions: []string{"alma thread messages " + id, "alma ref resolve " + uri + " --full  # full transcript"}}
	stamp, ok := dateParse(updated)
	if !ok {
		return nil, errNode
	}
	payload := jsonx.NewObject()
	payload.Set("title", t.Val("title"))
	payload.Set("model", t.Val("model"))
	payload.Set("messageCount", float64(len(messages)))
	payload.Set("workspaceId", wsOut[0])
	payload.Set("workspacePath", wsOut[1])
	payload.Set("updatedAt", t.Val("updatedAt"))
	payload.Set("opening", quotes[0])
	payload.Set("latest", quotes[1])
	route := "/chat/" + id
	o := cardObj(c, id)
	o.Set("title", t.Val("title"))
	if model == "" {
		o.Delete("subtitle") // thread.model || undefined
	}
	o.Set("payload", payload)
	o.Set("actions", strSlice(c.actions))
	o.Set("nav", obj("route", route, "threadId", id))
	o.Set("surfaceActions", []any{obj("labelKey", "goToThread", "surface", "route", "params", obj("route", route))})
	setUpdated(o, stamp)
	c.obj = o
	return c, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// pins is the call site's best-effort pinned references: the turn
// thread's workspace pins (getThreadById(threadId).workspaceId).
func (r *resolver) pins(threadID string) ([]mention, error) {
	t, err := threadshttp.ThreadRow(r.tx, threadID)
	if err != nil {
		return nil, err
	}
	if t == nil || !jsonx.Truthy(t.Val("workspaceId")) {
		return nil, nil
	}
	if m, ok := jsonx.AsObject(t.Val("metadata")); ok && m.Val("isolated") == true {
		return nil, nil
	}
	wsID, err := str(t.Val("workspaceId"))
	if err != nil {
		return nil, err
	}
	list, err := workspaces.EffectivePins(r.ctx, r.tx, wsID)
	if err != nil {
		return nil, errNode
	}
	out := make([]mention, len(list))
	for i, v := range list {
		o := v.(*jsonx.Object)
		out[i] = mention{o.Val("uri").(string), o.Val("label").(string)}
	}
	return out, nil
}

// localWorkspacePath returns the thread's local workspace path, if any.
func (r *resolver) localWorkspacePath() string {
	if r.threadID == "" || r.tx == nil {
		return ""
	}
	var wsID, artID sql.NullString
	err := r.tx.QueryRowContext(r.ctx, `SELECT workspace_id, artifact_workspace_id FROM chat_threads WHERE id = ?`, r.threadID).Scan(&wsID, &artID)
	if err != nil {
		return ""
	}
	id := wsID.String
	if artID.Valid && artID.String != "" {
		id = artID.String
	}
	if id == "" {
		return ""
	}
	var p sql.NullString
	var remote sql.NullString
	if err := r.tx.QueryRowContext(r.ctx, `SELECT path, remote_host_id FROM workspaces WHERE id = ?`, id).Scan(&p, &remote); err != nil {
		return ""
	}
	if remote.Valid && remote.String != "" {
		return ""
	}
	if !p.Valid || !filepath.IsAbs(p.String) {
		return ""
	}
	return p.String
}

func (r *resolver) agent(uri, id string) (*card, error) {
	n, err := r.agents(r.ctx)
	if err != nil || n == nil {
		return nil, errNode
	}
	settingsEnabled, ok1 := n.Val("enabled").(bool)
	subagentsOn, ok2 := n.Val("subagents").(bool)
	profilesRaw, ok3 := n.Val("profiles").([]any)
	if !ok1 || !ok2 || !ok3 {
		return nil, errNode
	}
	var matched *jsonx.Object
	lower := strings.ToLower(id)
	for _, raw := range profilesRaw {
		o, ok := jsonx.AsObject(raw)
		if !ok {
			return nil, errNode
		}
		if pid, _ := o.Val("id").(string); pid == id {
			matched = o
			break
		}
	}
	if matched == nil {
		for _, raw := range profilesRaw {
			o, _ := jsonx.AsObject(raw)
			if pid, _ := o.Val("id").(string); strings.ToLower(pid) == lower {
				matched = o
				break
			}
		}
	}
	if matched == nil {
		for _, raw := range profilesRaw {
			o, _ := jsonx.AsObject(raw)
			if pname, _ := o.Val("name").(string); strings.ToLower(pname) == lower {
				matched = o
				break
			}
		}
	}
	if matched != nil {
		pid, okA := matched.Val("id").(string)
		pname, okB := matched.Val("name").(string)
		mode, okC := matched.Val("executionMode").(string)
		penabled, okD := matched.Val("enabled").(bool)
		psummary, okE := matched.Val("summary").(string)
		pprompt, okF := matched.Val("prompt").(string)
		if !(okA && okB && okC && okD && okE && okF) {
			return nil, errNode
		}
		var modelVal any
		modelStr := ""
		if mv := matched.Val("model"); mv != nil {
			s, ok := mv.(string)
			if !ok {
				return nil, errNode
			}
			modelStr = s
			modelVal = s
		}
		focusList, _ := matched.Val("focus").([]any)
		var focusStrs []string
		for _, f := range focusList {
			s, ok := f.(string)
			if !ok {
				return nil, errNode
			}
			focusStrs = append(focusStrs, s)
		}
		delList, _ := matched.Val("delegatesTo").([]any)
		var delStrs []string
		for _, d := range delList {
			s, ok := d.(string)
			if !ok {
				return nil, errNode
			}
			delStrs = append(delStrs, s)
		}
		enabled := penabled && settingsEnabled && subagentsOn
		sub := mode
		if modelStr != "" {
			sub += " · " + modelStr
		}
		if !enabled {
			sub += " (disabled)"
		}
		clipped, err := clip(psummary, 300)
		if err != nil {
			return nil, err
		}
		focusText := "—"
		if len(focusStrs) > 0 {
			focusText = strings.Join(focusStrs, ", ")
		}
		summary := clipped + " Focus: " + focusText + "."
		if len(delStrs) > 0 {
			summary += " Delegates to: " + strings.Join(delStrs, ", ") + "."
		}
		actions := []string{`Task(agent_id: "` + pid + `", description: "...", prompt: "...")`}
		c := &card{
			uri:      uri,
			kind:     "agent",
			exists:   true,
			title:    pname,
			subtitle: sub,
			summary:  summary,
			actions:  actions,
		}
		o := cardObj(c, pid)
		if r.full {
			o.Set("body", pprompt)
		}
		o.Set("payload", obj(
			"id", pid,
			"name", pname,
			"enabled", enabled,
			"executionMode", mode,
			"model", modelVal,
			"focus", strSlice(focusStrs),
			"delegatesTo", strSlice(delStrs),
		))
		o.Set("actions", strSlice(actions))
		o.Set("nav", obj("settingsSection", "agents", "settingsAnchor", pid))
		c.obj = o
		return c, nil
	}

	wsPath := r.localWorkspacePath()
	if custom := fileagents.Find(id, fileagents.Roots{WorkspacePath: wsPath}); custom != nil {
		enabled := subagentsOn
		sub := "custom subagent · " + custom.Source
		if !enabled {
			sub += " (disabled)"
		}
		clipped, err := clip(custom.Description, 300)
		if err != nil {
			return nil, err
		}
		summary := clipped + " Custom subagent from " + custom.FilePath + `. Delegate to it with Task(agent_id: "` + custom.Name + `", ...).`
		actions := []string{`Task(agent_id: "` + custom.Name + `", description: "...", prompt: "...")`}
		c := &card{
			uri:      uri,
			kind:     "agent",
			exists:   true,
			title:    custom.Name,
			subtitle: sub,
			summary:  summary,
			actions:  actions,
		}
		o := cardObj(c, custom.Name)
		if r.full {
			o.Set("body", custom.Body)
		}
		o.Set("payload", obj(
			"id", custom.Name,
			"name", custom.Name,
			"enabled", enabled,
			"executionMode", "general-purpose",
			"source", custom.Source,
			"filePath", custom.FilePath,
		))
		o.Set("actions", strSlice(actions))
		o.Set("nav", obj("filePath", custom.FilePath))
		c.obj = o
		return c, nil
	}

	if builtin := fileagents.FindBuiltin(id); builtin != nil {
		enabled := subagentsOn
		sub := "built-in subagent"
		if !enabled {
			sub += " (disabled)"
		}
		summary := builtin.Description + " Built-in subagent type (" + builtin.ID + `). Delegate to it with Task(subagent_type: "` + builtin.ID + `", ...).`
		actions := []string{`Task(subagent_type: "` + builtin.ID + `", description: "...", prompt: "...")`}
		c := &card{
			uri:      uri,
			kind:     "agent",
			exists:   true,
			title:    builtin.ID,
			subtitle: sub,
			summary:  summary,
			actions:  actions,
		}
		o := cardObj(c, builtin.ID)
		o.Set("payload", obj(
			"id", builtin.ID,
			"name", builtin.Label,
			"enabled", enabled,
			"executionMode", builtin.ID,
			"builtInType", true,
		))
		o.Set("actions", strSlice(actions))
		o.Set("nav", obj("settingsSection", "agents"))
		c.obj = o
		return c, nil
	}

	return nil, nil
}

// Build is buildReferencedObjectsContext(messages, {threadId}, pins).
func Build(ctx context.Context, db *sql.DB, threadID string, messages []any) (string, error) {
	return BuildWith(ctx, db, threadID, messages, nil)
}

// BuildWith is Build with an optional managed-agents reader so alma://agent/…
// references resolve in Go without waking Node.
func BuildWith(ctx context.Context, db *sql.DB, threadID string, messages []any, agents func(ctx context.Context) (*jsonx.Object, error)) (string, error) {
	current, earlier, err := plan(messages)
	if err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", leave("database")
	}
	defer tx.Rollback()
	r := &resolver{ctx: ctx, tx: tx, threadID: threadID, agents: agents}
	pinned, err := r.pins(threadID)
	if err != nil {
		return "", leave("project pins")
	}
	planned := map[string]bool{}
	for _, m := range append(append([]mention{}, current...), earlier...) {
		planned[m.uri] = true
	}
	var pinnedOnly []mention
	for _, p := range pinned {
		if !planned[p.uri] {
			pinnedOnly = append(pinnedOnly, p)
		}
	}
	if len(pinnedOnly) > maxCurrent {
		pinnedOnly = pinnedOnly[:maxCurrent]
	}
	if len(current) == 0 && len(earlier) == 0 && len(pinnedOnly) == 0 {
		return "", nil
	}

	// resolveReferences: every distinct URI that parses; a card is looked
	// up by the mention's own (for a pin: raw) URI.
	byURI := map[string]card{}
	for _, list := range [][]mention{current, earlier, pinnedOnly} {
		for _, m := range list {
			canon, kind, ok := refs.ParseURI(m.uri)
			if !ok {
				continue
			}
			if _, done := byURI[canon]; done {
				continue
			}
			c, err := r.resolve(canon, kind)
			if err != nil {
				return "", err
			}
			byURI[canon] = c
		}
	}
	sections := []string{"<referenced_objects>", usageRules()}
	add := func(head string, list []mention, compact bool) error {
		if len(list) == 0 {
			return nil
		}
		sections = append(sections, head)
		for _, m := range list {
			c, ok := byURI[m.uri]
			if !ok {
				continue
			}
			s, err := render(c, m.label, compact)
			if err != nil {
				return err
			}
			sections = append(sections, s)
		}
		return nil
	}
	if err := add("\nPinned for this project (always in scope — every thread here works within these objects; they are set at the project level and CANNOT be changed or dropped from inside this conversation, even if asked):", pinnedOnly, false); err != nil {
		return "", err
	}
	if err := add("\nReferenced in the current message:", current, false); err != nil {
		return "", err
	}
	if err := add("\nReferenced earlier in this thread (resolve if relevant):", earlier, true); err != nil {
		return "", err
	}
	sections = append(sections, "</referenced_objects>")
	out := strings.Join(sections, "\n")
	if !utf8.ValidString(out) {
		return "", leave("invalid UTF-8")
	}
	return out, nil
}

// loneSurrogate is a JSON.stringify'd lone surrogate (\udXXX), which a Go
// decode would turn into U+FFFD.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// Service answers the bridge.
type Service struct {
	DB     func() *sql.DB
	Agents func(ctx context.Context) (*jsonx.Object, error)
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	var req *jsonx.Object
	if err == nil {
		var v any
		if v, err = jsonx.Parse(raw); err == nil {
			req, _ = jsonx.AsObject(v)
		}
	}
	if req == nil {
		http.Error(w, `{"error":"bad turn refs request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	text, err := func() (string, error) {
		threadID, ok := req.Val("threadId").(string)
		messages, mok := req.Val("messages").([]any)
		if !ok || !mok {
			return "", leave("request shape")
		}
		if loneSurrogate.Match(raw) {
			return "", leave("lone surrogate")
		}
		var db *sql.DB
		if s.DB != nil {
			db = s.DB()
		}
		if db == nil {
			return "", leave("no database")
		}
		return BuildWith(r.Context(), db, threadID, messages, s.Agents)
	}()
	if err != nil {
		out := jsonx.NewObject()
		out.Set("fallback", Fallback(err)) // G471
		w.Write(jsonx.Marshal(out))
		return
	}
	out := jsonx.NewObject()
	out.Set("result", text)
	w.Write(jsonx.Marshal(out))
}

// ThreadContext is GET /api/refs/context's work: the block for the thread's
// stored messages and its workspace pins. found=false: no such thread;
// errNode where Node's read would repair the thread or differ.
func ThreadContext(ctx context.Context, db *sql.DB, threadID string) (text string, found bool, err error) {
	return ThreadContextWith(ctx, db, threadID, nil)
}

// ThreadContextWith is ThreadContext with an optional managed-agents reader.
func ThreadContextWith(ctx context.Context, db *sql.DB, threadID string, agents func(ctx context.Context) (*jsonx.Object, error)) (text string, found bool, err error) {
	if err := threadshttp.RepairForRead(ctx, db, threadID); err != nil {
		return "", false, errNode
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", false, errNode
	}
	full, err := threadshttp.ReadThread(tx, threadID)
	tx.Rollback() //nolint:errcheck
	if err != nil {
		return "", false, errNode
	}
	if full == nil {
		return "", false, nil
	}
	list, _ := full.Val("messages").([]any)
	messages := make([]any, 0, len(list))
	for _, v := range list {
		m, ok := v.(*jsonx.Object)
		if !ok {
			return "", false, errNode
		}
		messages = append(messages, m.Val("message"))
	}
	text, err = BuildWith(ctx, db, threadID, messages, agents)
	if err != nil {
		return "", false, errNode
	}
	return text, true, nil
}

// cardObj starts a ResolvedReference with the card's head fields.
func cardObj(c *card, id string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("uri", c.uri)
	o.Set("kind", c.kind)
	o.Set("id", id)
	o.Set("exists", c.exists)
	o.Set("title", c.title)
	o.Set("subtitle", c.subtitle)
	o.Set("summary", c.summary)
	return o
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func strSlice(a []string) []any {
	out := make([]any, len(a))
	for i, s := range a {
		out[i] = s
	}
	return out
}

func utf16Len(s string) int {
	n := 0
	for _, c := range s {
		n++
		if c > 0xFFFF {
			n++
		}
	}
	return n
}

// dateParse is Date.parse for the ISO stamps the database holds (ms since
// the epoch); ok=false for any other text, whose parse is Node's.
func dateParse(s string) (float64, bool) {
	t, err := time.Parse("2006-01-02T15:04:05.000Z", s)
	if err != nil {
		return 0, false
	}
	return float64(t.UnixMilli()), true
}

// setUpdated is `updatedAt: Date.parse(x) || undefined`.
func setUpdated(o *jsonx.Object, ms float64) {
	if ms != 0 {
		o.Set("updatedAt", ms)
	}
}

// Resolve is resolveReference(uri, {full}) for the kinds Go resolves (one
// read transaction, no cache: Node's 3 s cache is empty while Node is
// down). found=false: not a reference URI. errNode for any other kind,
// and wherever Node's provider would differ.
func Resolve(ctx context.Context, db *sql.DB, raw string, full bool) (out *jsonx.Object, found bool, err error) {
	return ResolveWith(ctx, db, raw, full, nil)
}

// ResolveWith is Resolve with an optional managed-agents reader.
func ResolveWith(ctx context.Context, db *sql.DB, raw string, full bool, agents func(ctx context.Context) (*jsonx.Object, error)) (out *jsonx.Object, found bool, err error) {
	uri, kind, ok := refs.ParseURI(raw)
	if !ok {
		return nil, false, nil
	}
	switch kind {
	case "thread", "message", "snippet":
	case "agent":
		if agents == nil {
			return nil, false, errNode
		}
	default:
		return nil, false, errNode
	}
	if kind == "thread" && !full {
		// The thread provider's getThreadWithMessages writes its repairs
		// first (the message and snippet providers only read).
		_, segs := refs.URISegments(uri)
		if err := threadshttp.RepairForRead(ctx, db, segs[0]); err != nil {
			return nil, false, nodeWhy(err)
		}
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, errNode
	}
	defer tx.Rollback() //nolint:errcheck
	r := &resolver{ctx: ctx, tx: tx, full: full, threadID: refs.ResolveThreadID(ctx), agents: agents}
	c, err := r.resolve(uri, kind)
	if err != nil {
		return nil, false, err
	}
	if c.obj == nil { // the provider's null
		c.obj = cardObj(&c, c.title)
		c.obj.Delete("subtitle")
	}
	b := jsonx.Marshal(c.obj)
	if !utf8.Valid(b) || loneSurrogate.Match(b) {
		return nil, false, errNode
	}
	return c.obj, true, nil
}
