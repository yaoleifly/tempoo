package discordbridge

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// handleWsMessage is DiscordBridge.handleWsMessage. It runs on the socket's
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
	case "generation_stopped":
		b.mu.Lock()
		if g := b.gens[threadID]; g != nil {
			g.completed = true
		}
		b.mu.Unlock()
		b.cleanupGeneration(threadID)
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

// addFrameText adds a full assistant row's text that its deltas did not
// bring: the reply is the assistant's whole text, first chunk included.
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

// handleMessageDelta is DiscordBridge.handleMessageDelta.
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
			// The first tool call: ⚡ on the question and what the reply has so far.
			if g.toolStatus == 1 {
				if g.userMessageID != "" {
					ch, mid := g.channelID, g.userMessageID
					go func() { _, _ = b.botCall("setReaction", ch, mid, "⚡") }()
				}
				if early := jsonx.TrimJS(g.accumulatedText); early != "" && !chanops.IsSilentReply(early) {
					replyTo := ""
					if g.overlapped {
						replyTo = g.userMessageID
					}
					ch := g.channelID
					go func() { _, _ = b.sendDedup(ch, early, replyTo) }()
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

// handleGenerationCompleted is DiscordBridge.handleGenerationCompleted: the
// part before Node's first await runs here, the rest on its own goroutine.
func (b *Bot) handleGenerationCompleted(threadID, assistantMessageID, source string) {
	b.mu.Lock()
	if assistantMessageID != "" && b.isDeliveredLocked(threadID, assistantMessageID) {
		b.mu.Unlock()
		return
	}
	g := b.gens[threadID]
	if g != nil && (g.responseSent || g.deliveredMessageID != "") {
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
	if g != nil {
		g.toolStatus = 0
		g.deliveredMessageID = assistantMessageID
	}
	b.mu.Unlock()
	if g == nil {
		go b.recoverGo("completion fallback", func() { b.completionFallback(threadID, assistantMessageID, source) })
		return
	}
	go b.recoverGo("generation_completed", func() { b.completeGeneration(threadID, g, assistantMessageID) })
}

// completionFallback is the no-generation path: the thread's mapped channel
// gets the named (or last top-level) assistant text (or AttemptCompletion) and image.
func (b *Bot) completionFallback(threadID, assistantMessageID, source string) {
	if b.foreignTurn(threadID, source, platform) {
		return
	}
	channelID, userID, ok, err := b.mappedChat(threadID)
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
	text := textOf(msg)
	if text == "" {
		for _, p := range parts(msg) {
			if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" && jsonx.Truthy(get(p, "output", "result")) {
				text = jsonx.ToString(get(p, "output", "result"))
				break
			}
		}
	}
	if text != "" && !chanops.IsSilentReply(text) {
		_, _ = b.sendDedup(channelID, text, "")
	}
	if b.fallbackImage(channelID, userID, msg) {
		return
	}
	args := obj("channelId", channelID, "userId", userID, "threadId", threadID)
	if id != "" {
		args.Set("assistantMessageId", id)
	}
	_, _ = b.call("fallback-image", args)
}

var (
	// JS's \s, for the patterns ported from the bridge.
	jsWS             = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	filePathRe       = lazyre.New("(?i)([/~](?:[^" + jsWS + "`\"'<>()\\[\\]{}])+\\.(?:jpg|jpeg|png|gif|webp|mp4|mp3|wav|ogg|opus|aac|pdf|zip|csv|xlsx))")
	toolSendRe       = lazyre.New(`alma[` + jsWS + `]+discord[` + jsWS + `]+(?:send|dm)[` + jsWS + `]+[^` + jsWS + `]+[` + jsWS + `]+"([^"]+)"`)
	reactionCmdRe    = lazyre.New(`/api/discord/reaction|/api/reaction/set`)
	sentStatusStrip  = lazyre.New("[()（）.*_~`]")
	sentStatusRe     = lazyre.New(`(?i)^(sent|done|已发送|已发|message sent|消息已发送)\.?!?$`)
	lightweightTools = map[string]bool{"tool-Skill": true, "tool-ToolSearch": true, "tool-Reactions": true, "tool-reactions": true}
)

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

// substantiveToolCall is whether the assistant message ran a tool that
// can fulfil a promise (not a reaction, skill load or tool search).
func (b *Bot) substantiveToolCall(threadID, assistantMessageID string) bool {
	_, msg, err := b.assistantMessage(threadID, assistantMessageID)
	if err != nil || msg == nil {
		return false
	}
	for _, p := range parts(msg) {
		t := strField(p, "type")
		if !strings.HasPrefix(t, "tool-") || lightweightTools[t] {
			continue
		}
		if t == "tool-Bash" && reactionCmdRe.MatchString(strField(get(p, "input"), "command")) {
			continue
		}
		return true
	}
	return false
}

// completeGeneration is the rest of handleGenerationCompleted.
func (b *Bot) completeGeneration(threadID string, g *gen, assistantMessageID string) {
	b.mu.Lock()
	responseText := jsonx.TrimJS(g.accumulatedText)
	followup, hadTools := g.isCommitmentFollowup, g.hadToolCalls
	b.mu.Unlock()
	hasCommitment := false
	if !followup && responseText != "" && !chanops.IsSilentReply(responseText) {
		if !(hadTools && b.substantiveToolCall(threadID, assistantMessageID)) {
			hasCommitment = b.commitment(responseText)
		}
	}

	b.mu.Lock()
	g.completed = true
	g.responseSent = true
	b.mu.Unlock()
	g.stopTimers()

	if err := b.deliverFor(g, threadID, assistantMessageID); err != nil {
		b.logf("handleGenerationCompleted error: %v", err)
		b.mu.Lock()
		acc := jsonx.TrimJS(g.accumulatedText)
		b.mu.Unlock()
		if chanops.IsSilentReply(acc) {
			// Nothing to say.
		} else if acc != "" {
			_, _ = b.sendDedup(g.channelID, acc, "")
		} else if _, msg, err := b.assistantMessage(threadID, assistantMessageID); err == nil && msg != nil {
			if t := textOf(msg); t != "" && !chanops.IsSilentReply(t) {
				_, _ = b.sendDedup(g.channelID, t, "")
			}
		}
	}

	// finally: the slot empties after 2 s if it is still this generation.
	time.AfterFunc(2*time.Second, func() { b.dropGen(threadID, g) })
	if !hasCommitment {
		b.mu.Lock()
		b.recentlySent[threadID] = true
		b.mu.Unlock()
		laterDelete(b, b.recentlySent, threadID, 30*time.Second)
	} else {
		b.mu.Lock()
		delete(b.recentlySent, threadID)
		b.mu.Unlock()
	}

	if hasCommitment && b.wsIsOpen() {
		channelHint := ""
		if home, err := os.UserHomeDir(); err == nil {
			if ents, err := os.ReadDir(filepath.Join(home, ".config", "alma", "groups")); err == nil {
				seen := map[string]bool{}
				var ids []string
				for _, e := range ents {
					n := e.Name()
					if !strings.HasPrefix(n, "discord_") || !strings.HasSuffix(n, ".log") {
						continue
					}
					id := strings.SplitN(strings.Replace(n, "discord_", "", 1), "_", 2)[0]
					if !seen[id] {
						seen[id] = true
						ids = append(ids, id)
					}
				}
				if len(ids) > 0 {
					channelHint = " Available channels: " + strings.Join(ids, ", ") + ". Use `alma discord list` to see channel names if unsure which to use."
				}
			}
		}
		select {
		case <-time.After(800 * time.Millisecond):
		case <-b.ctx.Done():
			return
		}
		_ = b.wsSend("generate_response", obj(
			"threadId", threadID,
			"userMessage", obj("role", "user", "parts", []any{obj("type", "text", "text", "[System: You just promised to do something in your last message but did NOT actually execute it. You MUST execute it NOW using tools. CRITICAL: If you promised to tell/message someone in another channel, use `alma discord send <channelId> \"message\"` via Bash — your text reply here does NOT reach other channels. Do NOT just type the message. Execute the command."+channelHint+" If you don't know the channelId, run `alma discord list` first. After completing, send a brief confirmation of what you did.]")}),
			"source", "discord",
		))
		f := &gen{channelID: g.channelID, threadID: threadID, userMessageID: g.userMessageID, lastActivity: nowMS(), isCommitmentFollowup: true}
		b.mu.Lock()
		b.setGen(threadID, f)
		b.mu.Unlock()
	}
}

// deliver is deliverFor without a specific assistantMessageId.
func (b *Bot) deliver(g *gen, threadID string) error {
	return b.deliverFor(g, threadID, "")
}

// deliverFor is handleGenerationCompleted's try block: the stored reply (its
// full text, first chunk included) minus what went out early, then its media.
func (b *Bot) deliverFor(g *gen, threadID, assistantMessageID string) error {
	finalText := ""
	resolvedID := assistantMessageID
	id, msg, err := b.assistantMessage(threadID, assistantMessageID)
	if err == nil && msg != nil {
		if id != "" {
			resolvedID = id
			b.mu.Lock()
			b.markDeliveredLocked(threadID, id)
			if g.deliveredMessageID == "" {
				g.deliveredMessageID = id
			}
			b.mu.Unlock()
		}
		finalText = textOf(msg)
		// A turn that ends with AttemptCompletion hands its answer over in
		// `result`; the text parts are often only progress narration.
		completion := ""
		for _, p := range parts(msg) {
			if !jsonx.Truthy(get(p, "parentToolCallId")) && strField(p, "type") == "tool-AttemptCompletion" {
				if r, ok := get(p, "output", "result").(string); ok {
					completion = jsonx.TrimJS(r)
					break
				}
			}
		}
		if completion != "" && !strings.Contains(squashWhitespace(finalText), squashWhitespace(completion)) {
			if finalText == "" {
				finalText = completion
			} else {
				finalText = finalText + "\n" + completion
			}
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
	// NO_REPLY is Alma choosing not to speak, not a message.
	if finalText == "" || chanops.IsSilentReply(finalText) {
		return nil
	}

	// The model already sent this text with `alma discord send`.
	if msg != nil {
		norm := func(s string) string { return jsonx.TrimJS(strings.NewReplacer("'", "", "\"", "").Replace(s)) }
		nf := norm(finalText)
		for _, p := range parts(msg) {
			if !strings.HasPrefix(strField(p, "type"), "tool-") {
				continue
			}
			if m := toolSendRe.FindStringSubmatch(strField(get(p, "input"), "command")); m != nil && norm(m[1]) == nf {
				return nil
			}
		}
	}

	// A bare "(sent)" status: the content already went out through a tool.
	if sentStatusRe.MatchString(sentStatusStrip.ReplaceAllString(strings.ToLower(jsonx.TrimJS(finalText)), "")) {
		return nil
	}

	var filePaths []any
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
			return err
		}
		// Long replies go out as several messages (never truncated).
		replyTo := ""
		if g.isGroupChat || g.overlapped {
			replyTo = g.userMessageID
		}
		if _, err := b.sendParts(g.channelID, cleanedText, replyTo); err != nil {
			return err
		}
	}
	if b.mediaNone(g, threadID, resolvedID, cleanedText, filePaths) {
		return nil
	}
	if filePaths == nil {
		filePaths = []any{}
	}
	paths := make([]string, 0, len(filePaths))
	for _, fp := range filePaths {
		paths = append(paths, fp.(string))
	}
	if b.replyMedia(g, threadID, resolvedID, cleanedText, paths) {
		return nil
	}
	args := obj(
		"channelId", g.channelID, "threadId", threadID, "userId", optStr(g.userID),
		"isVoiceMessage", g.isVoiceMessage, "isGroupChat", g.isGroupChat,
		"cleanedText", cleanedText, "filePaths", filePaths,
	)
	if resolvedID != "" {
		args.Set("assistantMessageId", resolvedID)
	}
	_, err = b.call("media", args)
	return err
}

// handleGenerationError is DiscordBridge.handleGenerationError.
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
	go b.recoverGo("generation_error", func() {
		_, _ = b.sendDedup(g.channelID, "❌ Error: "+summarizeBridgeError(rawError), "")
	})
}

// summarizeBridgeError is bridgeEvents.ts's summarizeBridgeError (max 300).
func summarizeBridgeError(raw string) string {
	first := ""
	for _, l := range strings.Split(raw, "\n") {
		if jsonx.TrimJS(l) != "" {
			first = l
			break
		}
	}
	cleaned := jsonx.TrimJS(errorPrefixRe.ReplaceAllString(jsonx.TrimJS(first), ""))
	if cleaned == "" {
		return "Generation failed"
	}
	if htmlmd.UTF16Len(cleaned) > 300 {
		p, _ := htmlmd.UTF16Prefix(cleaned, 300)
		return p + "…"
	}
	return cleaned
}

var errorPrefixRe = lazyre.New(`(?i)^(Error:[` + jsWS + `]*)+`)

// foreignTurn is a completion on a desktop thread the chat follows by
// /continue (channelcontinue) that the chat did not send: it stays in the app.
func (b *Bot) foreignTurn(threadID, source string, platform string) bool {
	if channelcontinue.SourceIsPlatform(source, platform) {
		return false
	}
	db, err := b.db()
	return err == nil && channelcontinue.IsAttached(db, threadID)
}
