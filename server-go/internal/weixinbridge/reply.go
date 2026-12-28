package weixinbridge

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// handleWsMessage is WeixinBridge.handleWsMessage. It runs on the socket's
// reader, so what Node does synchronously on an event happens here before
// the next event; anything that waits on Node runs on its own goroutine.
func (b *Bot) handleWsMessage(v any) {
	msg, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := msg.Val("type").(string)
	data, ok := jsonx.AsObject(msg.Val("data"))
	if !ok {
		return
	}
	threadID, _ := data.Val("threadId").(string)
	switch typ {
	case "message_delta":
		messageID, _ := data.Val("messageId").(string)
		deltas, _ := data.Val("deltas").([]any)
		b.handleMessageDelta(threadID, messageID, deltas)
	case "message_added":
		// The first row carries the reply's first text chunk; deltas only follow it.
		// A personal agent's post is a message of its own, never part of the turn.
		if _, personal, ok := backgroundPost(data); !ok || !personal {
			b.mu.Lock()
			if g := b.gens[threadID]; g != nil {
				addFrameText(g, data)
			}
			b.mu.Unlock()
		}
		b.handleMessageAdded(threadID, data)
	case "subagent_message_added", "subagent_message_delta", "subagent_message_completed":
		if subTID, _ := get(data, "context", "threadId").(string); subTID != "" {
			b.mu.Lock()
			if g := b.gens[subTID]; g != nil {
				g.lastActivity = nowMS()
			}
			b.mu.Unlock()
		}
	case "generation_completed":
		assistantID, _ := data.Val("assistantMessageId").(string)
		source, _ := data.Val("source").(string)
		b.handleGenerationCompleted(threadID, assistantID, source)
	case "generation_error":
		errText, _ := data.Val("error").(string)
		b.handleGenerationError(threadID, errText)
	}
}

func (b *Bot) recoverGo(what string, f func()) {
	defer func() {
		if p := recover(); p != nil {
			b.logf("%s handler panic: %v", what, p)
		}
	}()
	f()
}

func strField(o any, k string) string {
	s, _ := get(o, k).(string)
	return s
}

func isReplyTextType(t string) bool { return t == "text" || t == "output_text" }

// deltaText is bridgeDeltaText: the reply text one delta carries.
func deltaText(d any) string {
	switch strField(d, "type") {
	case "text_append":
		if isReplyTextType(strField(d, "partType")) {
			return strField(d, "text")
		}
	case "text-delta":
		return strField(d, "textDelta")
	case "part_add":
		if part := get(d, "part"); !jsonx.Truthy(get(part, "parentToolCallId")) && isReplyTextType(strField(part, "type")) {
			return strField(part, "text")
		}
	}
	return ""
}

// addFrameText is addBridgeFrameText: a full assistant row's text that its
// deltas did not bring.
func addFrameText(g *gen, row *jsonx.Object) {
	if jsonx.Truthy(row.Val("parentToolCallId")) {
		return
	}
	id, isStr := row.Val("id").(string)
	m, ok := jsonx.AsObject(row.Val("message"))
	if !isStr || !ok || m.Val("role") != "assistant" {
		return
	}
	var texts []string
	for _, p := range parts(m) {
		if !jsonx.Truthy(get(p, "parentToolCallId")) && isReplyTextType(strField(p, "type")) {
			if s, ok := get(p, "text").(string); ok {
				texts = append(texts, s)
			}
		}
	}
	t := strings.Join(texts, "")
	if g.countedText == nil {
		g.countedText = map[string]string{}
	}
	counted := g.countedText[id]
	if len(t) <= len(counted) || !strings.HasPrefix(t, counted) {
		return
	}
	g.accumulatedText = g.part.AddFrame(g.accumulatedText, id, texts, len(counted))
	g.countedText[id] = t
}

// isToolPart is the delta check for a tool call starting.
func isToolPart(pt string) bool {
	return pt == "tool-invocation" || pt == "dynamic-tool" || (strings.HasPrefix(pt, "tool-") && !strings.Contains(pt, "result"))
}

// handleMessageDelta is WeixinBridge.handleMessageDelta: the reply text
// grows, and the first tool call sends what the reply has so far.
func (b *Bot) handleMessageDelta(threadID, messageID string, deltas []any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.gens[threadID]
	if g == nil {
		return
	}
	g.lastActivity = nowMS()
	for _, d := range deltas {
		if _, ok := jsonx.AsObject(d); !ok {
			continue
		}
		if t := deltaText(d); t != "" {
			g.accumulatedText = g.part.Add(g.accumulatedText, messageID, t, strField(d, "type") == "part_add")
			if messageID != "" {
				if g.countedText == nil {
					g.countedText = map[string]string{}
				}
				g.countedText[messageID] += t
			}
		}
		if strField(d, "type") == "part_add" && isToolPart(strField(get(d, "part"), "type")) && !g.hadToolCalls {
			g.hadToolCalls = true
			if early := jsonx.TrimJS(g.accumulatedText); early != "" && !chanops.IsSilentReply(early) {
				conv := g.conversationID
				go b.recoverGo("early send", func() { b.sendText(conv, early) })
				g.earlySentText = early
			}
		}
	}
}

// adoptSteered is adoptSteeredTurn: a completion with no pending generation
// is still ours while a steer is pending (the server ran it as a fresh
// turn); it is delivered on its own. Called with b.mu held.
func (b *Bot) adoptSteered(threadID string) *gen {
	s, ok := b.steered[threadID]
	if !ok {
		return nil
	}
	delete(b.steered, threadID)
	if nowMS()-s.at > steerPendingMS {
		return nil
	}
	return &gen{threadID: threadID, conversationID: s.conversationID, isVoiceInput: s.isVoiceInput, startedAt: s.at, lastActivity: s.at, detached: true}
}

// deliver hands a finished reply to whoever still waits for it.
func (b *Bot) deliver(g *gen, r reply) {
	b.mu.Lock()
	detached := g.detached
	b.mu.Unlock()
	if !detached {
		b.deliverTo(g.reqID, g.conversationID, r)
		return
	}
	b.deliverTo("", g.conversationID, r)
}

var (
	toolPathRe = lazyre.New(`(/[^` + jsS + `,.)。，"'` + "`" + `]+\.[a-zA-Z0-9]{1,10})`)
	textPathRe = lazyre.New(`(/[^` + jsS + `,.)。，]+\.[a-zA-Z0-9]{1,10})`)
	dataURLRe  = lazyre.New(`^data:([^;\n\r\x{2028}\x{2029}]+);base64,([^\n\r\x{2028}\x{2029}]+)$`)
	blankRunRe = lazyre.New(`\n{3,}`)
)

var audioExts = map[string]bool{"wav": true, "mp3": true, "ogg": true, "opus": true, "m4a": true, "silk": true}

// handleGenerationCompleted is WeixinBridge.handleGenerationCompleted: the
// part before Node's first await runs here, the rest on its own goroutine.
func (b *Bot) handleGenerationCompleted(threadID, assistantID, source string) {
	b.mu.Lock()
	if assistantID != "" && (b.forwarded[assistantID] || b.lastDelivered[threadID] == assistantID) {
		b.mu.Unlock()
		return
	}
	g := b.gens[threadID]
	if g == nil {
		g = b.adoptSteered(threadID)
	}
	if g == nil {
		b.mu.Unlock()
		// No WeChat message waits for this turn: a bound thread's answer
		// still goes to its chat (background.go).
		go b.recoverGo("fallback", func() { b.completionFallback(threadID, assistantID, source) })
		return
	}
	g.stopTimers()
	if b.gens[threadID] == g {
		delete(b.gens, threadID)
	}
	if assistantID != "" {
		b.markDelivered(threadID, assistantID)
	}
	b.mu.Unlock()
	go b.recoverGo("generation_completed", func() { b.complete(g, threadID, assistantID) })
}

// complete builds the reply from the stored message: its whole text (the
// stream is only the fallback), the files it carries or names, and the voice.
func (b *Bot) complete(g *gen, threadID, assistantID string) {
	b.mu.Lock()
	finalText := jsonx.TrimJS(g.accumulatedText)
	early := g.earlySentText
	hadTools := g.hadToolCalls
	isVoice := g.isVoiceInput
	b.mu.Unlock()
	var mediaFiles []string
	has := func(fp string) bool {
		for _, f := range mediaFiles {
			if f == fp {
				return true
			}
		}
		return false
	}

	if rows, err := b.threadMessages(threadID); err != nil {
		b.logf("DB recovery error: %v", err)
	} else {
		last := -1
		if assistantID != "" {
			for i, r := range rows {
				if r.id == assistantID {
					last = i
					break
				}
			}
		}
		if last < 0 {
			for i := len(rows) - 1; i >= 0; i-- {
				if rows[i].msg != nil && rows[i].msg.Val("role") == "assistant" {
					last = i
					break
				}
			}
		}
		if last >= 0 {
			// A steer folded into this answer: no follow-up turn is coming.
			b.mu.Lock()
			b.markDelivered(threadID, rows[last].id)
			if _, ok := b.steered[threadID]; ok {
				lastUser := -1
				for i, r := range rows {
					if r.msg != nil && r.msg.Val("role") == "user" {
						lastUser = i
					}
				}
				if lastUser >= 0 && strings.HasPrefix(rows[lastUser].id, "user-steer-") && lastUser < last {
					delete(b.steered, threadID)
				}
			}
			b.mu.Unlock()
			ps := parts(rows[last].msg)
			var texts []string
			for _, p := range ps {
				if !jsonx.Truthy(get(p, "parentToolCallId")) && isReplyTextType(strField(p, "type")) {
					if s, ok := get(p, "text").(string); ok {
						texts = append(texts, s)
					}
				}
			}
			stored := chanops.JoinParts(texts)
			completion := ""
			for _, p := range ps {
				if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" {
					if s, ok := get(p, "output", "result").(string); ok {
						completion = jsonx.TrimJS(s)
						break
					}
				}
			}
			full := stored
			if completion != "" && !strings.Contains(squash(stored), squash(completion)) {
				if stored != "" {
					full = stored + "\n" + completion
				} else {
					full = completion
				}
			}
			if full != "" {
				finalText = full
			}
			for _, p := range ps {
				if strField(p, "type") == "file" {
					if url, _ := get(p, "url").(string); url != "" {
						if !strings.HasPrefix(url, "data:") {
							if _, err := os.Stat(url); err == nil {
								mediaFiles = append(mediaFiles, url)
							}
						} else if m := dataURLRe.FindStringSubmatch(url); m != nil {
							mime := m[1]
							if mt, _ := get(p, "mediaType").(string); mt != "" {
								mime = mt
							}
							tmp := filepath.Join(os.TempDir(), fmt.Sprintf("alma-weixin-%d-%s.%s", nowMS(), rand36(4), extensionFromMime(mime)))
							if err := os.WriteFile(tmp, decodeBase64Lenient(m[2]), 0o644); err != nil {
								b.logf("DB recovery error: %v", err)
								break
							}
							mediaFiles = append(mediaFiles, tmp)
						}
					}
				}
				// Tool outputs name the files they wrote (a Bash tool's /tmp/x.ogg).
				out := get(p, "output")
				if !jsonx.Truthy(out) {
					out = get(p, "result")
				}
				if !jsonx.Truthy(out) && strings.HasPrefix(strField(p, "type"), "tool-") {
					out = ""
				}
				if s, ok := out.(string); ok && strings.Contains(s, "/") {
					for _, m := range toolPathRe.FindAllStringSubmatch(s, -1) {
						if fp := m[1]; !has(fp) && isFile(fp) {
							mediaFiles = append(mediaFiles, fp)
						}
					}
				}
			}
		}
	}

	if early != "" {
		finalText = stripSentPrefix(finalText, early)
	}
	// NO_REPLY is Alma choosing not to speak, not a message.
	if chanops.IsSilentReply(finalText) {
		finalText = ""
	}
	if finalText != "" {
		for _, m := range textPathRe.FindAllStringSubmatch(finalText, -1) {
			if fp := m[1]; isFile(fp) && !has(fp) {
				mediaFiles = append(mediaFiles, fp)
			}
		}
		for _, fp := range mediaFiles {
			finalText = strings.ReplaceAll(finalText, fp, "")
		}
		finalText = jsonx.TrimJS(blankRunRe.ReplaceAllString(finalText, "\n\n"))
	}

	var voiceFiles, files []string
	for _, fp := range mediaFiles {
		ext := strings.ToLower(fp[strings.LastIndex(fp, ".")+1:])
		if audioExts[ext] {
			voiceFiles = append(voiceFiles, fp)
		} else {
			files = append(files, fp)
		}
	}
	b.mu.Lock()
	badge := g.botBadge
	b.mu.Unlock()
	if badge != "" && finalText != "" && !strings.HasPrefix(strings.TrimSpace(finalText), badge) {
		finalText = badge + " " + strings.TrimSpace(finalText)
	}
	r := reply{text: finalText, mediaFiles: files}
	if len(voiceFiles) > 0 {
		r.voiceFile = voiceFiles[0]
	} else if isVoice && finalText != "" && !hadTools {
		r.tts = true
	}
	b.deliver(g, r)
}

// handleGenerationError is WeixinBridge.handleGenerationError: the raw
// error goes to the user.
func (b *Bot) handleGenerationError(threadID, rawError string) {
	b.mu.Lock()
	g := b.gens[threadID]
	if g == nil {
		g = b.adoptSteered(threadID)
	}
	if g == nil {
		b.mu.Unlock()
		return
	}
	g.stopTimers()
	if b.gens[threadID] == g {
		delete(b.gens, threadID)
	}
	b.mu.Unlock()
	if rawError == "" {
		rawError = "Unknown error"
	}
	go b.recoverGo("generation_error", func() { b.deliver(g, reply{text: "⚠️ Generation error:\n" + rawError}) })
}

func isFile(fp string) bool {
	st, err := os.Stat(fp)
	return err == nil && st.Mode().IsRegular()
}

// squash is squashWhitespace.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if jsonx.IsJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

// stripSentPrefix drops sent from the start of text, ignoring whitespace
// differences (sent-text.ts).
func stripSentPrefix(text, sent string) string {
	want := []rune(squash(sent))
	if len(want) == 0 {
		return jsonx.TrimJS(text)
	}
	matched := 0
	i := 0
	for i < len(text) && matched < len(want) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if jsonx.IsJSSpace(r) {
			i += size
			continue
		}
		if r != want[matched] {
			return jsonx.TrimJS(text)
		}
		matched++
		i += size
	}
	if matched == len(want) {
		return jsonx.TrimJS(text[i:])
	}
	return jsonx.TrimJS(text)
}

func extensionFromMime(mime string) string {
	m := map[string]string{
		"image/jpeg": "jpg", "image/png": "png", "image/gif": "gif", "image/webp": "webp",
		"video/mp4": "mp4", "video/quicktime": "mov", "video/webm": "webm",
		"audio/mpeg": "mp3", "audio/wav": "wav", "audio/ogg": "ogg",
		"application/pdf": "pdf",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   "docx",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         "xlsx",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
		"application/msword": "doc", "application/vnd.ms-excel": "xls",
		"application/zip": "zip", "text/plain": "txt", "application/json": "json",
	}
	if e, ok := m[mime]; ok {
		return e
	}
	if _, sub, ok := strings.Cut(mime, "/"); ok {
		var out strings.Builder
		for _, c := range sub {
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				out.WriteRune(c)
			}
		}
		// split('/')[1] stops at a second slash.
		if i := strings.Index(sub, "/"); i >= 0 {
			out.Reset()
			for _, c := range sub[:i] {
				if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
					out.WriteRune(c)
				}
			}
		}
		if out.Len() > 0 {
			return out.String()
		}
	}
	return "bin"
}

// decodeBase64Lenient is Buffer.from(s, 'base64'): it skips what is not
// base64 and stops at the padding.
func decodeBase64Lenient(s string) []byte {
	var clean strings.Builder
	for _, c := range s {
		switch {
		case c == '=':
			goto done
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			clean.WriteRune(c)
		case c == '-':
			clean.WriteRune('+')
		case c == '_':
			clean.WriteRune('/')
		}
	}
done:
	t := clean.String()
	if len(t)%4 == 1 {
		t = t[:len(t)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(t)
	return out
}

// rand36 is Math.random().toString(36).slice(2, 2+n).
func rand36(n int) string {
	var out strings.Builder
	for range n {
		out.WriteString(strconv.FormatInt(rand.Int64N(36), 36))
	}
	return out.String()
}
