package cloudstt

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the routes' kill switch.
const Group = "speechInput"

// audioLimit is express.raw's '25mb'; testLimit is the test route's
// express.json '5mb'.
const (
	audioLimit = 25 << 20
	testLimit  = 5 << 20
)

// Service answers the routes.
type Service struct {
	DB func() *sql.DB
	// Resolve is network.proxy "system" (nil = direct).
	Resolve func(ctx context.Context, target string) (string, error)
	// Fetch, Sleep, Now, DoubaoOpen and DashscopeOpen are test seams (nil = the real
	// ones).
	Fetch         Fetch
	Sleep         func(time.Duration)
	Now           func() time.Time
	DoubaoOpen    DoubaoOpener
	DashscopeOpen DashscopeOpener
	// Style (G197) is the small model a read-aloud style is derived with
	// (the tool model, as Node's briefSmallText): the text, ok false for
	// none, inGo false for a call Go does not make. nil leaves a derived
	// style to Node.
	Style func(ctx context.Context, system, prompt string) (text string, ok, inGo bool)
	// After is the style wait's timer (nil = time.After).
	After  func(time.Duration) <-chan time.Time
	styles styleCache
	// doubaoTimeout is the streaming recognizer's 30 s, dashscopeTimeout
	// a DashScope socket session's 60 s (0 = that).
	doubaoTimeout    time.Duration
	dashscopeTimeout time.Duration
}

// Register adds POST /api/speech/transcribe and POST /api/speech/test.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/speech/transcribe", Group, true, s.transcribe)
	r.Handle(http.MethodPost, "/api/speech/test", Group, true, s.test)
}

func (s *Service) db() *sql.DB {
	if s.DB == nil {
		return nil
	}
	return s.DB()
}

func (s *Service) client() *client {
	c := &client{fetch: s.Fetch, sleep: s.Sleep, now: s.Now, pollEvery: 500 * time.Millisecond, timeout: 120 * time.Second, open: s.DoubaoOpen, streamTimeout: s.doubaoTimeout}
	if c.open == nil {
		c.open = s.dialDoubao
	}
	c.dsOpen, c.dsTimeout = s.DashscopeOpen, s.dashscopeTimeout
	if c.dsOpen == nil {
		c.dsOpen = s.dialDashscope
	}
	if c.dsTimeout == 0 {
		c.dsTimeout = 60 * time.Second
	}
	if c.streamTimeout == 0 {
		c.streamTimeout = 30 * time.Second
	}
	if c.fetch == nil {
		c.fetch = func(ctx context.Context, method, url string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
			return providers.NetRequest(ctx, s.DB, s.Resolve, method, url, headers, body)
		}
	}
	if c.sleep == nil {
		c.sleep = time.Sleep
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

// readSettings is loadSettings: the parsed settings row, nil without one
// or when it does not parse.
func readSettings(db *sql.DB) (any, error) {
	if db == nil {
		return nil, httpx.ErrDefer
	}
	var raw any
	err := db.QueryRow(`SELECT "settings_data" FROM "app_settings" WHERE "id" = 'default' LIMIT 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, httpx.ErrDefer
	}
	str, ok := raw.(string)
	if !ok {
		return nil, httpx.ErrDefer
	}
	v, err := jsonx.Parse([]byte(str))
	if err != nil {
		return nil, nil
	}
	return v, nil
}

// requestLanguage is transcribeCloud's language: the one given, or
// whisper.language when none was (given == nil); "" to detect.
func requestLanguage(settings any, given *string) string {
	var l any
	if given != nil {
		l = *given
	} else {
		l = opt(opt(settings, "whisper"), "language")
	}
	str, ok := l.(string)
	if !ok || str == "" || str == "auto" {
		return ""
	}
	return primaryLanguage(str)
}

// run is transcribeCloud's dispatch once the provider is known.
func (s *Service) run(ctx context.Context, id string, cfg *Config, req *Request) (*Result, error) {
	if hasKeyList(cfg.APIKey) {
		return nil, errDefer
	}
	c := s.client()
	var out *Result
	var err error
	switch id {
	case "deepgram":
		out, err = c.deepgram(ctx, cfg, req)
	case "soniox":
		out, err = c.soniox(ctx, cfg, req)
	case "assemblyai":
		out, err = c.assemblyai(ctx, cfg, req)
	case "gladia":
		out, err = c.gladia(ctx, cfg, req)
	case "mimo":
		out, err = c.mimo(ctx, cfg, req)
	case "doubao":
		out, err = c.doubao(ctx, cfg, req)
	case "dashscope":
		out, err = c.dashscope(ctx, cfg, req)
	case openaiCompatibleID:
		out, err = c.openaiCompatible(ctx, cfg, req)
	default:
		return nil, errDefer
	}
	if errors.Is(err, errExoticWAV) {
		return nil, errDefer
	}
	if err != nil {
		return nil, err
	}
	out.Language = primaryLanguage(out.Language)
	return out, nil
}

// audioBody is the recording express.raw hands the handler; ok=false when
// another parser would have read the body first (or not as Go does).
func audioBody(r *http.Request, raw []byte, over bool) ([]byte, bool) {
	if over || len(raw) > audioLimit || r.Header.Get("Content-Encoding") != "" {
		return nil, false
	}
	if len(raw) == 0 {
		return raw, true
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || strings.Contains(mt, "json") || mt == "application/x-www-form-urlencoded" {
			return nil, false // the app-wide parsers' (an object, no Buffer)
		}
	}
	return raw, true
}

// queryLanguage is typeof req.query.language === 'string': ok=false for a
// query Express's parser reads differently.
func queryLanguage(r *http.Request) (lang *string, ok bool) {
	rq := r.URL.RawQuery
	if strings.Count(rq, "&") >= 1000 {
		return nil, false // querystring's maxKeys
	}
	q, err := url.ParseQuery(rq)
	if err != nil {
		return nil, false
	}
	v, has := q["language"]
	if !has || len(v) != 1 {
		return nil, true
	}
	if !utf8.ValidString(v[0]) {
		return nil, false
	}
	return &v[0], true
}

// transcribe is POST /api/speech/transcribe (transcribeSpeech).
func (s *Service) transcribe(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	audio, ok := audioBody(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	if len(audio) == 0 {
		httpx.Error(w, r, http.StatusBadRequest, "No audio")
		return nil
	}
	lang, ok := queryLanguage(r)
	if !ok {
		return httpx.ErrDefer
	}
	if len(r.Header.Values("X-Alma-Audio-Type")) > 1 {
		return httpx.ErrDefer // Node joins them
	}
	mimeType := r.Header.Get("X-Alma-Audio-Type")
	if mimeType == "" {
		ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		ct = jsonx.TrimJS(ct)
		mimeType = "audio/wav"
		if ct != "" && ct != "application/octet-stream" {
			mimeType = ct
		}
	}
	settings, err := readSettings(s.db())
	if err != nil {
		return err
	}
	id, cfg := sttProviderFrom(settings)
	if cfg == nil {
		httpx.Error(w, r, http.StatusBadRequest, "No speech provider is set up")
		return nil
	}
	req := &Request{Audio: audio, MimeType: mimeType, FileName: "speech.wav", Language: requestLanguage(settings, lang)}
	out, err := s.run(context.WithoutCancel(r.Context()), id, cfg, req)
	if errors.Is(err, errDefer) {
		return httpx.ErrDefer
	}
	if err != nil {
		log.Printf("[speech] cloud transcription failed: %s", err.Error())
		httpx.Error(w, r, http.StatusBadGateway, err.Error())
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, out.JSON())
	return nil
}

// loneSurrogate is a \uD8xx–\uDFxx escape in the raw body: a string Go
// could not carry as JS does.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// decodeBase64 is Buffer.from(s, 'base64') for the strings both read the
// same; ok=false for the rest (Node skips what it cannot read).
func decodeBase64(str string) ([]byte, bool) {
	if b, err := base64.StdEncoding.DecodeString(str); err == nil {
		return b, true
	}
	if b, err := base64.RawStdEncoding.DecodeString(str); err == nil {
		return b, true
	}
	return nil, false
}

func testAnswer(ok bool, key, val string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("ok", ok)
	if key != "" {
		o.Set(key, val)
	}
	return o
}

// test is POST /api/speech/test (testSpeechInput).
func (s *Service) test(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	body := jsonx.NewObject()
	if len(raw) > 0 || over {
		b, ok := httpx.JSONBody(r, raw, over)
		if !ok || len(raw) > testLimit || loneSurrogate.Match(raw) {
			return httpx.ErrDefer // body-parser's answers, an array, a lone surrogate
		}
		body = b
	}
	var config any
	if c := body.Val("config"); jsonx.Truthy(c) {
		switch c.(type) {
		case *jsonx.Object, []any:
			config = c
		}
	}
	var sample []byte
	var sampleLang *string
	if a, isStr := body.Val("audio").(string); isStr && a != "" {
		b, ok := decodeBase64(a)
		if !ok {
			return httpx.ErrDefer
		}
		sample = b
		if l, isStr := body.Val("language").(string); isStr {
			sampleLang = &l
		}
	}

	saved, err := readSettings(s.db())
	if err != nil {
		return err
	}
	provider := body.Val("provider")
	id, ok := isOneOf(provider, STTProviders)
	if !ok {
		if _, speech := isOneOf(provider, SpeechProviders); !speech {
			id, ok = isOneOf(opt(opt(saved, "whisper"), "provider"), STTProviders)
		}
	}
	if !ok {
		httpx.JSON(w, r, http.StatusOK, testAnswer(false, "error", "No speech provider is picked"))
		return nil
	}
	raws := opt(opt(saved, "speechProviders"), id)
	if config != nil {
		raws = config
	}
	cfg := resolve(id, raws)
	if cfg == nil {
		msg := "No API key"
		if id == openaiCompatibleID {
			msg = "No Base URL"
		}
		httpx.JSON(w, r, http.StatusOK, testAnswer(false, "error", msg))
		return nil
	}
	req := &Request{MimeType: "audio/wav", FileName: "test.wav"}
	if sample != nil {
		req.Audio = sample
		if sampleLang != nil {
			req.Language = requestLanguage(nil, sampleLang)
		}
	} else {
		req.Audio = pcm16ToWav(make([]byte, 16000), 16000)
	}
	out, err := s.run(context.WithoutCancel(r.Context()), id, cfg, req)
	switch {
	case errors.Is(err, errDefer):
		return httpx.ErrDefer
	case err != nil:
		msg := err.Error()
		if id == "doubao" {
			msg += doubaoRefusalHint
		}
		httpx.JSON(w, r, http.StatusOK, testAnswer(false, "error", msg))
	case sample != nil:
		httpx.JSON(w, r, http.StatusOK, testAnswer(true, "text", out.Text))
	default:
		httpx.JSON(w, r, http.StatusOK, testAnswer(true, "", ""))
	}
	return nil
}
