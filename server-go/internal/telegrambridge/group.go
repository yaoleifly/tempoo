package telegrambridge

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// G39b: the group branch of TelegramBot.handleUpdate for Go's own bot
// (owned.go): the bot joining a group, the ignore list, the group's
// metadata and history, its media for the history, link summaries,
// emotion and passive reactions, member profiles and avatars, the owner's
// mentions, the detection queue, and the turn of a message addressed to
// the bot. Node keeps, and is started for:
//
//	goTranscribeGroupVoice  a group voice note's transcription with a local whisper model (groupvoice.go)
//	goDecideWithImages      a detection batch with photos (detect.go)
//	media-fallback          media Go cannot fetch (an unported transport)
//
// A group message with media while group media is Node's
// (ALMA_NODE_TG_GROUP_MEDIA=1) goes whole to Node's handleUpdate, as before.

var groupKnownCommands = map[string]bool{"start": true, "help": true, "new": true, "list": true, "switch": true, "status": true, "settings": true, "continue": true}

// groupInGo: the group branch runs here only while every piece it writes
// to is Go's (the ledger, the group metadata, the detection queue and the
// reactions); else the whole update goes to Node's handleUpdate.
func (b *Bot) groupInGo() bool {
	return b.groups != nil && b.s.ledger() != nil && b.s.sentimentInGo()
}

// groupMessage is handleUpdate for a group or supergroup message.
func (b *Bot) groupMessage(ctx context.Context, u, msg any) {
	if hasMedia(msg) && !b.s.groupMediaInGo() {
		b.toNode(u)
		return
	}
	from := get(msg, "from")
	userID := num(get(from, "id"))
	chatID := num(get(msg, "chat", "id"))
	if userID == 0 || chatID == 0 {
		return
	}
	chatType := str(get(msg, "chat", "type"))
	username := str(get(from, "username"))
	fromBot := jsTruthy(get(from, "is_bot"))
	messageID := num(get(msg, "message_id"))
	topicID := num(get(msg, "message_thread_id"))
	b.logf("Update received: chat=%d type=%s from=%s", chatID, chatType, str(get(from, "first_name")))
	if topicID != 0 && b.groups != nil {
		b.groups.op(obj("call", "topic", "chatId", float64(chatID), "topicId", float64(topicID)))
	}
	title := str(get(msg, "chat", "title"))
	if title == "" {
		title = "Group " + strconv.FormatInt(chatID, 10)
	}
	if home, err := os.UserHomeDir(); err == nil {
		_ = os.MkdirAll(filepath.Join(home, ".config", "alma", "groups", "media"), 0o755)
	}

	b.mu.Lock()
	botID := b.det.botID
	botUsername := b.det.botUsername
	b.mu.Unlock()

	// The bot was just added to this group.
	if jsTruthy(botID) {
		if members, ok := get(msg, "new_chat_members").([]any); ok {
			added := false
			for _, m := range members {
				if f, ok := get(m, "id").(float64); ok && f == jsNum(botID, true) {
					added = true
				}
			}
			if added {
				b.logf("Bot added to group: %s (%d)", str(get(msg, "chat", "title")), chatID)
				b.updateGroupMeta(chatID, title, chatType)
				inviter := or2(str(get(from, "first_name")), or2(username, "someone"))
				b.addHistory(chatID, "System", "[Alma was just added to this group by "+inviter+". Alma should greet the group and ask what they were discussing to get context.]", false, nil, nil, nil, nil)
				inviterName := or2(str(get(from, "first_name")), or2(username, strconv.FormatInt(userID, 10)))
				text := "[System: You were just invited to this group \"" + jsUndef(get(msg, "chat", "title")) + "\" (chatId: " + strconv.FormatInt(chatID, 10) + ") by " + inviterName +
					". FIRST, run `alma group context " + strconv.FormatInt(chatID, 10) + "` to get group info (description, pinned messages, admins, member list, and any recent chat logs). Use this to understand what the group is about. Then greet the group naturally — show you understand the vibe. If there's an ongoing conversation, comment on it or ask to catch up. Be casual, like a friend walking into a room.]"
				m := inboundMessage{chatID: chatID, userID: userID, text: text, username: username, messageID: messageID, topicID: topicID}
				b.deliver(m)
				return
			}
		}
	}

	ownerID := b.ownerTelegramID()
	fromOwner := ownerID != "" && strconv.FormatInt(userID, 10) == ownerID
	if fromOwner && username != "" {
		if l := b.s.ledger(); l != nil {
			l.op(obj("call", "owner", "username", username))
		}
	}

	senderName := or2(str(get(from, "first_name")), or2(username, strconv.FormatInt(userID, 10)))
	rawText := str(get(msg, "text"))
	if rawText == "" {
		rawText = str(get(msg, "caption"))
	}
	if isUserIgnored(strconv.FormatInt(userID, 10)) {
		b.logf("Ignoring user %d in group %d", userID, chatID)
		b.updateGroupMeta(chatID, title, chatType)
		b.addHistory(chatID, senderName, or2(rawText, "[media]"), false, nilIfEmpty(username), fromBot, float64(userID), optF(messageID))
		return
	}

	text := rawText
	isReplyToBot := jsTruthy(botID) && get(msg, "reply_to_message", "from", "id") == botID
	isMentioned := botUsername != "" && strings.Contains(jsLower(text), "@"+jsLower(botUsername))
	isNameMentioned := strings.Contains(jsLower(text), "alma")
	isCommand := false
	if strings.HasPrefix(text, "/") {
		first := text // text.split(/\s/)[0]
		if i := strings.IndexFunc(text, isJSSpace); i >= 0 {
			first = text[:i]
		}
		if strings.Contains(first, "@") {
			isCommand = botUsername != "" && strings.Contains(jsLower(first), "@"+jsLower(botUsername))
		} else {
			isCommand = groupKnownCommands[jsLower(strings.TrimPrefix(first, "/"))]
		}
	}

	// The media, downloaded for the history (groupmedia.go); media Go
	// cannot fetch sends the whole update to Node's handleUpdate (nothing
	// above has a side effect it would repeat but the metadata's own).
	mediaInfo, audioPath := "", ""
	if hasMedia(msg) {
		r, ok := b.groupMedia(obj("msg", msg, "token", b.own.token)).(*jsonx.Object)
		if !ok {
			b.toNode(u)
			return
		}
		mediaInfo = str(r.Val("info"))
		audioPath, _ = r.Val("audioPath").(string)
	}
	b.updateGroupMeta(chatID, title, chatType)
	if audioPath != "" {
		go b.groupVoice(chatID, audioPath, senderName, messageID)
	}
	b.addHistory(chatID, senderName, or2(text, "[media]")+mediaInfo, false, nilIfEmpty(username), fromBot, float64(userID), optF(messageID))
	if text != "" {
		go b.linkSummaries(chatID, text)
	}
	b.queueEmotion(chatID)
	if text != "" && !fromBot && messageID != 0 {
		go b.passive(obj("chatId", float64(chatID), "messageId", float64(messageID), "senderName", senderName, "text", text, "messageDate", get(msg, "date")))
	}
	uname := or2(username, senderName)
	go b.ensureUserProfile(userID, senderName, username)
	go b.cacheUserAvatar(userID, uname)
	go b.enrichUserProfile(chatID, userID)

	customBotMatched := false
	if !isReplyToBot && !isMentioned && !isNameMentioned && !isCommand && text != "" && b.s.cfg.ResolveGroupBot != nil {
		if _, _, _, ok := b.s.cfg.ResolveGroupBot(ctx, "telegram", strconv.FormatInt(chatID, 10), text); ok {
			customBotMatched = true
		}
	}
	if !isReplyToBot && !isMentioned && !isNameMentioned && !isCommand && !customBotMatched {
		if !fromOwner && !fromBot && ownerID != "" && text != "" {
			replyToOwner := jsonx.ToString(get(msg, "reply_to_message", "from", "id")) == ownerID && get(msg, "reply_to_message", "from", "id") != nil
			ownerUsername := ""
			if !replyToOwner {
				if l := b.s.ledger(); l != nil {
					ownerUsername = str(get(l.op(obj("call", "view", "chatId", float64(chatID))), "ownerUsername"))
				}
			}
			ou := nonWord.ReplaceAllString(ownerUsername, "")
			mentionsOwner := ou != "" && regexp.MustCompile(`(?i)(^|\W)@`+regexp.QuoteMeta(ou)+`(\W|$)`).MatchString(text)
			if replyToOwner || mentionsOwner {
				reason := "owner_mention"
				if replyToOwner {
					reason = "owner_reply"
				}
				b.external(ExternalMsg{Reason: reason, ChatID: chatID, ChatTitle: str(get(msg, "chat", "title")), IsGroup: true,
					FromID: userID, FromName: senderName, FromUsername: username, Text: text, MessageID: messageID})
			}
		}
		detectionText := text
		switch {
		case detectionText != "":
		case jsTruthy(get(msg, "photo")):
			detectionText = "[sent a photo]"
		case jsTruthy(get(msg, "video")) || jsTruthy(get(msg, "video_note")):
			detectionText = "[sent a video]"
		case jsTruthy(get(msg, "document")):
			detectionText = "[sent a file: " + or2(str(get(msg, "document", "file_name")), "document") + "]"
		case jsTruthy(get(msg, "sticker")):
			detectionText = "[sent a sticker]"
		case jsTruthy(get(msg, "voice")) || jsTruthy(get(msg, "audio")):
			detectionText = "[sent a voice message]"
		}
		b.queueDetection(obj("chatId", float64(chatID), "senderName", senderName, "text", detectionText, "msg", msg, "botId", botID, "botUsername", botUsername))
		return
	}

	b.addressed(ctx, msg, true)
}

var nonWord = lazyre.New(`\W`)

// jsUndef is `${v}` for a value that may be missing.
func jsUndef(v any) string {
	if v == nil {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// isJSSpace is a character of JavaScript's \s.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// addHistory is addToGroupHistory while the group ledger is Go's: the
// ledger's add, then the member and the log line. nil values are
// undefined (left out).
func (b *Bot) addHistory(chatID int64, from, text string, isBot bool, username, isBotUser, userID, messageID any) {
	body := obj("call", "add", "chatId", float64(chatID), "from", from, "text", text, "isBot", isBot)
	for _, kv := range []struct {
		k string
		v any
	}{{"messageId", messageID}, {"username", username}, {"isBotUser", isBotUser}, {"userId", userID}} {
		if kv.v != nil {
			body.Set(kv.k, kv.v)
		}
	}
	body.Set("timestamp", float64(nowMS()))
	if l := b.s.ledger(); l != nil {
		l.op(body)
	}
	if b.groups != nil {
		b.groupAdded(body)
	}
}

// updateGroupMeta is TelegramBot.updateGroupMeta: the title and type, and
// the admins' profiles once a session per group.
func (b *Bot) updateGroupMeta(chatID int64, title, chatType string) {
	if b.groups != nil {
		b.groups.op(obj("call", "meta", "chatId", float64(chatID), "title", title, "type", chatType))
	}
	b.mu.Lock()
	if b.own.profiled == nil {
		b.own.profiled = map[int64]bool{}
	}
	done := b.own.profiled[chatID]
	b.own.profiled[chatID] = true
	b.mu.Unlock()
	if !done {
		go b.autoProfileGroupMembers(chatID)
	}
}

func (b *Bot) ownAPI(method string, body *jsonx.Object) any {
	if b.s.cfg.API == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	v, err := b.s.cfg.API(ctx, b.own.token, method, jsonx.Marshal(body))
	if err != nil {
		b.logf("%s failed: %v", method, err)
		return nil
	}
	return v
}

// autoProfileGroupMembers fetches the admins and makes sure each has a
// profile (and an avatar).
func (b *Bot) autoProfileGroupMembers(chatID int64) {
	v := b.ownAPI("getChatAdministrators", obj("chat_id", chatID))
	admins, ok := get(v, "result").([]any)
	if !jsTruthy(get(v, "ok")) || !ok {
		return
	}
	b.mu.Lock()
	botID := b.det.botID
	b.mu.Unlock()
	for _, a := range admins {
		user := get(a, "user")
		isBot := jsTruthy(get(user, "is_bot"))
		if isBot && get(user, "id") == botID {
			continue
		}
		uid := num(get(user, "id"))
		username := str(get(user, "username"))
		name := or2(str(get(user, "first_name")), or2(username, jsonx.ToString(get(user, "id"))))
		if b.groups != nil {
			b.groups.op(obj("call", "member", "chatId", float64(chatID), "name", name, "username", get(user, "username"), "isBot", isBot))
		}
		go b.ensureUserProfile(uid, name, username)
		if username != "" {
			go b.cacheUserAvatar(uid, username)
		}
	}
	b.logf("Auto-profiled %d admins for group %d", len(admins), chatID)
	if b.groups != nil {
		b.groups.op(obj("call", "readme"))
	}
}

// isUserIgnored is TelegramBot.isUserIgnored: ~/.config/alma/ignore.json.
func isUserIgnored(userID string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "alma", "ignore.json"))
	if err != nil {
		return false
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return false
	}
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, e := range list {
		if jsonx.ToString(get(e, "userId")) != userID {
			continue
		}
		if until := get(e, "until"); jsTruthy(until) {
			if t, ok := jsDate(until); ok && t.Before(time.Now()) {
				return false
			}
		}
		return true
	}
	return false
}

// jsDate is new Date(v) for the strings and numbers ignore.json holds.
func jsDate(v any) (time.Time, bool) {
	switch x := v.(type) {
	case float64:
		return time.UnixMilli(int64(x)), true
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, x); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// --- profiles (~/.config/alma/people) ---

// profileSlug is TelegramBot's safeName: the first @ dropped, lowercased,
// and each UTF-16 unit outside [a-z0-9_-] an underscore.
func profileSlug(name string) string {
	name = jsLower(strings.Replace(name, "@", "", 1))
	var sb strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			sb.WriteRune(r)
			continue
		}
		sb.WriteString(strings.Repeat("_", len(utf16.Encode([]rune{r}))))
	}
	return sb.String()
}

func peopleDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "alma", "people")
}

// findProfile is the case-insensitive lookup: dir/slug.md, else a file
// whose lowercased name is one of names.
func findProfile(dir, slug string, names ...string) string {
	p := filepath.Join(dir, slug+".md")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		l := jsLower(e.Name())
		for _, n := range names {
			if l == n {
				return filepath.Join(dir, e.Name())
			}
		}
	}
	return p
}

func (b *Bot) ensureUserProfile(userID int64, displayName, username string) {
	dir := peopleDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	slug := profileSlug(or2(username, displayName))
	p := findProfile(dir, slug, slug+".md", jsLower(displayName)+".md")
	existing, err := os.ReadFile(p)
	if err != nil {
		lines := nonEmpty(
			"---",
			"telegram_id: "+strconv.FormatInt(userID, 10),
			ifStr(username != "", `username: "@`+username+`"`),
			`display_name: "`+displayName+`"`,
			`avatar: "`+filepath.Join(dir, slug+".avatar.telegram.jpg")+`"`,
			`first_seen: "`+time.Now().UTC().Format("2006-01-02")+`"`,
			"---",
			"# "+displayName,
			"(Profile not yet filled — observe this person and update with personality, preferences, interests)",
		)
		if os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644) == nil {
			b.logf("Created profile for %s (telegram_id: %d)", slug, userID)
		}
		return
	}
	s := string(existing)
	switch {
	case !strings.Contains(s, "telegram_id:"):
		fm := strings.Join(nonEmpty(
			"---",
			"telegram_id: "+strconv.FormatInt(userID, 10),
			ifStr(username != "", `username: "@`+username+`"`),
			`display_name: "`+displayName+`"`,
			`first_seen: "unknown"`,
			"---",
		), "\n")
		if os.WriteFile(p, []byte(fm+s), 0o644) == nil {
			b.logf("Added telegram_id to existing profile: %s", slug)
		}
	case username != "" && !strings.Contains(s, "username:"):
		if u := strings.Replace(s, "---\n", "---\nusername: \"@"+username+"\"\n", 1); u != s {
			_ = os.WriteFile(p, []byte(u), 0o644)
		}
	}
}

func ifStr(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

// enrichUserProfile is TelegramBot.enrichUserProfile: getChatMember, the
// member in the group's metadata, and the status in the profile.
func (b *Bot) enrichUserProfile(chatID, userID int64) {
	v := b.ownAPI("getChatMember", obj("chat_id", chatID, "user_id", userID))
	member := get(v, "result")
	if !jsTruthy(get(v, "ok")) || !jsTruthy(member) {
		return
	}
	user := get(member, "user")
	username := str(get(user, "username"))
	name := or2(str(get(user, "first_name")), or2(username, jsonx.ToString(get(user, "id"))))
	if b.groups != nil {
		b.groups.op(obj("call", "member", "chatId", float64(chatID), "name", name, "username", get(user, "username"), "isBot", jsTruthy(get(user, "is_bot")), "userId", get(user, "id")))
	}
	dir := peopleDir()
	slug := profileSlug(or2(username, name))
	p := findProfile(dir, slug, slug+".md")
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	s := string(data)
	if strings.Contains(s, "status:") {
		return
	}
	add := "---\nstatus: \"" + jsonx.ToString(get(member, "status")) + "\"\n"
	if ct := get(member, "custom_title"); jsTruthy(ct) {
		add += "custom_title: \"" + jsonx.ToString(ct) + "\"\n"
	}
	_ = os.WriteFile(p, []byte(strings.Replace(s, "---\n", add, 1)), 0o644)
}

// cacheUserAvatar is TelegramBot.cacheUserAvatar: the profile photo at
// people/<slug>.avatar.telegram.jpg, at most once a day.
func (b *Bot) cacheUserAvatar(userID int64, name string) {
	dir := peopleDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	p := filepath.Join(dir, profileSlug(name)+".avatar.telegram.jpg")
	if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < 24*time.Hour {
		return
	}
	v := b.ownAPI("getUserProfilePhotos", obj("user_id", userID, "limit", 1))
	photos, _ := get(v, "result", "photos").([]any)
	if !jsTruthy(get(v, "ok")) || len(photos) == 0 {
		return
	}
	sizes, _ := photos[0].([]any)
	if len(sizes) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, time.Minute)
	defer cancel()
	u, err := b.fileURL(ctx, b.own.token, str(get(sizes[len(sizes)-1], "file_id")))
	if err != nil || u == "" {
		return
	}
	res, err := providers.NetForward(ctx, b.s.cfg.DB, "GET", authbase.URL(u), nil, nil)
	if err != nil || !res.OK() {
		return
	}
	if os.WriteFile(p, res.Body, 0o644) == nil {
		b.logf("Cached avatar for %s at %s", name, p)
	}
}

// --- link summaries (extractAndInjectLinkContent) ---

var (
	linkURLRe   = lazyre.New(`(?i)https?://[^\s<>)"']+`)
	linkMediaRe = lazyre.New(`(?i)\.(jpg|jpeg|png|gif|webp|mp4|mov|avi|pdf)$`)
	linkTitleRe = lazyre.New(`(?i)<title[^>]*>([^<]+)</title>`)
	linkBodyRe  = lazyre.New(`(?is)<body[^>]*>(.*?)</body>`)
	linkStrip   = []*lazyre.Regexp{
		lazyre.New(`(?is)<script[^>]*>.*?</script>`),
		lazyre.New(`(?is)<style[^>]*>.*?</style>`),
		lazyre.New(`(?is)<nav[^>]*>.*?</nav>`),
		lazyre.New(`(?is)<footer[^>]*>.*?</footer>`),
		lazyre.New(`(?is)<header[^>]*>.*?</header>`),
	}
	linkTagRe    = lazyre.New(`<[^>]+>`)
	linkEntityRe = lazyre.New(`(?i)&[a-z]+;`)
)

// jsWS collapses runs of JavaScript's \s to one space and trims them.
func jsWS(s string) string {
	return strings.Join(strings.FieldsFunc(s, isJSSpace), " ")
}

// linkSummaries is extractAndInjectLinkContent: up to two links of the
// message, each fetched once in 10 minutes, summarized by the tool model
// (else its title and first words) into the group's history.
func (b *Bot) linkSummaries(chatID int64, text string) {
	urls := linkURLRe.FindAllString(text, -1)
	if len(urls) > 2 {
		urls = urls[:2]
	}
	for _, url := range urls {
		b.mu.Lock()
		if b.own.fetchedURLs == nil {
			b.own.fetchedURLs = map[string]bool{}
		}
		seen := b.own.fetchedURLs[url]
		b.own.fetchedURLs[url] = true
		b.mu.Unlock()
		if seen {
			continue
		}
		time.AfterFunc(10*time.Minute, func() {
			b.mu.Lock()
			delete(b.own.fetchedURLs, url)
			b.mu.Unlock()
		})
		if linkMediaRe.MatchString(url) || strings.Contains(url, "t.me/") {
			continue
		}
		title, plain, ok := b.fetchPage(url)
		if !ok || title == "" && u16len(plain) < 50 {
			continue
		}
		prompt := "Summarize this webpage in 1-2 concise sentences (in the same language as the content). Include what it is and key details.\n\nTitle: " + title + "\nURL: " + url + "\nContent:\n" + plain
		if sum, err := b.toolText("link", "", prompt, 150); err == nil {
			t := ""
			if title != "" {
				t = title + " — "
			}
			b.addHistory(chatID, "System", u16cut("[Link: "+url+"] "+t+sum, 500), false, nil, nil, nil, nil)
			continue
		}
		rest := ""
		if plain != "" {
			rest = " — " + u16cut(plain, 200)
		}
		b.addHistory(chatID, "System", u16cut("[Link: "+url+"] "+title+rest, 400), false, nil, nil, nil, nil)
	}
}

// fetchPage is the link's fetch: its title and readable text (3000 UTF-16
// units), ok only for an HTML or plain-text answer.
func (b *Bot) fetchPage(url string) (title, plain string, ok bool) {
	ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
	defer cancel()
	res, err := providers.NetForward(ctx, b.s.cfg.DB, "GET", url, []providers.Header{{Name: "User-Agent", Value: "Mozilla/5.0 (compatible; AlmaBot/1.0)"}}, nil)
	if err != nil || !res.OK() {
		return "", "", false
	}
	ct := res.Header.Get("content-type")
	if !strings.Contains(ct, "text/html") && !strings.Contains(ct, "text/plain") {
		return "", "", false
	}
	html := res.Text()
	if m := linkTitleRe.FindStringSubmatch(html); m != nil {
		title = strings.TrimFunc(m[1], isJSSpace)
	}
	body := html
	if m := linkBodyRe.FindStringSubmatch(html); m != nil && m[1] != "" {
		body = m[1]
	}
	for _, re := range linkStrip {
		body = re.ReplaceAllString(body, "")
	}
	body = linkTagRe.ReplaceAllString(body, " ")
	body = linkEntityRe.ReplaceAllString(body, " ")
	return title, u16cut(jsWS(body), 3000), true
}
