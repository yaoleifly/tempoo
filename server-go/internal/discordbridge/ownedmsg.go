package discordbridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/cloudstt"
	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/memplatform"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/speechcfg"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// DiscordBot's message intake (discord-bot.ts handleMessage,
// handleMessageEdit, queueForDetection, interactionCreate) with the bot in
// Go: the gateway's messages become the bridge's onMessage / onCommand
// (handleMessage / handleCommand here), and the group's undirected ones
// wait for the classifier (checkShouldRespond).

const (
	detectionDebounce = 1500 * time.Millisecond
	skippedMax        = 20
	editMaxAge        = 24 * time.Hour
	discordEpochMS    = 1420070400000
)

type pendItem struct {
	senderName string
	text       string
	msg        *jsonx.Object
}

// intake is DiscordBot's answeredMessages, skippedMessages and
// pendingDetection (with their timers).
type intake struct {
	mu           sync.Mutex
	answered     *boundedSeen
	skippedOrder []string
	skipped      map[string][]*jsonx.Object
	pending      map[string][]pendItem
	timers       map[string]*time.Timer
	dms          map[string]dmAnswer // who may write directly (dmgate.go)
}

func newIntake() *intake {
	return &intake{
		answered: &boundedSeen{limit: 1000, set: map[string]bool{}},
		skipped:  map[string][]*jsonx.Object{},
		pending:  map[string][]pendItem{},
		timers:   map[string]*time.Timer{},
		dms:      map[string]dmAnswer{},
	}
}

// boundedSeen is BoundedSeenSet: past the limit, the newest half stays.
type boundedSeen struct {
	limit int
	order []string
	set   map[string]bool
}

func (s *boundedSeen) has(id string) bool { return s.set[id] }

func (s *boundedSeen) checkAndMark(id string) bool {
	if s.set[id] {
		return true
	}
	s.set[id] = true
	s.order = append(s.order, id)
	if len(s.order) > s.limit {
		s.order = append([]string(nil), s.order[len(s.order)-s.limit/2:]...)
		s.set = map[string]bool{}
		for _, x := range s.order {
			s.set[x] = true
		}
	}
	return false
}

func (in *intake) answeredMark(id string) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.answered.checkAndMark(id)
}

// pushSkipped is skippedMessages' push, the list kept to its last 20.
func (in *intake) pushSkipped(chatID string, m *jsonx.Object) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if _, ok := in.skipped[chatID]; !ok {
		in.skippedOrder = append(in.skippedOrder, chatID)
	}
	l := append(in.skipped[chatID], m)
	if len(l) > skippedMax {
		l = l[len(l)-skippedMax:]
	}
	in.skipped[chatID] = l
}

// clearSkipped is clearSkippedMessages.
func (in *intake) clearSkipped(chatID string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if _, ok := in.skipped[chatID]; !ok {
		return
	}
	delete(in.skipped, chatID)
	for i, id := range in.skippedOrder {
		if id == chatID {
			in.skippedOrder = append(in.skippedOrder[:i:i], in.skippedOrder[i+1:]...)
			break
		}
	}
}

func (in *intake) stopTimers() {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, t := range in.timers {
		t.Stop()
	}
	in.timers = map[string]*time.Timer{}
}

// groupStatus is DiscordBot.getGroupChatStatus.
func (b *Bot) groupStatus() []any {
	out := []any{}
	if b.ledger == nil || b.in == nil {
		return out
	}
	view := b.ledger.view("", false)
	now := float64(time.Now().UnixMilli())
	order := []string{}
	hist := map[string][]any{}
	for _, e := range view.Val("history").([]any) {
		p := e.([]any)
		id := p[0].(string)
		order = append(order, id)
		hist[id], _ = p[1].([]any)
	}
	last := map[string]any{}
	for _, e := range view.Val("lastBotReply").([]any) {
		p := e.([]any)
		last[p[0].(string)] = p[1]
	}
	b.in.mu.Lock()
	seen := map[string]bool{}
	for _, id := range order {
		seen[id] = true
	}
	for _, id := range b.in.skippedOrder {
		if !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	counts := map[string]int{}
	for id, l := range b.in.skipped {
		counts[id] = len(l)
	}
	b.in.mu.Unlock()
	for _, id := range order {
		h := hist[id]
		recent := h
		if len(recent) > 10 {
			recent = recent[len(recent)-10:]
		}
		var lastReply, sinceReply, sinceMsg any
		if v, ok := last[id]; ok && jsonx.Truthy(v) {
			lastReply = v
			sinceReply = floorMin(now - jsNum(v, true))
		}
		if len(h) > 0 {
			if o, ok := jsonx.AsObject(h[len(h)-1]); ok {
				if ts, present := o.Get("timestamp"); present && jsonx.Truthy(ts) {
					sinceMsg = floorMin(now - jsNum(ts, true))
				}
			}
		}
		out = append(out, obj(
			"chatId", id,
			"platform", "discord",
			"skippedCount", float64(counts[id]),
			"recentMessages", append([]any{}, recent...),
			"lastBotReply", lastReply,
			"minutesSinceLastBotReply", sinceReply,
			"minutesSinceLastMessage", sinceMsg,
		))
	}
	return out
}

func floorMin(ms float64) float64 { return math.Floor(ms / 60000) }

// --- the gateway's messages ---

// onMessage is client.on('messageCreate') → handleMessage (Owned dedups).
func (b *Bot) onMessage(m *jsonx.Object) {
	b.recoverGo("messageCreate", func() { b.intakeMessage(m) })
}

// onEdit is client.on('messageUpdate') → handleMessageEdit.
func (b *Bot) onEdit(old, cur *jsonx.Object) {
	go b.recoverGo("messageUpdate", func() {
		botID := b.own.BotID()
		if botID == "" {
			return
		}
		msg := cur
		if discord.MessagePartial(cur) {
			ctx, cancel := b.opCtx()
			m, err := b.own.FetchMessage(ctx, str(cur.Val("channel_id")), str(cur.Val("id")))
			cancel()
			if err != nil {
				return
			}
			msg = m
		}
		if str(get(msg, "author", "id")) == botID {
			return
		}
		id := str(msg.Val("id"))
		mentionedNow := b.own.Mentions(msg)
		mentionedBefore := false
		if old != nil && !discord.MessagePartial(old) {
			mentionedBefore = b.own.Mentions(old)
		}
		b.in.mu.Lock()
		handled := b.in.answered.has(id)
		b.in.mu.Unlock()
		if !mentionedNow || mentionedBefore || handled || time.Since(snowflakeTime(id)) >= editMaxAge {
			return
		}
		if b.in.answeredMark(id) {
			return
		}
		b.forgetMessage(str(msg.Val("channel_id")), id)
		b.intakeMessage(msg)
	})
}

// snowflakeTime is SnowflakeUtil.timestampFrom(id).
func snowflakeTime(id string) time.Time {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return time.UnixMilli(discordEpochMS)
	}
	return time.UnixMilli(int64(n>>22) + discordEpochMS)
}

// forgetMessage drops the pre-edit copy of a message.
func (b *Bot) forgetMessage(channelID, messageID string) {
	b.ledger.forget(channelID, messageID)
	b.in.mu.Lock()
	defer b.in.mu.Unlock()
	if l, ok := b.in.skipped[channelID]; ok {
		kept := []*jsonx.Object{}
		for _, m := range l {
			if v, _ := m.Val("messageId").(string); v != messageID {
				kept = append(kept, m)
			}
		}
		b.in.skipped[channelID] = kept
	}
	if l, ok := b.in.pending[channelID]; ok {
		kept := []pendItem{}
		for _, p := range l {
			if str(p.msg.Val("id")) != messageID {
				kept = append(kept, p)
			}
		}
		b.in.pending[channelID] = kept
	}
}

var (
	reImageExt = lazyre.New(`(?i)\.(jpg|jpeg|png|gif|webp|bmp)$`)
	reAudioExt = lazyre.New(`(?i)\.(ogg|mp3|wav|m4a|opus|flac|aac|weba)$`)
)

// jsExtname is path.extname.
func jsExtname(name string) string {
	base := name
	if i := strings.LastIndexAny(base, `/`); i >= 0 {
		base = base[i+1:]
	}
	i := strings.LastIndex(base, ".")
	if i <= 0 {
		return ""
	}
	if strings.Trim(base, ".") == "" {
		return ""
	}
	return base[i:]
}

// attachments is the msg.attachments loop: images and audio downloaded
// into the media folder (prefix discord_ or discord_ref_), other files as
// URL metadata.
func (b *Bot) attachments(m *jsonx.Object, channelID, prefix string, images, audio *[]string, files *[]any) {
	list, _ := m.Val("attachments").([]any)
	if len(list) == 0 {
		return
	}
	dir := mediaDir()
	_ = os.MkdirAll(dir, 0o755)
	for _, a := range list {
		name, _ := get(a, "filename").(string)
		u, _ := get(a, "url").(string)
		ctype, _ := get(a, "content_type").(string)
		base := name
		if base == "" {
			base = "file"
		}
		ext := jsExtname(base)
		if ext == "" {
			ext = ".bin"
		}
		isImage := reImageExt.MatchString(ext)
		isAudio := reAudioExt.MatchString(ext) || strings.HasPrefix(ctype, "audio/")
		if isImage || isAudio {
			data, ok := b.fetchAll(u)
			if !ok {
				continue
			}
			p := filepath.Join(dir, prefix+channelID+"_"+strconv.FormatInt(time.Now().UnixMilli(), 10)+ext)
			if os.WriteFile(p, data, 0o644) != nil {
				continue
			}
			if isImage {
				*images = append(*images, p)
			} else {
				*audio = append(*audio, p)
			}
			continue
		}
		f := obj("url", u, "name", name)
		if name == "" {
			f.Set("name", "file"+ext)
		}
		if ctype != "" {
			f.Set("contentType", ctype)
		}
		*files = append(*files, f)
	}
}

func mediaDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "alma", "groups", "media")
}

// fetchAll is networkFetch(url) + arrayBuffer(): any status.
func (b *Bot) fetchAll(u string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false
	}
	undiciDefaults(req)
	resp, err := b.fetchClient().Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return data, err == nil
}

// embedText is the text a webhook's embeds give the message.
func embedText(m *jsonx.Object, text string) string {
	embeds, _ := m.Val("embeds").([]any)
	if len(embeds) == 0 {
		return text
	}
	if jsonx.TrimJS(text) == "" {
		var parts []string
		for _, e := range embeds {
			var lines []string
			for _, k := range []string{"title", "description"} {
				if s, _ := get(e, k).(string); s != "" {
					lines = append(lines, s)
				}
			}
			fields, _ := get(e, "fields").([]any)
			for _, f := range fields {
				lines = append(lines, jsonx.ToString(get(f, "name"))+": "+jsonx.ToString(get(f, "value")))
			}
			if s := strings.Join(lines, "\n"); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
		return text
	}
	var sums []string
	for _, e := range embeds {
		var p []string
		for _, k := range []string{"title", "description"} {
			if s, _ := get(e, k).(string); s != "" {
				p = append(p, s)
			}
		}
		if s := strings.Join(p, ": "); s != "" {
			sums = append(sums, s)
		}
	}
	if sum := strings.Join(sums, "; "); sum != "" {
		text += " [embed: " + cut16(sum, 300) + "]"
	}
	return text
}

// senderName is msg.member?.displayName || msg.author.displayName ||
// msg.author.username.
func senderName(m *jsonx.Object) string {
	for _, v := range []any{get(m, "member", "nick"), get(m, "author", "global_name"), get(m, "author", "username")} {
		if s, _ := v.(string); s != "" {
			return s
		}
	}
	return ""
}

// displayName is User#displayName.
func displayName(u any) string {
	if s, _ := get(u, "global_name").(string); s != "" {
		return s
	}
	return str(get(u, "username"))
}

func hasAttachments(m *jsonx.Object) bool {
	l, _ := m.Val("attachments").([]any)
	for _, a := range l {
		name, _ := get(a, "filename").(string)
		if name == "" {
			name = "file"
		}
		ext := jsExtname(name)
		if ext == "" {
			ext = ".bin"
		}
		ctype, _ := get(a, "content_type").(string)
		if reImageExt.MatchString(ext) || reAudioExt.MatchString(ext) || strings.HasPrefix(ctype, "audio/") {
			return true
		}
	}
	return false
}

// intakeMessage is DiscordBot.handleMessage. Node's handler runs
// synchronously up to its first await (a download, the reply fetch); a
// message with neither is handled here in the gateway's order, the rest
// on its own.
func (b *Bot) intakeMessage(m *jsonx.Object) {
	botID := b.own.BotID()
	author, _ := jsonx.AsObject(m.Val("author"))
	if author == nil {
		return
	}
	userID := str(author.Val("id"))
	if userID == botID {
		return
	}
	channelID := str(m.Val("channel_id"))
	isGuild := b.own.IsGuild(m)
	if gid := str(m.Val("guild_id")); gid != "" {
		if len(b.oc.guilds) > 0 && !b.oc.guilds[gid] {
			return
		}
		if len(b.oc.channels) > 0 && !b.oc.channels[channelID] {
			return
		}
	}
	refID := str(get(m, "message_reference", "message_id"))
	if str(m.Val("guild_id")) == "" && b.dmChecked() {
		ok, known := b.dmKnown(userID)
		if !known {
			go b.recoverGo("messageCreate", func() {
				if b.dmAllowed(userID) {
					b.intakeRest(m, author, channelID, isGuild, refID)
				}
			})
			return
		}
		if !ok {
			return
		}
	}
	if hasAttachments(m) || refID != "" || b.starterPending(channelID) {
		go b.recoverGo("messageCreate", func() { b.intakeRest(m, author, channelID, isGuild, refID) })
		return
	}
	b.intakeRest(m, author, channelID, isGuild, refID)
}

func (b *Bot) intakeRest(m, author *jsonx.Object, channelID string, isGuild bool, refID string) {
	botID := b.own.BotID()
	userID := str(author.Val("id"))
	msgID := str(m.Val("id"))
	isBot := author.Val("bot") == true
	sender := senderName(m)
	username := str(author.Val("username"))
	content, _ := m.Val("content").(string)
	text := embedText(m, content)

	var images, audio []string
	var files []any
	b.attachments(m, channelID, "discord_", &images, &audio, &files)
	var transcriptions []string
	for _, p := range audio {
		if t := b.transcribe(p); t != "" {
			transcriptions = append(transcriptions, t)
		}
	}

	if isGuild {
		h := text
		if h == "" && len(transcriptions) > 0 {
			h = "[Voice message]: " + strings.Join(transcriptions, " ")
		}
		if h == "" {
			h = "[media]"
		}
		b.ledger.add(channelID, obj("from", sender, "text", cut16(h, 500), "isBot", isBot, "messageId", optStr(msgID), "username", optStr(username), "userId", optStr(userID)))
	}

	routing := text
	if len(transcriptions) > 0 {
		t := strings.Join(transcriptions, "\n")
		if routing != "" {
			routing += "\n\n[Voice message transcription]: " + t
		} else {
			routing = "[Voice message transcription]: " + t
		}
	}

	var ref *jsonx.Object
	fetchRef := func() *jsonx.Object {
		ctx, cancel := b.opCtx()
		defer cancel()
		r, err := b.own.FetchMessage(ctx, channelID, refID)
		if err != nil {
			return nil
		}
		return r
	}
	mentioned := b.own.Mentions(m)
	replyToBot := false
	if refID != "" {
		ref = fetchRef()
		replyToBot = ref != nil && botID != "" && str(get(ref, "author", "id")) == botID
	}
	mentionOnly := b.oc.ignoreNonMentions || b.oc.replyToMentions
	nameMentioned := !mentionOnly && !isBot && strings.Contains(strings.ToLower(routing), "alma")
	isCommand := strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/")
	customBotMatched := false
	if isGuild && !mentioned && !replyToBot && !nameMentioned && !isCommand && routing != "" && b.s.cfg.ResolveGroupBot != nil {
		if _, _, _, ok := b.s.cfg.ResolveGroupBot(b.ctx, "discord", channelID, routing); ok {
			customBotMatched = true
		}
	}

	if !isGuild || mentioned || replyToBot || nameMentioned || isCommand || customBotMatched {
		processed := text
		if botID != "" {
			processed = jsonx.TrimJS(regexp.MustCompile(`<@!?`+regexp.QuoteMeta(botID)+`>`).ReplaceAllString(processed, ""))
		}
		if refID != "" {
			// Node's second fetch: from the cache when the first one landed.
			r := ref
			if r == nil {
				r = fetchRef()
			}
			if r != nil {
				quoted := ""
				if c, ok := r.Val("content").(string); ok {
					quoted = cut16(c, 200)
				}
				if quoted != "" {
					who := displayName(r.Val("author")) + "'s"
					if str(get(r, "author", "id")) == botID {
						who = "your"
					}
					processed = `[Replying to ` + who + ` message: "` + quoted + `"] ` + processed
				}
				b.attachments(r, channelID, "discord_ref_", &images, &audio, &files)
			}
		}
		if isGuild {
			processed = b.withThreadStarter(channelID, processed, &images, &audio, &files)
		}
		if isGuild {
			tag := ""
			if username != "" {
				tag = " (@" + username + ")"
			}
			botTag := ""
			if isBot {
				botTag = " [BOT]"
			}
			processed = "[From: " + memplatform.SenderName(sender) + tag + " [id:" + userID + "] [msg:" + msgID + "]" + botTag + "] " + processed
		} else {
			processed = "[msg:" + msgID + "] " + processed
		}
		if isCommand {
			rest := jsonx.TrimJS(text)[1:] // text starts with ! or /
			cmd, args := rest, ""
			if i := strings.Index(rest, " "); i > 0 {
				cmd, args = rest[:i], jsonx.TrimJS(rest[i+1:])
			}
			go b.recoverGo("command", func() { b.handleCommand(channelID, userID, jsLowerD(cmd), args, isGuild) })
			return
		}
		if len(transcriptions) > 0 {
			t := strings.Join(transcriptions, "\n")
			if processed != "" {
				processed += "\n\n[Voice message transcription]: " + t
			} else {
				processed = "[Voice message transcription]: " + t
			}
		}
		avatar := discord.AvatarURL(author)
		b.in.answeredMark(msgID)
		in := inboundMessage{channelID: channelID, userID: userID, text: processed, username: username, userMessageID: msgID, isGuild: isGuild, avatarURL: avatar}
		if len(images) > 0 {
			in.imagePaths = stringsAny(images)
		}
		if len(files) > 0 {
			in.filePaths = files
		}
		go b.recoverGo("message", func() { b.handleMessage(in) })
		return
	}
	if !isGuild {
		return
	}
	if mentionOnly && len(transcriptions) == 0 {
		t := routing
		if t == "" {
			t = "[media]"
		}
		b.in.pushSkipped(channelID, obj("from", sender, "text", t, "isBot", isBot, "timestamp", float64(time.Now().UnixMilli()), "messageId", optStr(msgID), "username", optStr(username), "userId", optStr(userID)))
		return
	}
	b.queueForDetection(channelID, sender, routing, m)
}

func jsLowerD(s string) string { return strings.ToLower(s) }

func stringsAny(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// queueForDetection is DiscordBot.queueForDetection.
func (b *Bot) queueForDetection(channelID, sender, text string, m *jsonx.Object) {
	if jsonx.TrimJS(text) == "" {
		return
	}
	b.in.mu.Lock()
	defer b.in.mu.Unlock()
	b.in.pending[channelID] = append(b.in.pending[channelID], pendItem{senderName: sender, text: text, msg: m})
	if t := b.in.timers[channelID]; t != nil {
		t.Stop()
	}
	b.in.timers[channelID] = time.AfterFunc(detectionDebounce, func() {
		b.recoverGo("detection", func() { b.detect(channelID) })
	})
}

func (b *Bot) detect(channelID string) {
	if b.ctx.Err() != nil {
		return
	}
	b.in.mu.Lock()
	batch := b.in.pending[channelID]
	delete(b.in.pending, channelID)
	b.in.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	lines := make([]string, len(batch))
	for i, p := range batch {
		lines[i] = p.senderName + ": " + p.text
	}
	combined := strings.Join(lines, "\n")
	history := b.ledger.recent(channelID, 1<<30)
	last := batch[len(batch)-1]
	if !b.shouldRespond(channelID, last.senderName, combined, history) {
		for _, p := range batch {
			b.in.pushSkipped(channelID, obj("from", p.senderName, "text", p.text, "isBot", false, "timestamp", float64(time.Now().UnixMilli())))
		}
		return
	}
	for i, p := range batch {
		a := p.msg.Val("author")
		tag := ""
		if u := str(get(a, "username")); u != "" {
			tag = " (@" + u + ")"
		}
		botTag := ""
		if get(a, "bot") == true {
			botTag = " [BOT]"
		}
		lines[i] = "[From: " + memplatform.SenderName(p.senderName) + tag + " [id:" + str(get(a, "id")) + "] [msg:" + str(p.msg.Val("id")) + "]" + botTag + "] " + p.text
	}
	author, _ := jsonx.AsObject(last.msg.Val("author"))
	avatar := ""
	if author != nil {
		avatar = discord.AvatarURL(author)
	}
	for _, p := range batch {
		b.in.answeredMark(str(p.msg.Val("id")))
	}
	b.handleMessage(inboundMessage{
		channelID: channelID, userID: str(get(author, "id")), text: strings.Join(lines, "\n"),
		username: str(get(author, "username")), userMessageID: str(last.msg.Val("id")),
		isGuild: b.own.IsGuild(last.msg), avatarURL: avatar,
	})
}

// shouldRespondSystem is checkShouldRespond's instructions, verbatim.
const shouldRespondSystem = `You are a classifier that determines if an AI assistant named "Alma" should respond to a group chat message. Alma is a friendly AI participant. She should respond when: someone is asking a question she can help with, someone mentions a topic she has expertise in, the conversation is stalling and she can add value, or the message is clearly seeking engagement. She should NOT respond to: casual banter between humans, messages that are part of an ongoing human-to-human conversation, trivial reactions. Reply with ONLY "yes" or "no".`

// shouldRespond is DiscordBridge.checkShouldRespond: the tool model's
// yes/no. A model Go cannot build (a plugin provider) is asked in Node.
func (b *Bot) shouldRespond(channelID, sender, text string, history []*jsonx.Object) bool {
	if len(history) > 15 {
		history = history[len(history)-15:]
	}
	var hl []string
	for _, m := range history {
		ts, _ := m.Val("timestamp").(float64)
		hl = append(hl, "["+localHM(ts)+"] "+jsonx.ToString(m.Val("from"))+": "+cut16(jsonx.ToString(m.Val("text")), 150))
	}
	prompt := "Recent chat history:\n" + strings.Join(hl, "\n") + "\n\nNew message from " + sender + ": " + text + "\n\nShould Alma respond?"
	node := func() bool {
		hist := make([]any, len(history))
		for i, m := range history {
			hist[i] = m
		}
		v, err := b.call("should-respond", obj("channelId", channelID, "senderName", sender, "text", text, "history", hist))
		if err != nil {
			b.s.cfg.Logf("[DiscordBot] Detection error: %s", err.Error())
			return false
		}
		return v == true
	}
	gen, db := b.s.cfg.Gen, b.s.cfg.DB
	if gen == nil || db == nil || db() == nil {
		return node()
	}
	res, err := toolmodel.Resolve(db(), false)
	if err != nil {
		return node()
	}
	var model string
	switch m := res.Val("model").(type) {
	case string:
		model = m
	case nil:
	default:
		return node()
	}
	if model == "" {
		return false
	}
	pid, mid, ok := embeddings.ParseModelString(model)
	if !ok {
		return false
	}
	lm, err := gen.Model(b.ctx, pid, mid, toolgen.Usage{})
	if err != nil {
		return node()
	}
	if lm == nil {
		return false
	}
	maxOut := 20
	raw, ok, err := gen.TextMax(b.ctx, pid, mid, shouldRespondSystem, prompt, &maxOut, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		return node()
	}
	if err != nil {
		b.logf("checkShouldRespond error: %v", err)
		return false
	}
	return ok && strings.HasPrefix(strings.ToLower(jsonx.TrimJS(raw)), "yes")
}

// --- voice ---

const whisperURL = "https://api.openai.com/v1/audio/transcriptions"

// openAIKey is getOpenAIApiKey: of the enabled OpenAI providers (newest
// first) with a real key, the one without a base URL, else the first.
func (b *Bot) openAIKey() string {
	db, err := b.db()
	if err != nil {
		return ""
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	rows, err := providers.AllRows(ctx, db)
	if err != nil {
		return ""
	}
	first := ""
	for _, p := range rows {
		key, _ := p.Val("apiKey").(string)
		key = providers.PrimaryAPIKey(key)
		if !jsonx.Truthy(p.Val("enabled")) || p.Val("type") != "openai" || key == "" || key == "dummy" {
			continue
		}
		if !jsonx.Truthy(p.Val("baseURL")) {
			return key
		}
		if first == "" {
			first = key
		}
	}
	return first
}

// transcribe is handleMessage's whisper step: OpenAI's whisper-1, else
// the local whisper CLI ("" when both fail).
func (b *Bot) transcribe(path string) string {
	// The cloud speech provider picked in Settings → Speech Input comes
	// first, in Go unless this port does not run it.
	if speechcfg.CloudSTT(b.settings()) != "" {
		var out any
		err := cloudstt.ErrDefer
		if b.s.cfg.STT != nil {
			ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
			var r *cloudstt.Result
			r, err = b.s.cfg.STT.TranscribeFile(ctx, path)
			cancel()
			if r != nil {
				out = r.JSON()
			}
		}
		if errors.Is(err, cloudstt.ErrDefer) {
			out, err = b.call("transcribe-cloud", obj("path", path))
		}
		if err != nil {
			b.s.cfg.Logf("[DiscordBot] Speech provider failed for %s: %v", path, err)
		} else if o, ok := out.(*jsonx.Object); ok {
			if t, _ := o.Val("text").(string); jsonx.TrimJS(t) != "" {
				return jsonx.TrimJS(t)
			}
		}
	}
	if key := b.openAIKey(); key != "" {
		if data, err := os.ReadFile(path); err == nil {
			var buf bytes.Buffer
			w := multipart.NewWriter(&buf)
			part, _ := w.CreateFormFile("file", filepath.Base(path))
			_, _ = part.Write(data)
			_ = w.WriteField("model", "whisper-1")
			_ = w.WriteField("language", "zh")
			_ = w.Close()
			ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
			res, err := providers.NetForward(ctx, b.s.cfg.DB, "POST", whisperURL, []providers.Header{{Name: "Authorization", Value: "Bearer " + key}, {Name: "Content-Type", Value: w.FormDataContentType()}}, buf.Bytes())
			cancel()
			if err == nil && res.Status >= 200 && res.Status < 300 {
				if v, err := jsonx.Parse(res.Body); err == nil {
					if t, _ := get(v, "text").(string); jsonx.TrimJS(t) != "" {
						return jsonx.TrimJS(t)
					}
				}
			}
		}
	}
	tmp := os.TempDir()
	ctx, cancel := context.WithTimeout(b.ctx, 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "whisper", path, "--model", "turbo", "--language", "zh", "--output_format", "txt", "--output_dir", tmp)
	if err := cmd.Run(); err != nil {
		b.s.cfg.Logf("[DiscordBot] Whisper transcription failed for %s: %v", path, err)
		return ""
	}
	base := filepath.Base(path)
	strip := func(s string) string {
		if i := strings.LastIndex(s, "."); i >= 0 && !strings.ContainsAny(s[i:], `/\`) {
			return s[:i] + ".txt"
		}
		return s
	}
	for _, p := range []string{filepath.Join(tmp, strip(base)), strip(path)} {
		if data, err := os.ReadFile(p); err == nil {
			return jsonx.TrimJS(string(data))
		}
	}
	return ""
}

// --- components ---

// onInteraction is client.on('interactionCreate'): a button or a string
// select goes to handleComponentInteraction (Node's model picker, G21c),
// and its answer updates the message (else a deferUpdate).
func (b *Bot) onInteraction(d *jsonx.Object) {
	if get(d, "type") != float64(3) {
		return
	}
	ct := get(d, "data", "component_type")
	if ct != float64(2) && ct != float64(3) {
		return
	}
	go b.recoverGo("interactionCreate", func() {
		id, token := str(d.Val("id")), str(d.Val("token"))
		userID := str(get(d, "member", "user", "id"))
		if userID == "" {
			userID = str(get(d, "user", "id"))
		}
		if str(d.Val("guild_id")) == "" && !b.dmAllowed(userID) {
			return
		}
		action := str(get(d, "data", "custom_id"))
		if ct == float64(3) {
			if vs, _ := get(d, "data", "values").([]any); len(vs) > 0 {
				if v, _ := vs[0].(string); v != "" {
					action = v
				}
			}
		}
		ctx, cancel := b.opCtx()
		defer cancel()
		var v any
		local, err := b.component(action)
		switch {
		case errors.Is(err, errPickerNode):
			v, err = b.call("component", obj("channelId", str(d.Val("channel_id")), "userId", userID, "actionId", action))
		case local != nil:
			v = local
		}
		if err != nil {
			b.s.cfg.Logf("[DiscordBot] interactionCreate error: %s", err.Error())
			_ = b.own.InteractionCallback(ctx, id, token, nil)
			return
		}
		r, ok := jsonx.AsObject(v)
		if !ok {
			_ = b.own.InteractionCallback(ctx, id, token, nil)
			return
		}
		if err := b.own.InteractionCallback(ctx, id, token, discord.UpdateBody(jsonx.ToString(r.Val("content")), r.Val("components"))); err != nil {
			b.s.cfg.Logf("[DiscordBot] interactionCreate error: %s", err.Error())
			_ = b.own.InteractionCallback(ctx, id, token, nil)
		}
	})
}
