package telegrambridge

import (
	"errors"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// handleWsMessage is MessageBridge.handleWsMessage. It runs on the socket's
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
		if threadID != "" && messageID != "" {
			b.handleMessageDelta(threadID, messageID, deltas)
		}
	case "message_added":
		// The first row carries the reply's first text chunk; deltas only follow it.
		if threadID != "" {
			b.mu.Lock()
			if g := b.gens[threadID]; g != nil && !g.completed {
				g.addFrameText(data)
			}
			b.mu.Unlock()
		}
	case "subagent_message_added", "subagent_message_delta", "subagent_message_completed":
		if subTID, _ := get(data, "context", "threadId").(string); subTID != "" {
			b.mu.Lock()
			if g := b.gens[subTID]; g != nil && !g.completed && g.stopWatchdog != nil {
				g.lastActivity = nowMS()
			}
			b.mu.Unlock()
		}
	case "generation_completed":
		if threadID != "" {
			assistantID, _ := data.Val("assistantMessageId").(string)
			source, _ := data.Val("source").(string)
			b.handleGenerationCompleted(threadID, assistantID, source)
		}
	case "generation_error":
		if threadID != "" {
			errText, _ := data.Val("error").(string)
			model, _ := data.Val("model").(string)
			b.mu.Lock()
			g := b.gens[threadID]
			b.mu.Unlock()
			if g != nil {
				go b.recoverGo("generation_error", func() { b.handleGenerationError(threadID, g, errText, model) })
			}
		}
	case "generation_stopped":
		if threadID != "" {
			b.mu.Lock()
			if g := b.gens[threadID]; g != nil {
				g.completed = true
			}
			b.mu.Unlock()
			b.cleanupGeneration(threadID)
		}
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

// isReplyTextPart is a part type whose text is the reply's.
func isReplyTextPart(t string) bool { return t == "text" || t == "output_text" }

// deltaText is the reply text one delta carries ("" when it carries none).
func deltaText(d any) string {
	switch strField(d, "type") {
	case "text_append":
		if isReplyTextPart(strField(d, "partType")) {
			return strField(d, "text")
		}
	case "text-delta":
		return strField(d, "textDelta")
	case "part_add":
		// A new text part with its first chunk; later chunks come as text_append.
		if part := get(d, "part"); !jsonx.Truthy(get(part, "parentToolCallId")) && isReplyTextPart(strField(part, "type")) {
			return strField(part, "text")
		}
	}
	return ""
}

// addDeltaText appends a delta's text to the reply.
func (g *gen) addDeltaText(messageID, text string, starts bool) {
	g.accumulatedText = g.part.Add(g.accumulatedText, messageID, text, starts)
	if g.countedText == nil {
		g.countedText = map[string]string{}
	}
	g.countedText[messageID] += text
}

// addFrameText takes a full-message frame (message_added's data, the stored
// row {id, message}). A bot's reply is the assistant's whole text, and a
// turn's first row already carries the first text chunk: the server diffs
// every later delta against that row, so the deltas never repeat it, and a
// reply built from deltas alone lost its opening words ("Short answer" →
// "answer"). Only text not yet counted for the message joins the reply, so a
// frame repeated for a message (a retry or a continuation re-announcing it)
// adds only what is new, and an older one nothing.
func (g *gen) addFrameText(row *jsonx.Object) {
	if jsonx.Truthy(row.Val("parentToolCallId")) {
		return
	}
	id, _ := row.Val("id").(string)
	msg, ok := jsonx.AsObject(row.Val("message"))
	if id == "" || !ok || msg.Val("role") != "assistant" {
		return
	}
	var texts []string
	for _, p := range parts(msg) {
		if !jsonx.Truthy(get(p, "parentToolCallId")) {
			if s, ok := get(p, "text").(string); ok && isReplyTextPart(strField(p, "type")) {
				texts = append(texts, s)
			}
		}
	}
	full := strings.Join(texts, "")
	counted := g.countedText[id]
	if len(full) <= len(counted) || !strings.HasPrefix(full, counted) {
		return
	}
	g.accumulatedText = g.part.AddFrame(g.accumulatedText, id, texts, len(counted))
	if g.countedText == nil {
		g.countedText = map[string]string{}
	}
	g.countedText[id] = full
}

// handleMessageDelta is MessageBridge.handleMessageDelta.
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
		dt := strField(d, "type")
		part, _ := jsonx.AsObject(get(d, "part"))
		partType := ""
		if part != nil {
			partType = strField(part, "type")
		}
		switch text := deltaText(d); {
		case text != "":
			g.addDeltaText(messageID, text, dt == "part_add")
		case dt == "part_add" && (partType == "tool-invocation" || (strings.HasPrefix(partType, "tool-") && !strings.Contains(partType, "result"))):
			g.toolStatus++
			g.hadToolCalls = true
			g.lastActivity = nowMS()
			if g.toolStatus == 1 {
				if g.userMessageID != 0 {
					chat, mid := g.chatID, g.userMessageID
					go b.setReaction(chat, mid, "⚡")
				}
				if early := jsonx.TrimJS(g.accumulatedText); early != "" && !chanops.IsSilentReply(early) {
					chat, topic := g.chatID, g.topicID
					go func() { _, _ = b.sendMessage(chat, early, 0, topic) }()
					g.earlySentText = early
					g.accumulatedText = early
				}
			}
		}
	}
}

// textOf is the assistant message's top-level text: its text parts joined by
// "\n", trimmed (withOutput: 'text' or 'output_text' parts with string text,
// as the completion fallback reads them; else every 'text' part).
func textOf(msg *jsonx.Object, withOutput bool) string {
	var texts []string
	for _, p := range parts(msg) {
		if jsonx.Truthy(get(p, "parentToolCallId")) {
			continue
		}
		t := strField(p, "type")
		if t == "text" || (withOutput && t == "output_text") {
			s, ok := get(p, "text").(string)
			if ok || !withOutput {
				// [].join turns a missing text into "".
				texts = append(texts, s)
			}
		}
	}
	return chanops.JoinParts(texts)
}

// handleGenerationCompleted is MessageBridge.handleGenerationCompleted: the
// part before Node's first await runs here, the rest on its own goroutine.
func (b *Bot) handleGenerationCompleted(threadID, assistantMessageID, source string) {
	b.mu.Lock()
	if assistantMessageID != "" && b.isDeliveredLocked(threadID, assistantMessageID) {
		b.mu.Unlock()
		return
	}
	g := b.gens[threadID]
	if g != nil {
		g.lastActivity = nowMS()
	}
	if g != nil && g.responseSent {
		if assistantMessageID == "" || g.deliveredMessageID == "" || g.deliveredMessageID == assistantMessageID {
			b.mu.Unlock()
			return
		}
		// Distinct follow-up assistant message after the previous turn finished.
		g = nil
	}
	if g == nil {
		at, steered := b.steered[threadID]
		steerPending := steered && nowMS()-at < 30*60*1000
		recent := b.recentlySent[threadID]
		if assistantMessageID == "" && recent && !steerPending {
			b.mu.Unlock()
			return
		}
		if assistantMessageID != "" {
			b.markDeliveredLocked(threadID, assistantMessageID)
		}
		b.mu.Unlock()
		go b.recoverGo("fallback", func() { b.completionFallback(threadID, assistantMessageID, source) })
		return
	}
	g.toolStatus = 0
	b.mu.Unlock()

	if _, msg, err := b.assistantMessage(threadID, assistantMessageID); err == nil && msg != nil {
		ps := parts(msg)
		var last any
		for i := len(ps) - 1; i >= 0; i-- {
			if !jsonx.Truthy(get(ps[i], "parentToolCallId")) {
				last = ps[i]
				break
			}
		}
		lastType := strField(last, "type")
		if (lastType == "tool-invocation" || strings.HasPrefix(lastType, "tool-")) && lastType != "tool-AttemptCompletion" {
			b.mu.Lock()
			g.accumulatedText = ""
			g.toolStatus = 0
			b.mu.Unlock()
			b.scheduleToolWaitRecovery(threadID, g, 15*time.Second)
			return
		}
		if lastType == "tool-AttemptCompletion" {
			if r, ok := get(last, "output", "result").(string); ok && r != "" {
				b.mu.Lock()
				g.accumulatedText = r
				b.mu.Unlock()
			}
		}
	}
	go b.recoverGo("completion", func() { b.completeGeneration(threadID, g, assistantMessageID) })
}

func (b *Bot) completionFallback(threadID, assistantMessageID, source string) {
	if b.foreignTurn(threadID, source, platform) {
		return
	}
	err := func() error {
		t, err := b.thread(threadID)
		if err != nil {
			return err
		}
		if t == nil {
			return nil
		}
		chatKey, ok, err := b.mappedChatID(threadID)
		if err != nil || !ok {
			return err
		}
		chatID := parseIntJS(chatKey)
		id, msg, err := b.assistantMessage(threadID, assistantMessageID)
		if err != nil || msg == nil {
			return err
		}
		if assistantMessageID == "" && id != "" {
			b.mu.Lock()
			dup := b.isDeliveredLocked(threadID, id)
			if !dup {
				b.markDeliveredLocked(threadID, id)
			}
			b.mu.Unlock()
			if dup {
				return nil
			}
		}
		text := textOf(msg, true)
		if text == "" {
			for _, p := range parts(msg) {
				if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" && jsonx.Truthy(get(p, "output", "result")) {
					text = jsonx.ToString(get(p, "output", "result"))
					break
				}
			}
		}
		if text == "" || chanops.IsSilentReply(text) {
			return nil
		}
		if b.voiceDecision(true) != "false" {
			_, _ = b.call("voice-fallback", obj("chatId", chatID, "text", text))
		}
		_, _ = b.sendMessage(chatID, truncate(text), 0, 0)
		b.mu.Lock()
		b.markRecentlySent(threadID)
		if id != "" {
			b.markDeliveredLocked(threadID, id)
		}
		delete(b.steered, threadID)
		b.mu.Unlock()
		return nil
	}()
	if err != nil {
		b.logf("Fallback recovery error: %v", err)
		if chatKey, ok, err := b.mappedChatID(threadID); err == nil && ok {
			_, _ = b.sendMessage(parseIntJS(chatKey), "⚠️ 消息处理出现异常，请重试", 0, 0)
		}
	}
}

func (b *Bot) completeGeneration(threadID string, g *gen, assistantMessageID string) {
	b.mu.Lock()
	responseText := jsonx.TrimJS(g.accumulatedText)
	checkCommitment := !g.hadToolCalls && !g.isFollowup && responseText != "" && !chanops.IsSilentReply(responseText)
	b.mu.Unlock()
	hasCommitment := false
	if checkCommitment {
		hasCommitment = b.commitment(responseText)
	}

	b.mu.Lock()
	g.completed = true
	g.responseSent = true
	if assistantMessageID != "" {
		g.deliveredMessageID = assistantMessageID
		b.markDeliveredLocked(threadID, assistantMessageID)
	}
	b.mu.Unlock()
	g.stopTimers()
	b.clearCallbacks()

	done := make(chan error, 1)
	go func() {
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = errors.New("deliver panic")
					b.logf("deliverResponse panic: %v", p)
				}
			}()
			err = b.deliverResponse(g, threadID, assistantMessageID)
		}()
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(60 * time.Second):
		err = errors.New("Response delivery timeout")
	case <-b.ctx.Done():
		return
	}
	if err != nil {
		b.logf("handleGenerationCompleted error: %v", err)
		b.mu.Lock()
		acc := g.accumulatedText
		b.mu.Unlock()
		if jsonx.TrimJS(acc) != "" && !chanops.IsSilentReply(acc) {
			_, _ = b.sendMessage(g.chatID, truncate(acc), 0, g.topicID)
		}
	}

	b.dropGen(threadID, g)
	deliveredID, _, _ := b.assistantMessage(threadID, assistantMessageID)
	if deliveredID == "" {
		deliveredID = assistantMessageID
	}
	b.mu.Lock()
	if deliveredID != "" {
		b.markDeliveredLocked(threadID, deliveredID)
	}
	if !hasCommitment {
		b.markRecentlySent(threadID)
	}
	b.mu.Unlock()

	if hasCommitment && b.wsIsOpen() {
		select {
		case <-time.After(800 * time.Millisecond):
		case <-b.ctx.Done():
			return
		}
		_ = b.wsSend("generate_response", obj(
			"threadId", threadID,
			"userMessage", userMessage([]any{obj("type", "text", "text", "[System: You just promised to do something in your last message. Execute it NOW using your tools. Do not reply with more text about what you will do — just do it. After completing, send a brief confirmation of what you did.]")}),
			"source", "system-commitment-followup",
		))
		f := &gen{chatID: g.chatID, threadID: threadID, userMessageID: g.userMessageID, lastActivity: nowMS(), startTime: nowMS(), isFollowup: true}
		b.mu.Lock()
		b.gens[threadID] = f
		b.mu.Unlock()
		f.stopTyping = b.startTypingLoop(g.chatID, 0)
	}
}

var (
	sentStatusStrip = lazyre.New("[()（）.*_~`]")
	sentStatusRe    = lazyre.New(`(?i)^(sent|done|已发送|已发|message sent|消息已发送)\.?!?$`)
	voiceFileRe     = lazyre.New(`\.(wav|ogg|mp3|opus)`)
)

var toolSendCommands = []string{"alma group send", "alma discord send", "alma feishu send", "alma dm", "alma send", "alma msg sticker", "alma msg react"}

// deliverResponse is MessageBridge.deliverResponse.
func (b *Bot) deliverResponse(g *gen, threadID, assistantMessageID string) error {
	var v any
	var err error
	if loc := b.mediaLocalFor(threadID, assistantMessageID, true); loc != nil {
		v = loc // G13c: nothing to send (turninput.go)
	} else if sent := b.mediaGoFor(g.chatID, g.userID, g.topicID, threadID, assistantMessageID, true); sent != nil {
		v = sent // G41 (deliver.go)
	} else {
		args := obj("chatId", g.chatID, "userId", opt(g.userID), "threadId", threadID, "topicId", opt(g.topicID))
		if assistantMessageID != "" {
			args.Set("assistantMessageId", assistantMessageID)
		}
		v, err = b.call("deliver-media", args)
	}
	if err != nil {
		return err
	}
	b.mu.Lock()
	if get(v, "sentImages") == true {
		g.sentImages = true
	}
	acc := g.accumulatedText
	early := g.earlySentText
	sentImages := g.sentImages
	isVoiceInput := g.isVoiceInput
	b.mu.Unlock()

	if acc == "" {
		// In a group a turn without text is Alma deciding not to speak (or
		// only taking notes): say nothing there (Discord: doraemon).
		if !sentImages && g.chatID > 0 {
			_ = b.sendReply(g, "✅ 完成（无文本输出）")
		}
		return nil
	}
	if _, msg, err := b.assistantMessage(threadID, assistantMessageID); err == nil && msg != nil {
		chatKey := strconv.FormatInt(g.chatID, 10)
		toolSentToChat, toolSentVoice := false, false
		for _, p := range parts(msg) {
			cmd, ok := get(p, "input", "command").(string)
			if !ok || cmd == "" {
				continue
			}
			for _, c := range toolSendCommands {
				if strings.Contains(cmd, c) && strings.Contains(cmd, chatKey) {
					toolSentToChat = true
				}
			}
			if strings.Contains(cmd, "alma tts") || strings.Contains(cmd, "alma msg voice") || (strings.Contains(cmd, "alma send") && voiceFileRe.MatchString(cmd)) {
				toolSentVoice = true
			}
		}
		if toolSentToChat {
			return nil
		}
		if toolSentVoice {
			b.mu.Lock()
			g.voiceSentByTool = true
			b.mu.Unlock()
		}
	}

	finalText := acc
	if early != "" && strings.HasPrefix(finalText, early) {
		finalText = jsonx.TrimJS(finalText[len(early):])
	}
	if finalText == "" {
		return nil
	}
	if jsonx.TrimJS(finalText) == "HEARTBEAT_OK" {
		return nil
	}
	// NO_REPLY is Alma choosing not to speak; it went out as a message
	// (Discord: doraemon).
	if chanops.IsSilentReply(finalText) {
		return nil
	}
	if t := sentStatusStrip.ReplaceAllString(strings.ToLower(jsonx.TrimJS(finalText)), ""); sentStatusRe.MatchString(t) {
		return nil
	}

	b.mu.Lock()
	voiceSentByTool := g.voiceSentByTool
	b.mu.Unlock()
	shouldSendVoice := false
	if !voiceSentByTool {
		switch b.voiceDecision(isVoiceInput) {
		case "true":
			shouldSendVoice = true
		case "smart":
			shouldSendVoice = b.voiceSmart(finalText, g.chatID, isVoiceInput) // G207
		}
	}
	if shouldSendVoice {
		_, _ = b.call("voice-send", obj("chatId", g.chatID, "text", finalText, "topicId", opt(g.topicID)))
	}
	_ = b.sendReply(g, truncate(finalText))
	return nil
}

// voiceDecision is shouldSendVoiceReply: "true", "false" or "smart".
func (b *Bot) voiceDecision(isVoiceInput bool) string {
	switch get(b.settings(), "tts", "auto") {
	case "always":
		return "true"
	case "off":
		return "false"
	case "smart":
		return "smart"
	}
	if isVoiceInput {
		return "true"
	}
	return "false"
}

type redaction struct {
	re         *lazyre.Regexp
	head, tail int
}

var redactions = []redaction{
	{lazyre.New(`\b(sk-[a-zA-Z0-9]{20,})\b`), 5, 4},
	{lazyre.New(`\b(AIzaSy[a-zA-Z0-9_-]{30,})\b`), 8, 4},
	{lazyre.New(`\b(ghp_[a-zA-Z0-9]{30,})\b`), 6, 4},
	{lazyre.New(`\b(key-[a-zA-Z0-9]{20,})\b`), 6, 4},
	{lazyre.New(`\b(xai-[a-zA-Z0-9]{20,})\b`), 6, 4},
	{lazyre.New(`\b(sk-ant-[a-zA-Z0-9-]{20,})\b`), 9, 4},
	{lazyre.New(`\b(sk-proj-[a-zA-Z0-9-]{20,})\b`), 10, 4},
}

// redactSecrets is MessageBridge.redactSecrets (the matches are ASCII).
func redactSecrets(text string) string {
	for _, r := range redactions {
		text = r.re.ReplaceAllStringFunc(text, func(m string) string {
			return m[:r.head] + "..." + m[len(m)-r.tail:]
		})
	}
	return text
}

var paragraphBreak = lazyre.New(`\n\n+`)

// splitDelay is the pause between the segments of a split reply;
// ALMA_TEST_TELEGRAM_SPLIT_DELAY_MS pins it (tests).
func splitDelay() time.Duration {
	if s := os.Getenv("ALMA_TEST_TELEGRAM_SPLIT_DELAY_MS"); s != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return time.Duration(f * float64(time.Millisecond))
		}
	}
	return time.Duration((500 + rand.Float64()*1500) * float64(time.Millisecond))
}

// sendReply is MessageBridge.sendReply.
func (b *Bot) sendReply(g *gen, text string) error {
	text = redactSecrets(text)
	b.mu.Lock()
	badge := g.botBadge
	b.mu.Unlock()
	if badge != "" && text != "" && !strings.HasPrefix(strings.TrimSpace(text), badge) {
		text = badge + " " + strings.TrimSpace(text)
	}
	var replyTo int64
	if g.chatID < 0 {
		replyTo = g.userMessageID
	}
	key := strconv.FormatInt(g.chatID, 10) + ":" + cut(text, 100)
	b.mu.Lock()
	if at, ok := b.recentMsgs[key]; ok && at != 0 && nowMS()-at < 30_000 {
		b.mu.Unlock()
		return nil
	}
	b.recentMsgs[key] = nowMS()
	laterDelete(b, b.recentMsgs, key, 30*time.Second)
	b.mu.Unlock()

	if !shouldSendAsRichMessage(text) && htmlmd.UTF16Len(text) > 200 {
		var segs []string
		for _, s := range paragraphBreak.Split(text, -1) {
			if s = jsonx.TrimJS(s); s != "" {
				segs = append(segs, s)
			}
		}
		if len(segs) >= 2 && len(segs) <= 3 {
			for i, s := range segs {
				var rt int64
				if i == 0 {
					rt = replyTo
				}
				id, err := b.sendMessage(g.chatID, s, rt, g.topicID)
				if err != nil {
					return err
				}
				if id != 0 {
					b.logSent(g.chatID, id)
				}
				if i < len(segs)-1 {
					select {
					case <-time.After(splitDelay()):
					case <-b.ctx.Done():
						return b.ctx.Err()
					}
				}
			}
			return nil
		}
	}
	id, err := b.sendMessage(g.chatID, text, replyTo, g.topicID)
	if err != nil {
		return err
	}
	if id != 0 {
		b.logSent(g.chatID, id)
	}
	return nil
}

func (b *Bot) logSent(chatID, msgID int64) {
	if b.logSentLocal(chatID, msgID) {
		return
	}
	_, _ = b.call("log-sent", obj("chatId", chatID, "msgId", msgID, "type", "text"))
}

var (
	staleMsgRe  = lazyre.New(`(?i)\bmsg_[a-zA-Z0-9]+\b.*not found|not found.*\bmsg_[a-zA-Z0-9]+\b`)
	tooLongRe   = lazyre.New(`(?i)string too long|maximum length \d+`)
	errPrefixRe = lazyre.New(`(?i)^(Error:\s*)+`)
	apiPrefixRe = lazyre.New(`(?i)^(AI_APICallError:\s*)+`)
)

// handleGenerationError is MessageBridge.handleGenerationError.
func (b *Bot) handleGenerationError(threadID string, g *gen, rawError, model string) {
	if rawError == "" {
		rawError = "Unknown error"
	}
	if model == "" {
		model = "unknown"
	}
	firstErrorLine, _, _ := strings.Cut(rawError, "\n")
	src := source(g.chatID)
	if staleMsgRe.MatchString(firstErrorLine) {
		b.mu.Lock()
		count := b.staleRetry[threadID]
		if count >= 1 {
			delete(b.staleRetry, threadID)
			b.mu.Unlock()
		} else {
			b.staleRetry[threadID] = count + 1
			laterDelete(b, b.staleRetry, threadID, 60*time.Second)
			b.mu.Unlock()
			v, err := b.stripItemIDs(threadID)
			if err == nil && b.wsIsOpen() {
				b.cleanupGeneration(threadID)
				var retryModel, retryOf any
				if model != "unknown" {
					retryModel = model
				}
				if id, ok := get(v, "lastAssistantId").(string); ok {
					retryOf = id
				}
				_ = b.wsSend("generate_response", obj("threadId", threadID, "model", retryModel, "userMessage", nil, "retryOfMessageId", retryOf, "source", src))
				b.mu.Lock()
				ng := &gen{chatID: g.chatID, threadID: threadID, userMessageID: g.userMessageID, topicID: g.topicID,
					stopTyping: g.stopTyping, userMessageText: g.userMessageText, startTime: nowMS()}
				b.gens[threadID] = ng
				b.mu.Unlock()
				return
			}
			if err != nil {
				b.logf("Failed to strip stale itemIds: %v", err)
			}
			b.cleanupGeneration(threadID)
			return
		}
	}

	if tooLongRe.MatchString(rawError) {
		b.mu.Lock()
		umt := g.userMessageText
		b.mu.Unlock()
		v, err := b.freshThread(threadID, g.chatID, umt)
		if err != nil {
			b.logf("Failed to auto-recover from string-too-long: %v", err)
		} else if newID := strField(v, "threadId"); newID != "" && umt != "" && b.wsIsOpen() {
			b.mu.Lock()
			ng := *g
			ng.threadID = newID
			ng.accumulatedText = ""
			ng.toolStatus = 0
			ng.completed = false
			ng.startTime = nowMS()
			b.gens[newID] = &ng
			if b.gens[threadID] == g {
				delete(b.gens, threadID)
			}
			b.mu.Unlock()
			_ = b.wsSend("generate_response", obj("threadId", newID, "model", or(get(v, "model"), nil), "userMessage", nil, "source", src))
			return
		}
	}

	firstLine := cut(firstErrorLine, 300)
	cleaned := jsonx.TrimJS(apiPrefixRe.ReplaceAllString(errPrefixRe.ReplaceAllString(firstLine, ""), ""))
	short := cleaned
	if htmlmd.UTF16Len(cleaned) > 150 {
		short = cut(cleaned, 150) + "..."
	}
	modelTag := ""
	if model != "unknown" {
		modelTag = " [model: " + model + "]"
	}
	friendly := "出了点未知问题" + modelTag
	if short != "" {
		friendly = "出了点问题" + modelTag + "：" + short
	}
	b.mu.Lock()
	acc := g.accumulatedText
	b.mu.Unlock()
	text := "❌ " + friendly
	if acc != "" && !chanops.IsSilentReply(acc) {
		text = acc + "\n\n❌ " + friendly
	}
	_ = b.sendReply(g, text)
	b.cleanupGeneration(threadID)
}

// cleanupGeneration is MessageBridge.cleanupGeneration.
func (b *Bot) cleanupGeneration(threadID string) {
	b.mu.Lock()
	g := b.gens[threadID]
	delete(b.gens, threadID)
	b.mu.Unlock()
	if g != nil {
		g.stopTimers()
	}
}

// scheduleToolWaitRecovery is MessageBridge.scheduleToolWaitRecovery.
func (b *Bot) scheduleToolWaitRecovery(threadID string, g *gen, d time.Duration) {
	time.AfterFunc(d, func() {
		if b.ctx.Err() != nil {
			return
		}
		b.recoverGo("tool-wait", func() { b.toolWaitRecovery(threadID, g) })
	})
}

func (b *Bot) toolWaitRecovery(threadID string, g *gen) {
	b.mu.Lock()
	same := b.gens[threadID] == g && !g.completed && !g.responseSent
	b.mu.Unlock()
	if !same {
		return
	}
	if !(g.startTime != 0 && nowMS()-g.startTime > 10*60*1000) {
		if t, err := b.thread(threadID); err == nil && t != nil && t.isGenerating {
			b.scheduleToolWaitRecovery(threadID, g, 15*time.Second)
			return
		}
	}
	var recoveredID string
	err := func() error {
		id, msg, err := b.lastAssistant(threadID)
		if err != nil || msg == nil {
			return err
		}
		recoveredID = id
		recovered := textOf(msg, false)
		if recovered == "" {
			for _, p := range parts(msg) {
				if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" && jsonx.Truthy(get(p, "output", "result")) {
					recovered = jsonx.ToString(get(p, "output", "result"))
					break
				}
			}
		}
		if recovered != "" {
			if id != "" {
				b.mu.Lock()
				dup := b.isDeliveredLocked(threadID, id)
				if !dup {
					b.markDeliveredLocked(threadID, id)
				}
				b.mu.Unlock()
				if dup {
					return nil
				}
			}
			if !chanops.IsSilentReply(recovered) {
				_, _ = b.sendMessage(g.chatID, truncate(recovered), 0, g.topicID)
			}
			return nil
		}
		if b.mediaLocal(threadID, false) != nil || b.mediaGo(g.chatID, g.userID, g.topicID, threadID, false) != nil {
			return nil
		}
		_, err = b.call("images", obj("chatId", g.chatID, "userId", opt(g.userID), "threadId", threadID, "topicId", opt(g.topicID)))
		return err
	}()
	if err != nil {
		b.logf("Tool-wait recovery error: %v", err)
		_, _ = b.sendMessage(g.chatID, "⚠️ 工具执行后恢复失败，请重试。", 0, g.topicID)
	}
	b.mu.Lock()
	if recoveredID != "" {
		b.markDeliveredLocked(threadID, recoveredID)
	}
	b.markRecentlySent(threadID)
	b.mu.Unlock()
	b.cleanupGeneration(threadID)
}

// cleanupAllGenerations is MessageBridge.cleanupAllGenerations.
func (b *Bot) cleanupAllGenerations(reason string) {
	b.mu.Lock()
	gens := b.gens
	b.gens = map[string]*gen{}
	type note struct {
		chatID, topicID int64
		text            string
	}
	var notes []note
	for _, g := range gens {
		text := "⚠️ " + reason
		if t := jsonx.TrimJS(g.accumulatedText); t != "" && !chanops.IsSilentReply(t) {
			text = t + "\n\n⚠️ " + reason
		}
		notes = append(notes, note{g.chatID, g.topicID, text})
	}
	b.mu.Unlock()
	for _, g := range gens {
		g.stopTimers()
	}
	for _, n := range notes {
		go func() { _, _ = b.sendMessage(n.chatID, n.text, 0, n.topicID) }()
	}
}

// voiceSent is the SendVoice tool's callback: no auto TTS for this turn.
func (b *Bot) voiceSent(threadID string) {
	b.mu.Lock()
	if g := b.gens[threadID]; g != nil {
		g.voiceSentByTool = true
	}
	b.mu.Unlock()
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
