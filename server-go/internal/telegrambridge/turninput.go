package telegrambridge

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G13c: the Telegram turn's calls a Go bot answers itself (server-go/PLAN.md
// "G13"). MessageBridge's buildTurnInput for a private chat, the
// deliver-media / images scans when the turn left nothing to send, and
// logSentMessageId when Go writes the chat logs. Whatever needs Node's
// TelegramBot state (a group's title, members and rules; a link fetch; a
// voice language name; a file to upload) still goes to Node, unchanged.
//
// ALMA_NODE_CHANNEL_TELEGRAM=1 (also ALMA_NODE_GEN_OWNER and
// ALMA_NODE_GEN_REGISTRY) sends every one of these calls to Node again.

// nodeChannel is cronops.NodeChannel("TELEGRAM") (no import: cronops is
// above this package).
func nodeChannel() bool {
	return os.Getenv("ALMA_NODE_CHANNEL_TELEGRAM") == "1" || os.Getenv("ALMA_NODE_GEN_OWNER") == "1" || os.Getenv("ALMA_NODE_GEN_REGISTRY") == "1"
}

// ownerInfo is MessageBridge.getOwnerInfo: USER.md's front matter.
type ownerInfo struct{ name, telegramID, discordID string }

var (
	fmRe        = lazyre.New(`^---\n((?s:.)*?)\n---`)
	fmNameRe    = lazyre.New("name:[" + jsSpace + "]*([^\n\r\u2028\u2029]+)")
	fmTgRe      = lazyre.New("telegram_id:[" + jsSpace + `]*"?(\d+)"?`)
	fmDcRe      = lazyre.New("discord_id:[" + jsSpace + `]*"?(\d+)"?`)
	fmQuoteRe   = lazyre.New(`^["']|["']$`)
	fromRe      = lazyre.New(`\[From:[` + jsSpace + `]*([^(@\]]+)`)
	urlSchemeRe = lazyre.New(`(?i)https?://`)
)

func readOwnerInfo(home string) ownerInfo {
	var info ownerInfo
	b, err := os.ReadFile(filepath.Join(home, ".config", "alma", "USER.md"))
	if err != nil {
		return info
	}
	m := fmRe.FindStringSubmatch(string(b))
	if m == nil {
		return info
	}
	fm := m[1]
	if n := fmNameRe.FindStringSubmatch(fm); n != nil {
		info.name = fmQuoteRe.ReplaceAllString(jsonx.TrimJS(n[1]), "")
	}
	if t := fmTgRe.FindStringSubmatch(fm); t != nil {
		info.telegramID = t[1]
	}
	if d := fmDcRe.FindStringSubmatch(fm); d != nil {
		info.discordID = d[1]
	}
	return info
}

// utf16Len is a JS string's length.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// senderProfile is buildTurnInput's [SENDER PROFILE] block: a people file
// whose content names the sender's telegram_id, else one named after the
// sender; only a profile under 500 UTF-16 units is injected.
func senderProfile(home string, userID int64, text, username string) string {
	dir := filepath.Join(home, ".config", "alma", "people")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var files []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".md") {
			files = append(files, e.Name())
		}
	}
	senderName := username
	if m := fromRe.FindStringSubmatch(text); m != nil {
		senderName = jsonx.TrimJS(m[1])
	}
	block := func(name, content string) string {
		return "\n\n[SENDER PROFILE — " + name + "]:\n" + content + "\n[/SENDER PROFILE]"
	}
	if userID != 0 {
		id := jsonx.ToString(float64(userID))
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil {
				return "" // readFileSync throws: the catch injects nothing
			}
			content := jsonx.TrimJS(string(b))
			if strings.Contains(content, "telegram_id: "+id) || strings.Contains(content, `telegram_id: "`+id+`"`) {
				if utf16Len(content) < 500 {
					return block(strings.Replace(f, ".md", "", 1), content)
				}
				return ""
			}
		}
	}
	if senderName == "" {
		return ""
	}
	for _, f := range files {
		name := strings.Replace(f, ".md", "", 1)
		if strings.ToLower(name) == strings.ToLower(senderName) || (username != "" && strings.ToLower(name) == strings.ToLower(username)) {
			b, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil {
				return ""
			}
			content := jsonx.TrimJS(string(b))
			if content != "" && utf16Len(content) < 500 {
				return block(name, content)
			}
			return ""
		}
	}
	return ""
}

// imageMime is buildTurnInput's mime type by the path's last '.' part.
func imageMime(p string) string {
	ext := "jpg"
	if i := strings.LastIndex(p, "."); i >= 0 {
		ext = strings.ToLower(p[i+1:])
	} else {
		ext = strings.ToLower(p)
	}
	if ext == "" {
		ext = "jpg"
	}
	switch ext {
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	}
	return "image/jpeg"
}

// crossGroupNeedsNode reports whether a private chat's cross-group context
// would not be empty (Node then builds it: it needs the groups' titles).
// ok is false when Node would throw on the ledger's values.
func (s *Service) crossGroupNeedsNode(l *ledger, username string) bool {
	cutoff := float64(nowMS() - 30*60*1000)
	lu := strings.ToLower(username)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range l.histOrder {
		for _, m := range l.history[id] {
			from, ok := m.Val("from").(string)
			var ts float64
			switch x := m.Val("timestamp").(type) {
			case float64:
				ts = x
			case int64: // added here (ledger.add)
				ts = float64(x)
			default:
				return true
			}
			if !ok {
				return true
			}
			if ts > cutoff && (strings.Contains(strings.ToLower(from), lu) || jsonx.Truthy(m.Val("isBot"))) {
				return true
			}
		}
	}
	return false
}

// turnInputLocal is buildTurnInput; nil when Node is to build it. A
// group's needs the group metadata in Go (G13f).
func (b *Bot) turnInputLocal(chatID, userID int64, text, username string, imagePaths []string, isVoice bool, voiceLang any, filePaths ...[]fileAttachment) *jsonx.Object {
	isGroup := chatID < 0
	if nodeChannel() || (isGroup && b.groups == nil) {
		return nil
	}
	l := b.s.ledger()
	if l == nil {
		return nil // Node's TelegramBot keeps the group history
	}
	spoken := ""
	if isVoice && jsonx.Truthy(voiceLang) {
		var isStr bool
		if spoken, isStr = voiceLang.(string); !isStr {
			return nil // getLanguageName's toLowerCase on a non-string
		}
	}
	if !isGroup && text != "" && urlSchemeRe.MatchString(text) {
		return nil // a link may be fetched (networkFetch, the proxy)
	}
	if !isGroup && username != "" && b.s.crossGroupNeedsNode(l, username) {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	tg, _ := jsonx.AsObject(b.settings().Val("telegram"))
	var ownerID, allowed any
	if tg != nil {
		ownerID = tg.Val("ownerId")
		// initializeTelegramBot: a string is JSON.parse'd, a falsy value is [].
		v := tg.Val("allowedUserIds")
		if s, isStr := v.(string); isStr && s != "" {
			pv, err := jsonx.Parse([]byte(s))
			if err != nil {
				return nil
			}
			v = pv
		}
		if a, ok := v.([]any); ok {
			if len(a) > 0 {
				allowed = a[0]
			}
		} else if jsonx.Truthy(v) {
			return nil // allowedUserIds?.[0] of something else
		}
	}
	gossip := or(ownerID, allowed, "OWNER_ID")
	switch gossip.(type) {
	case string, float64, bool:
	default:
		return nil
	}

	osName := "Linux"
	switch runtime.GOOS {
	case "darwin":
		osName = "macOS"
	case "windows":
		osName = "Windows"
	}
	info := readOwnerInfo(home)
	ownerHint := ""
	if info.telegramID != "" {
		nameTag := ""
		if info.name != "" {
			nameTag = ` (name: "` + info.name + `")`
		}
		ownerHint = ownerHintText(info.telegramID, nameTag)
	}
	user := username
	if user == "" {
		user = "unknown"
	}
	groupName, tail, history, rules := "", "", "", ""
	if isGroup {
		id := jsonx.FormatNumber(float64(chatID))
		title, _ := b.groups.title(chatID)
		if title == "" {
			title = "Unknown"
		}
		groupName = joinParts(groupNameParts, title, id)
		people, ok := groupPeopleContext(home, username)
		if !ok {
			return nil
		}
		tail = joinParts(groupHintParts, id, id) + people
		if history, ok = groupHistoryContext(l, chatID); !ok {
			return nil
		}
		rules = groupRulesContext(home, chatID)
	}
	ephemeral := platformHintText(user, groupName, osName, ownerHint, jsonx.ToString(gossip), tail)
	ephemeral += history + rules
	ephemeral += senderProfile(home, userID, text, username)
	if spoken != "" { // G43: the voice language routing hint
		name := languageName(spoken)
		ephemeral += "\n\nVOICE LANGUAGE ROUTING (CRITICAL): The user sent a voice message. The STT engine detected the spoken language as " + name + " (" + spoken + "). You MUST reply in " + name + " regardless of what language the transcript text appears to be in. The transcript may have been translated or mis-recognized into a different language — trust the detected spoken language, not the transcript language."
	}

	userText := text
	if len(imagePaths) > 0 {
		q := make([]string, len(imagePaths))
		for i, p := range imagePaths {
			q[i] = "`" + p + "`"
		}
		userText += "\n\n[Attached image files saved at: " + strings.Join(q, ", ") + ". You can use these paths for image editing/processing.]"
	}
	partsOut := append([]any{obj("type", "text", "text", userText)}, b.imageParts(imagePaths)...)
	if len(filePaths) > 0 && len(filePaths[0]) > 0 {
		partsOut = append(partsOut, b.fileParts(filePaths[0])...)
	}
	return obj("ephemeralContext", ephemeral, "parts", partsOut)
}

var telegramFileMimes = map[string]string{
	"pdf":  "application/pdf",
	"doc":  "application/msword",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xls":  "application/vnd.ms-excel",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"ppt":  "application/vnd.ms-powerpoint",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"txt":  "text/plain",
	"md":   "text/markdown",
	"csv":  "text/csv",
	"json": "application/json",
	"xml":  "application/xml",
	"html": "text/html",
	"htm":  "text/html",
	"yaml": "text/yaml",
	"yml":  "text/yaml",
	"zip":  "application/zip",
	"tar":  "application/x-tar",
	"gz":   "application/gzip",
}

const telegramInlineMaxBytes = 20 * 1024 * 1024

var telegramXMLJSONRe = lazyre.New(`\+(json|xml)$`)

func canInlineTelegramFile(mt string) bool {
	return mt == "application/pdf" ||
		mt == "application/json" ||
		mt == "application/xml" ||
		mt == "application/vnd.openxmlformats-officedocument.wordprocessingml.document" ||
		strings.HasPrefix(mt, "text/") ||
		telegramXMLJSONRe.MatchString(mt)
}

func resolveTelegramFileMime(f fileAttachment) string {
	rawMime := strings.ToLower(jsonx.TrimJS(strings.SplitN(f.mimeType, ";", 2)[0]))
	ext := ""
	if i := strings.LastIndexByte(f.name, '.'); i >= 0 {
		ext = strings.ToLower(f.name[i+1:])
	}
	byExt := telegramFileMimes[ext]
	if rawMime != "" && rawMime != "application/octet-stream" {
		return rawMime
	}
	if byExt != "" {
		return byExt
	}
	if rawMime != "" {
		return rawMime
	}
	return "application/octet-stream"
}

func fileAttachmentList(v any) []fileAttachment {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]fileAttachment, 0, len(a))
	for _, e := range a {
		o, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		p := str(o.Val("path"))
		if p == "" {
			continue
		}
		name := str(o.Val("name"))
		if name == "" {
			name = filepath.Base(p)
		}
		out = append(out, fileAttachment{path: p, name: name, mimeType: str(o.Val("mimeType"))})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func fileAttachmentsToJSON(files []fileAttachment) []any {
	out := make([]any, 0, len(files))
	for _, f := range files {
		o := obj("path", f.path, "name", f.name)
		if f.mimeType != "" {
			o.Set("mimeType", f.mimeType)
		}
		out = append(out, o)
	}
	return out
}

// fileParts is buildFileParts: each model-supported document (<=20 MB) as a
// data URL FileUIPart; unsupported/oversized/unreadable files are skipped
// (their saved path remains in the text part).
func (b *Bot) fileParts(files []fileAttachment) []any {
	out := []any{}
	for _, f := range files {
		mt := resolveTelegramFileMime(f)
		if !canInlineTelegramFile(mt) {
			continue
		}
		st, err := os.Stat(f.path)
		if err != nil {
			b.logf("Failed to stat file %s: %v", f.path, err)
			continue
		}
		if st.Size() > telegramInlineMaxBytes {
			continue
		}
		buf, err := os.ReadFile(f.path)
		if err != nil {
			b.logf("Failed to read file %s: %v", f.path, err)
			continue
		}
		if len(buf) > telegramInlineMaxBytes {
			continue
		}
		media := mt
		if mt == "application/xml" {
			media = "text/xml"
		}
		out = append(out, obj(
			"type", "file",
			"url", "data:"+mt+";base64,"+base64.StdEncoding.EncodeToString(buf),
			"mediaType", media,
			"filename", f.name,
		))
	}
	return out
}

// imageParts is buildImageParts: each readable image as a data URL file
// part; one that cannot be read is left out.
func (b *Bot) imageParts(paths []string) []any {
	out := []any{}
	for _, p := range paths {
		buf, err := os.ReadFile(p)
		if err != nil {
			b.logf("Failed to read image %s: %v", p, err)
			continue
		}
		mime := imageMime(p)
		out = append(out, obj("type", "file", "url", "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(buf), "mediaType", mime))
	}
	return out
}

// ── deliver-media / images ──

// jsSpace is JS's \s.
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	toolPathRe  = lazyre.New("([/~](?:[^" + jsSpace + "`\"'<>()\\[\\]{}])+\\.\\w+)")
	pathTrailRe = lazyre.New(`[.,;:!?)]+$`)
	dataURLRe   = lazyre.New(`(?s)^data:[^;]+;base64,(.+)$`)
)

// imageToSend is sendGeneratedImages' pick: the last image file part, when
// its url is a base64 data URL. ok is false when Node would throw.
func imageToSend(ps []any) (send, ok bool) {
	var last *jsonx.Object
	for _, p := range ps {
		o, isObj := jsonx.AsObject(p)
		if !isObj {
			if p == nil {
				return false, false // p.type of null throws
			}
			continue
		}
		if jsonx.Truthy(o.Val("parentToolCallId")) || o.Val("type") != "file" {
			continue
		}
		mt := o.Val("mediaType")
		if mt == nil {
			continue
		}
		s, isStr := mt.(string)
		if !isStr {
			return false, false
		}
		if strings.HasPrefix(s, "image/") && jsonx.Truthy(o.Val("url")) {
			last = o
		}
	}
	if last == nil {
		return false, true
	}
	u, isStr := last.Val("url").(string)
	if !isStr {
		return false, false
	}
	return dataURLRe.MatchString(u), true
}

// toolFileToSend is sendFilesFromToolResults' scan: whether any tool
// result names an existing file it would send. ok is false when Node would
// throw part-way.
func toolFileToSend(ps []any, home string) (send, ok bool) {
	for _, p := range ps {
		o, isObj := jsonx.AsObject(p)
		if !isObj {
			return false, false
		}
		ty := o.Val("type")
		if !jsonx.Truthy(ty) {
			continue
		}
		t, isStr := ty.(string)
		if !isStr {
			return false, false
		}
		if !strings.HasPrefix(t, "tool-") {
			continue
		}
		var text string
		if r, isStr := o.Val("result").(string); isStr {
			text = r
		} else if v := o.Val("text"); jsonx.Truthy(v) {
			s, isStr := v.(string)
			if !isStr {
				return false, false
			}
			text = s
		}
		if text == "" {
			continue
		}
		for _, m := range toolPathRe.FindAllStringSubmatch(text, -1) {
			fp := pathTrailRe.ReplaceAllString(m[1], "")
			if strings.HasPrefix(fp, "~") {
				fp = strings.Replace(fp, "~", home, 1)
			}
			if strings.Contains(fp, "/selfies/") || strings.Contains(fp, "/alma/selfies") {
				continue
			}
			if st, err := os.Stat(fp); err == nil && st.Mode().IsRegular() {
				return true, true
			}
		}
	}
	return false, true
}

// mediaLocal answers 'deliver-media' (images false: also the tool results)
// or 'images' when the turn's last assistant message has nothing to send;
// nil when Node is to answer (it sends, or would throw).
func (b *Bot) mediaLocal(threadID string, withFiles bool) (result *jsonx.Object) {
	return b.mediaLocalFor(threadID, "", withFiles)
}

func (b *Bot) mediaLocalFor(threadID, assistantMessageID string, withFiles bool) (result *jsonx.Object) {
	if nodeChannel() {
		return nil
	}
	_, msg, err := b.assistantMessage(threadID, assistantMessageID)
	if err != nil {
		return nil
	}
	key := "sent"
	if withFiles {
		key = "sentImages"
	}
	if msg == nil {
		return obj(key, false)
	}
	pv := msg.Val("parts")
	if pv == nil {
		return obj(key, false)
	}
	ps, isArr := pv.([]any)
	if !isArr {
		return nil
	}
	if send, ok := imageToSend(ps); !ok || send {
		return nil
	}
	if withFiles {
		home := os.Getenv("HOME")
		if home == "" {
			if h, err := os.UserHomeDir(); err == nil {
				home = h
			}
		}
		if send, ok := toolFileToSend(ps, home); !ok || send {
			return nil
		}
	}
	return obj(key, false)
}

// logSentLocal is logSentMessageId's chat-log line written here; false
// when Node is to write it.
func (b *Bot) logSentLocal(chatID, msgID int64) bool {
	if nodeChannel() || !chatLogInGo() {
		return false
	}
	if msgID == 0 {
		return true // if (msgId): nothing logged
	}
	b.logf("Sent text to %d, messageId: %d", chatID, msgID)
	body := obj("chatId", float64(chatID), "from", "Alma", "text", "[sent text]", "isBot", true,
		"timestamp", float64(nowMS()), "messageId", float64(msgID))
	if chatID < 0 {
		return b.s.chatLog(body) // a group's reply line is the ledger's, not this file's
	}
	b.s.sentAfterReply(sentKey{chatID, msgID}, body)
	return true
}

// In Node a private reply's own line (sendMessage's appendToChatLog, posted
// here as 'chat-log') reaches the file before logSentMessageId's
// "[sent text]": both go through the ledger's promise chain, in call order.
// Written here the "[sent text]" line would race that post, so it waits
// for the reply line with the same chat and message id (sentLineWritten),
// at most sentWait.

const sentWait = 3 * time.Second

type sentKey struct{ chat, msg int64 }

type sentOrder struct {
	mu      sync.Mutex
	logged  map[sentKey]int64 // reply lines written, when
	pending map[sentKey]*jsonx.Object
}

// sentAfterReply writes body once the reply line for k is in the file.
func (s *Service) sentAfterReply(k sentKey, body *jsonx.Object) {
	o := &s.sent
	o.mu.Lock()
	if _, done := o.logged[k]; done {
		delete(o.logged, k)
		o.mu.Unlock()
		s.chatLog(body)
		return
	}
	if o.pending == nil {
		o.pending = map[sentKey]*jsonx.Object{}
	}
	o.pending[k] = body
	o.mu.Unlock()
	time.AfterFunc(sentWait, func() {
		if s.takePendingSent(k) != nil {
			s.chatLog(body)
		}
	})
}

func (s *Service) takePendingSent(k sentKey) *jsonx.Object {
	o := &s.sent
	o.mu.Lock()
	defer o.mu.Unlock()
	body := o.pending[k]
	delete(o.pending, k)
	return body
}

// sentLineWritten notes a bot line Go wrote (chatLog), and writes a
// "[sent text]" line that waited for it.
func (s *Service) sentLineWritten(body *jsonx.Object) {
	chat, ok1 := body.Val("chatId").(float64)
	msg, ok2 := body.Val("messageId").(float64)
	if !ok1 || !ok2 || !jsTruthy(body.Val("isBot")) || body.Val("text") == "[sent text]" {
		return
	}
	k := sentKey{int64(chat), int64(msg)}
	if p := s.takePendingSent(k); p != nil {
		s.chatLog(p)
		return
	}
	o := &s.sent
	o.mu.Lock()
	defer o.mu.Unlock()
	now := nowMS()
	for key, at := range o.logged {
		if now-at > 60_000 {
			delete(o.logged, key)
		}
	}
	if o.logged == nil {
		o.logged = map[sentKey]int64{}
	}
	o.logged[k] = now
}
