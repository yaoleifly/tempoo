package discordbridge

import (
	"context"
	"database/sql"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// G21c: a reply's media (DiscordBridge.sendReplyMedia) and the fallback
// path's image (sendFallbackImage) with Go's own bot: the auto voice reply
// (tts.auto, the smart classifier), the reply's file paths, the last inline
// image, the tool results' files and the selfie block. Speech synthesis is
// on-device (sherpa-onnx) and stays Node's: the B89 'generate' op, called
// only when a voice reply is due. ALMA_NODE_DC_REPLY_MEDIA=1 hands both to
// Node (through its proxy bot) again.
const EnvNodeReplyMedia = "ALMA_NODE_DC_REPLY_MEDIA"

// mediaInGo is whether the reply's media is sent from here.
func (b *Bot) mediaInGo() bool {
	return b.own != nil && inGo(EnvNodeReplyMedia) && b.s.cfg.Speech != nil
}

var (
	mediaImageRe   = lazyre.New(`(?i)\.(jpg|jpeg|png|gif|webp)$`)
	selfieRe       = lazyre.New(`(?i)alma[` + jsWS + `]+selfie`)
	dataURLRe      = lazyre.New(`(?s)^data:[^;]+;base64,(.+)$`)
	voiceFileRe    = lazyre.New(`\.(wav|ogg|mp3|opus)`)
	mediaAudioExts = map[string]bool{"mp3": true, "wav": true, "ogg": true, "flac": true, "aac": true, "m4a": true, "opus": true}
	toolImageExts  = map[string]bool{"jpg": true, "jpeg": true, "png": true, "gif": true, "webp": true, "bmp": true, "svg": true, "tiff": true, "heic": true, "heif": true, "avif": true}
)

// voiceSmartInstructions is tts-utils shouldSendVoiceSmart's, verbatim
// (chanops.VoiceSmartInstructions, shared with Telegram's).
const voiceSmartInstructions = chanops.VoiceSmartInstructions

// mediaPlan is what the last assistant message decides before anything
// is sent; ok false where Node's reading (a throw it catches, a value it
// coerces) is not reproduced here.
type mediaPlan struct {
	voiceByTool bool
	selfie      bool
	inline      *inlineImage
}

type inlineImage struct {
	data []byte
	png  bool
	gif  bool
}

// plan reads the message the way voiceSentByToolIn, threadContainsSelfie
// and the inline image block each do.
func plan(msg *jsonx.Object) (mediaPlan, bool) {
	var p mediaPlan
	if msg == nil {
		return p, true
	}
	raw := msg.Val("parts")
	ps, isArr := raw.([]any)
	if !isArr && jsonx.Truthy(raw) {
		return p, false
	}
	var img any
	for _, part := range ps {
		po, isObj := jsonx.AsObject(part)
		if !isObj || po == nil {
			return p, false
		}
		// voiceSentByToolIn: p.input?.command.
		if cmd := get(po, "input", "command"); jsonx.Truthy(cmd) {
			s, isStr := cmd.(string)
			if !isStr {
				return p, false
			}
			if strings.Contains(s, "alma tts") || strings.Contains(s, "alma msg voice") || strings.Contains(s, "alma send") && voiceFileRe.MatchString(s) {
				p.voiceByTool = true
			}
		}
		typ := po.Val("type")
		ts, isStr := typ.(string)
		if !isStr && jsonx.Truthy(typ) {
			return p, false
		}
		// threadContainsSelfie: a tool part's args or result text.
		if strings.HasPrefix(ts, "tool-") {
			args := or(get(po, "toolInvocation", "args"), po.Val("args"))
			cmd := ""
			if jsonx.Truthy(args) {
				c := or(get(args, "command"), get(args, "input"))
				if jsonx.Truthy(c) {
					s, isStr := c.(string)
					if !isStr {
						return p, false
					}
					cmd = s
				}
			}
			res := ""
			if s, isStr := po.Val("result").(string); isStr {
				res = s
			} else if t := po.Val("text"); jsonx.Truthy(t) {
				s, isStr := t.(string)
				if !isStr {
					return p, false
				}
				res = s
			}
			if selfieRe.MatchString(cmd) || selfieRe.MatchString(res) {
				p.selfie = true
			}
		}
		// The inline image: the last top-level file part with an image/
		// mediaType and a url.
		if ts == "file" && !jsonx.Truthy(po.Val("parentToolCallId")) {
			mt, url := po.Val("mediaType"), po.Val("url")
			if mt != nil {
				s, isStr := mt.(string)
				if !isStr {
					return p, false
				}
				if strings.HasPrefix(s, "image/") && jsonx.Truthy(url) {
					if _, isStr := url.(string); !isStr {
						return p, false
					}
					img = po
				}
			}
		}
	}
	if img != nil {
		m := dataURLRe.FindStringSubmatch(jsonx.ToString(get(img, "url")))
		if m != nil {
			mt := jsonx.ToString(get(img, "mediaType"))
			p.inline = &inlineImage{data: decodeBase64JS(m[1]), png: strings.Contains(mt, "png"), gif: strings.Contains(mt, "gif")}
		}
	}
	return p, true
}

// decodeBase64JS is Buffer.from(s, 'base64'): the URL-safe alphabet too,
// other characters skipped, decoding stops at the first '='.
func decodeBase64JS(s string) []byte {
	val := func(c byte) int {
		switch {
		case c >= 'A' && c <= 'Z':
			return int(c - 'A')
		case c >= 'a' && c <= 'z':
			return int(c-'a') + 26
		case c >= '0' && c <= '9':
			return int(c-'0') + 52
		case c == '+' || c == '-':
			return 62
		case c == '/' || c == '_':
			return 63
		}
		return -1
	}
	out := make([]byte, 0, len(s)*3/4)
	acc, bits := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '=' {
			break
		}
		v := val(s[i])
		if v < 0 {
			continue
		}
		acc = acc<<6 | v
		bits += 6
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(acc>>bits))
			acc &= 1<<bits - 1
		}
	}
	return out
}

// extname is path.extname(fp) without its dot, lower-cased: a leading
// dot alone is no extension.
func extname(fp string) string {
	base := filepath.Base(fp)
	i := strings.LastIndex(base, ".")
	if i <= 0 {
		return ""
	}
	return strings.ToLower(base[i+1:])
}

// isOwner is isOwnerChat(userId): USER.md's discord_id.
func isOwner(userID string) bool {
	return userID != "" && userID == ownerDiscordID()
}

// ownerDiscordID is USER.md's discord_id, "" where it has none.
func ownerDiscordID() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return readOwnerInfo(home).discordID
}

// replyMedia is the 'media' call answered here (true), or Node's (false:
// nothing was sent).
func (b *Bot) replyMedia(g *gen, threadID, assistantMessageID, cleanedText string, filePaths []string) bool {
	if !b.mediaInGo() {
		return false
	}
	db, err := b.db()
	if err != nil {
		return false
	}
	ctx, cancel := b.opCtx()
	msg, err := chanops.AssistantMessage(ctx, db, threadID, assistantMessageID)
	if err != nil {
		cancel()
		return false
	}
	p, ok := plan(msg)
	if !ok {
		cancel()
		return false
	}
	already := map[string]bool{}
	for _, fp := range filePaths {
		already[fp] = true
	}
	toolFiles, err := chanops.ToolResultFilesFor(ctx, db, threadID, assistantMessageID, already)
	cancel()
	if err != nil {
		return false
	}

	// Auto TTS (tts.auto), unless a tool already sent a voice.
	if cleanedText != "" && !p.voiceByTool {
		d := voiceDecision(b.settings(), g.isVoiceMessage)
		voice := d == true
		if d == "smart" {
			v, err := b.voiceSmart(db, g, cleanedText)
			if errors.Is(err, chanops.ErrNode) {
				return false
			}
			voice = v
		}
		if voice {
			b.speak(g.channelID, cleanedText)
		}
	}

	blocked := !isOwner(g.userID) && p.selfie
	for _, fp := range filePaths {
		ext := extname(fp)
		switch {
		case mediaImageRe.MatchString(fp):
			if blocked {
				continue
			}
			b.sendPathFile(g.channelID, fp, "", "sendPhoto", "[photo]")
		case mediaAudioExts[ext]:
			b.sendAudio(g.channelID, fp, ext)
		default:
			b.sendPathFile(g.channelID, fp, "", "sendFile", "[file]")
		}
	}
	if blocked {
		return true
	}
	if p.inline != nil {
		ext := "jpg"
		if p.inline.png {
			ext = "png"
		} else if p.inline.gif {
			ext = "gif"
		}
		b.sendInline(g.channelID, p.inline.data, ext)
	}
	// sendFilesFromToolResults: a path named twice goes once.
	sent := map[string]bool{}
	for _, fp := range toolFiles {
		if sent[fp] {
			continue
		}
		sent[fp] = true
		ext := extname(fp)
		switch {
		case toolImageExts[ext]:
			b.sendPathFile(g.channelID, fp, "", "sendPhoto", "[photo]")
		case mediaAudioExts[ext]:
			b.sendAudio(g.channelID, fp, ext)
		default:
			b.sendPathFile(g.channelID, fp, "", "sendFile", "[file]")
		}
	}
	return true
}

// fallbackImage is the 'fallback-image' call answered here (true).
func (b *Bot) fallbackImage(channelID, userID string, msg *jsonx.Object) bool {
	if !b.mediaInGo() {
		return false
	}
	p, ok := plan(msg)
	if !ok {
		return false
	}
	if !isOwner(userID) && p.selfie {
		return true
	}
	if p.inline != nil {
		ext := "jpg"
		if p.inline.png {
			ext = "png"
		}
		b.sendInline(channelID, p.inline.data, ext)
	}
	return true
}

// sendInline writes the image to os.tmpdir()'s alma-discord-gen-<ms>.<ext>,
// sends it and removes it a minute later.
func (b *Bot) sendInline(channelID string, data []byte, ext string) {
	tmp := filepath.Join(os.TempDir(), "alma-discord-gen-"+strconv.FormatInt(time.Now().UnixMilli(), 10)+"."+ext)
	if os.WriteFile(tmp, data, 0o644) != nil {
		return
	}
	b.sendPathFile(channelID, tmp, "", "sendPhoto", "[photo]")
	time.AfterFunc(time.Minute, func() { os.Remove(tmp) })
}

// sendAudio sends an audio file as OGG/Opus (Discord's player), the file
// itself when it cannot be read or converted.
func (b *Bot) sendAudio(channelID, fp, ext string) {
	data, err := os.ReadFile(fp)
	if err == nil && ext != "ogg" && ext != "opus" {
		data, err = convertToOpus(b.ctx, data)
	}
	if err != nil {
		b.sendPathFile(channelID, fp, "", "sendFile", "[file]")
		return
	}
	b.sendData(channelID, "alma-voice.ogg", data, "", "sendVoice", "[voice]")
}

// ffmpegRun runs ffmpeg (tests replace it).
var ffmpegRun = func(ctx context.Context, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ffmpeg", args...).Run()
}

// convertToOpus is tts-utils convertToOpus: ffmpeg, 15 s, both temp
// files removed.
func convertToOpus(ctx context.Context, in []byte) ([]byte, error) {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	id := make([]byte, 8)
	for i := range id {
		id[i] = digits[rand.Intn(len(digits))]
	}
	src := "/tmp/alma-tts-in-" + string(id) + ".mp3"
	dst := "/tmp/alma-tts-out-" + string(id) + ".ogg"
	if err := os.WriteFile(src, in, 0o666); err != nil {
		return nil, err
	}
	defer os.Remove(src)
	defer os.Remove(dst)
	if err := ffmpegRun(ctx, []string{"-y", "-i", src, "-c:a", "libopus", "-b:a", "64k", "-ar", "48000", "-ac", "1", dst}); err != nil {
		return nil, err
	}
	return os.ReadFile(dst)
}

// speak is textToSpeech + sendVoice; failures are logged and dropped.
func (b *Bot) speak(channelID, text string) {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	audio, err := b.s.cfg.Speech(ctx, text)
	cancel()
	if err != nil || len(audio) == 0 {
		return
	}
	b.sendData(channelID, "alma-voice.ogg", audio, "", "sendVoice", "[voice]")
}

// voiceSmart is shouldSendVoiceSmart with the channel's last five lines;
// chanops.ErrNode where the tool model is Node's.
func (b *Bot) voiceSmart(db *sql.DB, g *gen, reply string) (bool, error) {
	var lines []string
	for _, m := range b.ledger.recent(g.channelID, 5) {
		t, ok := chanops.Cut16(jsonx.ToString(m.Val("text")), 100)
		if !ok {
			return false, chanops.ErrNode
		}
		lines = append(lines, "["+jsonx.ToString(m.Val("from"))+"]: "+t)
	}
	if g.isVoiceMessage {
		return true, nil
	}
	gen := b.s.cfg.Gen
	if gen == nil {
		return false, chanops.ErrNode
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	res, err := toolmodel.Resolve(db, false)
	if err != nil {
		return false, chanops.ErrNode
	}
	model, isStr := res.Val("model").(string)
	if !isStr {
		if res.Val("model") != nil {
			return false, chanops.ErrNode
		}
		return false, nil
	}
	if model == "" {
		return false, nil
	}
	pid, mid, ok := embeddings.ParseModelString(model)
	if !ok {
		return false, nil
	}
	usage := toolgen.Usage{Purpose: "tool"}
	lm, err := gen.Model(ctx, pid, mid, usage)
	if err != nil {
		return false, chanops.ErrNode
	}
	if lm == nil {
		return false, nil
	}
	excerpt, ok := chanops.Cut16(reply, 200)
	if !ok {
		return false, chanops.ErrNode
	}
	kind := "Private chat"
	if g.isGroupChat {
		kind = "Group chat"
	}
	recent := ""
	if r := strings.Join(lines, "\n"); r != "" {
		recent = "Recent context:\n" + r + "\n\n"
	}
	prompt := kind + ". User sent text.\n" + recent + "Alma's reply: \"" + excerpt + "\"\n\nVOICE or TEXT?"
	maxTokens := 8
	out, ok, err := gen.TextMax(ctx, pid, mid, voiceSmartInstructions, prompt, &maxTokens, usage)
	if errors.Is(err, toolgen.ErrNode) {
		return false, chanops.ErrNode
	}
	if err != nil || !ok {
		return false, nil
	}
	return strings.HasPrefix(strings.ToUpper(jsonx.TrimJS(out)), "VOICE"), nil
}
