package cloudstt

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/speechtext"
)

// Read aloud with a cloud voice, G196: index.ts synthesizeCloudWav and the
// providers' synthesizers (deepgram.ts, soniox.ts, dashscope.ts with
// dashscope-ws.ts, doubao.ts, mimo.ts, murf.ts). A key list and a style
// derived by a small model (style.ts) stay Node's.

// TTSProviders is index.ts TTS_PROVIDER_IDS.
var TTSProviders = []string{"deepgram", "soniox", "dashscope", "doubao", "mimo", "murf", openaiCompatibleID}

// ttsMaxChars is index.ts MAX_CHARS: the longest piece each provider takes.
var ttsMaxChars = map[string]int{
	"deepgram":  2000,
	"soniox":    5000,
	"dashscope": 500,
	"doubao":    300,
	"mimo":      1000,
	"murf":      3000,

	openaiCompatibleID: 2000,
}

const (
	deepgramTTSVoice   = "aura-2-thalia-en"
	sonioxTTSURL       = "https://tts-rt.soniox.com/tts"
	sonioxTTSModel     = "tts-rt-v2"
	sonioxTTSVoice     = "Adrian"
	doubaoTTSURL       = "https://openspeech.bytedance.com/api/v3/tts/unidirectional"
	doubaoTTSVoice     = "zh_female_vv_uranus_bigtts"
	doubaoTTSRate      = 24000
	mimoTTSModel       = "mimo-v2.5-tts"
	mimoTagWords       = 4
	mimoTagWordCJK     = 6
	mimoTagWordLatin   = 16
	murfTTSURL         = "https://api.murf.ai/v1/speech/stream" // murf.ts MURF_TTS_URL: US East, not global
	murfGenerateURL    = "https://api.murf.ai/v1/speech/generate"
	murfTTSModel       = "falcon-2.1"
	murfTTSVoice       = "en-US-natalie"
	dashscopeTTSPath   = "/api/v1/services/audio/tts/SpeechSynthesizer"
	dashscopeTTSModel  = "qwen3-tts-flash"
	dashscopeTTSVoice  = "Cherry"
	dashscopeWSTTSRate = 24000
)

// ttsConfig is a resolved provider with its read-aloud fields.
type ttsConfig struct {
	Config
	Model, Voice, Resource, Instructions string
	// Auto is ttsAutoInstructions === true.
	Auto bool
}

// ttsProviderFrom is index.ts ttsProviderFrom over parsed settings.
func ttsProviderFrom(settings any) (string, *ttsConfig) {
	id, ok := isOneOf(opt(opt(settings, "tts"), "provider"), TTSProviders)
	if !ok {
		return "", nil
	}
	raw := opt(opt(settings, "speechProviders"), id)
	str := func(k string) string {
		s, _ := opt(raw, k).(string)
		return jsonx.TrimJS(s)
	}
	cfg := resolve(id, raw)
	if id == openaiCompatibleID {
		cfg = openaiCompatibleSpeech(cfg, str("ttsBaseUrl"), str("ttsApiKey"))
	}
	if cfg == nil {
		return "", nil
	}
	return id, &ttsConfig{Config: *cfg, Model: str("ttsModel"), Voice: str("ttsVoice"), Resource: str("ttsResource"),
		Instructions: str("ttsInstructions"), Auto: opt(raw, "ttsAutoInstructions") == true}
}

// ttsTakesInstructions is index.ts ttsTakesInstructions.
func ttsTakesInstructions(id string, cfg *ttsConfig) bool {
	switch id {
	case "mimo":
		return true
	case "dashscope":
		m := cfg.Model
		if m == "" {
			m = dashscopeTTSModel
		}
		return dashscopeTTSTakesInstructions(m)
	}
	return false
}

// isSentenceBreak is splitForProvider's /[.!?。！？；;\n]/.
func isSentenceBreak(r rune) bool { return strings.ContainsRune(".!?。！？；;\n", r) }

// splitForProvider is index.ts splitForProvider: cut at sentence ends (or
// anywhere, for a sentence too long) into pieces of at most limit
// characters.
func splitForProvider(text string, limit int) []string {
	chars := []rune(jsonx.TrimJS(text))
	if len(chars) <= limit {
		if len(chars) == 0 {
			return nil
		}
		return []string{string(chars)}
	}
	var out []string
	var cur []rune
	lastBreak := -1
	for _, ch := range chars {
		cur = append(cur, ch)
		if isSentenceBreak(ch) {
			lastBreak = len(cur)
		}
		if len(cur) >= limit {
			cut := len(cur)
			if lastBreak > 0 {
				cut = lastBreak
			}
			if s := jsonx.TrimJS(string(cur[:cut])); s != "" {
				out = append(out, s)
			}
			cur = append([]rune(nil), cur[cut:]...)
			lastBreak = -1
		}
	}
	if s := jsonx.TrimJS(string(cur)); s != "" {
		out = append(out, s)
	}
	return out
}

// normalizeWav is wav.ts normalizeWav: the header made exact.
func normalizeWav(buf []byte) ([]byte, error) {
	a, err := parseWav(buf)
	if err != nil {
		return nil, err
	}
	return encodeWav(a), nil
}

// concatWavs is wav.ts concatWavs.
func concatWavs(wavs [][]byte) ([]byte, error) {
	if len(wavs) == 1 {
		return normalizeWav(wavs[0])
	}
	parts := make([]*pcmAudio, len(wavs))
	for i, w := range wavs {
		a, err := parseWav(w)
		if err != nil {
			return nil, err
		}
		parts[i] = a
	}
	head := parts[0]
	var data []byte
	for _, p := range parts {
		if p.sampleRate != head.sampleRate || p.channels != head.channels || p.bitsPerSample != head.bitsPerSample || p.audioFormat != head.audioFormat {
			return nil, errors.New("WAV parts differ in format")
		}
		data = append(data, p.data...)
	}
	out := *head
	out.data = data
	return encodeWav(&out), nil
}

// nodeBase64 is Buffer.from(s, 'base64'): either alphabet, characters
// outside it skipped, the first "=" ends it, a lone last character dropped.
func nodeBase64(s string) []byte {
	var out []byte
	var acc uint32
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v byte
		switch {
		case c >= 'A' && c <= 'Z':
			v = c - 'A'
		case c >= 'a' && c <= 'z':
			v = c - 'a' + 26
		case c >= '0' && c <= '9':
			v = c - '0' + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		case c == '=':
			i = len(s)
			continue
		default:
			continue
		}
		acc = acc<<6 | uint32(v)
		n++
		if n == 4 {
			out = append(out, byte(acc>>16), byte(acc>>8), byte(acc))
			acc, n = 0, 0
		}
	}
	switch n {
	case 2:
		out = append(out, byte(acc>>4))
	case 3:
		out = append(out, byte(acc>>10), byte(acc>>2))
	}
	return out
}

// Ready is cloudTtsReady: a cloud voice is picked and keyed. ok false:
// the settings could not be read.
func (s *Service) Ready(ctx context.Context) (ready, ok bool) {
	settings, err := readSettings(s.db())
	if err != nil {
		return false, false
	}
	_, cfg := ttsProviderFrom(settings)
	return cfg != nil, true
}

// Speak is synthesizeCloudWav for text already cleaned of markdown, as one
// WAV; about is what text is part of (cleaned too), for a derived style.
// ok false: the voice is Node's (none picked and keyed, a key list, a
// derived style Go cannot ask for) and nothing was sent; err is the
// voice's failure.
func (s *Service) Speak(ctx context.Context, text, about string) (wav []byte, ok bool, err error) {
	settings, err := readSettings(s.db())
	if err != nil {
		return nil, false, nil
	}
	id, cfg := ttsProviderFrom(settings)
	if cfg == nil || hasKeyList(cfg.APIKey) {
		return nil, false, nil
	}
	if !ttsTakesInstructions(id, cfg) {
		cfg.Instructions = ""
	} else if cfg.Auto && len(splitForProvider(text, ttsMaxChars[id])) > 0 {
		// G197: deriveSpeechStyle, after the "no speakable text" check.
		style, inGo := s.styleOf(ctx, text, about)
		if !inGo {
			return nil, false, nil
		}
		if style != "" {
			cfg.Instructions = style
		}
	}
	wav, err = s.client().synthesize(ctx, id, cfg, text)
	if errors.Is(err, errDefer) || errors.Is(err, errExoticWAV) {
		return nil, false, nil
	}
	return wav, true, err
}

// synthesize is synthesizeCloudWav's loop: each piece spoken in turn,
// the WAVs joined.
func (c *client) synthesize(ctx context.Context, id string, cfg *ttsConfig, text string) ([]byte, error) {
	parts := splitForProvider(text, ttsMaxChars[id])
	if len(parts) == 0 {
		return nil, errors.New("no speakable text")
	}
	wavs := make([][]byte, 0, len(parts))
	for _, part := range parts {
		var w []byte
		var err error
		switch id {
		case "deepgram":
			w, err = c.deepgramSpeak(ctx, cfg, part)
		case "soniox":
			w, err = c.sonioxSpeak(ctx, cfg, part, speechtext.DominantLang(part))
		case "dashscope":
			w, err = c.dashscopeSpeak(ctx, cfg, part)
		case "doubao":
			w, err = c.doubaoSpeak(ctx, cfg, part)
		case "mimo":
			w, err = c.mimoSpeak(ctx, cfg, part)
		case "murf":
			w, err = c.murfSpeak(ctx, cfg, part)
		case openaiCompatibleID:
			w, err = c.openaiCompatibleSpeak(ctx, cfg, part)
		default:
			return nil, errDefer
		}
		if err != nil {
			return nil, err
		}
		wavs = append(wavs, w)
	}
	return concatWavs(wavs)
}

// deepgramSpeak is deepgramSynthesize: Aura on /v1/speak, Flux on
// /v2/speak, 24 kHz linear16 in a WAV.
func (c *client) deepgramSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	model := cfg.Voice
	if model == "" {
		model = deepgramTTSVoice
	}
	model = jsonx.TrimJS(model)
	path := "/v1/speak"
	if fluxModel.MatchString(model) {
		path = "/v2/speak"
	}
	url := deepgramAPI + path + "?model=" + formEncode(model) + "&encoding=linear16&container=wav&sample_rate=24000"
	res, err := c.do(ctx, "POST", url, hdr("Authorization", "Token "+cfg.APIKey, "Content-Type", "application/json"), jsonBody(dsObj("text", text)))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, deepgramError(res)
	}
	return normalizeWav(res.Body)
}

// sonioxSpeak is sonioxSynthesize; language is the text's own.
func (c *client) sonioxSpeak(ctx context.Context, cfg *ttsConfig, text, language string) ([]byte, error) {
	model, voice := cfg.Model, cfg.Voice
	if model == "" {
		model = sonioxTTSModel
	}
	if voice == "" {
		voice = sonioxTTSVoice
	}
	body := dsObj("model", model, "language", language, "voice", voice, "audio_format", "wav", "text", text)
	res, err := c.do(ctx, "POST", sonioxTTSURL, hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", "application/json"), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		body := res.Text()
		msg := "HTTP " + strconv.Itoa(res.Status)
		j, perr := jsonx.Parse([]byte(body))
		switch {
		case perr == nil && j != nil:
			if em := opt(j, "error_message"); jsonx.Truthy(em) {
				typ := opt(j, "error_type")
				name := "error"
				if typ != nil {
					name = jsonx.ToString(typ)
				}
				msg += " " + name + ": " + jsonx.ToString(em)
			}
		default: // not JSON, or null (null.error_message throws)
			if t := jsonx.TrimJS(body); t != "" {
				s, _ := sliceJS(t, 300)
				msg += " " + s
			}
		}
		return nil, &ProviderError{"Soniox", res.Status, msg}
	}
	return normalizeWav(res.Body)
}

// doubaoTTSResource is doubaoTtsResource: 2.0 voices end in
// uranus_bigtts, cloned ones start with S_.
func doubaoTTSResource(cfg *ttsConfig) string {
	if cfg.Resource != "" {
		return cfg.Resource
	}
	voice := cfg.Voice
	if voice == "" {
		voice = doubaoTTSVoice
	}
	switch {
	case strings.HasPrefix(voice, "S_"):
		return "seed-icl-1.0"
	case strings.Contains(voice, "_uranus_"):
		return "seed-tts-2.0"
	}
	return "seed-tts-1.0"
}

// splitJSONObjects is doubao.ts splitJsonObjects: the JSON objects of a
// chunked answer, back to back or a line each.
func splitJSONObjects(body string) ([]any, error) {
	var out []any
	depth, start := 0, -1
	inString, escaped := false, false
	for i := 0; i < len(body); i++ {
		ch := body[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}
		switch {
		case ch == '"':
			inString = true
		case ch == '{':
			if depth == 0 {
				start = i
			}
			depth++
		case ch == '}' && depth > 0:
			depth--
			if depth == 0 && start >= 0 {
				v, err := jsonx.Parse([]byte(body[start : i+1]))
				if err != nil {
					return nil, errors.New(syntaxMessage(body[start : i+1]))
				}
				out = append(out, v)
				start = -1
			}
		}
	}
	return out, nil
}

// doubaoSpeak is doubaoSynthesize: 24 kHz PCM in base64 chunks.
func (c *client) doubaoSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	voice := cfg.Voice
	if voice == "" {
		voice = doubaoTTSVoice
	}
	headers := append(doubaoAuth(&cfg.Config, "X-Api-App-Id"), hdr(
		"X-Api-Resource-Id", doubaoTTSResource(cfg),
		"X-Api-Request-Id", randomUUID(),
		"Content-Type", "application/json")...)
	body := dsObj("user", dsObj("uid", "alma"), "req_params", dsObj(
		"text", text,
		"speaker", voice,
		"audio_params", dsObj("format", "pcm", "sample_rate", float64(doubaoTTSRate))))
	res, err := c.do(ctx, "POST", doubaoTTSURL, headers, jsonBody(body))
	if err != nil {
		return nil, err
	}
	reply := res.Text()
	if !res.OK() {
		detail := reply
		if m := header(res, "X-Api-Message"); m != nil && *m != "" {
			detail = *m
		}
		d, _ := sliceJS(detail, 300)
		return nil, &ProviderError{"Doubao", res.Status, jsonx.TrimJS("HTTP " + strconv.Itoa(res.Status) + " " + d)}
	}
	objs, err := splitJSONObjects(reply)
	if err != nil {
		return nil, err
	}
	var pcm []byte
	for _, raw := range objs {
		if d, ok := opt(raw, "data").(string); ok && d != "" {
			pcm = append(pcm, nodeBase64(d)...)
		}
		o, _ := raw.(*jsonx.Object)
		if o == nil {
			continue
		}
		code, has := o.Get("code")
		if !has || code == float64(0) || code == float64(doubaoOK) {
			continue
		}
		msg := ""
		if m := o.Val("message"); m != nil {
			msg = jsonx.ToString(m)
		}
		return nil, &ProviderError{"Doubao", res.Status, jsonx.TrimJS(jsonx.ToString(code) + " " + msg)}
	}
	if len(pcm) == 0 {
		return nil, &ProviderError{"Doubao", res.Status, "no audio in the response"}
	}
	return pcm16ToWav(pcm, doubaoTTSRate), nil
}

var (
	mimoStyleEnd = lazyre.New(`[。.！!]+$`)
	mimoTagSplit = lazyre.New(`[\s、,，/]+`)
	mimoTagWord  = lazyre.New(`^[\p{L}\p{N}'-]+$`)
	cjkIdeograph = lazyre.New(`[\x{3400}-\x{9fff}]`)
)

// mimoStyleTag is mimo.ts mimoStyleTag: a few short style words as MiMo's
// leading (style) tag on the text it speaks; a sentence there gets read
// aloud, so anything longer stays out of the text.
func mimoStyleTag(style string) string {
	s := mimoStyleEnd.ReplaceAllString(jsonx.TrimJS(jsSpaces.ReplaceAllString(style, " ")), "")
	if s == "" {
		return ""
	}
	var words []string
	for _, w := range mimoTagSplit.Split(s, -1) {
		if w != "" {
			words = append(words, w)
		}
	}
	if len(words) == 0 || len(words) > mimoTagWords {
		return ""
	}
	for _, w := range words {
		if !mimoTagWord.MatchString(w) {
			return ""
		}
		max := mimoTagWordLatin
		if cjkIdeograph.MatchString(w) {
			max = mimoTagWordCJK
		}
		if utf8.RuneCountInString(w) > max {
			return ""
		}
	}
	tag := strings.Join(words, " ")
	if cjkIdeograph.MatchString(tag) {
		return "（" + tag + "）"
	}
	return "(" + tag + ")"
}

// mimoSpeak is mimoSynthesize, in the style ttsInstructions describes.
func (c *client) mimoSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	model := cfg.Model
	if model == "" {
		model = mimoTTSModel
	}
	style := jsonx.TrimJS(cfg.Instructions)
	var messages []any
	if style != "" {
		messages = append(messages, dsObj("role", "user", "content", style))
	}
	messages = append(messages, dsObj("role", "assistant", "content", mimoStyleTag(style)+text))
	audio := dsObj("format", "wav")
	if cfg.Voice != "" {
		audio.Set("voice", cfg.Voice)
	}
	res, err := c.do(ctx, "POST", mimoHost(cfg.APIKey, cfg.Region)+mimoPath, hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", "application/json"),
		jsonBody(dsObj("model", model, "messages", messages, "audio", audio)))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, mimoError(res, model)
	}
	j, err := jsonOf(res)
	if err != nil {
		return nil, err
	}
	choices, err := field(j, "choices")
	if err != nil {
		return nil, err
	}
	data, _ := opt(opt(opt(first(choices), "message"), "audio"), "data").(string)
	if data == "" {
		return nil, &ProviderError{"Xiaomi MiMo", res.Status, "no audio in the response"}
	}
	return normalizeWav(nodeBase64(data))
}

var (
	murfGen3   = lazyre.New(`(?i)^gen[\s_-]*3$`)
	murfVoice  = lazyre.New(`(?i)^([a-z]{2})-([a-z]{2})-`)
	hanScript  = lazyre.New(`\p{Han}`)
	murfFields = []string{"errorMessage", "message", "error", "detail"}
)

// murfError is murf.ts murfError: Murf's own words, or the text.
func murfError(res *providers.FetchResult) error {
	body := jsonx.TrimJS(res.Text())
	detail := body
	if j, err := jsonx.Parse([]byte(body)); err == nil && j != nil {
		for _, k := range murfFields {
			if s, ok := opt(j, k).(string); ok && jsonx.TrimJS(s) != "" {
				detail = jsonx.TrimJS(s)
				break
			}
		}
	}
	return &ProviderError{"Murf", res.Status, statusMessage(res.Status, cut300(detail))}
}

// murfLocale is murf.ts murfLocale: Chinese text as zh-CN, else the
// voice's own, else en-US.
func murfLocale(voice, text string) string {
	if hanScript.MatchString(text) {
		return "zh-CN"
	}
	if m := murfVoice.FindStringSubmatch(jsonx.TrimJS(voice)); m != nil {
		return strings.ToLower(m[1]) + "-" + strings.ToUpper(m[2])
	}
	return "en-US"
}

// murfSpeak is murfSynthesize: Falcon over the stream endpoint, Gen3 over
// generate.
func (c *client) murfSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	voiceID := cfg.Voice
	if voiceID == "" {
		voiceID = murfTTSVoice
	}
	locale := murfLocale(voiceID, text)
	if murfGen3.MatchString(cfg.Model) {
		body := dsObj("text", text, "voiceId", voiceID, "locale", locale, "modelVersion", "GEN3",
			"format", "WAV", "sampleRate", float64(24000), "channelType", "MONO")
		return c.murfGenerate(ctx, cfg.APIKey, body)
	}
	model := cfg.Model
	if model == "" {
		model = murfTTSModel
	}
	body := dsObj("text", text, "voiceId", voiceID, "model", model, "locale", locale,
		"format", "WAV", "sampleRate", float64(24000), "channelType", "MONO")
	res, err := c.do(ctx, "POST", murfTTSURL, hdr("api-key", cfg.APIKey, "Content-Type", "application/json"), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, murfError(res)
	}
	return normalizeWav(res.Body)
}

// murfGenerate is murf.ts murfGenerate: a link to the audio, or the audio
// in base64.
func (c *client) murfGenerate(ctx context.Context, key string, body *jsonx.Object) ([]byte, error) {
	res, err := c.do(ctx, "POST", murfGenerateURL, hdr("api-key", key, "Content-Type", "application/json", "Accept", "application/json"), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, murfError(res)
	}
	j, _ := res.JSON() // .catch(() => null)
	if a, ok := opt(j, "encodedAudio").(string); ok && a != "" {
		return normalizeWav(nodeBase64(a))
	}
	link, _ := opt(j, "audioFile").(string)
	if link == "" {
		return nil, &ProviderError{"Murf", 502, "no audio in the reply"}
	}
	audio, err := c.do(ctx, "GET", link, nil, nil)
	if err != nil {
		return nil, err
	}
	if !audio.OK() {
		return nil, murfError(audio)
	}
	return normalizeWav(audio.Body)
}

var (
	dashscopeAudioTTSNext = lazyre.New(`^qwen-audio-[\d.]+-tts-next`)
	dashscopeCJKText      = lazyre.New(`[\x{3040}-\x{30ff}\x{3400}-\x{9fff}\x{ac00}-\x{d7af}]`)
	dashscopePromptEnd    = lazyre.New(`[\s\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}\x{0b}。.:：,，]+$`)
	dashscopeVoiceUpper   = lazyre.New(`^[A-Z]`)
	dashscopeV35          = lazyre.New(`^cosyvoice-v3\.5`)
	// dashscopeSystemVoices is SYSTEM_VOICES: a model's own voice.
	dashscopeSystemVoices = []struct {
		re    *lazyre.Regexp
		voice string
	}{
		{lazyre.New(`^cosyvoice-v3-(flash|plus)`), "longanyang"},
		{lazyre.New(`^cosyvoice-v2`), "longxiaochun_v2"},
		{lazyre.New(`^cosyvoice-v1`), "longxiaochun"},
		{lazyre.New(`^qwen-audio-3\.1-tts`), "longanhuan_v3.1"},
		{lazyre.New(`^qwen-audio-3\.0-tts`), "longanhuan_v3.6"},
	}
)

// dashscopeTTSRoute is dashscopeTtsRoute: how a read-aloud model is
// reached.
func dashscopeTTSRoute(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.HasPrefix(m, "sambert"):
		return "unsupported"
	case strings.Contains(m, "realtime"):
		return "realtime"
	case strings.HasPrefix(m, "cosyvoice"):
		return "cosyvoice"
	case dashscopeAudioTTSNext.MatchString(m):
		return "qwen-audio-tts-next"
	case dashscopeAudioModel.MatchString(m):
		return "qwen-audio-tts"
	}
	return "qwen-tts"
}

// dashscopeTTSTakesInstructions is dashscopeTtsTakesInstructions.
func dashscopeTTSTakesInstructions(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "qwen3-tts-instruct") || (dashscopeAudioModel.MatchString(m) && strings.Contains(m, "-tts"))
}

// dashscopeTextPrompt is Qwen-Audio-3.1-TTS-Next's text_prompt: who
// speaks and how, then the lines.
func dashscopeTextPrompt(text, style string) string {
	cjk := dashscopeCJKText.MatchString(text)
	who := dashscopePromptEnd.ReplaceAllString(jsonx.TrimJS(style), "")
	if who == "" {
		if cjk {
			who = "一位女性用自然、清晰的语气说"
		} else {
			who = "A woman says, in a natural, clear voice"
		}
	}
	if cjk {
		return who + "：“" + text + "”"
	}
	return who + ": \"" + text + "\""
}

// dashscopeFamilyVoice is dashscopeFamilyVoice: the voice set unless it is
// a Qwen-TTS one (capitalized), else the model's own.
func dashscopeFamilyVoice(model, voice string) (string, error) {
	if v := jsonx.TrimJS(voice); v != "" && !dashscopeVoiceUpper.MatchString(v) {
		return v, nil
	}
	m := strings.ToLower(model)
	for _, sv := range dashscopeSystemVoices {
		if sv.re.MatchString(m) {
			return sv.voice, nil
		}
	}
	if dashscopeV35.MatchString(m) {
		return "", dsFail(model+" has no system voices: create one with voice design or cloning for "+model+" in Model Studio (Beijing), then set Voice to its id (Settings → Voice → Advanced)", 0)
	}
	return "", dsFail(model+" has no default voice: set Voice to one of its voice ids (Settings → Voice → Advanced)", 0)
}

// dashscopeSpeak is dashscopeSynthesize.
func (c *client) dashscopeSpeak(ctx context.Context, cfg *ttsConfig, text string) ([]byte, error) {
	model := cfg.Model
	if model == "" {
		model = dashscopeTTSModel
	}
	host := dashscopeHost(cfg.Region)
	style := ""
	if dashscopeTTSTakesInstructions(model) {
		style = jsonx.TrimJS(cfg.Instructions)
	}
	var url string
	var body *jsonx.Object
	switch dashscopeTTSRoute(model) {
	case "unsupported":
		return nil, dsFail(model+" is not supported: use qwen3-tts-flash, cosyvoice-v3-flash or qwen-audio-3.1-tts-flash", 0)
	case "cosyvoice":
		voice, err := dashscopeFamilyVoice(model, cfg.Voice)
		if err != nil {
			return nil, err
		}
		return c.cosyvoiceSpeak(ctx, host, cfg.APIKey, model, voice, text)
	case "realtime":
		voice := cfg.Voice
		if voice == "" {
			voice = dashscopeTTSVoice
		}
		return c.dashscopeRealtimeSpeak(ctx, host, cfg.APIKey, model, voice, text, style)
	case "qwen-audio-tts":
		voice, err := dashscopeFamilyVoice(model, cfg.Voice)
		if err != nil {
			return nil, err
		}
		input := dsObj("text", text, "voice", voice, "format", "wav", "sample_rate", float64(24000))
		if style != "" {
			input.Set("instruction", style)
		}
		url, body = host+dashscopeTTSPath, dsObj("model", model, "input", input)
	case "qwen-audio-tts-next":
		// No voice ids: the prompt describes the speaker and quotes the lines.
		url, body = host+dashscopeTTSPath, dsObj("model", model, "input", dsObj(
			"text_prompt", dashscopeTextPrompt(text, style), "format", "wav", "sample_rate", float64(24000), "channels", float64(1)))
	default: // qwen-tts
		voice := cfg.Voice
		if voice == "" {
			voice = dashscopeTTSVoice
		}
		body = dsObj("model", model, "input", dsObj("text", text, "voice", voice))
		if style != "" {
			body.Set("parameters", dsObj("instructions", style))
		}
		url = host + dashscopePath
	}
	res, err := c.do(ctx, "POST", url, jsonHeaders(cfg.APIKey), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, dashscopeError(res, model)
	}
	j, err := jsonOf(res)
	if err != nil {
		return nil, err
	}
	output, err := field(j, "output")
	if err != nil {
		return nil, err
	}
	link := opt(opt(output, "audio"), "url")
	if !jsonx.Truthy(link) {
		msg := "no audio url in the response"
		if m := opt(j, "message"); jsonx.Truthy(m) {
			msg = jsonx.ToString(m)
		}
		return nil, dsFail(msg, res.Status)
	}
	// A signed OSS link (24 h): fetched as it is, without the key.
	audio, err := c.do(ctx, "GET", jsonx.ToString(link), nil, nil)
	if err != nil {
		return nil, err
	}
	if !audio.OK() {
		return nil, dsFail("audio download HTTP "+strconv.Itoa(audio.Status), audio.Status)
	}
	return normalizeWav(audio.Body)
}

// cosyvoiceSpeak is cosyvoiceSynthesize: CosyVoice over the inference
// socket, 24 kHz PCM as a WAV.
func (c *client) cosyvoiceSpeak(ctx context.Context, host, key, model, voice, text string) ([]byte, error) {
	taskID := strings.ReplaceAll(randomUUID(), "-", "")
	header := func(action string) *jsonx.Object {
		return dsObj("action", action, "task_id", taskID, "streaming", "duplex")
	}
	var pcm, out []byte
	chunks := 0 // pcm.length in Node: frames pushed, empty ones too
	finished := false
	wav := func() []byte { return pcm16ToWav(pcm, dashscopeWSTTSRate) }
	_, err := c.dashscopeSession(ctx, wsURL(host)+"/api-ws/v1/inference/", hdr("Authorization", "Bearer "+key), model, dsSession{
		start: func(send func(bool, []byte)) {
			send(false, jsonBody(dsObj("header", header("run-task"), "payload", dsObj(
				"task_group", "audio",
				"task", "tts",
				"function", "SpeechSynthesizer",
				"model", model,
				"parameters", dsObj("text_type", "PlainText", "voice", voice, "format", "pcm", "sample_rate", float64(dashscopeWSTTSRate),
					"volume", float64(50), "rate", float64(1), "pitch", float64(1)),
				"input", jsonx.NewObject()))))
		},
		event: func(ev any, send func(bool, []byte)) (bool, string, error) {
			switch opt(opt(ev, "header"), "event") {
			case "task-started":
				send(false, jsonBody(dsObj("header", header("continue-task"), "payload", dsObj("input", dsObj("text", text)))))
				send(false, jsonBody(dsObj("header", header("finish-task"), "payload", dsObj("input", jsonx.NewObject()))))
			case "task-finished":
				finished = true
				if chunks == 0 {
					return true, "", dsFail(model+" answered no audio", 0)
				}
				out = wav()
				return true, "", nil
			case "task-failed":
				h := opt(ev, "header")
				msg := joinTruthy(opt(h, "error_code"), opt(h, "error_message"))
				if msg == "" {
					msg = "task failed"
				}
				return true, "", dsFail(msg, 0)
			}
			return false, "", nil
		},
		binary: func(b []byte) { pcm, chunks = append(pcm, b...), chunks+1 },
		onClose: func() (string, bool) {
			if finished && chunks > 0 {
				out = wav()
				return "", true
			}
			return "", false
		},
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// dashscopeRealtimeSpeak is dashscopeRealtimeSynthesize: Qwen-TTS-Realtime
// in commit mode, 24 kHz PCM deltas as a WAV.
func (c *client) dashscopeRealtimeSpeak(ctx context.Context, host, key, model, voice, text, instructions string) ([]byte, error) {
	var pcm, out []byte
	chunks := 0
	wav := func() []byte { return pcm16ToWav(pcm, dashscopeWSTTSRate) }
	session := dsObj("mode", "commit", "voice", voice, "response_format", "pcm", "sample_rate", float64(dashscopeWSTTSRate))
	if instructions != "" {
		session.Set("instructions", instructions)
	}
	ev := func(typ string, rest ...any) []byte {
		return jsonBody(dsObj(append([]any{"event_id", "event_" + strings.ReplaceAll(randomUUID(), "-", ""), "type", typ}, rest...)...))
	}
	url := wsURL(host) + "/api-ws/v1/realtime?model=" + encodeURIComponent(model)
	_, err := c.dashscopeSession(ctx, url, hdr("Authorization", "Bearer "+key), model, dsSession{
		event: func(e any, send func(bool, []byte)) (bool, string, error) {
			switch opt(e, "type") {
			case "session.created":
				send(false, ev("session.update", "session", session))
				send(false, ev("input_text_buffer.append", "text", text))
				send(false, ev("input_text_buffer.commit"))
			case "response.audio.delta":
				if d, ok := opt(e, "delta").(string); ok {
					pcm, chunks = append(pcm, nodeBase64(d)...), chunks+1
				}
			case "response.done":
				send(false, ev("session.finish"))
			case "session.finished":
				if chunks == 0 {
					return true, "", dsFail(model+" answered no audio", 0)
				}
				out = wav()
				return true, "", nil
			case "error":
				er := opt(e, "error")
				msg := joinTruthy(opt(er, "code"), opt(er, "message"))
				if msg == "" {
					msg = "error"
				}
				return true, "", dsFail(msg, 0)
			}
			return false, "", nil
		},
		onClose: func() (string, bool) {
			if chunks > 0 {
				out = wav()
				return "", true
			}
			return "", false
		},
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
