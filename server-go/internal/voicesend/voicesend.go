// Package voicesend is the Go port of POST /api/voice/send (server.ts
// sendVoiceApi, B97): the send_voice skill's command.
//
// Node keeps one thing: the pending send_voice callback of the Telegram
// turn in flight (electron/tools/sendVoice.ts, a closure in Node's
// memory). One narrow op, POST /__alma_go/voice-pending {text}, runs it and
// answers {success} or {threw}. Everything else is Go's: the body check,
// the stored settings, the TTS request (ElevenLabs, else OpenAI tts-1 with
// getOpenAIApiKeyForTts's key), the ffmpeg conversion to OGG/Opus at
// convertToOpus's /tmp paths, and the Bot API sendVoice upload through the
// Telegram wire (networkFetch semantics, authEndpoint's test redirect).
package voicesend

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route's kill-switch name.
const Group = "voice-send"

// Pending is the Node op: {success: bool}, or {threw: String(e)} when the
// callback threw.
type Pending func(ctx context.Context, text string) (*jsonx.Object, error)

// FetchFunc sends one request: mode "bare" is a bare fetch() in Node's
// main process, "net" is networkFetch.
type FetchFunc func(ctx context.Context, mode, method, url string, headers []providers.Header, body []byte) (*providers.FetchResult, error)

// Service serves the route.
type Service struct {
	DB      func() *sql.DB
	Pending Pending     // nil: the route is Node's
	NodeUp  func() bool // nil: assumed up
	// Fetch, FFmpeg and the bases are the outside world; tests replace
	// them (nil / "": the real ones).
	Fetch          FetchFunc
	FFmpeg         func(ctx context.Context, args []string) error
	ElevenLabsBase string // https://api.elevenlabs.io
	OpenAIBase     string // https://api.openai.com
	TelegramBase   string // https://api.telegram.org (authEndpoint applies)
	TmpDir         string // /tmp
}

// Register adds the route.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/voice/send", Group, true, s.send)
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// body is express.json's req.body: {} for an empty request.
func body(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		return jsonx.NewObject(), true
	}
	o, ok := httpx.JSONBody(r, raw, over)
	if !ok || loneSurrogate.Match(raw) {
		return nil, false
	}
	return o, true
}

func answer(w http.ResponseWriter, r *http.Request, status int, success bool, errMsg string) {
	o := jsonx.NewObject()
	o.Set("success", success)
	if errMsg != "" {
		o.Set("error", errMsg)
	}
	httpx.JSON(w, r, status, o)
}

func (s *Service) fetch(ctx context.Context, mode, method, u string, headers []providers.Header, b []byte) (*providers.FetchResult, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, mode, method, u, headers, b)
	}
	if mode == "bare" {
		return providers.BareFetch(ctx, s.DB, method, u, headers, b)
	}
	return providers.NetForward(ctx, s.DB, method, u, headers, b)
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// get is `o?.k` for a parsed JSON value.
func get(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

// errDefer marks an input whose Node behavior is not reproduced: nothing
// left this process for it yet.
var errDefer = errors.New("voicesend: defer")

func (s *Service) send(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if s.Pending == nil || s.DB == nil || s.DB() == nil {
		return httpx.ErrDefer
	}
	in, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	text, isStr := in.Val("text").(string)
	if !isStr || text == "" {
		answer(w, r, http.StatusBadRequest, false, `Missing "text" field`)
		return nil
	}
	ctx := r.Context()
	db := s.DB()
	// Everything that could defer is read before Node's callback runs:
	// after it, the request is Go's to finish.
	settings, err := readSettings(ctx, db)
	if err != nil {
		return httpx.ErrDefer
	}
	plan, err := s.planFallback(ctx, db, settings, in.Val("chatId"))
	if err != nil {
		return httpx.ErrDefer
	}
	if s.NodeUp != nil && !s.NodeUp() {
		return httpx.ErrDefer
	}
	out, err := s.Pending(ctx, text)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		// The callback may have sent: never hand the request to Node again.
		log.Printf("[voice-send] Node's pending send_voice did not answer: %v", err)
		answer(w, r, http.StatusInternalServerError, false, "Error: Node's pending send_voice did not answer")
		return nil
	}
	if threw, ok := out.Val("threw").(string); ok {
		answer(w, r, http.StatusInternalServerError, false, threw)
		return nil
	}
	if out.Val("success") == true {
		answer(w, r, http.StatusOK, true, "")
		return nil
	}
	if plan == nil {
		answer(w, r, http.StatusOK, false, "No active Telegram context and no bot token configured")
		return nil
	}
	audio := s.generateTTS(ctx, db, text, plan)
	if audio == nil {
		answer(w, r, http.StatusOK, false, "TTS generation failed")
		return nil
	}
	res, err := s.sendVoice(ctx, plan, audio)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		answer(w, r, http.StatusInternalServerError, false, jsError(err))
		return nil
	}
	v, ok := res.JSON()
	if !ok {
		// response.json()'s SyntaxError: V8's message is not reproduced.
		answer(w, r, http.StatusInternalServerError, false, "SyntaxError: Unexpected token in JSON")
		return nil
	}
	answer(w, r, http.StatusOK, get(v, "ok") == true, "")
	return nil
}

// jsError is String(e) for a rejected fetch.
func jsError(err error) string {
	if errors.Is(err, providers.ErrUnportedFetch) {
		return "Error: fetch failed"
	}
	if err.Error() == "fetch failed" {
		return "TypeError: fetch failed"
	}
	return "Error: " + err.Error()
}

// readSettings is `settingsRow ? JSON.parse(settingsRow.settingsData) : {}`;
// a text JSON.parse throws on is errDefer.
func readSettings(ctx context.Context, db *sql.DB) (any, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return jsonx.NewObject(), nil
	}
	if err != nil || !raw.Valid || loneSurrogate.MatchString(raw.String) {
		return nil, errDefer
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return nil, errDefer
	}
	return v, nil
}

// fallbackPlan is the decided fallback send (nil: no token or chat).
type fallbackPlan struct {
	botToken string
	chatID   string // String(targetChatId)
	// ElevenLabs, when tts.provider is 'elevenlabs' with a key.
	elevenKey, voiceID string
	modelID            any // tts.modelId || 'eleven_multilingual_v2', as JSON.stringify writes it
	eleven             bool
}

// planFallback reads what the fallback will send; errDefer for a value
// whose JS coercion this port does not reproduce, or a proxy Go leaves to
// Node.
func (s *Service) planFallback(ctx context.Context, db *sql.DB, settings, chatID any) (*fallbackPlan, error) {
	tg := get(settings, "telegram")
	token := get(tg, "botToken")
	target := chatID
	if !jsonx.Truthy(target) {
		target = get(tg, "chatId")
	}
	if !jsonx.Truthy(target) {
		target = get(get(settings, "heartbeat"), "targetChatId")
	}
	if !jsonx.Truthy(token) || !jsonx.Truthy(target) {
		return nil, nil
	}
	p := &fallbackPlan{}
	var ok bool
	if p.botToken, ok = token.(string); !ok {
		return nil, errDefer
	}
	switch target.(type) {
	case string, float64, bool:
		p.chatID = jsonx.ToString(target)
	default:
		return nil, errDefer
	}
	tts := get(settings, "tts")
	if get(tts, "provider") == "elevenlabs" && jsonx.Truthy(get(tts, "apiKey")) {
		key, ok := get(tts, "apiKey").(string)
		if !ok {
			return nil, errDefer
		}
		p.eleven, p.elevenKey = true, key
		p.voiceID = "r6qgCCGI7RWKXCagm158"
		if v := get(tts, "voiceId"); jsonx.Truthy(v) {
			vs, ok := v.(string)
			if !ok {
				return nil, errDefer
			}
			p.voiceID = vs
		}
		p.modelID = "eleven_multilingual_v2"
		if m := get(tts, "modelId"); jsonx.Truthy(m) {
			p.modelID = m
		}
		if s.Fetch == nil && providers.SystemProxy(ctx, s.DB, "api.elevenlabs.io") {
			return nil, errDefer
		}
	}
	if s.Fetch == nil && (providers.SystemProxy(ctx, s.DB, "api.openai.com") || providers.SystemProxy(ctx, s.DB, "api.telegram.org")) {
		return nil, errDefer
	}
	return p, nil
}

// openAIKey is getOpenAIApiKeyForTts.
func openAIKey(ctx context.Context, db *sql.DB) string {
	rows, err := db.QueryContext(ctx, `SELECT api_key, base_url FROM providers WHERE type = ?`, "openai")
	if err != nil {
		return ""
	}
	defer rows.Close()
	var first string
	n := 0
	for rows.Next() {
		var key, base sql.NullString
		if rows.Scan(&key, &base) != nil {
			return ""
		}
		if n == 0 {
			first = key.String
		}
		n++
		if (!base.Valid || base.String == "") && key.String != "" && !strings.Contains(key.String, "dummy") {
			return key.String
		}
	}
	return first
}

// generateTTS is generateTtsAudio: nil on any failure.
func (s *Service) generateTTS(ctx context.Context, db *sql.DB, text string, p *fallbackPlan) []byte {
	var mp3 []byte
	if p.eleven {
		b := jsonx.NewObject()
		b.Set("text", text)
		b.Set("model_id", p.modelID)
		u := or(s.ElevenLabsBase, "https://api.elevenlabs.io") + "/v1/text-to-speech/" + p.voiceID
		res, err := s.fetch(ctx, "bare", http.MethodPost, u, []providers.Header{
			{Name: "Content-Type", Value: "application/json"},
			{Name: "xi-api-key", Value: p.elevenKey},
		}, []byte(jsonx.MarshalString(b)))
		if err == nil && res.OK() {
			mp3 = res.Body
		}
	}
	if mp3 == nil {
		key := openAIKey(ctx, db)
		if key == "" {
			return nil
		}
		b := jsonx.NewObject()
		b.Set("model", "tts-1")
		b.Set("voice", "alloy")
		b.Set("input", text)
		res, err := s.fetch(ctx, "bare", http.MethodPost, or(s.OpenAIBase, "https://api.openai.com")+"/v1/audio/speech", []providers.Header{
			{Name: "Content-Type", Value: "application/json"},
			{Name: "Authorization", Value: "Bearer " + key},
		}, []byte(jsonx.MarshalString(b)))
		if err != nil || !res.OK() {
			if err != nil {
				log.Printf("[TTS] Generation failed: %v", err)
			}
			return nil
		}
		mp3 = res.Body
	}
	out, err := s.convertToOpus(ctx, mp3)
	if err != nil {
		log.Printf("[TTS] Generation failed: %v", err)
		return nil
	}
	return out
}

// randID is Math.random().toString(36).slice(2, 10).
func randID() string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, 8)
	for i := range b {
		k, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			k = big.NewInt(time.Now().UnixNano() % 36)
		}
		b[i] = digits[k.Int64()]
	}
	return string(b)
}

// convertToOpus is tts-utils convertToOpus: ffmpeg, 15 s, both temp files
// removed.
func (s *Service) convertToOpus(ctx context.Context, mp3 []byte) ([]byte, error) {
	id := randID()
	dir := or(s.TmpDir, "/tmp")
	in := dir + "/alma-tts-in-" + id + ".mp3"
	out := dir + "/alma-tts-out-" + id + ".ogg"
	if err := os.WriteFile(in, mp3, 0o666); err != nil {
		return nil, err
	}
	defer os.Remove(in)
	defer os.Remove(out)
	args := []string{"-y", "-i", in, "-c:a", "libopus", "-b:a", "64k", "-ar", "48000", "-ac", "1", out}
	run := s.FFmpeg
	if run == nil {
		run = func(ctx context.Context, args []string) error {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return exec.CommandContext(ctx, "ffmpeg", args...).Run()
		}
	}
	if err := run(ctx, args); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// boundary is undici's FormData boundary shape.
func boundary() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1e11))
	if err != nil {
		n = big.NewInt(time.Now().UnixNano() % 1e11)
	}
	return fmt.Sprintf("----formdata-undici-0%011d", n.Int64())
}

// sendVoice is the sendVoice upload: chat_id, then voice (voice.ogg,
// audio/ogg).
func (s *Service) sendVoice(ctx context.Context, p *fallbackPlan, audio []byte) (*providers.FetchResult, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.SetBoundary(boundary()); err != nil {
		return nil, err
	}
	if err := mw.WriteField("chat_id", p.chatID); err != nil {
		return nil, err
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="voice"; filename="voice.ogg"`)
	h.Set("Content-Type", "audio/ogg")
	part, err := mw.CreatePart(h)
	if err != nil {
		return nil, err
	}
	part.Write(audio)
	if err := mw.Close(); err != nil {
		return nil, err
	}
	u := authbase.URL(or(s.TelegramBase, "https://api.telegram.org") + "/bot" + p.botToken + "/sendVoice")
	return s.fetch(ctx, "net", http.MethodPost, u, []providers.Header{
		{Name: "Content-Type", Value: mw.FormDataContentType()},
	}, buf.Bytes())
}
