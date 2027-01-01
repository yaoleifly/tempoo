package telegrambridge

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/bridgeidle"
	"github.com/yetone/alma/server-go/internal/chanbind"
	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// gen is ActiveGeneration.
type gen struct {
	chatID          int64
	threadID        string
	userID          int64
	userMessageID   int64
	topicID         int64
	accumulatedText string
	// part is the part of accumulatedText being written (chanops.ReplyPart).
	part chanops.ReplyPart
	// countedText is, per assistant message, the text already counted into
	// accumulatedText (see addFrameText).
	countedText        map[string]string
	toolStatus         int
	completed          bool
	responseSent       bool
	deliveredMessageID string
	hadToolCalls       bool
	isFollowup         bool
	isVoiceInput       bool
	voiceSentByTool    bool
	sentImages         bool // _sentGeneratedImages
	earlySentText      string
	userMessageText    string
	startTime          int64
	lastActivity       int64
	stopTyping         func()
	stopWatchdog       func() // the generationTimer (nil: none)
	botBadge           string
}

func (g *gen) stopTimers() {
	if g.stopTyping != nil {
		g.stopTyping()
	}
	if g.stopWatchdog != nil {
		g.stopWatchdog()
	}
}

type fileAttachment struct {
	path     string
	name     string
	mimeType string
}

type inboundMessage struct {
	chatID, userID int64
	text, username string
	messageID      int64
	voiceFileID    string
	imagePaths     []string
	filePaths      []fileAttachment
	topicID        int64
}

func source(chatID int64) string {
	if chatID < 0 {
		return "telegram-group"
	}
	return "telegram"
}

// truncate is `t.length > 4000 ? t.substring(0, 4000) + '\n\n... (truncated)' : t`
// for plain text; rich Markdown messages keep their full text so sendRichMessage
// can use Bot API 10.1's 32768-character budget (and split cleanly if needed).
func truncate(t string) string {
	if shouldSendAsRichMessage(t) {
		return t
	}
	if htmlmd.UTF16Len(t) > 4000 {
		p, _ := htmlmd.UTF16Prefix(t, 4000)
		return p + "\n\n... (truncated)"
	}
	return t
}

func cut(t string, n int) string {
	p, _ := htmlmd.UTF16Prefix(t, n)
	return p
}

func userMessage(parts []any) *jsonx.Object {
	return obj("role", "user", "parts", parts)
}

// privateNotice is `if (chatId > 0) await this.bot?.sendMessage(chatId, text, …, topicId)`.
func (b *Bot) privateNotice(chatID int64, text string, topicID int64) {
	if chatID > 0 {
		_, _ = b.sendMessage(chatID, text, 0, topicID)
	}
}

// handleMessage is MessageBridge.handleMessage.
func (b *Bot) handleMessage(m inboundMessage) {
	b.fatigue()
	chatID, topicID := m.chatID, m.topicID
	text := m.text
	defer func() {
		if p := recover(); p != nil {
			b.logf("handleMessage error: %v", p)
			b.privateNotice(chatID, "❌ 出错了，请重试", topicID)
		}
	}()
	fail := func(err error) {
		b.logf("handleMessage error: %v", err)
		b.privateNotice(chatID, "❌ 出错了，请重试", topicID)
	}

	isVoiceInput := false
	var voiceLang any
	if m.voiceFileID != "" && text == "" {
		isVoiceInput = true
		if _, err := b.botCall("sendChatAction", chatID, "typing", opt(topicID)); err != nil {
			fail(err)
			return
		}
		r, err := b.transcribe(m.voiceFileID) // G43
		if err != nil {
			fail(err)
			return
		}
		if r == nil {
			if _, err := b.sendMessage(chatID, "❌ 语音识别失败，请重试", 0, topicID); err != nil {
				fail(err)
			}
			return
		}
		text = jsonx.ToString(get(r, "text"))
		langTag := ""
		if l := get(r, "language"); jsonx.Truthy(l) {
			voiceLang = l
			langTag = " | spoken_language: " + jsonx.ToString(l)
		}
		text = "[Voice message transcription" + langTag + "] " + text
	}

	settings := b.settings()
	telegramDefaultModel := get(settings, "telegram", "defaultModel")
	defaultModel := or(telegramDefaultModel, get(settings, "chat", "defaultModel"))

	isGroupChat := chatID < 0
	mappingUserID := strconv.FormatInt(m.userID, 10)
	if isGroupChat {
		mappingUserID = "group"
	}
	chatKey := strconv.FormatInt(chatID, 10)
	workspaceID, err := b.workspace(chatID)
	if err != nil {
		fail(err)
		return
	}
	threadID, isNew, err := b.getOrCreateMapping(chatKey, mappingUserID, defaultModel, workspaceID)
	if err != nil {
		fail(err)
		return
	}
	if isNew && m.username != "" {
		if err := b.updateThread(threadID, "title", "Telegram: "+m.username); err != nil {
			fail(err)
			return
		}
	}
	// A desktop thread the chat follows by /continue keeps its own workspace.
	if db, err := b.db(); !isNew && jsonx.Truthy(workspaceID) && !(err == nil && channelcontinue.IsAttached(db, threadID)) {
		t, err := b.thread(threadID)
		if err != nil {
			fail(err)
			return
		}
		if t != nil && (!t.workspaceID.Valid || t.workspaceID.String != jsonx.ToString(workspaceID)) {
			if err := b.updateThread(threadID, "workspaceId", workspaceID); err != nil {
				fail(err)
				return
			}
		}
	}

	// A running turn on this thread: steer it.
	b.mu.Lock()
	running := b.gens[threadID]
	b.mu.Unlock()
	if running != nil && !running.completed {
		if !b.wsIsOpen() {
			b.privateNotice(chatID, "❌ 内部连接错误，请重试", topicID)
			return
		}
		steerText := text
		var imageParts []any
		if len(m.imagePaths) > 0 {
			q := make([]string, len(m.imagePaths))
			for i, p := range m.imagePaths {
				q[i] = "`" + p + "`"
			}
			steerText += "\n\n[Attached image files saved at: " + strings.Join(q, ", ") + ". You can use these paths for image editing/processing.]"
			if nodeChannel() {
				v, err := b.call("image-parts", obj("paths", m.imagePaths))
				if err != nil {
					fail(err)
					return
				}
				imageParts, _ = v.([]any)
			} else {
				imageParts = b.imageParts(m.imagePaths) // G41b
			}
		}
		var fileParts []any
		if len(m.filePaths) > 0 {
			if nodeChannel() {
				v, err := b.call("file-parts", obj("files", fileAttachmentsToJSON(m.filePaths)))
				if err != nil {
					fail(err)
					return
				}
				fileParts, _ = v.([]any)
			} else {
				fileParts = b.fileParts(m.filePaths)
			}
		}
		steerParts := append([]any{obj("type", "text", "text", steerText)}, imageParts...)
		steerParts = append(steerParts, fileParts...)
		t, err := b.thread(threadID)
		if err != nil {
			fail(err)
			return
		}
		var threadModel any
		if t != nil && t.model.Valid {
			threadModel = t.model.String
		}
		b.mu.Lock()
		running.lastActivity = nowMS()
		running.userMessageText = text
		if isVoiceInput {
			running.isVoiceInput = true
		}
		delete(b.recentlySent, threadID)
		b.steered[threadID] = nowMS()
		b.mu.Unlock()
		data := obj("threadId", threadID, "model", or(telegramDefaultModel, threadModel, defaultModel), "userMessage", userMessage(steerParts), "source", source(chatID))
		if err := b.wsSend("steer_generation", data); err != nil {
			b.mu.Lock()
			delete(b.steered, threadID)
			b.mu.Unlock()
			b.privateNotice(chatID, "❌ 发送消息失败，请重试", topicID)
		}
		return
	}

	if err := b.setCallbacks(chatID, mappingUserID, m.messageID, topicID, threadID); err != nil {
		fail(err)
		return
	}
	if m.messageID != 0 && text != "" {
		go b.react(chatID, m.messageID, text)
	}

	stopTyping := b.startTypingLoop(chatID, topicID)
	g := &gen{
		chatID: chatID, threadID: threadID, userID: m.userID, userMessageID: m.messageID, topicID: topicID,
		userMessageText: text, isVoiceInput: isVoiceInput, startTime: nowMS(), stopTyping: stopTyping,
	}
	b.mu.Lock()
	delete(b.recentlySent, threadID)
	delete(b.steered, threadID)
	b.gens[threadID] = g
	b.mu.Unlock()
	b.startWatchdog(g)

	t, err := b.thread(threadID)
	if err != nil {
		fail(err)
		return
	}
	var threadModel any
	if t != nil && t.model.Valid {
		threadModel = t.model.String
	}
	model := or(telegramDefaultModel, threadModel, defaultModel)
	if !jsonx.Truthy(model) {
		stopTyping()
		if _, err := b.sendMessage(chatID, "❌ 未配置模型，请在 Alma 设置中选择默认模型", 0, topicID); err != nil {
			b.logf("send: %v", err)
		}
		b.dropGen(threadID, g)
		return
	}

	if !b.wsIsOpen() {
		stopTyping()
		b.privateNotice(chatID, "❌ 内部连接错误，请重试", topicID)
		b.dropGen(threadID, g)
		return
	}
	var username any
	if m.username != "" {
		username = m.username
	}
	var imagePaths any
	if m.imagePaths != nil {
		imagePaths = m.imagePaths
	}
	var filePaths any
	if len(m.filePaths) > 0 {
		filePaths = fileAttachmentsToJSON(m.filePaths)
	}
	var in any
	err = nil
	if loc := b.turnInputLocal(chatID, m.userID, text, m.username, m.imagePaths, isVoiceInput, voiceLang, m.filePaths); loc != nil {
		in = loc // G13c: built here (turninput.go)
	} else {
		in, err = b.call("turn-input", obj("chatId", chatID, "userId", m.userID, "text", text, "username", username,
			"imagePaths", imagePaths, "filePaths", filePaths, "isVoiceInput", isVoiceInput, "voiceSpokenLanguage", voiceLang))
	}
	if err != nil {
		fail(err)
		return
	}
	data := obj("threadId", threadID, "model", model, "userMessage", userMessage(asList(get(in, "parts"))))
	if chatID < 0 && b.s.cfg.ResolveGroupBot != nil {
		if botID, botModel, badge, ok := b.s.cfg.ResolveGroupBot(b.ctx, "telegram", strconv.FormatInt(chatID, 10), text); ok && botID != "" {
			data.Set("botId", botID)
			if botModel != "" {
				data.Set("model", botModel)
			}
			b.mu.Lock()
			g.botBadge = badge
			b.mu.Unlock()
		}
	}
	if bd, ok := b.binding(strconv.FormatInt(chatID, 10)); ok {
		data.Set("botId", bd.BotID)
		if bd.Model != "" {
			data.Set("model", bd.Model)
		}
		b.mu.Lock()
		g.botBadge = ""
		b.mu.Unlock()
	}
	if ec := get(in, "ephemeralContext"); jsonx.Truthy(ec) {
		data.Set("ephemeralContext", ec)
	}
	data.Set("source", source(chatID))
	if err := b.wsSend("generate_response", data); err != nil {
		stopTyping()
		b.privateNotice(chatID, "❌ 发送消息失败，请重试", topicID)
		b.dropGen(threadID, g)
	}
}

func asList(v any) []any {
	a, _ := v.([]any)
	if a == nil {
		a = []any{}
	}
	return a
}

// dropGen is activeGenerations.delete(threadId) — of this generation.
func (b *Bot) dropGen(threadID string, g *gen) {
	b.mu.Lock()
	if b.gens[threadID] == g {
		delete(b.gens, threadID)
	}
	b.mu.Unlock()
}

// startWatchdog is the generation idle timeout: every 30 s; 5 minutes idle
// (15 with tools in use) ends the turn with whatever the thread has.
func (b *Bot) startWatchdog(g *gen) {
	stop := make(chan struct{})
	var once sync.Once
	b.mu.Lock()
	g.stopWatchdog = func() { once.Do(func() { close(stop) }) }
	started := nowMS()
	b.mu.Unlock()
	go func() {
		held := false
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-b.ctx.Done():
				return
			case <-t.C:
			}
			b.mu.Lock()
			if b.gens[g.threadID] != g || g.completed {
				b.mu.Unlock()
				return
			}
			last := g.lastActivity
			if last == 0 {
				last = started
			}
			limit := int64(5 * 60 * 1000)
			if g.toolStatus > 0 {
				limit = 15 * 60 * 1000
			}
			if nowMS()-last < limit {
				b.mu.Unlock()
				continue
			}
			// G405: a turn the server still runs (a stalled stream waiting
			// for its retry) is waited for; its own reply comes later.
			if bridgeidle.Hold(b.s.cfg.Generating, g.threadID, nowMS()-last) {
				b.mu.Unlock()
				if !held {
					held = true
					b.logf("Generation idle for thread %s, but its turn is still running; waiting", g.threadID)
				}
				continue
			}
			g.completed = true
			delete(b.gens, g.threadID)
			acc := g.accumulatedText
			b.mu.Unlock()
			if g.stopTyping != nil {
				g.stopTyping()
			}
			b.watchdogRecover(g, acc)
			return
		}
	}()
}

func (b *Bot) watchdogRecover(g *gen, acc string) {
	if id, msg, stale, err := b.turnReplyRow(g.threadID); stale {
		b.logf("Idle timeout: the thread's last reply is an earlier turn's, not sent again")
	} else if err == nil && msg != nil {
		recovered := textOf(msg, false)
		if recovered != "" && recovered != jsonx.TrimJS(acc) {
			if id != "" {
				b.mu.Lock()
				dup := b.isDeliveredLocked(g.threadID, id)
				if !dup {
					b.markDeliveredLocked(g.threadID, id)
				}
				b.mu.Unlock()
				if dup {
					return
				}
			}
			if !chanops.IsSilentReply(recovered) {
				_, _ = b.sendMessage(g.chatID, truncate(recovered), 0, g.topicID)
			}
			return
		}
	}
	var v any
	if loc := b.mediaGo(g.chatID, g.userID, g.topicID, g.threadID, false); loc != nil {
		v = loc // G41 (deliver.go)
	} else if r, err := b.call("images", obj("chatId", g.chatID, "userId", opt(g.userID), "threadId", g.threadID, "topicId", opt(g.topicID))); err == nil {
		v = r
	}
	if get(v, "sent") == true {
		return
	}
	b.privateNotice(g.chatID, "⏰ 响应超时，请重试。", g.topicID)
}

// --- commands ---

const welcome = "👋 Welcome to Alma!\n\n" +
	"Send me any message and I'll respond using AI.\n\n" +
	"Commands:\n" +
	"/new [title] - Start a new conversation\n" +
	"/threads - List your conversations\n" +
	"/thread <number> - Switch to a conversation\n" +
	"/continue [number] - Continue a conversation from the Alma app\n" +
	"/stop - Stop current generation\n" +
	"/model - Show/switch current model"

// handleCommand is MessageBridge.handleCommand.
func (b *Bot) handleCommand(chatID, userID int64, command, args string) {
	if err := b.command(chatID, userID, command, args); err != nil {
		b.logf("handleCommand error: %v", err)
		if chatID > 0 {
			_, _ = b.sendMessage(chatID, "❌ 命令执行失败", 0, 0)
		}
	}
}

func (b *Bot) command(chatID, userID int64, command, args string) error {
	chatKey := strconv.FormatInt(chatID, 10)
	userKey := strconv.FormatInt(userID, 10)
	send := func(text string) error {
		_, err := b.sendMessage(chatID, text, 0, 0)
		return err
	}
	switch command {
	case "new", "thread", "continue":
		if bd, ok := b.binding(chatKey); ok {
			return send(chanbind.LockedReply(channelcontinue.ZH, bd.BotName))
		}
	}
	switch command {
	case "start":
		return send(welcome)
	case "continue":
		db, err := b.db()
		if err != nil {
			return err
		}
		reply, err := channelcontinue.Run(context.Background(), db, channelcontinue.ZH, platform, chatKey, userKey, args, chatID < 0,
			channelcontinue.Who{Owner: b.ownerTelegramID(), Key: "telegram_id", Listed: b.gated()})
		if err != nil {
			return err
		}
		return send(reply)
	case "new":
		title := args
		if title == "" {
			title = "New Chat"
		}
		settings := b.settings()
		defaultModel := or(get(settings, "telegram", "defaultModel"), get(settings, "chat", "defaultModel"))
		parent, hasParent, err := b.activeMapping(chatKey, userKey)
		if err != nil {
			return err
		}
		wsID, err := b.workspace(chatID)
		if err != nil {
			return err
		}
		var parentID any
		if hasParent {
			parentID = parent
		}
		threadID, err := b.createThread(title, defaultModel, wsID, parentID)
		if err != nil {
			return err
		}
		if err := b.setActiveThread(chatKey, userKey, threadID); err != nil {
			return err
		}
		hint := ""
		if hasParent && parent != "" {
			hint = " (继承自 " + cut(parent, 8) + "…)"
		}
		return send("✅ 新对话已创建: \"" + title + "\"" + hint)
	case "threads":
		ms, err := b.userMappings(userKey)
		if err != nil {
			return err
		}
		if len(ms) == 0 {
			return send("No conversations yet. Just send a message to start one!")
		}
		text := "📋 Your conversations:\n\n"
		for i, m := range ms {
			title, err := b.threadTitle(m.threadID)
			if err != nil {
				return err
			}
			active := ""
			if m.isActive {
				active = " ✅"
			}
			text += fmt.Sprintf("%d. %s%s\n", i+1, title, active)
		}
		text += "\nUse /thread <number> to switch."
		return send(text)
	case "thread":
		n := parseIntJS(args)
		if n < 1 {
			return send("Usage: /thread <number>\nUse /threads to see the list.")
		}
		ms, err := b.userMappings(userKey)
		if err != nil {
			return err
		}
		if n > int64(len(ms)) {
			return send(fmt.Sprintf("Thread #%d not found. Use /threads to see available conversations.", n))
		}
		m := ms[n-1]
		if err := b.setActiveThread(chatKey, userKey, m.threadID); err != nil {
			return err
		}
		title, err := b.threadTitle(m.threadID)
		if err != nil {
			return err
		}
		return send("✅ 已切换到: \"" + title + "\"")
	case "stop":
		b.mu.Lock()
		var threadID string
		for id, g := range b.gens {
			if g.chatID == chatID {
				threadID = id
				break
			}
		}
		b.mu.Unlock()
		if threadID == "" {
			return send("No active generation to stop.")
		}
		_ = b.wsSend("stop_generation", obj("threadId", threadID))
		if err := send("🛑 Generation stopped."); err != nil {
			return err
		}
		b.cleanupGeneration(threadID)
		return nil
	case "model":
		current := b.currentModel()
		kb, err := b.pickerCall("picker-providers", nil)
		if err != nil {
			return err
		}
		if rows := asList(kb); len(rows) > 0 {
			_, err := b.botCall("sendMessageWithInlineKeyboard", chatID, "🤖 Current model: "+current+"\n\nSelect a provider to browse models:", rows)
			return err
		}
		return send("🤖 Current model: " + current + "\n\nNo providers configured.")
	}
	return send("Unknown command: /" + command + "\nSend /start for help.")
}

func (b *Bot) currentModel() string {
	settings := b.settings()
	m := or(get(settings, "telegram", "defaultModel"), get(settings, "chat", "defaultModel"))
	if !jsonx.Truthy(m) {
		return "Not set"
	}
	return jsonx.ToString(m)
}

// threadTitle is `getThreadById(id)?.title || 'Untitled'`.
func (b *Bot) threadTitle(id string) (string, error) {
	t, err := b.thread(id)
	if err != nil {
		return "", err
	}
	if t == nil || !t.title.Valid || t.title.String == "" {
		return "Untitled", nil
	}
	return t.title.String, nil
}

// parseIntJS is parseInt(s) for a decimal argument (0 for NaN).
func parseIntJS(s string) int64 {
	s = jsonx.TrimJS(s)
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.ParseInt(s[:end], 10, 64)
	if err != nil {
		return 0
	}
	if neg {
		n = -n
	}
	return n
}

// --- the model picker ---

// handleCallbackQuery is MessageBridge.handleCallbackQuery.
func (b *Bot) handleCallbackQuery(id string, chatID int64, data string, messageID int64) {
	answer := func(text any) error {
		_, err := b.botCall("answerCallbackQuery", id, text)
		return err
	}
	err := func() error {
		switch {
		case strings.HasPrefix(data, "mp:"):
			providerID := data[3:]
			p, err := b.pickerCall("picker-provider", obj("providerId", providerID))
			if err != nil {
				return err
			}
			if p == nil {
				return answer("Provider not found")
			}
			models := strList(get(p, "enabledModels"))
			if len(models) == 0 {
				return answer("No enabled models for this provider")
			}
			b.mu.Lock()
			b.modelCache[providerID] = models
			b.mu.Unlock()
			var rows []any
			for i := 0; i < len(models) && i < 50; i++ {
				rows = append(rows, []any{obj("text", models[i], "callback_data", "ms:"+providerID+":"+strconv.Itoa(i))})
			}
			rows = append(rows, []any{obj("text", "⬅️ Back to providers", "callback_data", "mb")})
			if messageID != 0 {
				if _, err := b.botCall("editMessageWithInlineKeyboard", chatID, messageID, "📦 "+jsonx.ToString(get(p, "name"))+"\n\nSelect a model:", rows); err != nil {
					return err
				}
			}
			return answer(nil)
		case strings.HasPrefix(data, "ms:"):
			rest := data[3:]
			colon := strings.LastIndex(rest, ":")
			if colon < 0 {
				return answer("Invalid selection")
			}
			providerID := rest[:colon]
			idx := parseIntJS(rest[colon+1:])
			valid := idx != 0 || strings.HasPrefix(jsonx.TrimJS(rest[colon+1:]), "0") || strings.HasPrefix(jsonx.TrimJS(rest[colon+1:]), "-0") || strings.HasPrefix(jsonx.TrimJS(rest[colon+1:]), "+0")
			b.mu.Lock()
			cached := b.modelCache[providerID]
			b.mu.Unlock()
			if cached == nil || !valid || idx < 0 || idx >= int64(len(cached)) {
				return answer("Session expired, use /model again")
			}
			modelID := cached[idx]
			full := providerID + ":" + modelID
			if _, err := b.pickerCall("set-default-model", obj("model", full)); err != nil {
				return err
			}
			if messageID != 0 {
				kb, err := b.pickerCall("picker-providers", nil)
				if err != nil {
					return err
				}
				if _, err := b.botCall("editMessageWithInlineKeyboard", chatID, messageID, "✅ Model switched to: "+full+"\n\nSelect a provider to change again:", asList(kb)); err != nil {
					return err
				}
			}
			return answer("Switched to " + modelID)
		case data == "mb":
			current := b.currentModel()
			kb, err := b.pickerCall("picker-providers", nil)
			if err != nil {
				return err
			}
			if rows := asList(kb); messageID != 0 && len(rows) > 0 {
				if _, err := b.botCall("editMessageWithInlineKeyboard", chatID, messageID, "🤖 Current model: "+current+"\n\nSelect a provider to browse models:", rows); err != nil {
					return err
				}
			}
			return answer(nil)
		}
		return answer(nil)
	}()
	if err != nil {
		b.logf("handleCallbackQuery error: %v", err)
		_ = answer("Error processing selection")
	}
}
