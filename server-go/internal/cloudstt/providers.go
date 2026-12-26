package cloudstt

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"mime/multipart"
	"net/textproto"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// The providers' hosts (vars so the tests point them at a fake).
var (
	deepgramAPI   = "https://api.deepgram.com"
	sonioxAPI     = "https://api.soniox.com"
	assemblyaiAPI = "https://api.assemblyai.com"
	assemblyaiEU  = "https://api.eu.assemblyai.com"
	gladiaAPI     = "https://api.gladia.io"
	mimoAPI       = "https://api.xiaomimimo.com"
	mimoPlanHosts = map[string]string{
		"cn":  "https://token-plan-cn.xiaomimimo.com",
		"sgp": "https://token-plan-sgp.xiaomimimo.com",
		"ams": "https://token-plan-ams.xiaomimimo.com",
	}
)

const (
	deepgramModel = "nova-3"
	sonioxModel   = "stt-async-v6"
	gladiaModel   = "solaria-1"
	mimoModel     = "mimo-v2.5-asr"
	mimoPath      = "/v1/chat/completions"
	mimoMaxBase64 = 10 * 1024 * 1024
)

var assemblyaiModels = []any{"assemblyai-stt-3-7", "universal-2"}

func hdr(kv ...string) []providers.Header {
	out := make([]providers.Header, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, providers.Header{Name: kv[i], Value: kv[i+1]})
	}
	return out
}

func jsonBody(o *jsonx.Object) []byte { return jsonx.Marshal(o) }

// blobType is new Blob([...], { type }).type: lower-cased, or "" when it
// holds a character outside U+0020–U+007E.
func blobType(t string) string {
	for i := 0; i < len(t); i++ {
		if t[i] < 0x20 || t[i] > 0x7e {
			return ""
		}
	}
	return strings.ToLower(t)
}

// formFile is a FormData with one file field, as undici sends it.
func formFile(field string, req *Request) (body []byte, contentType string, err error) {
	if strings.ContainsAny(req.FileName, "\"\r\n") {
		return nil, "", errDefer // undici escapes these in the filename
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+req.FileName+`"`)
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
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

var fluxModel = lazyre.New(`(?i)^flux-`)

// deepgramError is deepgram.ts deepgramError.
func deepgramError(res *providers.FetchResult) error {
	body := jsonx.TrimJS(res.Text())
	detail := body
	if j, err := jsonx.Parse([]byte(body)); err == nil {
		str := func(k string) string {
			s, _ := opt(j, k).(string)
			return jsonx.TrimJS(s)
		}
		code := str("err_code")
		if code == "" {
			code = str("category")
		}
		msg := str("err_msg")
		if msg == "" {
			msg = str("message")
		}
		if msg == "" {
			msg = str("details")
		}
		if code != "" || msg != "" {
			parts := []string{}
			for _, p := range []string{code, msg} {
				if p != "" {
					parts = append(parts, p)
				}
			}
			detail = strings.Join(parts, ": ")
		}
	}
	return &ProviderError{"Deepgram", res.Status, statusMessage(res.Status, cut300(detail))}
}

// deepgram is deepgram.ts deepgramTranscribe.
func (c *client) deepgram(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	model := cfg.STTModel
	if model == "" {
		model = deepgramModel
	}
	if fluxModel.MatchString(jsonx.TrimJS(model)) {
		return nil, &ProviderError{"Deepgram", 400, model + " is a Flux model, which Deepgram serves only as a live stream (/v2/listen), not for a finished recording. Use a Nova model such as " + deepgramModel + " for speech input."}
	}
	q := "model=" + formEncode(model) + "&smart_format=true"
	if req.Language != "" {
		q += "&language=" + formEncode(req.Language)
	} else {
		q += "&detect_language=true"
	}
	res, err := c.do(ctx, "POST", deepgramAPI+"/v1/listen?"+q, hdr("Authorization", "Token "+cfg.APIKey, "Content-Type", req.MimeType), req.Audio)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, deepgramError(res)
	}
	j, err := jsonOf(res)
	if err != nil {
		return nil, err
	}
	results, err := field(j, "results")
	if err != nil {
		return nil, err
	}
	var channel any
	if chans, ok := opt(results, "channels").([]any); ok && len(chans) > 0 {
		channel = chans[0]
	}
	var transcript any
	if alts, ok := opt(channel, "alternatives").([]any); ok && len(alts) > 0 {
		transcript = opt(alts[0], "transcript")
	}
	text, err := trimText(transcript)
	if err != nil {
		return nil, err
	}
	lang := primaryLanguage(opt(channel, "detected_language"))
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: text, Language: lang}, nil
}

// soniox is soniox.ts sonioxTranscribe.
func (c *client) soniox(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	auth := hdr("Authorization", "Bearer "+cfg.APIKey)
	asJSON := hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", "application/json")
	deadline := c.now().Add(c.timeout)
	fileID, transcriptionID := "", ""
	defer func() {
		// Soniox keeps files and transcriptions until deleted.
		if transcriptionID != "" {
			c.cleanup(ctx, sonioxAPI+"/v1/transcriptions/"+transcriptionID, auth)
		}
		if fileID != "" {
			c.cleanup(ctx, sonioxAPI+"/v1/files/"+fileID, auth)
		}
	}()
	form, ct, err := formFile("file", req)
	if err != nil {
		return nil, err
	}
	up, err := c.do(ctx, "POST", sonioxAPI+"/v1/files", hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", ct), form)
	if err != nil {
		return nil, err
	}
	if !up.OK() {
		return nil, responseError("Soniox", up)
	}
	j, err := jsonOf(up)
	if err != nil {
		return nil, err
	}
	id, err := field(j, "id")
	if err != nil {
		return nil, err
	}
	if fileID = idOf(id); fileID == "" {
		return nil, &ProviderError{"Soniox", up.Status, "upload returned no file id"}
	}

	body := jsonx.NewObject()
	model := cfg.STTModel
	if model == "" {
		model = sonioxModel
	}
	body.Set("model", model)
	body.Set("file_id", fileID)
	if req.Language != "" {
		body.Set("language_hints", []any{req.Language})
	}
	created, err := c.do(ctx, "POST", sonioxAPI+"/v1/transcriptions", asJSON, jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !created.OK() {
		return nil, responseError("Soniox", created)
	}
	t, err := jsonOf(created)
	if err != nil {
		return nil, err
	}
	if id, err = field(t, "id"); err != nil {
		return nil, err
	}
	if transcriptionID = idOf(id); transcriptionID == "" {
		return nil, &ProviderError{"Soniox", created.Status, "no transcription id"}
	}

	for {
		status, err := field(t, "status")
		if err != nil {
			return nil, err
		}
		if status == "completed" {
			break
		}
		if status == "error" {
			et, em := opt(t, "error_type"), opt(t, "error_message")
			ets, ems := "error", "transcription failed"
			if et != nil {
				ets = jsonx.ToString(et)
			}
			if em != nil {
				ems = jsonx.ToString(em)
			}
			return nil, &ProviderError{"Soniox", 200, ets + ": " + ems}
		}
		if c.pastDeadline(deadline) {
			return nil, &ProviderError{"Soniox", 0, "transcription timed out"}
		}
		c.sleep(c.pollEvery)
		s, err := c.do(ctx, "GET", sonioxAPI+"/v1/transcriptions/"+transcriptionID, auth, nil)
		if err != nil {
			return nil, err
		}
		if !s.OK() {
			return nil, responseError("Soniox", s)
		}
		if t, err = jsonOf(s); err != nil {
			return nil, err
		}
	}

	tr, err := c.do(ctx, "GET", sonioxAPI+"/v1/transcriptions/"+transcriptionID+"/transcript", auth, nil)
	if err != nil {
		return nil, err
	}
	if !tr.OK() {
		return nil, responseError("Soniox", tr)
	}
	out, err := jsonOf(tr)
	if err != nil {
		return nil, err
	}
	textV, err := field(out, "text")
	if err != nil {
		return nil, err
	}
	text, err := trimText(textV)
	if err != nil {
		return nil, err
	}
	lang := dominantTokenLanguage(opt(out, "tokens"))
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: text, Language: lang}, nil
}

// dominantTokenLanguage is soniox.ts dominantTokenLanguage: the language
// most tokens are in, the first to reach the top count winning a tie.
func dominantTokenLanguage(tokens any) string {
	list, _ := tokens.([]any)
	counts := map[string]int{}
	var order []string
	for _, tok := range list {
		if l := primaryLanguage(opt(tok, "language")); l != "" {
			if _, seen := counts[l]; !seen {
				order = append(order, l)
			}
			counts[l]++
		}
	}
	best, n := "", 0
	for _, l := range order {
		if counts[l] > n {
			best, n = l, counts[l]
		}
	}
	return best
}

// assemblyaiError is assemblyai.ts assemblyaiError.
func assemblyaiError(res *providers.FetchResult) error {
	body := jsonx.TrimJS(res.Text())
	detail := body
	if j, err := jsonx.Parse([]byte(body)); err == nil && j != nil {
		msg := ""
		if s, ok := opt(j, "error").(string); ok {
			msg = s
		} else if s, ok := opt(j, "message").(string); ok {
			msg = s
		}
		if m := jsonx.TrimJS(msg); m != "" {
			detail = m
		}
	}
	return &ProviderError{"AssemblyAI", res.Status, statusMessage(res.Status, cut300(detail))}
}

// assemblyai is assemblyai.ts assemblyaiTranscribe.
func (c *client) assemblyai(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	base := assemblyaiAPI
	if strings.ToLower(cfg.Region) == "eu" {
		base = assemblyaiEU
	}
	auth := hdr("authorization", cfg.APIKey)
	deadline := c.now().Add(c.timeout)
	id := ""
	defer func() {
		// AssemblyAI keeps the transcript and the upload until the transcript is deleted.
		if id != "" {
			c.cleanup(ctx, base+"/v2/transcript/"+id, auth)
		}
	}()
	up, err := c.do(ctx, "POST", base+"/v2/upload", hdr("authorization", cfg.APIKey, "Content-Type", "application/octet-stream"), req.Audio)
	if err != nil {
		return nil, err
	}
	if !up.OK() {
		return nil, assemblyaiError(up)
	}
	j, err := jsonOf(up)
	if err != nil {
		return nil, err
	}
	audioURL, err := field(j, "upload_url")
	if err != nil {
		return nil, err
	}
	if !jsonx.Truthy(audioURL) {
		return nil, &ProviderError{"AssemblyAI", up.Status, "upload returned no url"}
	}

	models := []any{}
	for _, m := range strings.Split(cfg.STTModel, ",") {
		if m = jsonx.TrimJS(m); m != "" {
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		models = assemblyaiModels
	}
	body := jsonx.NewObject()
	body.Set("audio_url", audioURL)
	body.Set("speech_models", models)
	if req.Language != "" {
		body.Set("language_code", req.Language)
	} else {
		body.Set("language_detection", true)
	}
	created, err := c.do(ctx, "POST", base+"/v2/transcript", hdr("authorization", cfg.APIKey, "Content-Type", "application/json"), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !created.OK() {
		return nil, assemblyaiError(created)
	}
	t, err := jsonOf(created)
	if err != nil {
		return nil, err
	}
	idV, err := field(t, "id")
	if err != nil {
		return nil, err
	}
	if id = idOf(idV); id == "" {
		return nil, &ProviderError{"AssemblyAI", created.Status, "no transcript id"}
	}

	for {
		status, err := field(t, "status")
		if err != nil {
			return nil, err
		}
		if status == "completed" {
			break
		}
		if status == "error" {
			msg := "transcription failed"
			if e := opt(t, "error"); jsonx.Truthy(e) {
				msg = jsonx.ToString(e)
			}
			return nil, &ProviderError{"AssemblyAI", 200, msg}
		}
		if c.pastDeadline(deadline) {
			return nil, &ProviderError{"AssemblyAI", 0, "transcription timed out"}
		}
		c.sleep(c.pollEvery)
		s, err := c.do(ctx, "GET", base+"/v2/transcript/"+id, auth, nil)
		if err != nil {
			return nil, err
		}
		if !s.OK() {
			return nil, assemblyaiError(s)
		}
		if t, err = jsonOf(s); err != nil {
			return nil, err
		}
	}
	text, err := trimText(opt(t, "text"))
	if err != nil {
		return nil, err
	}
	lang := primaryLanguage(opt(t, "language_code"))
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: text, Language: lang}, nil
}

// gladiaError is gladia.ts gladiaError.
func gladiaError(res *providers.FetchResult) error {
	body := jsonx.TrimJS(res.Text())
	detail := body
	if j, err := jsonx.Parse([]byte(body)); err == nil && j != nil {
		if m, ok := opt(j, "message").(string); ok && jsonx.TrimJS(m) != "" {
			detail = jsonx.TrimJS(m)
			if ve, ok := opt(j, "validation_errors").([]any); ok && len(ve) > 0 {
				parts := make([]string, len(ve))
				for i, v := range ve {
					parts[i] = jsonx.ToString(v)
				}
				detail += " (" + strings.Join(parts, "; ") + ")"
			}
		}
	}
	return &ProviderError{"Gladia", res.Status, statusMessage(res.Status, cut300(detail))}
}

// gladia is gladia.ts gladiaTranscribe.
func (c *client) gladia(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	deadline := c.now().Add(c.timeout)
	auth := hdr("x-gladia-key", cfg.APIKey)
	id := ""
	defer func() {
		// Gladia keeps the job and its audio until deleted.
		if id != "" {
			c.cleanup(ctx, gladiaAPI+"/v2/pre-recorded/"+id, auth)
		}
	}()
	form, ct, err := formFile("audio", req)
	if err != nil {
		return nil, err
	}
	up, err := c.do(ctx, "POST", gladiaAPI+"/v2/upload", hdr("x-gladia-key", cfg.APIKey, "Content-Type", ct), form)
	if err != nil {
		return nil, err
	}
	if !up.OK() {
		return nil, gladiaError(up)
	}
	j, err := jsonOf(up)
	if err != nil {
		return nil, err
	}
	audioURL, err := field(j, "audio_url")
	if err != nil {
		return nil, err
	}
	if !jsonx.Truthy(audioURL) {
		return nil, &ProviderError{"Gladia", up.Status, "upload returned no audio_url"}
	}

	model := cfg.STTModel
	if model == "" {
		model = gladiaModel
	}
	body := jsonx.NewObject()
	body.Set("audio_url", audioURL)
	body.Set("model", model)
	if req.Language != "" {
		lc := jsonx.NewObject()
		lc.Set("languages", []any{req.Language})
		lc.Set("code_switching", false)
		body.Set("language_config", lc)
	}
	created, err := c.do(ctx, "POST", gladiaAPI+"/v2/pre-recorded", hdr("x-gladia-key", cfg.APIKey, "Content-Type", "application/json"), jsonBody(body))
	if err != nil {
		return nil, err
	}
	if !created.OK() {
		return nil, gladiaError(created)
	}
	jc, err := jsonOf(created)
	if err != nil {
		return nil, err
	}
	idV, err := field(jc, "id")
	if err != nil {
		return nil, err
	}
	if id = idOf(idV); id == "" {
		return nil, &ProviderError{"Gladia", created.Status, "no job id"}
	}

	var job any
	for {
		if c.pastDeadline(deadline) {
			return nil, &ProviderError{"Gladia", 0, "transcription timed out"}
		}
		c.sleep(c.pollEvery)
		s, err := c.do(ctx, "GET", gladiaAPI+"/v2/pre-recorded/"+id, auth, nil)
		if err != nil {
			return nil, err
		}
		if !s.OK() {
			return nil, gladiaError(s)
		}
		if job, err = jsonOf(s); err != nil {
			return nil, err
		}
		status, err := field(job, "status")
		if err != nil {
			return nil, err
		}
		if status == "done" {
			break
		}
		if status == "error" {
			msg := "transcription failed"
			if code := opt(job, "error_code"); jsonx.Truthy(code) {
				msg += " (" + jsonx.ToString(code) + ")"
			}
			return nil, &ProviderError{"Gladia", 200, msg}
		}
	}
	tr := opt(opt(job, "result"), "transcription")
	text, err := trimText(opt(tr, "full_transcript"))
	if err != nil {
		return nil, err
	}
	var first any
	if ls, ok := opt(tr, "languages").([]any); ok && len(ls) > 0 {
		first = ls[0]
	}
	lang := primaryLanguage(first)
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: text, Language: lang}, nil
}

var tokenPlanKey = lazyre.New(`(?i)^t?tp-`)

// mimoHost is mimo.ts mimoHost.
func mimoHost(key, region string) string {
	if !tokenPlanKey.MatchString(jsonx.TrimJS(key)) {
		return mimoAPI
	}
	if h, ok := mimoPlanHosts[region]; ok {
		return h
	}
	return mimoPlanHosts["cn"]
}

// mimoError is mimo.ts mimoError.
func mimoError(res *providers.FetchResult, model string) error {
	body := res.Text()
	msg := statusMessage(res.Status, "")
	j, err := jsonx.Parse([]byte(body))
	if err == nil && j == nil {
		err = errors.New("null") // j.error throws on null
	}
	if err == nil {
		var detail any
		switch e := opt(j, "error").(type) {
		case string:
			detail = e
		default:
			var parts []string
			for _, p := range []any{opt(e, "code"), opt(e, "message")} {
				if jsonx.Truthy(p) {
					parts = append(parts, jsonx.ToString(p))
				}
			}
			if s := strings.Join(parts, ": "); s != "" {
				detail = s
			} else {
				detail = opt(j, "message")
			}
		}
		if jsonx.Truthy(detail) {
			msg += " " + jsonx.ToString(detail)
		}
	} else if t := jsonx.TrimJS(body); t != "" {
		c, _ := sliceJS(t, 300)
		msg += " " + c
	}
	switch res.Status {
	case 401:
		msg += " (a Token Plan key needs its cluster: Settings → Voice → Advanced → Region)"
	case 400, 404:
		msg += " (model " + model + ")"
	}
	return &ProviderError{"Xiaomi MiMo", res.Status, msg}
}

// mimoAudio is mimo.ts mimoAudio: a WAV as 16 kHz mono, an MP3 as it is.
func mimoAudio(req *Request) (string, []byte, error) {
	mime := strings.ToLower(req.MimeType)
	name := strings.ToLower(req.FileName)
	riff := len(req.Audio) >= 4 && asciiIs(req.Audio[:4], "RIFF")
	if riff || strings.Contains(mime, "wav") || strings.HasSuffix(name, ".wav") {
		w, err := parseWav(req.Audio)
		if err != nil {
			return "", nil, err
		}
		data := req.Audio
		if w.audioFormat == 1 && w.bitsPerSample == 16 {
			pcm, err := pcm16Mono(w.data, w.sampleRate, w.channels, 16000)
			if err != nil {
				return "", nil, err
			}
			data = pcm16ToWav(pcm, 16000)
		}
		return "audio/wav", data, nil
	}
	if strings.Contains(mime, "mpeg") || strings.Contains(mime, "mp3") || strings.HasSuffix(name, ".mp3") {
		return "audio/mpeg", req.Audio, nil
	}
	what := req.MimeType
	if what == "" {
		what = req.FileName
	}
	return "", nil, &ProviderError{"Xiaomi MiMo", 0, "MiMo speech input takes WAV or MP3 recordings, not " + what}
}

// mimo is mimo.ts mimoTranscribe.
func (c *client) mimo(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	model := cfg.STTModel
	if model == "" {
		model = mimoModel
	}
	mt, data, err := mimoAudio(req)
	if err != nil {
		return nil, err
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	if len(b64) > mimoMaxBase64 {
		return nil, &ProviderError{"Xiaomi MiMo", 0, "the recording is over MiMo’s 10 MB limit"}
	}
	language := primaryLanguage(req.Language)
	asrLang := "auto"
	if language == "zh" || language == "en" {
		asrLang = language
	}
	in := jsonx.NewObject()
	in.Set("data", "data:"+mt+";base64,"+b64)
	part := jsonx.NewObject()
	part.Set("type", "input_audio")
	part.Set("input_audio", in)
	msg := jsonx.NewObject()
	msg.Set("role", "user")
	msg.Set("content", []any{part})
	asr := jsonx.NewObject()
	asr.Set("language", asrLang)
	body := jsonx.NewObject()
	body.Set("model", model)
	body.Set("messages", []any{msg})
	body.Set("asr_options", asr)
	res, err := c.do(ctx, "POST", mimoHost(cfg.APIKey, cfg.Region)+mimoPath, hdr("Authorization", "Bearer "+cfg.APIKey, "Content-Type", "application/json"), jsonBody(body))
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
	if _, err := field(j, "choices"); err != nil {
		return nil, err
	}
	var content any
	if cs, ok := opt(j, "choices").([]any); ok && len(cs) > 0 {
		content = opt(opt(cs[0], "message"), "content")
	}
	text, err := trimText(content)
	if err != nil {
		return nil, err
	}
	return &Result{Text: text, Language: language}, nil
}
