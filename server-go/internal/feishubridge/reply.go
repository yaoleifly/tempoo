package feishubridge

import (
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// handleWsMessage is FeishuBridge.handleWsMessage. It runs on the socket's
// reader, so what Node does synchronously on an event happens here before the
// next event; anything that waits on Node runs on its own goroutine.
func (b *Bot) handleWsMessage(v any) {
	msg, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, ok := msg.Val("type").(string)
	if !ok {
		return
	}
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
		// A turn's first row carries the reply's first text chunk; the
		// deltas only follow it.
		b.mu.Lock()
		if g := b.gens[threadID]; g != nil && !g.completed {
			addFrameText(g, data)
		}
		b.mu.Unlock()
	case "subagent_message_added", "subagent_message_delta", "subagent_message_completed":
		if subTID, _ := get(data, "context", "threadId").(string); subTID != "" {
			b.mu.Lock()
			if g := b.gens[subTID]; g != nil && !g.completed && g.stopWatchdog != nil {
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

// deltaText is the reply text one delta carries ("" when none).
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

// addFrameText is bridgeEvents.ts's addBridgeFrameText: a full assistant
// row's text that its deltas did not bring, so the reply is the assistant's
// whole text, first chunk included.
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
	// A frame older than what the deltas already brought adds nothing.
	if len(t) <= len(counted) || !strings.HasPrefix(t, counted) {
		return
	}
	g.accumulatedText = g.part.AddFrame(g.accumulatedText, id, texts, len(counted))
	g.countedText[id] = t
}

// handleMessageDelta is FeishuBridge.handleMessageDelta.
func (b *Bot) handleMessageDelta(threadID, messageID string, deltas []any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.gens[threadID]
	if g == nil || g.completed {
		return
	}
	if g.stopWatchdog != nil {
		g.lastActivity = nowMS()
	}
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
			continue
		}
		pt := strField(get(d, "part"), "type")
		if strField(d, "type") == "part_add" && (pt == "tool-invocation" || strings.HasPrefix(pt, "tool-")) {
			g.toolStatus++
			g.hadToolCalls = true
			// The first tool call: what the reply has so far goes out now
			// (in the user's topic when they wrote in one).
			if g.toolStatus == 1 {
				if early := jsonx.TrimJS(g.accumulatedText); early != "" && !chanops.IsSilentReply(early) {
					ch, mid, inTopic, opens := g.channelID, g.userMessageID, g.inTopic, g.opensTopic
					go func() {
						if inTopic {
							if opens {
								if _, topic, err := b.sendMessageWithTopic(ch, early, mid, true); err == nil {
									b.bindOpenedTopic(g, topic)
								}
							} else {
								b.sendMessage(ch, early, mid, true)
							}
						} else {
							b.sendMessage(ch, early, "", false)
						}
					}()
					g.earlySentText = early
				}
			}
		}
	}
}

// textOf is the assistant message's top-level 'text' parts joined by "\n", trimmed.
func textOf(msg *jsonx.Object) string {
	var texts []string
	for _, p := range parts(msg) {
		if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "text" {
			s, _ := get(p, "text").(string)
			texts = append(texts, s)
		}
	}
	return chanops.JoinParts(texts)
}

// squashWhitespace is sent-text.ts's squashWhitespace.
func squashWhitespace(s string) string {
	return strings.Map(func(r rune) rune {
		if jsonx.IsJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

// stripSentPrefix is sent-text.ts's stripSentPrefix: sent dropped from the
// start of text, whitespace differences ignored.
func stripSentPrefix(text, sent string) string {
	want := []rune(squashWhitespace(sent))
	if len(want) == 0 {
		return jsonx.TrimJS(text)
	}
	matched := 0
	i := 0
	for i < len(text) && matched < len(want) {
		r, n := utf8.DecodeRuneInString(text[i:])
		if jsonx.IsJSSpace(r) {
			i += n
			continue
		}
		if r != want[matched] {
			return jsonx.TrimJS(text)
		}
		matched++
		i += n
	}
	if matched == len(want) {
		return jsonx.TrimJS(text[i:])
	}
	return jsonx.TrimJS(text)
}

// textOrCompletion is the message's text, else its AttemptCompletion result.
func textOrCompletion(msg *jsonx.Object) string {
	if t := textOf(msg); t != "" {
		return t
	}
	for _, p := range parts(msg) {
		if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" && jsonx.Truthy(get(p, "output", "result")) {
			return jsonx.ToString(get(p, "output", "result"))
		}
	}
	return ""
}

// handleGenerationCompleted is FeishuBridge.handleGenerationCompleted: the
// part before Node's first await runs here, the rest on its own goroutine.
func (b *Bot) handleGenerationCompleted(threadID, assistantMessageID, source string) {
	b.mu.Lock()
	if assistantMessageID != "" && b.isDeliveredLocked(threadID, assistantMessageID) {
		b.mu.Unlock()
		return
	}
	g := b.gens[threadID]
	if g != nil && g.responseSent {
		if assistantMessageID == "" || g.deliveredMessageID == "" || g.deliveredMessageID == assistantMessageID {
			b.mu.Unlock()
			return
		}
		// Distinct follow-up assistant message after the previous turn finished.
		g = nil
	}
	if assistantMessageID == "" && b.recentlySent[threadID] {
		b.mu.Unlock()
		return
	}
	// Marked at once, against any concurrent delivery.
	if assistantMessageID != "" {
		b.markDeliveredLocked(threadID, assistantMessageID)
	}
	b.recentlySent[threadID] = true
	laterDelete(b, b.recentlySent, threadID, 60*time.Second)
	if g == nil {
		b.mu.Unlock()
		go b.recoverGo("completion fallback", func() { b.completionFallback(threadID, assistantMessageID, source) })
		return
	}
	// generation_completed means every tool round is done. (The commitment
	// follow-up is disabled for Feishu.)
	g.toolStatus = 0
	g.completed = true
	g.responseSent = true
	g.deliveredMessageID = assistantMessageID
	b.mu.Unlock()
	g.stopTimers()
	b.clearTypingReaction(g)
	go b.recoverGo("generation_completed", func() {
		attempted, err := b.deliverFor(g, threadID, assistantMessageID)
		if err != nil {
			b.logf("handleGenerationCompleted error: %v", err)
			b.mu.Lock()
			acc := g.accumulatedText
			b.mu.Unlock()
			if !attempted && jsonx.TrimJS(acc) != "" && !chanops.IsSilentReply(acc) {
				b.sendMessage(g.channelID, acc, "", false)
			}
		}
		// finally: empty the slot if it is still this generation.
		b.mu.Lock()
		if b.gens[threadID] == g {
			delete(b.gens, threadID)
		}
		b.mu.Unlock()
	})
}

// completionFallback is the no-generation path: the thread's mapped chat
// gets the named (or last top-level) assistant text (or AttemptCompletion).
func (b *Bot) completionFallback(threadID, assistantMessageID, source string) {
	if b.foreignTurn(threadID, source, b.platform) {
		return
	}
	chatID, _, ok, err := b.mappedChat(threadID)
	if err != nil || !ok {
		return
	}
	id, msg, err := b.assistantMessage(threadID, assistantMessageID)
	if err != nil || msg == nil {
		return
	}
	if assistantMessageID == "" && id != "" {
		b.mu.Lock()
		dup := b.isDeliveredLocked(threadID, id)
		if !dup {
			b.markDeliveredLocked(threadID, id)
		}
		b.mu.Unlock()
		if dup {
			return
		}
	}
	if text := textOrCompletion(msg); text != "" && !chanops.IsSilentReply(text) {
		if b.sendMessage(chatID, text, "", false) == "" {
			b.logf("Fallback recovery: sendMessage failed for chat: %s", chatID)
		}
	}
}

var (
	// JS's \s, for the patterns ported from the bridge.
	jsWS = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	// /(?:^|\s)(\/[\w./-]+\.(?:jpg|…|xlsx))\b/gi
	filePathRe      = lazyre.New(`(?i)(?:^|[` + jsWS + `])(/[\w./-]+\.(?:jpg|jpeg|png|gif|webp|mp4|mp3|wav|pdf|zip|csv|xlsx))\b`)
	imageExtRe      = lazyre.New(`(?i)\.(jpg|jpeg|png|gif|webp)$`)
	sentStatusStrip = lazyre.New("[()（）.*_~`]")
	sentStatusRe    = lazyre.New(`(?i)^(sent|done|已发送|已发|message sent|消息已发送)\.?!?$`)
	authErrorRe     = lazyre.New(`(?i)authentication|token|unauthorized|401|signing in`)
)

// deliver is deliverFor without a specific assistantMessageId.
func (b *Bot) deliver(g *gen, threadID string) (attempted bool, err error) {
	return b.deliverFor(g, threadID, "")
}

// deliverFor is handleGenerationCompleted's try block: the stored reply minus
// what went out early, then its files. attempted is textDeliveryAttempted.
func (b *Bot) deliverFor(g *gen, threadID, assistantMessageID string) (attempted bool, err error) {
	finalText := ""
	resolvedID := assistantMessageID
	if id, msg, err := b.assistantMessage(threadID, assistantMessageID); err == nil && msg != nil {
		finalText = textOrCompletion(msg)
		if id != "" {
			resolvedID = id
			b.mu.Lock()
			b.markDeliveredLocked(threadID, id)
			if g.deliveredMessageID == "" {
				g.deliveredMessageID = id
			}
			b.mu.Unlock()
		}
	}
	b.mu.Lock()
	acc, early := g.accumulatedText, g.earlySentText
	b.mu.Unlock()
	if finalText == "" {
		finalText = jsonx.TrimJS(acc)
	}
	if early != "" {
		finalText = stripSentPrefix(finalText, early)
	}
	if finalText == "" || chanops.IsSilentReply(finalText) {
		return false, nil
	}
	// A bare "(sent)" status: the content already went out through a tool.
	if sentStatusRe.MatchString(sentStatusStrip.ReplaceAllString(strings.ToLower(jsonx.TrimJS(finalText)), "")) {
		return false, nil
	}

	var filePaths []string
	for _, m := range filePathRe.FindAllStringSubmatch(finalText, -1) {
		if _, err := os.Stat(m[1]); err == nil {
			filePaths = append(filePaths, m[1])
		}
	}
	cleanedText := jsonx.TrimJS(filePathRe.ReplaceAllString(finalText, ""))
	b.mu.Lock()
	badge := g.botBadge
	b.mu.Unlock()
	if badge != "" && cleanedText != "" && !strings.HasPrefix(strings.TrimSpace(cleanedText), badge) {
		cleanedText = badge + " " + strings.TrimSpace(cleanedText)
	}
	if cleanedText != "" {
		logText, _ := htmlmd.UTF16Prefix(cleanedText, 500)
		if err := b.chatLog(g.channelID, "Alma", logText, true); err != nil {
			return false, err
		}
		replyTo := ""
		if g.isGroupChat {
			replyTo = g.userMessageID
		}
		attempted = true
		outcome, topic, err := b.sendMessageWithTopic(g.channelID, cleanedText, replyTo, g.inTopic)
		if err != nil {
			return true, err
		}
		b.bindOpenedTopic(g, topic)
		// Only a definite rejection may be retried: after a timeout the
		// message may already be in the chat, and a resend duplicates it.
		if outcome == "failed" && replyTo != "" {
			b.logf("sendMessage failed, retrying without replyTo...")
			retry, err := b.sendMessageWithOutcome(g.channelID, cleanedText, "", false)
			if err != nil {
				return true, err
			}
			if retry == "failed" {
				b.logf("sendMessage retry also failed for channel: %s", g.channelID)
			}
		}
	}
	// In a topic the attachments are replies to the user's message too, or
	// Feishu posts them to the group (a new topic in a topic group).
	topicReplyTo := ""
	if g.inTopic {
		topicReplyTo = g.userMessageID
	}
	for _, fp := range filePaths {
		if b.owned {
			if imageExtRe.MatchString(fp) {
				b.sendPhoto(g.channelID, fp, "", topicReplyTo, topicReplyTo != "")
			} else {
				b.sendFile(g.channelID, fp, "", topicReplyTo, topicReplyTo != "")
			}
			continue
		}
		method := "sendFile"
		if imageExtRe.MatchString(fp) {
			method = "sendPhoto"
		}
		args := []any{g.channelID, fp}
		if topicReplyTo != "" {
			args = append(args, nil, topicReplyTo, true)
		}
		if _, err := b.botCall(method, args...); err != nil {
			return attempted, err
		}
	}
	// The files the tool results name go out too (Node reads and sends them).
	if err := b.toolResultFiles(g.channelID, g.threadID, resolvedID, filePaths, topicReplyTo); err != nil {
		b.logf("sendFilesFromToolResults error: %v", err)
	}
	return attempted, nil
}

// handleGenerationError is FeishuBridge.handleGenerationError.
func (b *Bot) handleGenerationError(threadID, rawError string) {
	b.mu.Lock()
	g := b.gens[threadID]
	if g == nil {
		b.mu.Unlock()
		return
	}
	g.completed = true
	delete(b.gens, threadID)
	b.mu.Unlock()
	g.stopTimers()
	b.clearTypingReaction(g)
	if g.isGroupChat && chanops.IsEmptyStreamError(rawError) {
		b.logf("Suppressing empty-stream error in group chat %s: %s", g.channelID, summarizeError(rawError))
		return
	}
	text := "❌ 错误: " + summarizeError(rawError)
	go b.recoverGo("generation_error", func() { b.sendMessage(g.channelID, text, "", false) })
}

// summarizeError is handleGenerationError's message: errors often carry full
// stack traces, so only the message line (at most 500) goes to the chat, with
// a hint to sign in again when the provider's login is the cause.
func summarizeError(rawError string) string {
	if rawError == "" {
		rawError = "生成失败"
	}
	raw := jsonx.TrimJS(rawError)
	lines := strings.Split(raw, "\n")
	first := lines[0]
	for _, l := range lines {
		if t := jsonx.TrimJS(l); t != "" && !strings.HasPrefix(t, "at ") {
			first = l
			break
		}
	}
	summary, _ := htmlmd.UTF16Prefix(jsonx.TrimJS(first), 500)
	if authErrorRe.MatchString(raw) {
		summary += "\n💡 模型提供商登录已失效，请在 Alma 设置 → 模型提供商 中重新登录。"
	}
	return summary
}

// foreignTurn is a completion on a desktop thread the chat follows by
// /continue (channelcontinue) that the chat did not send: it stays in the app.
func (b *Bot) foreignTurn(threadID, source string, platform string) bool {
	if channelcontinue.SourceIsPlatform(source, platform) {
		return false
	}
	db, err := b.db()
	return err == nil && channelcontinue.IsAttached(db, threadID)
}
