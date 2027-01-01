package weixinbridge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/chanbind"
	"github.com/yetone/alma/server-go/internal/channelcontinue"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// gen is PendingGeneration.
type gen struct {
	seq            int64
	threadID       string
	conversationID string
	reqID          string // the message whose reply WeixinBot awaits ("" when adopted)
	// accumulatedText and countedText are bridgeEvents' BridgeReplyText.
	accumulatedText string
	// part is the part of accumulatedText being written (chanops.ReplyPart).
	part          chanops.ReplyPart
	countedText   map[string]string
	earlySentText string
	hadToolCalls  bool
	isVoiceInput  bool
	startedAt     int64
	lastActivity  int64
	// detached: the handler stopped waiting (idle too long) and the user was
	// told the answer follows; the reply then goes out on its own.
	detached     bool
	stopWatchdog func() // nil: none (an adopted steered turn)
	botBadge     string
}

func (g *gen) stopTimers() {
	if g.stopWatchdog != nil {
		g.stopWatchdog()
	}
}

type inboundMessage struct {
	reqID          string
	conversationID string
	text           string
	mediaTypes     []string // MediaAttachment.type of each attachment, in order
}

const (
	idleTimeoutMS     = 5 * 60 * 1000
	idleTimeoutToolMS = 15 * 60 * 1000
	detachedMaxMS     = 2 * 60 * 60 * 1000
	steerPendingMS    = 30 * 60 * 1000
	watchdogTick      = 15 * time.Second
	stillWorking      = "⏳ 还在处理中，完成后会把结果发给你。"
)

const ephemeralContext = "[System: The user is chatting via WeChat (微信). This is a messaging channel with FULL file-sending capability.\n\n" +
	"WECHAT CHANNEL FILE SENDING: You CAN send files (PDF, images, videos, documents, etc.) to the user. When the user asks for a file, use a tool to write it to disk. The file will be AUTOMATICALLY detected and sent to the user via WeChat — do NOT mention the file path in your text reply. Just say something like \"Here is the PDF\" and the file will be delivered alongside your message. Do NOT say you cannot send files.\n\n" +
	"SCHEDULED TASKS: For a reminder or routine whose result should reach this WeChat chat, create it with `alma cron add ... --delivery-platform weixin --deliver-to $ALMA_CHAT_ID`.\n\n" +
	"TEXT FORMATTING: WeChat does NOT render Markdown. Keep responses in plain text. Do not use markdown headers, bold, italic, or code blocks — they will be stripped before sending.]"

// jsS is JS's `\s` as a regexp class body.
const jsS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	commandRe = lazyre.New(`^/([A-Za-z]+)(?:[` + jsS + `]+([\s\S]*))?$`)
	quoteRe   = lazyre.New(`^\[引用:[^\]]*\][` + jsS + `]*`)
	spacesRe  = lazyre.New(`[` + jsS + `]+`)
)

var weixinCommands = map[string]bool{"start": true, "help": true, "new": true, "threads": true, "thread": true, "continue": true, "stop": true, "model": true}

// parseCommand is parseWeixinCommand: only known commands count, so a
// message that starts with a path still reaches the model.
func parseCommand(text string) (command, args string, ok bool) {
	m := commandRe.FindStringSubmatch(jsonx.TrimJS(text))
	if m == nil {
		return "", "", false
	}
	command = strings.ToLower(m[1])
	if !weixinCommands[command] {
		return "", "", false
	}
	return command, jsonx.TrimJS(m[2]), true
}

// threadTitle is weixinThreadTitle: the first message (the ilink API
// carries no nickname), else the first attachment's kind.
func threadTitle(text string, mediaTypes []string) string {
	plain := jsonx.TrimJS(spacesRe.ReplaceAllString(quoteRe.ReplaceAllString(text, ""), " "))
	if plain != "" {
		if r := []rune(plain); len(r) > 40 {
			return "WeChat: " + string(r[:40]) + "…"
		}
		return "WeChat: " + plain
	}
	label := ""
	if len(mediaTypes) > 0 {
		switch mediaTypes[0] {
		case "image":
			label = "图片"
		case "audio":
			label = "语音"
		case "video":
			label = "视频"
		case "":
		default:
			label = "文件"
		}
	}
	if label != "" {
		return "WeChat: [" + label + "]"
	}
	return "WeChat Chat"
}

// handleMessage is WeixinBridge.handleMessage; its return value is the
// 'deliver' of m.reqID, sent here or (for a turn) when the turn ends.
func (b *Bot) handleMessage(m inboundMessage) {
	if jsonx.TrimJS(m.text) == "" && len(m.mediaTypes) == 0 {
		b.deliverTo(m.reqID, m.conversationID, reply{})
		return
	}
	if len(m.mediaTypes) == 0 {
		if command, args, ok := parseCommand(m.text); ok {
			b.deliverTo(m.reqID, m.conversationID, reply{text: b.command(m.conversationID, command, args)})
			return
		}
	}
	text, waiting, err := b.turn(m)
	if err != nil {
		text = "⚠️ Error:\n" + err.Error()
		b.logf("handleMessage error: %v", err)
	}
	if !waiting {
		b.deliverTo(m.reqID, m.conversationID, reply{text: text})
	}
}

// turn starts (or steers) the turn: a reply text when it answers at once,
// waiting when the turn's end answers.
func (b *Bot) turn(m inboundMessage) (string, bool, error) {
	conv := m.conversationID
	settings := b.settings()
	weixinDefault := get(settings, "weixin", "defaultModel")
	defaultModel := or(weixinDefault, get(settings, "chat", "defaultModel"))

	workspaceID := b.workspaceFor(conv)
	threadID, isNew, err := b.getOrCreateMapping(conv, conv, defaultModel, workspaceID)
	if err != nil {
		return "", false, err
	}
	if isNew {
		if err := b.updateThread(threadID, threadTitle(m.text, m.mediaTypes), nil); err != nil {
			return "", false, err
		}
	}
	// A desktop thread the chat follows by /continue keeps its own workspace.
	if db, err := b.db(); !isNew && workspaceID != nil && !(err == nil && channelcontinue.IsAttached(db, threadID)) {
		t, err := b.thread(threadID)
		if err != nil {
			return "", false, err
		}
		if t != nil && (!t.workspaceID.Valid || t.workspaceID.String != workspaceID) {
			if err := b.updateThread(threadID, nil, workspaceID); err != nil {
				return "", false, err
			}
		}
	}
	t, err := b.thread(threadID)
	if err != nil {
		return "", false, err
	}
	var threadModel any
	if t != nil && t.model.Valid {
		threadModel = t.model.String
	}
	model, _ := or(weixinDefault, threadModel, defaultModel).(string)
	if !jsonx.Truthy(or(weixinDefault, threadModel, defaultModel)) {
		return "No model configured. Please set a default model in Alma settings.", false, nil
	}
	if !b.wsIsOpen() {
		return "Connection to Alma is not available.", false, nil
	}
	isVoice := false
	for _, t := range m.mediaTypes {
		if t == "audio" {
			isVoice = true
		}
	}

	// Already generating: fold the message into the running turn, whose
	// reply covers both.
	b.mu.Lock()
	busy := b.gens[threadID] != nil
	b.mu.Unlock()
	if busy {
		return "", false, b.steer(threadID, conv, model, m, isVoice)
	}
	return "", true, b.generate(threadID, conv, model, m, isVoice)
}

// generate is generateAndWait: the generation is registered, then the
// generate_response goes out. A send that fails takes it back and answers
// the message with the error.
func (b *Bot) generate(threadID, conv, model string, m inboundMessage, isVoice bool) error {
	now := nowMS()
	g := &gen{threadID: threadID, conversationID: conv, reqID: m.reqID, isVoiceInput: isVoice, startedAt: now, lastActivity: now}
	b.mu.Lock()
	if prev := b.gens[threadID]; prev != nil {
		prev.stopTimers()
	}
	b.setGen(threadID, g)
	delete(b.steered, threadID)
	b.mu.Unlock()
	b.startWatchdog(g)

	parts, err := b.turnParts(m.reqID, m.text)
	if err == nil {
		payload := obj(
			"threadId", threadID,
			"model", model,
			"userMessage", obj("role", "user", "parts", parts),
			"ephemeralContext", ephemeralContext,
			"source", "weixin",
		)
		if b.s.cfg.ResolveGroupBot != nil {
			if botID, botModel, badge, ok := b.s.cfg.ResolveGroupBot(b.ctx, "weixin", conv, m.text); ok && botID != "" {
				payload.Set("botId", botID)
				if botModel != "" {
					payload.Set("model", botModel)
				}
				b.mu.Lock()
				g.botBadge = badge
				b.mu.Unlock()
			}
		}
		if bd, ok := b.binding(conv); ok {
			payload.Set("botId", bd.BotID)
			if bd.Model != "" {
				payload.Set("model", bd.Model)
			}
			b.mu.Lock()
			g.botBadge = ""
			b.mu.Unlock()
		}
		err = b.wsSend("generate_response", payload)
	}
	if err != nil {
		b.mu.Lock()
		if b.gens[threadID] == g {
			delete(b.gens, threadID)
		}
		b.mu.Unlock()
		g.stopTimers()
	}
	return err
}

// steer folds a message into the thread's running turn.
func (b *Bot) steer(threadID, conv, model string, m inboundMessage, isVoice bool) error {
	b.mu.Lock()
	if g := b.gens[threadID]; g != nil {
		g.lastActivity = nowMS()
		if isVoice {
			g.isVoiceInput = true
		}
	}
	b.steered[threadID] = steer{conversationID: conv, at: nowMS(), isVoiceInput: isVoice}
	b.mu.Unlock()
	parts, err := b.turnParts(m.reqID, m.text)
	if err == nil {
		err = b.wsSend("steer_generation", obj(
			"threadId", threadID,
			"model", model,
			"userMessage", obj("role", "user", "parts", parts),
			"source", "weixin",
		))
	}
	if err != nil {
		b.mu.Lock()
		delete(b.steered, threadID)
		b.mu.Unlock()
	}
	return err
}

// startWatchdog is checkIdle on a 15 s tick: a turn quiet for too long (5
// minutes, 15 after a tool call) stops holding the handler, which tells the
// user the answer follows; the reply still goes out when the turn ends. A
// detached turn is forgotten after 2 hours.
func (b *Bot) startWatchdog(g *gen) {
	stop := make(chan struct{})
	var once sync.Once
	b.mu.Lock()
	g.stopWatchdog = func() { once.Do(func() { close(stop) }) }
	b.mu.Unlock()
	go func() {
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
			if !b.checkIdle(g) {
				return
			}
		}
	}()
}

// checkIdle is one watchdog tick; false ends the watchdog.
func (b *Bot) checkIdle(g *gen) bool {
	b.mu.Lock()
	if b.gens[g.threadID] != g {
		b.mu.Unlock()
		return false
	}
	now := nowMS()
	if g.detached {
		if now-g.startedAt > detachedMaxMS {
			delete(b.gens, g.threadID)
			b.mu.Unlock()
			b.logf("Detached generation expired: %s", g.threadID)
			return false
		}
		b.mu.Unlock()
		return true
	}
	limit := int64(idleTimeoutMS)
	if g.hadToolCalls {
		limit = idleTimeoutToolMS
	}
	if now-g.lastActivity < limit {
		b.mu.Unlock()
		return true
	}
	g.detached = true
	b.mu.Unlock()
	b.logf("Generation idle, detaching; reply will be sent on completion: %s", g.threadID)
	b.deliverTo(g.reqID, g.conversationID, reply{text: stillWorking})
	return true
}

// --- commands ---

const help = "👋 Alma 在此！\n\n" +
	"发送任何消息，我会使用 AI 回复。\n\n" +
	"命令：\n" +
	"/new [标题] - 开始新对话\n" +
	"/threads - 列出你的对话\n" +
	"/thread <序号> - 切换到某个对话\n" +
	"/continue [序号] - 接着聊 Alma 桌面上的对话\n" +
	"/stop - 停止当前生成\n" +
	"/model [序号|模型] - 显示或切换当前模型"

// currentModel is settings.weixin.defaultModel || settings.chat.defaultModel.
func currentModel(settings *jsonx.Object) any {
	return or(get(settings, "weixin", "defaultModel"), get(settings, "chat", "defaultModel"))
}

// command is WeixinBridge.handleCommand: the reply's text ("" for none).
func (b *Bot) command(conv, command, args string) string {
	text, err := b.commandText(conv, command, args)
	if err != nil {
		b.logf("handleCommand error: %v", err)
		return "❌ 命令执行失败"
	}
	return text
}

func (b *Bot) threadTitleOr(threadID string) (string, error) {
	t, err := b.thread(threadID)
	if err != nil {
		return "", err
	}
	if t != nil && t.title.Valid && t.title.String != "" {
		return t.title.String, nil
	}
	return "Untitled", nil
}

func (b *Bot) commandText(conv, command, args string) (string, error) {
	// WeChat DMs only: the sender is both the chat and the user.
	userID := conv
	switch command {
	case "new", "thread", "continue":
		if bd, ok := b.binding(conv); ok {
			return chanbind.LockedReply(channelcontinue.ZH, bd.BotName), nil
		}
	}
	switch command {
	case "start", "help":
		return help, nil
	case "continue":
		db, err := b.db()
		if err != nil {
			return "", err
		}
		// A WeChat bot belongs to the account that scanned its code.
		return channelcontinue.Run(context.Background(), db, channelcontinue.ZH, platform, conv, userID, args, false, channelcontinue.Who{Owner: userID})
	case "new":
		title := args
		if title == "" {
			title = "New Chat"
		}
		parent, _, err := b.activeMapping(conv, userID)
		if err != nil {
			return "", err
		}
		var parentID any
		if parent != "" {
			parentID = parent
		}
		threadID, err := b.createThread(title, currentModel(b.settings()), b.workspaceFor(conv), parentID)
		if err != nil {
			return "", err
		}
		if err := b.setActiveThread(conv, userID, threadID); err != nil {
			return "", err
		}
		hint := ""
		if parent != "" {
			hint = "（继承自 " + jsSlice8(parent) + "…）"
		}
		return fmt.Sprintf("✅ 新对话已创建: \"%s\"%s", title, hint), nil
	case "threads":
		ms, err := b.userMappings(userID)
		if err != nil {
			return "", err
		}
		if len(ms) == 0 {
			return "还没有对话，直接发消息即可开始。", nil
		}
		lines := make([]string, len(ms))
		for i, m := range ms {
			title, err := b.threadTitleOr(m.threadID)
			if err != nil {
				return "", err
			}
			mark := ""
			if m.isActive {
				mark = " ✅"
			}
			lines[i] = fmt.Sprintf("%d. %s%s", i+1, title, mark)
		}
		return "📋 你的对话：\n\n" + strings.Join(lines, "\n") + "\n\n发送 /thread <序号> 切换。", nil
	case "thread":
		num, ok := jsParseInt(args)
		if !ok || num < 1 {
			return "用法：/thread <序号>\n发送 /threads 查看列表。", nil
		}
		ms, err := b.userMappings(userID)
		if err != nil {
			return "", err
		}
		if num > int64(len(ms)) {
			return fmt.Sprintf("没有第 %d 个对话，发送 /threads 查看列表。", num), nil
		}
		m := ms[num-1]
		if err := b.setActiveThread(conv, userID, m.threadID); err != nil {
			return "", err
		}
		title, err := b.threadTitleOr(m.threadID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ 已切换到: \"%s\"", title), nil
	case "stop":
		b.mu.Lock()
		var g *gen
		for _, x := range b.gens {
			if x.conversationID == conv && (g == nil || x.seq < g.seq) {
				g = x
			}
		}
		if g == nil {
			b.mu.Unlock()
			return "当前没有活跃的生成任务", nil
		}
		delete(b.gens, g.threadID)
		delete(b.steered, g.threadID)
		b.stoppedAt[g.threadID] = nowMS()
		detached := g.detached
		b.mu.Unlock()
		if b.wsIsOpen() {
			_ = b.wsSend("stop_generation", obj("threadId", g.threadID))
		}
		g.stopTimers()
		// The waiting handler ends quietly; this reply is the answer.
		if !detached {
			b.deliverTo(g.reqID, g.conversationID, reply{})
		}
		return "🛑 生成已停止", nil
	case "model":
		return b.modelCommand(conv, args)
	}
	return "", nil
}

var digitsRe = lazyre.New(`^\d+$`)

// modelCommand is handleModelCommand: /model lists the models, numbered
// (WeChat has no buttons); /model <n> or /model <provider:model> switches
// by writing weixin.defaultModel.
func (b *Bot) modelCommand(conv, args string) (string, error) {
	current := jsonx.ToString(currentModel(b.settings()))
	if !jsonx.Truthy(currentModel(b.settings())) {
		current = "未设置"
	}
	choices, err := b.goModelChoices()
	if errors.Is(err, errModelNode) {
		v, err := b.call("model-choices", nil)
		if err != nil {
			return "", err
		}
		choices = nil
		if arr, ok := get(v, "choices").([]any); ok {
			for _, c := range arr {
				choices = append(choices, str(c))
			}
		}
	} else if err != nil {
		return "", err
	}
	if args == "" {
		if len(choices) == 0 {
			return "🤖 当前模型: " + current + "\n\n没有可用的模型提供商。", nil
		}
		b.mu.Lock()
		b.modelChoices[conv] = choices
		b.mu.Unlock()
		lines := make([]string, len(choices))
		for i, c := range choices {
			mark := ""
			if c == current {
				mark = " ✅"
			}
			lines[i] = fmt.Sprintf("%d. %s%s", i+1, c, mark)
		}
		return "🤖 当前模型: " + current + "\n\n" + strings.Join(lines, "\n") + "\n\n发送 /model <序号> 切换。", nil
	}
	picked := ""
	if digitsRe.MatchString(args) {
		b.mu.Lock()
		list, ok := b.modelChoices[conv]
		b.mu.Unlock()
		if !ok {
			list = choices
		}
		if n, _ := jsParseInt(args); n >= 1 && n <= int64(len(list)) {
			picked = list[n-1]
		}
		if picked == "" {
			return "没有第 " + args + " 个模型，发送 /model 查看列表。", nil
		}
	} else {
		for _, c := range choices {
			if c == args {
				picked = c
				break
			}
		}
		if picked == "" {
			for _, c := range choices {
				if strings.HasSuffix(c, ":"+args) {
					picked = c
					break
				}
			}
		}
		if picked == "" {
			return "找不到模型 \"" + args + "\"，发送 /model 查看列表。", nil
		}
	}
	if err := b.goSetModel(picked); errors.Is(err, errModelNode) {
		if _, err := b.call("set-model", obj("model", picked)); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return "✅ 模型已切换为: " + picked, nil
}

// jsParseInt is parseInt(s, 10) as an integer: false for NaN.
func jsParseInt(s string) (int64, bool) {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		n = 1 << 62 // past any list
	}
	if neg {
		n = -n
	}
	return n, true
}

// jsSlice8 is s.slice(0, 8) on UTF-16 code units (ids are ASCII).
func jsSlice8(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
