package telegrambridge

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/weixinbot"
)

// G41: the photos and files a turn ends with ('deliver-media' and 'images'),
// sent here when Go sends for the bot; Node's MessageBridge otherwise.

var selfieCmdRe = lazyre.New(`(?i)alma[` + jsSpace + `]+selfie`)

var (
	imageExts = extSet("jpg jpeg png gif webp bmp svg tiff tif heic heif avif")
	videoExts = extSet("mp4 mov avi mkv webm flv m4v 3gp")
	audioExts = extSet("mp3 wav ogg flac aac m4a opus wma aiff")
)

func extSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(s) {
		m[e] = true
	}
	return m
}

// homeDir is `process.env.HOME || os.homedir()`.
func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// isOwnerChat is MessageBridge.isOwnerChat.
func isOwnerChat(userID int64) bool {
	if userID == 0 {
		return false
	}
	id := readOwnerInfo(homeDir()).telegramID
	return id != "" && strconv.FormatInt(userID, 10) == id
}

// containsSelfie is threadContainsSelfie on the last assistant message.
func containsSelfie(msg *jsonx.Object) bool {
	if msg == nil {
		return false
	}
	ps, _ := msg.Val("parts").([]any)
	for _, p := range ps {
		o, ok := jsonx.AsObject(p)
		if !ok {
			return false // Node's catch
		}
		t, _ := o.Val("type").(string)
		if !strings.HasPrefix(t, "tool-") {
			continue
		}
		args := get(o, "toolInvocation", "args")
		if !jsTruthy(args) {
			args = o.Val("args")
		}
		var command any
		if a, ok := jsonx.AsObject(args); ok {
			command = a.Val("command")
			if !jsTruthy(command) {
				command = a.Val("input")
			}
		}
		if jsTruthy(command) && selfieCmdRe.MatchString(jsonx.ToString(command)) {
			return true
		}
		var result any = o.Val("result")
		if _, isStr := result.(string); !isStr {
			result = o.Val("text")
		}
		if jsTruthy(result) && selfieCmdRe.MatchString(jsonx.ToString(result)) {
			return true
		}
	}
	return false
}

// lastImagePart is sendGeneratedImages' pick: the last image file part
// with a url.
func lastImagePart(ps []any) *jsonx.Object {
	var last *jsonx.Object
	for _, p := range ps {
		o, ok := jsonx.AsObject(p)
		if !ok || jsonx.Truthy(o.Val("parentToolCallId")) || o.Val("type") != "file" {
			continue
		}
		if mt, _ := o.Val("mediaType").(string); strings.HasPrefix(mt, "image/") && jsTruthy(o.Val("url")) {
			last = o
		}
	}
	return last
}

var b64Junk = lazyre.New(`[^A-Za-z0-9+/]`)

// nodeBase64 is Buffer.from(s, 'base64'): other characters are skipped.
func nodeBase64(s string) []byte {
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	if i := strings.IndexByte(s, '='); i >= 0 {
		s = s[:i]
	}
	s = b64Junk.ReplaceAllString(s, "")
	if len(s)%4 == 1 {
		s = s[:len(s)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(s)
	return out
}

// mediaGo answers 'deliver-media' (withFiles) or 'images' here; nil when
// Node is to.
func (b *Bot) mediaGo(chatID, userID, topicID int64, threadID string, withFiles bool) *jsonx.Object {
	return b.mediaGoFor(chatID, userID, topicID, threadID, "", withFiles)
}

func (b *Bot) mediaGoFor(chatID, userID, topicID int64, threadID, assistantMessageID string, withFiles bool) *jsonx.Object {
	if nodeChannel() || b.s.cfg.SendForm == nil || !sendsInGo() || !chatLogInGo() || b.s.ledger() == nil || (chatID < 0 && b.groups == nil) {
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
	var ps []any
	if msg != nil {
		var isArr bool
		if ps, isArr = msg.Val("parts").([]any); !isArr && msg.Val("parts") != nil {
			return nil
		}
	}
	// The shapes on which Node's scans throw part-way stay Node's.
	if _, ok := imageToSend(ps); !ok {
		return nil
	}
	if withFiles {
		if _, ok := toolFileToSend(ps, homeDir()); !ok {
			return nil
		}
	}
	if !isOwnerChat(userID) && containsSelfie(msg) {
		return obj(key, false)
	}
	chat := float64(chatID)
	var topic any // a JS number, as the form's message_thread_id is String(tid)
	if topicID != 0 {
		topic = float64(topicID)
	}
	sentPaths := map[string]bool{}
	sent, deferred := b.sendGeneratedImage(chat, threadID, ps, sentPaths, topic)
	if deferred {
		return nil
	}
	if withFiles && b.sendToolResultFiles(chat, ps, sentPaths, topic, !sent) {
		return nil
	}
	return obj(key, sent)
}

// sendGeneratedImage is MessageBridge.sendGeneratedImages; deferred when
// Node is to send it (nothing was sent here).
func (b *Bot) sendGeneratedImage(chat float64, threadID string, ps []any, sentPaths map[string]bool, topic any) (sent, deferred bool) {
	part := lastImagePart(ps)
	if part == nil {
		return false, false
	}
	m := dataURLRe.FindStringSubmatch(jsonx.ToString(part.Val("url")))
	if m == nil {
		return false, false
	}
	mt := jsonx.ToString(part.Val("mediaType"))
	ext := "jpg"
	if strings.Contains(mt, "png") {
		ext = "png"
	} else if strings.Contains(mt, "gif") {
		ext = "gif"
	}
	tmp := filepath.Join(os.TempDir(), "alma-gen-"+strconv.FormatInt(nowMS(), 10)+"."+ext)
	if err := os.WriteFile(tmp, nodeBase64(m[1]), 0o644); err != nil {
		b.logf("sendGeneratedImages error: %v", err)
		return false, false
	}
	removeLater := func() { time.AfterFunc(30*time.Second, func() { _ = os.Remove(tmp) }) }
	if _, err := b.sendGroupFile(chat, "photo", tmp, nil, "", topic); err != nil {
		if errors.Is(err, errDeferred) {
			_ = os.Remove(tmp)
			return false, true
		}
		removeLater()
		b.logf("sendGeneratedImages error: %v", err)
		return false, false
	}
	sentPaths[tmp] = true
	removeLater()
	b.mu.Lock()
	if g := b.gens[threadID]; g != nil && g.chatID == int64(chat) {
		g.sentImages = true
	} else {
		for _, g := range b.gens {
			if g.chatID == int64(chat) {
				g.sentImages = true
				break
			}
		}
	}
	b.mu.Unlock()
	return true, false
}

// sendToolResultFiles is MessageBridge.sendFilesFromToolResults; deferred
// when its first send is Node's (canDefer: nothing was sent before it).
// After a send here, one Go can no longer make fails like Node's would.
func (b *Bot) sendToolResultFiles(chat float64, ps []any, sentPaths map[string]bool, topic any, canDefer bool) (deferred bool) {
	home := homeDir()
	for _, p := range ps {
		o, _ := jsonx.AsObject(p)
		t, _ := o.Val("type").(string)
		if !strings.HasPrefix(t, "tool-") {
			continue
		}
		text, isStr := o.Val("result").(string)
		if !isStr {
			text, _ = o.Val("text").(string)
		}
		if text == "" {
			continue
		}
		for _, m := range toolPathRe.FindAllStringSubmatch(text, -1) {
			fp := pathTrailRe.ReplaceAllString(m[1], "")
			if strings.HasPrefix(fp, "~") {
				fp = strings.Replace(fp, "~", home, 1)
			}
			if strings.Contains(fp, "/selfies/") || strings.Contains(fp, "/alma/selfies") || sentPaths[fp] {
				continue
			}
			if st, err := os.Stat(fp); err != nil || !st.Mode().IsRegular() {
				continue
			}
			ext := strings.ToLower(strings.TrimPrefix(nodeExt(fp), "."))
			var err error
			switch {
			case imageExts[ext]:
				_, err = b.sendGroupFile(chat, "photo", fp, nil, "", topic)
			case videoExts[ext]:
				_, err = b.sendGroupFile(chat, "video", fp, nil, "", topic)
			case audioExts[ext]:
				// A voice bubble (OGG/Opus); the raw file when that fails.
				var data []byte
				if data, err = weixinbot.ReadFile(fp); err == nil {
					if opus, cerr := convertToOpus(b.ctx, data); cerr == nil {
						if _, err = b.sendFile(chat, "voice", "", opus, "", topic); err == nil {
							break
						}
					}
					_, err = b.sendFile(chat, "voice", "", data, "", topic)
				}
			default:
				_, err = b.sendGroupFile(chat, "document", fp, nil, "", topic)
			}
			if canDefer && errors.Is(err, errDeferred) {
				return true
			}
			canDefer = false
			if err != nil {
				b.logf("Failed to send file from tool result %s: %v", fp, err)
				continue
			}
			sentPaths[fp] = true
		}
	}
	return false
}
