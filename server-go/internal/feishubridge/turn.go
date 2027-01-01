package feishubridge

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/bridgeidle"
	"github.com/yetone/alma/server-go/internal/chanbind"
	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// gen is ActiveGeneration.
type gen struct {
	seq             int64
	channelID       string
	threadID        string
	userMessageID   string
	userMessageText string
	accumulatedText string
	// part is the part of accumulatedText being written (chanops.ReplyPart).
	part chanops.ReplyPart
	// countedText is, per assistant message, the text already in
	// accumulatedText (a full frame adds only what its deltas did not).
	countedText        map[string]string
	toolStatus         int
	completed          bool
	responseSent       bool
	deliveredMessageID string
	hadToolCalls       bool
	isGroupChat        bool
	inTopic            bool // the user wrote in a group topic: every reply stays in it
	// opensTopic (replyInThread): the reply opens a topic on the user's
	// plain group message; the topic a send returns is bound to the thread.
	opensTopic    bool
	earlySentText string
	lastActivity  int64
	// typingReactionID is the "Typing" reaction on the user's message while
	// the turn runs (Feishu has no typing API for bots).
	typingReactionID string
	stopWatchdog     func() // the generationTimer (nil: none)
	botBadge         string
}

func (g *gen) stopTimers() {
	if g.stopWatchdog != nil {
		g.stopWatchdog()
	}
}

type inboundMessage struct {
	chatID           string
	userID           string
	text             string
	username         string
	userMessageID    string
	imagePaths       any
	isGroup          bool
	replyToMessageID string
	topicID          string
}

// takeTypingReaction takes the generation's "Typing" reaction ("" for none).
func (b *Bot) takeTypingReaction(g *gen) (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if g.userMessageID == "" || g.typingReactionID == "" {
		return "", ""
	}
	rid := g.typingReactionID
	g.typingReactionID = ""
	return g.userMessageID, rid
}

// clearTypingReaction is FeishuBridge.clearTypingReaction: the reaction
// comes off, without waiting.
func (b *Bot) clearTypingReaction(g *gen) {
	if mid, rid := b.takeTypingReaction(g); rid != "" {
		go b.removeReaction(mid, rid)
	}
}

// cleanupGeneration is FeishuBridge.cleanupGeneration.
func (b *Bot) cleanupGeneration(threadID string) {
	b.mu.Lock()
	g := b.gens[threadID]
	delete(b.gens, threadID)
	b.mu.Unlock()
	if g != nil {
		g.stopTimers()
		b.clearTypingReaction(g)
	}
}

// cleanupAllGenerations is FeishuBridge.cleanupAllGenerations: dropped
// without a word to the chat.
func (b *Bot) cleanupAllGenerations() {
	b.mu.Lock()
	var gens []*gen
	for k, g := range b.gens {
		gens = append(gens, g)
		delete(b.gens, k)
	}
	b.mu.Unlock()
	for _, g := range gens {
		g.stopTimers()
		b.clearTypingReaction(g)
	}
}

// mappingUserID is feishuMappingUserId: the user in a DM, the topic in a
// group topic, the group as a whole for its plain messages.
func mappingUserID(isGroup bool, userID, topicID string) string {
	if !isGroup {
		return userID
	}
	if topicID != "" {
		return "group:topic:" + topicID
	}
	return "group"
}

// newTopicMappingUserID is feishuNewTopicMappingUserId: a plain group
// message answered in a new topic is its own conversation until the reply's
// topic id is known.
func newTopicMappingUserID(messageID string) string {
	return "group:msg:" + messageID
}

// defaultModels is the brand's default model and the effective default
// (the brand's, else the chat's).
func (b *Bot) defaultModels(settings *jsonx.Object) (any, any) {
	brand := get(settings, b.platform, "defaultModel")
	return brand, or(brand, get(settings, "chat", "defaultModel"))
}

func (b *Bot) brandName() string {
	if b.platform == "lark" {
		return "Lark"
	}
	return "Feishu"
}

// handleMessage is FeishuBridge.handleMessage.
func (b *Bot) handleMessage(m inboundMessage) {
	if err := b.inbound(m); err != nil { // the chat log line
		b.logf("inbound: %v", err)
		return
	}
	if err := b.turn(m); err != nil {
		b.logf("handleMessage error: %v", err)
		b.sendMessage(m.chatID, "❌ 出错了，请重试", "", false)
	}
}

func (b *Bot) turn(m inboundMessage) error {
	isGroupChat := m.isGroup
	text := m.text
	settings := b.settings()
	brandDefault, defaultModel := b.defaultModels(settings)
	// replyInThread: a plain group message is answered in a topic opened on
	// it, a conversation of its own (Discord: closedai777).
	opensTopic := isGroupChat && m.topicID == "" && m.userMessageID != "" && get(settings, b.platform, "replyInThread") == true

	// A group topic is its own conversation.
	mappingUser := mappingUserID(isGroupChat, m.userID, m.topicID)
	if opensTopic {
		mappingUser = newTopicMappingUserID(m.userMessageID)
	}
	channelWorkspaceID, err := b.workspace(m.chatID)
	if err != nil {
		return err
	}
	threadID, isNew, err := b.getOrCreateMapping(m.chatID, mappingUser, defaultModel, channelWorkspaceID)
	if err != nil {
		return err
	}
	if isNew {
		name := m.username
		if name == "" {
			name = m.chatID
		}
		if err := b.updateThread(threadID, "title", b.brandName()+": "+name); err != nil {
			return err
		}
	}
	// A desktop thread the chat follows by /continue keeps its own workspace.
	attached := false
	if db, err := b.db(); err == nil {
		attached = channelcontinue.IsAttached(db, threadID)
	}
	// Lazy update: the chat's workspace binding changed.
	if wsID := str(channelWorkspaceID); !isNew && wsID != "" && !attached {
		t, err := b.thread(threadID)
		if err != nil {
			return err
		}
		if t != nil && t.workspaceID.String != wsID {
			if err := b.updateThread(threadID, "workspaceId", wsID); err != nil {
				return err
			}
		}
	}

	// The thread is still generating: the message goes to a new thread.
	b.mu.Lock()
	busyGen := b.gens[threadID]
	b.mu.Unlock()
	if busyGen != nil && attached {
		// Not forked (the chat would lose the desktop thread): the server folds
		// the message into the running turn, and this generation takes over.
		b.cleanupGeneration(threadID)
	} else if busyGen != nil {
		busyThreadID := threadID
		title := "Feishu Chat"
		if m.username != "" {
			title = "Feishu: " + m.username
		}
		newID, err := b.createThread(title, defaultModel, channelWorkspaceID, busyThreadID)
		if err != nil {
			return err
		}
		if err := b.setActiveThread(m.chatID, mappingUser, newID); err != nil {
			return err
		}
		threadID = newID
		text = "[System: Previous thread (" + busyThreadID + ") is still processing.]\n\n" + text
	}

	g := &gen{
		channelID:       m.chatID,
		threadID:        threadID,
		userMessageID:   m.userMessageID,
		userMessageText: text,
		isGroupChat:     isGroupChat,
		inTopic:         isGroupChat && (m.topicID != "" || opensTopic),
		opensTopic:      opensTopic,
	}
	b.mu.Lock()
	// Clear the dedup guard so generation_completed is not skipped.
	delete(b.recentlySent, threadID)
	b.setGen(threadID, g)
	b.mu.Unlock()
	b.startWatchdog(g)

	// Typing indicator: the "Typing" reaction on the user's message, taken
	// back once the reply is sent (or the turn fails).
	if m.userMessageID != "" {
		go func() {
			rid := b.addReaction(m.userMessageID, "Typing")
			if rid == "" {
				return
			}
			b.mu.Lock()
			cur := b.gens[threadID]
			if cur != nil && !cur.completed {
				cur.typingReactionID = rid
				b.mu.Unlock()
				return
			}
			b.mu.Unlock()
			// The turn finished before the reaction landed.
			b.removeReaction(m.userMessageID, rid)
		}()
	}

	// The brand's default model wins over the thread's, so a change in the
	// Feishu settings takes effect at once.
	t, err := b.thread(threadID)
	if err != nil {
		return err
	}
	var threadModel any
	if t != nil && t.model.Valid {
		threadModel = t.model.String
	}
	model := or(brandDefault, threadModel, defaultModel)
	if !jsonx.Truthy(model) {
		b.sendMessage(m.chatID, "❌ 未配置模型，请在 Alma 设置中选择默认模型", "", false)
		b.cleanupGeneration(threadID)
		return nil
	}

	if !b.wsIsOpen() {
		b.sendMessage(m.chatID, "❌ 内部连接错误，请重试", "", false)
		b.cleanupGeneration(threadID)
		return nil
	}
	// The quoted reply, the system hint, the group history, the sender's
	// profile and the images (turninput.go; Node's while the history is).
	in, err := b.turnInput(m, text, isGroupChat)
	if err != nil {
		return err
	}
	data := obj("threadId", threadID, "model", model, "userMessage", obj("role", "user", "parts", get(in, "parts")))
	if isGroupChat && b.s.cfg.ResolveGroupBot != nil {
		if botID, botModel, badge, ok := b.s.cfg.ResolveGroupBot(b.ctx, b.platform, m.chatID, text); ok && botID != "" {
			data.Set("botId", botID)
			if botModel != "" {
				data.Set("model", botModel)
			}
			b.mu.Lock()
			g.botBadge = badge
			b.mu.Unlock()
		}
	}
	if bd, ok := b.binding(m.chatID); ok {
		data.Set("botId", bd.BotID)
		if bd.Model != "" {
			data.Set("model", bd.Model)
		}
		b.mu.Lock()
		g.botBadge = ""
		b.mu.Unlock()
	}
	if ec := str(get(in, "ephemeralContext")); ec != "" {
		data.Set("ephemeralContext", ec)
	}
	data.Set("source", b.platform)
	if err := b.wsSend("generate_response", data); err != nil {
		b.logf("WS send error: %v", err)
		b.sendMessage(m.chatID, "❌ 发送消息失败，请重试", "", false)
		b.cleanupGeneration(threadID)
	}
	return nil
}

// watchdogTick is the generationTimer's interval (tests shorten it).
var watchdogTick = 30 * time.Second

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
		t := time.NewTicker(watchdogTick)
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
			cur := b.gens[g.threadID]
			if cur == nil || cur.completed {
				b.mu.Unlock()
				return
			}
			last := cur.lastActivity
			if last == 0 {
				last = started
			}
			limit := int64(5 * 60 * 1000)
			if cur.toolStatus > 0 {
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
			cur.completed = true
			delete(b.gens, g.threadID)
			// Marked as sent: a late generation_completed without assistantMessageId
			// must not deliver twice.
			b.recentlySent[g.threadID] = true
			laterDelete(b, b.recentlySent, g.threadID, 60*time.Second)
			b.mu.Unlock()
			b.clearTypingReaction(cur)
			if id, msg, stale, err := b.turnReplyRow(g.threadID); stale {
				b.logf("Idle timeout: the thread's last reply is an earlier turn's, not sent again")
			} else if err == nil && msg != nil {
				if recovered := textOrCompletion(msg); recovered != "" && !chanops.IsSilentReply(recovered) {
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
					outcome, err := b.sendMessageWithOutcome(g.channelID, recovered, "", false)
					if err == nil && outcome == "failed" {
						b.sendMessage(g.channelID, recovered, "", false)
					}
				}
			}
			return
		}
	}()
}

// --- commands ---

const help = "👋 Alma 在此！\n\n" +
	"发送任何消息，我会使用 AI 回复。\n\n" +
	"命令：\n" +
	"/new [标题] - 开始新对话\n" +
	"/continue [序号] - 接着聊 Alma 桌面上的对话\n" +
	"/stop - 停止当前生成\n" +
	"/model - 显示当前模型"

// handleCommand is FeishuBridge.handleCommand.
func (b *Bot) handleCommand(chatID, userID, command, args string, isGroup bool) {
	if err := b.command(chatID, userID, command, args, isGroup); err != nil {
		b.logf("handleCommand error: %v", err)
		b.sendMessage(chatID, "❌ 命令执行失败", "", false)
	}
}

func (b *Bot) command(chatID, userID, command, args string, isGroup bool) error {
	switch command {
	case "new", "thread", "continue":
		if bd, ok := b.binding(chatID); ok {
			b.sendMessage(chatID, chanbind.LockedReply(channelcontinue.ZH, bd.BotName), "", false)
			return nil
		}
	}
	switch command {
	case "start", "help":
		b.sendMessage(chatID, help, "", false)
	case "continue":
		db, err := b.db()
		if err != nil {
			return err
		}
		reply, err := channelcontinue.Run(context.Background(), db, channelcontinue.ZH, b.platform, chatID, userID, args, isGroup, b.continueWho())
		if err != nil {
			return err
		}
		b.sendMessage(chatID, reply, "", false)
	case "new":
		title := args
		if title == "" {
			title = "New Chat"
		}
		_, defaultModel := b.defaultModels(b.settings())
		// The current thread is the new one's parent.
		parent, ok, err := b.activeMapping(chatID, userID)
		if err != nil {
			return err
		}
		ws, err := b.workspace(chatID)
		if err != nil {
			return err
		}
		var parentID any
		if ok && parent != "" {
			parentID = parent
		}
		id, err := b.createThread(title, defaultModel, ws, parentID)
		if err != nil {
			return err
		}
		if err := b.setActiveThread(chatID, userID, id); err != nil {
			return err
		}
		parentHint := ""
		if parentID != nil {
			parentHint = "（继承自 " + jsSlice8(parent) + "…）"
		}
		b.sendMessage(chatID, "✅ 新对话已创建: \""+title+"\""+parentHint, "", false)
	case "stop":
		b.mu.Lock()
		var hit *gen
		for _, g := range b.gens {
			if g.channelID == chatID && (hit == nil || g.seq < hit.seq) {
				hit = g
			}
		}
		b.mu.Unlock()
		if hit != nil {
			if b.wsIsOpen() {
				_ = b.wsSend("stop_generation", obj("threadId", hit.threadID))
			}
			b.sendMessage(chatID, "🛑 生成已停止", "", false)
			b.cleanupGeneration(hit.threadID)
			return nil
		}
		b.sendMessage(chatID, "当前没有活跃的生成任务", "", false)
	case "model":
		// The command reads the feishu settings, for either brand (as Node does).
		s := b.settings()
		current := or(get(s, "feishu", "defaultModel"), get(s, "chat", "defaultModel"), "未设置")
		b.sendMessage(chatID, "🤖 当前模型: "+jsonx.ToString(current), "", false)
	default:
		// Unknown commands go in as a message (Node passes no group flag).
		b.handleMessage(inboundMessage{chatID: chatID, userID: userID, text: jsonx.TrimJS("/" + command + " " + args)})
	}
	return nil
}

// jsSlice8 is s.slice(0, 8) (thread ids are ASCII).
func jsSlice8(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// continueWho is who /continue may open the desktop's conversations for. A
// direct message only gets here from a listed user while the list is on.
func (b *Bot) continueWho() channelcontinue.Who {
	w := channelcontinue.Who{Key: "feishu_id", Listed: get(b.settings(), b.platform, "allowlistOnly") == true}
	if home, err := os.UserHomeDir(); err == nil {
		w.Owner = readOwnerInfo(home).feishuID
	}
	return w
}
