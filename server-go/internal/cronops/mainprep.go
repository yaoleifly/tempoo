package cronops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turns"
)

// ── main-prepare: cronService.ts prepareMainSession ──

// mainPrepare is goCronOp 'main-prepare': a main-session run's prompt (the
// routine, its instructions and the conversation so far, written to a
// snapshot file) and model; {found:false} when the conversation is gone.
func (o *Ops) mainPrepare(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	db := o.DB()
	if db == nil || o.DataDir == "" {
		return nil, deferWhy("input Go does not read as Node: 1")
	}
	threadID, ok := b.Val("threadId").(string)
	if !ok {
		return nil, deferWhy("input Go does not read as Node: 2") // String(b.threadId) of anything else
	}
	job, ok := jsonx.AsObject(b.Val("job"))
	if !ok {
		return nil, deferWhy("input Go does not read as Node: 3")
	}
	payload, ok := jsonx.AsObject(job.Val("payload"))
	if !ok {
		return nil, deferWhy("input Go does not read as Node: 4") // job.payload.x throws in Node
	}
	th, err := threadshttp.ReadThreadRepaired(ctx, db, threadID)
	if err != nil {
		return nil, deferWhy("reading the thread: a repair or a read only Node makes")
	}
	if th == nil {
		return obj("found", false), nil
	}

	name := job.Val("name")
	raw, ok := firstTruthyString(payload.Val("systemEvent"), payload.Val("agentTurn"))
	if !ok {
		return nil, deferWhy("input Go does not read as Node: 7")
	}
	if raw == "" {
		n, ok := name.(string)
		if !ok {
			return nil, deferWhy("input Go does not read as Node: 8")
		}
		raw = "[CronJob: " + n + "]"
	}
	nameStr, ok := name.(string)
	if !ok {
		return nil, deferWhy("input Go does not read as Node: 9") // `${job.name}` of anything else
	}
	var instructions string
	if dt := payload.Val("deliverTo"); jsonx.Truthy(dt) {
		target, ok := dt.(string)
		if !ok {
			return nil, deferWhy("input Go does not read as Node: 10")
		}
		platform, ok := deliveryPlatform(payload)
		if !ok {
			return nil, deferWhy("input Go does not read as Node: 11") // getDeliveryPlatform throws
		}
		instructions = `[System: This is your scheduled routine "` + nameStr + `". Your ENTIRE response will be sent directly to ` + platform + ` target ` + target + `. Output ONLY the final content — no meta-commentary. If there is NOTHING to report, output EXACTLY "(no output)" and nothing else.]`
	} else {
		instructions = `[System: This is your scheduled routine "` + nameStr + `", running quietly in the background; the user never sees this thread. Do what it asks, silently. Your final reply is posted into your conversation with the user as a message from you, so write exactly that message, in the conversation's language and voice — no meta-commentary, no mention of routines, cron or this thread. If there is nothing worth telling the user right now, reply EXACTLY "(no output)" and nothing else.]`
	}

	messages, _ := th.Val("messages").([]any)
	body, ok := ConversationTranscript(messages)
	if !ok {
		return nil, deferWhy("the conversation may hold a secret to mask") // one Go cannot mask as Node does
	}
	lines := []string{raw, "", instructions}
	if body != "" {
		file, err := WriteConversationFile(filepath.Join(o.DataDir, "conversation-snapshots"), threadID, body, time.Now())
		if err != nil {
			// Node then pastes recentConversation in; its write is Node's.
			return nil, deferWhy("the snapshot file could not be written")
		}
		lines = append(lines, "", personal.ConversationFileNote(file, "The conversation so far"))
	}
	// An empty transcript leaves recentConversation empty too: every
	// user/assistant text it keeps is one the transcript keeps.

	var settings *jsonx.Object
	if o.Settings != nil {
		if settings, err = o.Settings(ctx); err != nil {
			return nil, deferWhy("settings unreadable")
		}
	}
	// payload.model || thread.model || settings.chat?.defaultModel, then
	// `?? null`: the last of them as it is when none is truthy.
	var defModel any
	if settings != nil {
		if chat, ok := jsonx.AsObject(settings.Val("chat")); ok {
			defModel = chat.Val("defaultModel")
		}
	}
	model := orJS(payload.Val("model"), th.Val("model"), defModel)
	var ws any
	if w := th.Val("workspaceId"); jsonx.Truthy(w) {
		ws = w
	}
	var effort any
	if e, ok := normalizeEffort(payload.Val("reasoningEffort")); ok && e != "" {
		effort = e
	} else if e, ok := normalizeEffort(th.Val("reasoningEffort")); ok && e != "" {
		effort = e
	}
	return obj("found", true, "messageText", strings.Join(lines, "\n"), "model", model, "workspaceId", ws, "reasoningEffort", effort), nil
}

// firstTruthyString is a || b for two payload fields that must be strings
// when truthy; "" when neither is.
func firstTruthyString(vs ...any) (string, bool) {
	for _, v := range vs {
		if !jsonx.Truthy(v) {
			continue
		}
		s, ok := v.(string)
		return s, ok
	}
	return "", true
}

// orJS is a || b || c: the first truthy value, else the last.
func orJS(vs ...any) any {
	for _, v := range vs {
		if jsonx.Truthy(v) {
			return v
		}
	}
	return vs[len(vs)-1]
}

// deliveryPlatform is cronService.ts getDeliveryPlatform; ok=false where
// it throws.
func deliveryPlatform(payload *jsonx.Object) (string, bool) {
	p, has := payload.Get("deliveryPlatform")
	if !has || p == "telegram" {
		return "telegram", true
	}
	if p == "discord" || p == "weixin" || p == "dingtalk" { // dingtalk: Go's alone (#960)
		return p.(string), true
	}
	if p, ok := p.(string); ok && strings.HasPrefix(p, "plugin:") { // a plugin's channel: Go's alone (#512)
		return p, true
	}
	return "", false
}

// ── conversationFile.ts ──

const transcriptMax = 400
const snapshotKeep = 7 * 24 * time.Hour

var cronPromptRe = lazyre.New(`^\[System Event - CronJob `)

// ConversationTranscript is conversationTranscript(messages): the user and
// assistant text, oldest first, the last 400 kept, credentials masked as
// redactSecrets masks them (G260: the references are Go's, which Node
// adopts). ok=false when a mask is one only Node writes as Node does, so the
// caller leaves the snapshot to Node.
func ConversationTranscript(messages []any) (string, bool) {
	var blocks []string
	for _, v := range messages {
		m, ok := jsonx.AsObject(v)
		if !ok {
			return "", false // m.message of null throws
		}
		msg, _ := jsonx.AsObject(m.Val("message"))
		if msg == nil {
			continue // m.message?.role is undefined
		}
		role := msg.Val("role")
		if role != "user" && role != "assistant" {
			continue
		}
		text, ok := turns.RedactSecretText(textOf(msg.Val("parts")))
		if !ok {
			return "", false // a mask only Node writes as Node does
		}
		if text == "" || cronPromptRe.MatchString(text) {
			continue
		}
		at := ""
		if c := m.Val("createdAt"); jsonx.Truthy(c) {
			s, ok := c.(string)
			if !ok {
				return "", false
			}
			at = " · " + s
		}
		blocks = append(blocks, "## "+role.(string)+at+"\n\n"+text)
	}
	if len(blocks) > transcriptMax {
		blocks = blocks[len(blocks)-transcriptMax:]
	}
	return strings.Join(blocks, "\n\n"), true
}

// textOf is conversationFile.ts textOf: the text parts, trimmed, the empty
// ones dropped, joined by a blank line.
func textOf(parts any) string {
	arr, ok := parts.([]any)
	if !ok {
		return ""
	}
	var out []string
	for _, p := range arr {
		po, ok := jsonx.AsObject(p)
		if !ok || po.Val("type") != "text" {
			continue
		}
		s, ok := po.Val("text").(string)
		if !ok {
			continue
		}
		if s = jsonx.TrimJS(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

// WriteConversationFile is writeConversationFile for a non-empty body:
// <dir>/<threadId>-<now>.md, sweeping files older than a week first.
func WriteConversationFile(dir, threadID, body string, now time.Time) (string, error) {
	return WriteConversationFileAs(dir, threadID, "", body, now)
}

// WriteConversationFileAs is WriteConversationFile with its name argument:
// <dir>/<name>.md, or <threadId>-<now>.md for "".
func WriteConversationFileAs(dir, threadID, name, body string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	nowMS := now.UnixMilli()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		st, err := os.Stat(p) // statSync follows a link
		if err != nil {
			continue
		}
		if float64(nowMS)-float64(st.ModTime().UnixNano())/1e6 <= float64(snapshotKeep.Milliseconds()) {
			continue
		}
		// rmSync(p, {force: true}) unlinks a file or a link and throws on a
		// directory (caught: the sweep goes on).
		if lst, err := os.Lstat(p); err != nil || lst.IsDir() {
			continue
		}
		_ = os.Remove(p)
	}
	if name == "" {
		name = fmt.Sprintf("%s-%d", threadID, nowMS)
	}
	file := filepath.Join(dir, snapshotName(name)+".md")
	content := "# Conversation " + threadID + "\n\nOldest first; the latest message is at the end.\n\n" + body + "\n"
	if err := os.WriteFile(file, []byte(content), 0o666); err != nil {
		return "", err
	}
	return file, nil
}

// snapshotName is name.replace(/[^\w.-]/g, '_'), one '_' per UTF-16 unit.
func snapshotName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("__")
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// jsWS is JavaScript's \s.
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
