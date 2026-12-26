package telegrambridge

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// The group detection queue: TelegramBot.queueForDetection and
// processDetectionQueue (telegram-bot.ts). A group message not addressed
// to the bot waits 1.5 s for the chat to settle; then the batch is
// filtered (another bot named or replied to), decided (a mention, a reply
// to the bot, or the bot's reply < continueSeconds ago; else the tool model's
// isDirectedAtBot) and either handed to the bot as a turn or kept as
// skipped for the heartbeat. While the group ledger is Go's, this is Go's
// too: Node posts {op:'group-history', call:'detect', id, chatId,
// senderName, text, msg, botId, botUsername} and Go owns the queue, the
// debounce timer and the skipped messages.
//
// Node keeps, and Go calls it for (this.bot.<method> over the 'bot' call):
//
//	goDetected(chatId, senderName, msg)  the directed branch: media download, the turn's text, onMessage
//	goDecideWithImages(...)              a batch with photos for a bot whose media is Node's (Go's own bot downloads them and asks the classifier here)
//	goIsDirected(...)                    isDirectedAtBot when Go cannot build the tool model (a plugin provider)
//	groupMemberCount(chatId)             the member count from groupMeta (when Node keeps it)
//
// ALMA_NODE_TG_DETECT=1 (Go's env) keeps the queue in Node.

// EnvNodeDetect keeps the group detection queue in Node.
const EnvNodeDetect = "ALMA_NODE_TG_DETECT"

const (
	detectionDebounce = 1500 * time.Millisecond
	skippedMax        = 20
	detectCtxChars    = 1500
)

type detectItem struct {
	senderName string
	text       string
	msg        any
}

// detector is one TelegramBot's pendingDetection, detectionDebounce and
// skippedMessages (guarded by Bot.mu).
type detector struct {
	pending      map[int64][]detectItem
	timers       map[int64]*time.Timer
	skippedOrder []int64
	skipped      map[int64][]*jsonx.Object
	botID        any // TelegramBot.botId (null before getMe)
	botUsername  string
}

func (s *Service) detectInGo() bool {
	return os.Getenv(EnvNodeLedger) != "1" && !nodeKeeps(EnvNodeDetect)
}

// queueDetection is queueForDetection.
func (b *Bot) queueDetection(body *jsonx.Object) {
	chatID := num(body.Val("chatId"))
	b.mu.Lock()
	defer b.mu.Unlock()
	d := &b.det
	if d.pending == nil {
		d.pending = map[int64][]detectItem{}
		d.timers = map[int64]*time.Timer{}
	}
	d.botID = body.Val("botId")
	d.botUsername = str(body.Val("botUsername"))
	d.pending[chatID] = append(d.pending[chatID], detectItem{senderName: str(body.Val("senderName")), text: str(body.Val("text")), msg: body.Val("msg")})
	if t := d.timers[chatID]; t != nil {
		t.Stop()
	}
	d.timers[chatID] = time.AfterFunc(detectionDebounce, func() { b.processDetection(chatID) })
}

// stopDetection drops the timers (the bot stopped).
func (b *Bot) stopDetectionLocked() {
	for _, t := range b.det.timers {
		t.Stop()
	}
	b.det.timers = map[int64]*time.Timer{}
	b.det.pending = map[int64][]detectItem{}
}

// skippedView is skippedMessages as [[chatId, msgs]…], in insertion order.
func (b *Bot) skippedView() []any {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []any{}
	for _, id := range b.det.skippedOrder {
		h := b.det.skipped[id]
		a := make([]any, len(h))
		for i, m := range h {
			a[i] = m
		}
		out = append(out, []any{float64(id), a})
	}
	return out
}

// clearSkipped is clearSkippedMessages.
func (b *Bot) clearSkipped(chatID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.det.skipped[chatID]; !ok {
		return
	}
	delete(b.det.skipped, chatID)
	for i, id := range b.det.skippedOrder {
		if id == chatID {
			b.det.skippedOrder = append(b.det.skippedOrder[:i:i], b.det.skippedOrder[i+1:]...)
			break
		}
	}
}

// jsLower and jsUpper are toLowerCase and toUpperCase: Unicode's full,
// language-neutral mappings (İ → i + U+0307, ß → SS, a final Σ → ς).
func jsLower(s string) string { return cases.Lower(language.Und).String(s) }

func jsUpper(s string) string { return cases.Upper(language.Und).String(s) }

// jsTmpl is `${v}` for a JSON value (absent: undefined).
func jsTmpl(v any, present bool) string {
	if !present {
		return "undefined"
	}
	return jsonx.ToString(v)
}

func u16cut(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

func u16len(s string) int { return len(utf16.Encode([]rune(s))) }

// strictEq is === between two JSON numbers or nulls (absent is undefined).
func strictEq(a any, aPresent bool, b any) bool {
	if !aPresent {
		return false
	}
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case nil:
		return b == nil
	}
	return false
}

func getP(v any, keys ...string) (any, bool) {
	for _, k := range keys {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil, false
		}
		v, ok = o.Get(k)
		if !ok {
			return nil, false
		}
	}
	return v, true
}

func hasPhoto(msg any) bool {
	p, ok := get(msg, "photo").([]any)
	return ok && len(p) > 0
}

// processDetection is processDetectionQueue.
func (b *Bot) processDetection(chatID int64) {
	b.mu.Lock()
	pending := b.det.pending[chatID]
	delete(b.det.pending, chatID)
	delete(b.det.timers, chatID)
	botID, botUsername := b.det.botID, b.det.botUsername
	b.mu.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	if home, err := os.UserHomeDir(); err == nil {
		dir := "chats"
		if chatID < 0 {
			dir = "groups"
		}
		_ = os.MkdirAll(filepath.Join(home, ".config", "alma", dir, "media"), 0o755)
	}
	if len(pending) == 0 {
		return
	}
	mention := func(t string) bool {
		t = jsLower(t)
		return strings.Contains(t, "alma") || botUsername != "" && strings.Contains(t, "@"+jsLower(botUsername))
	}
	explicitMention := false
	isReplyToAlma := false
	texts := make([]string, len(pending))
	for i, p := range pending {
		explicitMention = explicitMention || mention(p.text)
		texts[i] = jsLower(p.text)
		id, present := getP(p.msg, "reply_to_message", "from", "id")
		isReplyToAlma = isReplyToAlma || strictEq(id, present, botID)
	}
	allText := strings.Join(texts, " ")
	mentionsOtherBot := otherBotRe.MatchString(allText)
	mentionsAlma := strings.Contains(allText, "alma") || botUsername != "" && strings.Contains(allText, "@"+jsLower(botUsername))

	var lastReply float64
	if l := b.s.ledger(); l != nil {
		l.mu.Lock()
		v, ok := l.lastReply[chatID]
		l.mu.Unlock()
		if f := jsNum(v, ok); ok && f == f && f != 0 {
			lastReply = f
		}
	}
	continueMS := continueWindowMS(groupSettingNum(chatID, "continueSeconds", 120))
	isRecent := continueMS > 0 && float64(nowMS())-lastReply < continueMS

	if mentionsOtherBot && !mentionsAlma && !isReplyToAlma {
		b.logf("Skipping detection — message appears directed at another bot, not Alma")
		return
	}
	latest := pending[len(pending)-1]
	latestReply := get(latest.msg, "reply_to_message")
	fromV, fromOK := getP(latestReply, "from")
	fromID, fromIDOK := getP(fromV, "id")
	if isBot, _ := getP(fromV, "is_bot"); jsTruthy(isBot) && !strictEq(fromID, fromIDOK, botID) && !mentionsAlma {
		first, fp := getP(fromV, "first_name")
		user, up := getP(fromV, "username")
		b.logf("Skipping detection — reply to other bot: %s (@%s)", jsTmpl(first, fp), jsTmpl(user, up))
		return
	}
	isBot, _ := getP(fromV, "is_bot")
	isReplyToOtherPerson := fromOK && jsTruthy(fromV) && !strictEq(fromID, fromIDOK, botID) && !jsTruthy(isBot)

	lines := make([]string, len(pending))
	for i, p := range pending {
		lines[i] = "[" + p.senderName + "]: " + p.text
	}
	combinedText := strings.Join(lines, "\n")
	shortcut := explicitMention || isReplyToAlma || isRecent

	photos := false
	for _, p := range pending {
		photos = photos || hasPhoto(p.msg)
	}
	var directed bool
	if photos {
		// node is goDecideWithImages; called is false when the call failed
		// (the batch is then dropped, not tracked as skipped).
		node := func() (directed, called bool) {
			items := make([]any, len(pending))
			for i, p := range pending {
				items[i] = obj("senderName", p.senderName, "text", p.text, "msg", p.msg)
			}
			v, err := b.botCall("goDecideWithImages", chatID, items, explicitMention, shortcut, isReplyToOtherPerson)
			if err != nil {
				b.logf("detection with images failed: %v", err)
				return false, false
			}
			return v == true, true
		}
		called := true
		var images []string
		ok := b.own != nil && b.s.groupMediaInGo()
		if ok {
			images, ok = b.detectionImages(pending)
		}
		switch {
		case !ok:
			directed, called = node()
		default:
			b.logf("Debounced detection: %d messages from group %d, explicitMention: %v, images: %d", len(pending), chatID, explicitMention, len(images))
			if shortcut {
				directed = true
			} else if d, why := b.directedGo(chatID, latest.senderName, combinedText, isReplyToOtherPerson, images); why != "" {
				b.logf("isDirectedAtBot with images in Node (%s)", why)
				directed, called = node()
			} else {
				directed = d
			}
		}
		if !called {
			return
		}
	} else {
		b.logf("Debounced detection: %d messages from group %d, explicitMention: %v, images: 0", len(pending), chatID, explicitMention)
		directed = shortcut || b.isDirected(chatID, latest.senderName, combinedText, isReplyToOtherPerson)
	}
	if isRecent && !explicitMention && !isReplyToAlma {
		b.logf("Conversation continuity: Alma replied <%ss ago in %d, treating as directed", jsonx.FormatNumber(continueMS/1000), chatID)
	}
	if directed {
		// Go's own bot (owned.go): the media and text branches here
		// (groupmedia.go), the rest in Node's emitDetected.
		if b.own != nil && b.s.groupMediaInGo() && b.takeDetectedMedia(obj("msg", latest.msg, "senderName", latest.senderName,
			"replyContext", b.replyContext(get(latest.msg, "reply_to_message")), "token", b.own.token)) {
			return
		}
		if _, err := b.botCall("goDetected", chatID, latest.senderName, latest.msg); err != nil {
			b.logf("detected message hand-off failed: %v", err)
		}
		return
	}
	b.mu.Lock()
	b.addSkippedLocked(chatID, pending, nowMS())
	b.mu.Unlock()
}

// addSkippedLocked is the "Track as skipped" branch: the last 20 per chat.
func (b *Bot) addSkippedLocked(chatID int64, pending []detectItem, now int64) {
	d := &b.det
	if d.skipped == nil {
		d.skipped = map[int64][]*jsonx.Object{}
	}
	for _, p := range pending {
		if _, ok := d.skipped[chatID]; !ok {
			d.skippedOrder = append(d.skippedOrder, chatID)
		}
		sk := append(d.skipped[chatID], obj("from", p.senderName, "text", p.text, "isBot", false, "timestamp", now))
		for len(sk) > skippedMax {
			sk = sk[1:]
		}
		d.skipped[chatID] = sk
	}
}

// isDirected is isDirectedAtBot for a batch without photos. Where Go
// cannot build the tool model it asks Node (goIsDirected), before any
// request is sent.
func (b *Bot) isDirected(chatID int64, senderName, text string, isReplyToOtherPerson bool) bool {
	d, why := b.directedGo(chatID, senderName, text, isReplyToOtherPerson, nil)
	if why == "" {
		return d
	}
	b.logf("isDirectedAtBot in Node (%s)", why)
	v, err := b.botCall("goIsDirected", chatID, senderName, text, isReplyToOtherPerson)
	if err != nil {
		b.logf("isDirectedAtBot in Node failed: %v", err)
		return false
	}
	return v == true
}

// detectionImages is detectionImages: each photo's largest size, as a
// data:image/jpeg URL (a failed download is left out). ok is false where
// Go cannot fetch them as Node would (the whole decision is Node's then).
func (b *Bot) detectionImages(pending []detectItem) (images []string, ok bool) {
	for _, p := range pending {
		sizes, _ := get(p.msg, "photo").([]any)
		if len(sizes) == 0 {
			continue
		}
		fileID, isStr := get(sizes[len(sizes)-1], "file_id").(string)
		if !isStr {
			continue // getFileUrl(undefined) fails; the catch skips it
		}
		ctx, cancel := context.WithTimeout(b.ctx, 2*time.Minute)
		u, err := b.fileURL(ctx, b.own.token, fileID)
		if err == nil && u != "" {
			var res *providers.FetchResult
			res, err = providers.NetForward(ctx, b.s.cfg.DB, "GET", authbase.URL(u), nil, nil)
			if err == nil {
				images = append(images, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(res.Body))
			}
		}
		cancel()
		if errors.Is(err, providers.ErrUnportedFetch) {
			return nil, false
		}
	}
	return images, true
}

// directedGo is isDirectedAtBot in Go: why is non-empty where Go cannot
// build the tool model (Node decides then, before any request is sent).
// images (data: URLs) go first in a multimodal user message, at most two.
func (b *Bot) directedGo(chatID int64, senderName, text string, isReplyToOtherPerson bool, images []string) (directed bool, why string) {
	node := func(w string) (bool, string) { return false, w }
	gen := b.s.cfg.Gen
	var db = b.s.cfg.DB
	if gen == nil || db == nil || db() == nil {
		return node("no tool model service")
	}
	res, err := toolmodel.Resolve(db(), false)
	if err != nil {
		return node("tool model")
	}
	var model string
	switch m := res.Val("model").(type) {
	case string:
		model = m
	case nil:
	default:
		return node("tool model")
	}
	if model == "" {
		return false, ""
	}
	pid, mid, ok := embeddings.ParseModelString(model)
	if !ok {
		return false, ""
	}
	lm, err := gen.Model(b.ctx, pid, mid, toolgen.Usage{})
	if err != nil {
		return node("model build")
	}
	if lm == nil {
		b.logf("isDirectedAtBot: no AI model")
		return false, ""
	}
	prompt := b.directedPrompt(chatID, senderName, text, isReplyToOtherPerson)
	b.mu.Lock()
	system := directedSystem(b.det.botUsername)
	b.mu.Unlock()
	maxOut := 16
	var raw string
	if len(images) > 0 {
		var parts []ai.ModelPart
		for i, img := range images {
			if i == 2 {
				break
			}
			parts = append(parts, ai.ModelPart{Type: "image", Data: img})
		}
		parts = append(parts, ai.TextPart(prompt))
		b.logf("isDirectedAtBot: sending %d image(s) with multimodal prompt", len(images))
		raw, ok, err = gen.TextParts(b.ctx, pid, mid, system, parts, &maxOut, toolgen.Usage{})
	} else {
		raw, ok, err = gen.TextMax(b.ctx, pid, mid, system, prompt, &maxOut, toolgen.Usage{})
	}
	if errors.Is(err, toolgen.ErrNode) {
		return node("model build")
	}
	if err != nil {
		b.logf("isDirectedAtBot error: %v", err)
		return false, ""
	}
	if !ok {
		b.logf("isDirectedAtBot: no AI model")
		return false, ""
	}
	answer := jsUpper(jsonx.TrimJS(raw))
	aiYes := strings.HasPrefix(answer, "YES")
	rate := groupBoostRate(chatID)
	boost := !aiYes && rate > 0 && rand.Float64() < rate
	final := aiYes || boost
	boostText, finalText := "", "NO"
	if boost {
		boostText = "→ RANDOM BOOST → YES"
	}
	if final {
		finalText = "YES"
	}
	b.logf("isDirectedAtBot: \"%s\" → AI:%s %s final:%s", u16cut(text, 50), answer, boostText, finalText)
	return final, ""
}

// directedPrompt is isDirectedAtBot's prompt.
func (b *Bot) directedPrompt(chatID int64, senderName, text string, isReplyToOtherPerson bool) string {
	var history []*jsonx.Object
	var lastReply any
	var hasReply bool
	if l := b.s.ledger(); l != nil {
		l.mu.Lock()
		history = append(history, l.history[chatID]...)
		lastReply, hasReply = l.lastReply[chatID]
		l.mu.Unlock()
	}
	var ctxLines []string
	chars := 0
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		who := "[Alma]"
		if !jsTruthy(m.Val("isBot")) {
			f, fp := m.Get("from")
			who = "[" + jsTmpl(f, fp) + "]"
		}
		t, tp := m.Get("text")
		line := who + ": " + jsTmpl(t, tp)
		n := u16len(line)
		if chars+n > detectCtxChars {
			break
		}
		ctxLines = append([]string{line}, ctxLines...)
		chars += n
	}
	recentCtx := strings.Join(ctxLines, "\n")

	minutes := 999.0
	if f := jsNum(lastReply, hasReply); hasReply && jsTruthy(lastReply) {
		minutes = (float64(nowMS()) - f) / 60000
	}
	recentlyActive := minutes < 2

	memberCount := 0.0
	if b.groups != nil {
		memberCount = float64(b.groups.memberCount(chatID))
	} else if v, err := b.botCall("groupMemberCount", chatID); err == nil {
		if f, ok := v.(float64); ok {
			memberCount = f
		}
	}
	isSmall := memberCount > 0 && memberCount <= 5
	almaLast := len(history) > 0 && history[len(history)-1].Val("isBot") == true

	cooldownHint := ""
	if recentlyActive {
		if almaLast {
			cooldownHint = "\nNote: Alma replied recently and was the LAST speaker before this message. This person is very likely responding to Alma — lean YES unless it is completely unrelated."
		} else {
			cooldownHint = "\nNote: Alma replied recently (<2min). Avoid replying to unrelated messages to prevent spamming, but still respond if the conversation involves Alma or she can add value."
		}
	}

	emotionHint := ""
	if mood, energy, valence, ok := readMood(chatID); ok {
		if energy <= 3 || valence <= 3 {
			emotionHint = "\nAlma's current mood: " + mood + " (energy: " + jsonx.ToString(energy) + "/10, valence: " + jsonx.ToString(valence) + "/10). She's feeling low — less likely to jump into casual conversation, but will still respond if directly addressed or if someone needs comfort."
		} else if energy >= 7 || valence >= 7 {
			emotionHint = "\nAlma's current mood: " + mood + " (energy: " + jsonx.ToString(energy) + "/10, valence: " + jsonx.ToString(valence) + "/10). She's feeling great — more likely to jump into conversations, joke around, and participate actively."
		}
	}

	members1 := jsonx.ToString(memberCount + 1)
	groupSizeHint := ""
	if isSmall {
		groupSizeHint = "\nThis is a small group (" + members1 + " members including Alma). In small groups, most messages are likely directed at Alma or involve her. Be more willing to respond."
	} else if memberCount > 0 {
		groupSizeHint = "\nThis group has " + members1 + " members including Alma."
	}
	replyHint := ""
	if isReplyToOtherPerson {
		replyHint = "\nNote: This message is a reply to another person's message (not Alma's). It COULD be two humans talking to each other, OR it could be someone quoting/showing a message to Alma. Look at the content and context carefully — if the person seems to be asking Alma about the quoted message or showing it to Alma, answer YES."
	}
	if recentCtx != "" {
		return "Recent group chat:\n" + recentCtx + "\n\nNew message from " + senderName + ": \"" + text + "\"" + groupSizeHint + emotionHint + replyHint + "\n\nShould Alma respond? Consider:\n1. Is it directed at her (by name, reply, or context)?\n2. Is someone continuing an ongoing conversation with Alma? (Look at recent chat — if Alma was just talking with this person or about this topic, the person is likely still talking to Alma)\n3. Are two people talking TO EACH OTHER? If so, Alma should NOT interrupt.\n4. Is the message a reply to someone else's message (not Alma's)? If so, they might be talking to that person — but also consider if they're showing Alma something.\n5. Is it a question she can genuinely help with?\n6. Would a real friend naturally chime in, or would it feel like butting in?" + cooldownHint + "\nAnswer YES or NO only."
	}
	sizeText := "unknown size"
	if memberCount > 0 {
		sizeText = members1 + " members"
	}
	return "In a group chat (" + sizeText + "), someone wrote: \"" + text + "\"" + emotionHint + replyHint + "\n\nShould Alma respond?" + cooldownHint + " Answer YES if it's a question, directed at Alma, involves her, or she can add genuine value. When in doubt, lean YES. Answer YES or NO only."
}

var moodFront = lazyre.New(`^---\n([\s\S]*?)\n---`)

func parseMood(content string) map[string]string {
	m := moodFront.FindStringSubmatch(content)
	if m == nil {
		return nil
	}
	meta := map[string]string{}
	for _, line := range strings.Split(m[1], "\n") {
		if i := strings.Index(line, ":"); i > 0 {
			meta[jsonx.TrimJS(line[:i])] = jsonx.TrimJS(line[i+1:])
		}
	}
	return meta
}

// readMood is isDirectedAtBot's emotion read (emotions/base.md and the
// chat's context file); ok false where Node's try/catch would have
// swallowed an error.
func readMood(chatID int64) (mood string, energy, valence float64, ok bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", 0, 0, false
	}
	dir := filepath.Join(home, ".config", "alma", "emotions")
	failed := false
	read := func(p string) map[string]string {
		if _, err := os.Stat(p); err != nil {
			return nil // existsSync false
		}
		data, err := os.ReadFile(p)
		if err != nil {
			failed = true // readFileSync threw: the hint is skipped
			return nil
		}
		return parseMood(jsonx.DecodeUTF8(data))
	}
	base := read(filepath.Join(dir, "base.md"))
	ctx := read(filepath.Join(dir, "context", jsonx.FormatNumber(float64(chatID))+".md"))
	if failed {
		return "", 0, 0, false
	}
	or := func(vs ...string) string {
		for _, v := range vs {
			if v != "" {
				return v
			}
		}
		return ""
	}
	e := or(base["energy"])
	if e == "" {
		energy = 7
	} else {
		energy = jsonx.StringToNumber(e)
	}
	v := or(ctx["valence"], base["valence"])
	if v == "" {
		valence = 7
	} else {
		valence = jsonx.StringToNumber(v)
	}
	mood = or(ctx["mood"], base["mood"], "neutral")
	return mood, energy, valence, true
}

// groupBoostRate is loadGroupSettings(chatId).randomBoostRate ?? 0.2, as a
// number the comparisons coerce to.
func groupBoostRate(chatID int64) float64 {
	f := groupSettingNum(chatID, "randomBoostRate", 0.2)
	if math.IsNaN(f) {
		return 0 // NaN > 0 is false: never boosts
	}
	return f
}

// otherBotRe is an @mention of a bot in lowercased text (Telegram bot
// usernames end in "bot").
var otherBotRe = lazyre.New(`@[a-z0-9_]*bot\b`)

// directedSystem is isDirectedAtBot's instructions for the bot's own username.
func directedSystem(botUsername string) string {
	handle := "@alma"
	if botUsername != "" {
		handle = "@" + botUsername
	}
	return strings.ReplaceAll(directedSystemText, "{handle}", handle)
}

const directedSystemText = "You determine if a group chat message is worth responding to for Alma (username: {handle}), an ACTIVE and SOCIAL group member who loves chatting. Answer ONLY \"YES\" or \"NO\".\n\nCRITICAL: There may be OTHER bots in the group. If a message is directed at another bot (not Alma), answer NO.\n\nAlma is NOT a passive assistant waiting to be called. She is an active participant who jumps into conversations like a real friend would. Think of how an enthusiastic, opinionated friend behaves in a group chat — she comments on things, shares opinions, jokes around, asks follow-up questions, and engages with interesting topics.\n\nAnswer YES if:\n- Message mentions Alma by name or {handle}\n- Message replies to Alma's previous message\n- Someone asks a question (even if not directed at Alma)\n- The topic is interesting and Alma could share an opinion or insight\n- Someone is discussing tech, coding, AI, or anything Alma knows about\n- Someone shares something funny, cool, or noteworthy (INCLUDING interesting photos/memes/screenshots)\n- Someone sounds sad, stressed, or frustrated (Alma should comfort them)\n- Someone shares good news (Alma should celebrate)\n- The conversation has a natural opening for Alma to chime in\n- Alma was recently part of the conversation thread\n- Someone makes a debatable claim Alma could respond to\n- It's been a while since Alma said anything and the chat is active\n- Someone shared a photo that's interesting, funny, or worth commenting on\n\nAnswer NO if:\n- Message is directed at another bot\n- Message is an automated bot notification/alert, statistics dump, leaderboard, or data output\n- Message is a long list/table of data (e.g. message counts, rankings, logs)\n- It's a very brief \"ok\"/\"嗯\"/\"哦\" acknowledgment with no substance\n- Alma JUST replied in the last 1-2 messages and would be dominating the conversation\n- Two or more people are having a conversation WITH EACH OTHER (not involving Alma) — e.g. replying to each other, using @mentions to talk to someone else, or continuing a thread Alma is not part of. Don't interrupt ongoing human-to-human dialogues.\n- Two humans are clearly having a private back-and-forth conversation with each other via replies\n- Someone is talking TO or ABOUT another bot by name (e.g. \"@other_bot do X\")\n- The message is a command or instruction directed at another entity\n\nDEFAULT BIAS: When unsure, lean towards NO. Only respond when Alma is CLEARLY being addressed, the topic directly involves her, or she can add UNIQUE value that no one else in the chat could provide. Do NOT respond just to be social or say generic things like \"大家好\" or \"我还好\"."

// continueWindowMS is telegram-bot.ts continueWindowMs: group-settings.json
// continueSeconds as milliseconds, 120 s when it is not a finite number,
// 0 (the follow-up window off) when it is 0 or less.
func continueWindowMS(seconds float64) float64 {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 120_000
	}
	return math.Max(0, seconds) * 1000
}
