package telegrambridge

// Slice 5c: the media in group messages (telegram-bot.ts handleUpdate's
// group branch and emitDetected's directed branch).
//
//	{op:'group-history', call:'group-media', id, msg, token}
//	  → {info, audioPath} | null
//
// info is groupMediaInfo, the text handleUpdate appends to the group
// history line; audioPath is the voice/audio file Node's
// transcribeGroupVoice reads (the transcription stays in Node). null hands
// the message back to Node's own downloads.
//
//	{op:'group-history', call:'detected-media', id, msg, senderName, replyContext, token}
//	  → true | false
//
// emitDetected's branches: Go downloads the reply photo (and the photo,
// video or document) and hands the turn to handleMessage. The voice branch
// hands over the voice file id with the reply context as the text, so the
// transcription stays Node's (handleMessage's, as for a private voice
// message); the text branch adds the group's recent photos
// (collectRecentGroupImages). false (a shape Go does not read the same way,
// or ALMA_NODE_TG_DETECTEDTEXT=1 for the voice and text branches) keeps the
// branch in Node.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/memplatform"
)

// EnvNodeGroupMedia keeps the group media in Node.
const EnvNodeGroupMedia = "ALMA_NODE_TG_GROUPMEDIA"

// EnvNodeDetectedText keeps emitDetected's voice and text branches in Node.
const EnvNodeDetectedText = "ALMA_NODE_TG_DETECTEDTEXT"

func (s *Service) groupMediaInGo() bool {
	return s.mediaInGo() && !nodeKeeps(EnvNodeGroupMedia)
}

// groupMedia answers group-media: nil hands the message back to Node.
func (b *Bot) groupMedia(body *jsonx.Object) any {
	info, audio, err := b.groupMediaJob(body)
	if err != nil {
		b.logf("group media handed back to Node")
		return nil
	}
	b.logf("group media taken in Go: message %s", jsonx.ToString(get(body.Val("msg"), "message_id")))
	return obj("info", info, "audioPath", nilIfEmpty(audio))
}

// safeName is a file name path.join keeps as one segment in mediaDir.
func safeName(s string) bool {
	return !strings.ContainsAny(s, `/\`) && s != "." && s != ".." && !strings.ContainsRune(s, 0)
}

func (b *Bot) groupMediaJob(body *jsonx.Object) (string, string, error) {
	msg := body.Val("msg")
	token := str(body.Val("token"))
	chatID, cOK := get(msg, "chat", "id").(float64)
	if token == "" || !cOK || chatID != float64(int64(chatID)) {
		return "", "", errMediaNode
	}
	photo, hasPhoto, ok := largestPhotoID(msg)
	if !ok {
		return "", "", errMediaNode
	}
	doc := get(msg, "document")
	var docID, docName string
	if jsTruthy(doc) {
		var ok1, ok2 bool
		docID, ok1 = get(doc, "file_id").(string)
		docName, ok2 = optStr(doc, "file_name")
		if !ok1 || !ok2 {
			return "", "", errMediaNode
		}
	}
	vid := get(msg, "video")
	if !jsTruthy(vid) {
		vid = get(msg, "video_note")
	}
	var vidID, mime string
	if jsTruthy(vid) {
		var ok1, ok2 bool
		vidID, ok1 = get(vid, "file_id").(string)
		mime, ok2 = optStr(get(msg, "video"), "mime_type")
		if !ok1 || !ok2 {
			return "", "", errMediaNode
		}
	}
	voiceID, vOK := voiceFileID(msg)
	if !vOK || voiceID == "" && (jsTruthy(get(msg, "voice")) || jsTruthy(get(msg, "audio"))) {
		return "", "", errMediaNode
	}
	st := get(msg, "sticker")
	var stID, stEmoji, stSet string
	if jsTruthy(st) {
		var ok1, ok2, ok3 bool
		stID, ok1 = get(st, "file_id").(string)
		stEmoji, ok2 = optStr(st, "emoji")
		stSet, ok3 = optStr(st, "set_name")
		if !ok1 || !ok2 || !ok3 {
			return "", "", errMediaNode
		}
	}
	if hasPhoto && photo == "" || jsTruthy(doc) && docID == "" || jsTruthy(vid) && vidID == "" {
		return "", "", errMediaNode
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", errMediaNode
	}
	mediaDir := filepath.Join(home, ".config", "alma", "groups", "media")
	_ = os.MkdirAll(mediaDir, 0o755)
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	defer cancel()
	chat := jsonx.FormatNumber(chatID)
	// grab, with a download error ignored as Node's catch does.
	fetch := func(id string, name func() string) (string, error) {
		p, err := b.grab(ctx, token, id, func(string) string { return filepath.Join(mediaDir, name()) })
		if errors.Is(err, errMediaNode) {
			return "", err
		}
		return p, nil
	}

	var info, audioPath string
	if hasPhoto {
		p, err := fetch(photo, func() string { return chat + "_photo_" + msNow() + ".jpg" })
		if err != nil {
			return "", "", err
		}
		if p != "" {
			info = " [image: " + p + "]"
		}
	}
	if docID != "" {
		p, err := fetch(docID, func() string { return chat + "_doc_" + msNow() + "_" + sanitizeFileName(docName, "file_"+msNow()) })
		if err != nil {
			return "", "", err
		}
		if p != "" {
			info += " [file: " + p + "]"
		}
	}
	if vidID != "" {
		ext := "mp4"
		if parts := strings.Split(mime, "/"); len(parts) > 1 && parts[1] != "" {
			ext = parts[1]
		}
		if !safeName(ext) {
			return "", "", errMediaNode
		}
		p, err := fetch(vidID, func() string { return chat + "_video_" + msNow() + "." + ext })
		if err != nil {
			return "", "", err
		}
		if p != "" {
			info += " [video: " + p + "] [System hint: Use `alma video analyze \"" + p + "\"` for native video understanding, NOT ffmpeg]"
		}
	}
	if voiceID != "" {
		ext := "mp3"
		if jsTruthy(get(msg, "voice")) {
			ext = "ogg"
		}
		p, err := fetch(voiceID, func() string { return chat + "_audio_" + msNow() + "." + ext })
		if err != nil {
			return "", "", err
		}
		if p != "" {
			info += " [audio: " + p + "]"
			audioPath = p
		}
	}
	if jsTruthy(st) {
		ext := "webp"
		if jsTruthy(get(st, "is_video")) {
			ext = "webm"
		} else if jsTruthy(get(st, "is_animated")) {
			ext = "tgs"
		}
		p, err := fetch(stID, func() string { return chat + "_sticker_" + msNow() + "." + ext })
		if err != nil {
			return "", "", err
		}
		tag := " [sticker: " + or2(stEmoji, "?") + " set:" + or2(stSet, "unknown")
		if p != "" {
			tag += " file:" + p
		}
		info += tag + "]"
		if stSet != "" {
			go b.indexSticker(stSet)
		}
	}
	return info, audioPath, nil
}

// takeDetectedMedia answers detected-media: whether Go took the turn.
func (b *Bot) takeDetectedMedia(body *jsonx.Object) bool {
	err := b.detectedMediaJob(body)
	if err != nil && !errors.Is(err, errDetectedText) && !errors.Is(err, errDetectedVoice) {
		if !errors.Is(err, errNotMedia) {
			b.logf("detected media handed back to Node")
		}
		return false
	}
	kind := "media"
	if errors.Is(err, errDetectedText) {
		kind = "text"
	} else if errors.Is(err, errDetectedVoice) {
		kind = "voice"
	}
	b.logf("detected %s taken in Go: message %s", kind, jsonx.ToString(get(body.Val("msg"), "message_id")))
	return true
}

var (
	errNotMedia = errors.New("left to Node by its kill switch")
	// Not failures: which branch took the turn.
	errDetectedText  = errors.New("text branch")
	errDetectedVoice = errors.New("voice branch")
)

func (b *Bot) detectedMediaJob(body *jsonx.Object) error {
	msg := body.Val("msg")
	token := str(body.Val("token"))
	senderName, snOK := body.Val("senderName").(string)
	replyContext, rcOK := optStrNull(body, "replyContext")
	from := get(msg, "from")
	userID, uOK := get(from, "id").(float64)
	chatID, cOK := get(msg, "chat", "id").(float64)
	if token == "" || !snOK || !rcOK || !uOK || !cOK || userID != float64(int64(userID)) || chatID != float64(int64(chatID)) {
		return errMediaNode
	}
	voiceID, vOK := voiceFileID(msg)
	if !vOK {
		return errMediaNode
	}
	var (
		photo         string
		hasPhoto, ok  bool
		vid, doc      any
		voice, isText bool
	)
	if voiceID != "" {
		voice = true
	} else {
		photo, hasPhoto, ok = largestPhotoID(msg)
		if !ok || hasPhoto && photo == "" {
			return errMediaNode
		}
		vid = get(msg, "video")
		if !jsTruthy(vid) {
			vid = get(msg, "video_note")
		}
		doc = get(msg, "document")
		isText = !hasPhoto && !jsTruthy(vid) && !jsTruthy(doc)
	}
	if (voice || isText) && nodeKeeps(EnvNodeDetectedText) {
		return errNotMedia
	}
	username, ok1 := optStr(from, "username")
	caption, ok2 := optStr(msg, "caption")
	text, ok3 := optStr(msg, "text")
	messageID, mOK := numField(msg, "message_id")
	topicID, tOK := numField(msg, "message_thread_id")
	if !ok1 || !ok2 || !ok3 || !mOK || !tOK {
		return errMediaNode
	}
	_, hasMID := getP(msg, "message_id")
	if !hasMID {
		return errMediaNode // `[msg:undefined]`
	}
	replyPhoto, hasReplyPhoto, ok4 := largestPhotoID(get(msg, "reply_to_message"))
	if !ok4 || hasReplyPhoto && replyPhoto == "" {
		return errMediaNode
	}
	var vidID, mime, docID, docName, docMime string
	switch {
	case voice, isText, hasPhoto:
	case jsTruthy(vid):
		var ok1, ok2 bool
		vidID, ok1 = get(vid, "file_id").(string)
		mime, ok2 = optStr(get(msg, "video"), "mime_type")
		if !ok1 || !ok2 || vidID == "" {
			return errMediaNode
		}
	default:
		var ok1, ok2, ok3 bool
		docID, ok1 = get(doc, "file_id").(string)
		docName, ok2 = optStr(doc, "file_name")
		docMime, ok3 = optStr(doc, "mime_type")
		if !ok1 || !ok2 || !ok3 || docID == "" {
			return errMediaNode
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errMediaNode
	}
	kind := "chats"
	if chatID < 0 {
		kind = "groups"
	}
	mediaDir := filepath.Join(home, ".config", "alma", kind, "media")
	_ = os.MkdirAll(mediaDir, 0o755)
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	defer cancel()

	senderTag := ""
	if username != "" {
		senderTag = " (@" + username + ")"
	}
	senderPrefix := "[From: " + memplatform.SenderName(senderName) + senderTag + " [id:" + jsonx.FormatNumber(userID) + "] [msg:" + jsonx.FormatNumber(float64(messageID)) + "]]"
	m := inboundMessage{chatID: int64(chatID), userID: int64(userID), username: username, messageID: messageID, topicID: topicID}
	trimmed := jsonx.TrimJS(caption)
	orText := or2(text, caption)

	replyPhotoPath, err := b.replyPhoto(ctx, token, home, replyPhoto, hasReplyPhoto)
	if err != nil {
		return err
	}

	switch {
	case voice:
		// this.onMessage(chatId, userId, replyContext || '', username, messageId, voiceFileId, imgs, detectedTopicId)
		m.text = replyContext
		m.voiceFileID = voiceID
		if replyPhotoPath != "" {
			m.imagePaths = []string{replyPhotoPath}
		}
		b.deliver(m)
		return errDetectedVoice

	case isText:
		t := senderPrefix
		if replyContext != "" {
			t += " " + replyContext
		}
		m.text = t + " " + orText
		var imgs []string
		if replyPhotoPath != "" {
			imgs = append(imgs, replyPhotoPath)
		}
		m.imagePaths = append(imgs, recentGroupImages(home, chatID, 60_000, float64(time.Now().UnixMilli()))...)
		if len(m.imagePaths) == 0 {
			m.imagePaths = nil
		}
		b.deliver(m)
		return errDetectedText

	case hasPhoto:
		p, err := b.grab(ctx, token, photo, func(u string) string {
			return mediaDir + "/alma-telegram-photo-" + msNow() + photoExt(u)
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download group photo: %v", err)
		}
		if p == "" {
			m.text = senderPrefix + " " + or2(orText, "[sent a photo but download failed]")
			break
		}
		c := or2(trimmed, "User sent a photo")
		if replyContext != "" {
			c = replyContext + " " + c
		}
		m.text = senderPrefix + " " + c
		if replyPhotoPath != "" {
			m.imagePaths = []string{replyPhotoPath, p}
		} else {
			m.imagePaths = []string{p}
		}

	case vidID != "":
		ext := "mp4"
		if parts := strings.Split(mime, "/"); len(parts) > 1 && parts[1] != "" {
			ext = parts[1]
		}
		p, err := b.grab(ctx, token, vidID, func(string) string {
			return mediaDir + "/alma-telegram-video-" + msNow() + "." + ext
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download group video: %v", err)
			m.text = senderPrefix + " " + or2(orText, "[sent a video but download failed]")
			break
		}
		if p == "" {
			return nil // Node sends nothing
		}
		m.text = senderPrefix + " " + or2(trimmed, "User sent a video") + "\n\n[Video saved at: " + p + "]"

	default:
		name := sanitizeFileName(docName, "file")
		p, err := b.grab(ctx, token, docID, func(string) string {
			return mediaDir + "/alma-telegram-doc-" + msNow() + "-" + name
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download group document: %v", err)
			return nil
		}
		if p == "" {
			return nil
		}
		docText := or2(trimmed, "User sent a file: "+name)
		if replyContext != "" {
			docText = replyContext + " " + docText
		}
		m.text = senderPrefix + " " + docText + "\n\n[File saved at: `" + p + "`]"
		if isImageName(name) {
			if replyPhotoPath != "" {
				m.imagePaths = []string{replyPhotoPath, p}
			} else {
				m.imagePaths = []string{p}
			}
		} else {
			if replyPhotoPath != "" {
				m.imagePaths = []string{replyPhotoPath}
			}
			m.filePaths = []fileAttachment{{path: p, name: name, mimeType: docMime}}
		}
	}
	b.deliver(m)
	return nil
}

var recentPhotoTS = lazyre.New(`_photo_([0-9]+)\.`)

// recentGroupImages is collectRecentGroupImages: the chat's
// `<chatId>_photo_<ms>.(jpg|jpeg|png)` files under groups/media sent within
// windowMs of now, sorted as JS sorts strings (UTF-16 code units), the last
// five.
func recentGroupImages(home string, chatID, windowMs, now float64) []string {
	mediaDir := filepath.Join(home, ".config", "alma", "groups", "media")
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		return nil
	}
	prefix := jsonx.FormatNumber(chatID) + "_photo_"
	var recent []string
	for _, e := range entries {
		f := e.Name()
		if !strings.HasPrefix(f, prefix) || !photoName(f) {
			continue
		}
		m := recentPhotoTS.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		// parseInt: only ErrRange is possible, and its ±Inf is parseInt's Infinity.
		ts, _ := strconv.ParseFloat(m[1], 64)
		if now-ts <= windowMs {
			recent = append(recent, filepath.Join(mediaDir, f))
		}
	}
	sort.SliceStable(recent, func(i, j int) bool { return utf16Less(recent[i], recent[j]) })
	if len(recent) > 5 {
		recent = recent[len(recent)-5:]
	}
	return recent
}

// photoName is /\.(jpg|jpeg|png)$/i (ASCII case folding: no u flag).
func photoName(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 || !asciiOnly(name[i+1:]) {
		return false
	}
	switch strings.ToLower(name[i+1:]) {
	case "jpg", "jpeg", "png":
		return true
	}
	return false
}

// utf16Less is JS's default sort order: UTF-16 code units.
func utf16Less(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}
