package cloudstt

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/textproto"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// OpenAI Compatible is openai-compatible.ts: speech input through any
// service answering OpenAI's POST /audio/transcriptions, and reading aloud
// through any answering its POST /audio/speech, with or without a key
// (X: @Oxidane1; Discord: fan).
const (
	openaiCompatibleID    = "openai-compatible"
	openaiCompatibleName  = "OpenAI Compatible"
	openaiCompatibleModel = "whisper-1"

	openaiCompatibleTTSModel = "tts-1"
	openaiCompatibleTTSVoice = "alloy"
)

var (
	httpURL           = lazyre.New(`(?i)^https?://[^/]`)
	transcriptionPath = lazyre.New(`(?i)/audio/transcriptions$`)
	speechPath        = lazyre.New(`(?i)/audio/(transcriptions|speech)$`)
	languageCode      = lazyre.New(`(?i)^[a-z]{2,3}([-_][a-z0-9]+)*$`)
)

// openaiCompatibleEndpoint is openai-compatible.ts openaiCompatibleEndpoint:
// "" when the base is not an http(s) URL.
func openaiCompatibleEndpoint(base string) string {
	base = jsonx.TrimJS(base)
	if !httpURL.MatchString(base) {
		return ""
	}
	base = strings.TrimRight(base, "/")
	if transcriptionPath.MatchString(base) {
		return base
	}
	return base + "/audio/transcriptions"
}

// openaiCompatibleError is openai-compatible.ts openaiCompatibleError.
func openaiCompatibleError(res *providers.FetchResult) error {
	body := jsonx.TrimJS(res.Text())
	detail := body
	if j, err := jsonx.Parse([]byte(body)); err == nil {
		str := func(v any) string {
			s, _ := v.(string)
			return jsonx.TrimJS(s)
		}
		e := opt(j, "error")
		msg := str(e)
		if msg == "" {
			msg = str(opt(e, "message"))
		}
		if msg == "" {
			msg = str(opt(j, "message"))
		}
		if msg == "" {
			msg = str(opt(j, "detail"))
		}
		if msg != "" {
			detail = msg
		}
	}
	return &ProviderError{openaiCompatibleName, res.Status, statusMessage(res.Status, cut300(detail))}
}

// openaiForm is the FormData openai-compatible.ts sends: the file, then the
// text fields in order, as undici writes them.
func openaiForm(req *Request, fields [][2]string) ([]byte, string, error) {
	if strings.ContainsAny(req.FileName, "\"\r\n") {
		return nil, "", errDefer // undici escapes these in the filename
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+req.FileName+`"`)
	t := blobType(req.MimeType)
	if t == "" {
		t = "application/octet-stream"
	}
	h.Set("Content-Type", t)
	p, err := w.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := p.Write(req.Audio); err != nil {
		return nil, "", err
	}
	for _, f := range fields {
		if strings.ContainsAny(f[1], "\r\n") {
			return nil, "", errDefer // undici normalizes line breaks in a value
		}
		fw, err := w.CreateFormField(f[0])
		if err != nil {
			return nil, "", err
		}
		if _, err := fw.Write([]byte(f[1])); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// openaiCompatible is openai-compatible.ts openaiCompatibleTranscribe.
func (c *client) openaiCompatible(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	url := openaiCompatibleEndpoint(cfg.BaseURL)
	if url == "" {
		return nil, &ProviderError{openaiCompatibleName, 0, "the Base URL must start with http:// or https://"}
	}
	for _, r := range url {
		if r <= ' ' || r > '~' {
			return nil, errDefer // a URL WHATWG's parser rewrites
		}
	}
	model := cfg.STTModel
	if model == "" {
		model = openaiCompatibleModel
	}
	fields := [][2]string{{"model", model}}
	if req.Language != "" {
		fields = append(fields, [2]string{"language", req.Language})
	}
	form, ct, err := openaiForm(req, fields)
	if err != nil {
		return nil, err
	}
	headers := hdr("Content-Type", ct)
	if cfg.APIKey != "" {
		headers = hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", ct)
	}
	res, err := c.do(ctx, "POST", url, headers, form)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, openaiCompatibleError(res)
	}
	raw := res.Text()
	text, lang := raw, ""
	if j, err := jsonx.Parse([]byte(raw)); err == nil {
		switch v := j.(type) {
		case *jsonx.Object:
			text, _ = opt(v, "text").(string)
			// verbose_json names the language in full ("english"): only a code is one.
			if l, ok := opt(v, "language").(string); ok && languageCode.MatchString(jsonx.TrimJS(l)) {
				lang = primaryLanguage(l)
			}
		case string:
			text = v
		}
	}
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: jsonx.TrimJS(text), Language: lang}, nil
}

// openaiCompatibleSpeech is openai-compatible.ts openaiCompatibleSpeech: the
// service that reads aloud, given the speech-input one (nil when it has no
// Base URL). Reading aloud may have a service of its own; without one it
// asks the speech-input service. The speech-input key only ever goes to the
// speech-input service.
func openaiCompatibleSpeech(stt *Config, base, key string) *Config {
	switch {
	case base != "":
		return &Config{BaseURL: base, APIKey: key}
	case stt == nil:
		return nil
	case key != "":
		return &Config{BaseURL: stt.BaseURL, APIKey: key}
	}
	return stt
}

// openaiCompatibleSpeechEndpoint is openai-compatible.ts
// openaiCompatibleSpeechEndpoint: "" when the base is not an http(s) URL.
func openaiCompatibleSpeechEndpoint(base string) string {
	base = jsonx.TrimJS(base)
	if !httpURL.MatchString(base) {
		return ""
	}
	base = strings.TrimRight(base, "/")
	if at := speechPath.FindStringIndex(base); at != nil {
		base = base[:at[0]]
	}
	return base + "/audio/speech"
}

// openaiCompatibleSpeak is openai-compatible.ts openaiCompatibleSynthesize.
func (c *client) openaiCompatibleSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	url := openaiCompatibleSpeechEndpoint(cfg.BaseURL)
	if url == "" {
		return nil, &ProviderError{openaiCompatibleName, 0, "the Base URL must start with http:// or https://"}
	}
	for _, r := range url {
		if r <= ' ' || r > '~' {
			return nil, errDefer // a URL WHATWG's parser rewrites
		}
	}
	model, voice := cfg.Model, cfg.Voice
	if model == "" {
		model = openaiCompatibleTTSModel
	}
	if voice == "" {
		voice = openaiCompatibleTTSVoice
	}
	headers := hdr("Content-Type", "application/json")
	if cfg.APIKey != "" {
		headers = hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", "application/json")
	}
	res, err := c.do(ctx, "POST", url, headers, jsonBody(dsObj("model", model, "input", text, "voice", voice, "response_format", "wav")))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, openaiCompatibleError(res)
	}
	if kind := notWav(res.Body); kind != "" {
		return nil, &ProviderError{openaiCompatibleName, 0, "asked for WAV audio, the service answered with " + kind}
	}
	return normalizeWav(res.Body)
}

// notWav names what body is when it is not a WAV; "" for a WAV.
func notWav(body []byte) string {
	switch {
	case len(body) == 0:
		return "nothing"
	case len(body) >= 12 && asciiIs(body[:4], "RIFF") && asciiIs(body[8:12], "WAVE"):
		return ""
	case bytes.HasPrefix(body, []byte("ID3")), len(body) > 1 && body[0] == 0xff && body[1]&0xe0 == 0xe0:
		return "MP3"
	case bytes.HasPrefix(body, []byte("OggS")):
		return "Ogg"
	case bytes.HasPrefix(body, []byte("fLaC")):
		return "FLAC"
	}
	return "something else"
}
