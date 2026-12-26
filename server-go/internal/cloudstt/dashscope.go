package cloudstt

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"mime/multipart"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// Qwen on Alibaba Cloud Model Studio (DashScope) speech input, G195:
// dashscope.ts dashscopeTranscribe and the recognizers of dashscope-ws.ts.
// The model picks the route: qwen3-asr-flash and its kin on the multimodal
// endpoint, qwen-audio-3.x-asr-flash there with input_audio and a format,
// Paraformer / Fun-ASR real-time over the inference socket,
// qwen3-asr-flash-realtime over the realtime socket, and the file models
// through temporary storage and an async task.

const (
	dashscopeCN       = "https://dashscope.aliyuncs.com"
	dashscopeIntl     = "https://dashscope-intl.aliyuncs.com"
	dashscopePath     = "/api/v1/services/aigc/multimodal-generation/generation"
	dashscopeFilePath = "/api/v1/services/audio/asr/transcription"
	dashscopeSTTModel = "qwen3-asr-flash"
	// dashscopeNoSpeech is Paraformer's way of saying the text is empty.
	dashscopeNoSpeech = "SUCCESS_WITH_NO_VALID_FRAGMENT"
	// dashscopePacket is 100 ms of 16 kHz 16-bit mono.
	dashscopePacket = 3200
)

func dashscopeHost(region string) string {
	if region == "intl" {
		return dashscopeIntl
	}
	return dashscopeCN
}

var (
	dashscopeFileModel  = lazyre.New(`^(paraformer|fun-asr|sensevoice)`)
	dashscopeAudioModel = lazyre.New(`^qwen-audio-\d`)
	dashscopeQwen       = lazyre.New(`(?i)^qwen`)
	dashscopeModelHint  = lazyre.New(`(?i)model|not support|invalid`)
)

// dashscopeSTTRoute is dashscopeSttRoute.
func dashscopeSTTRoute(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "realtime"):
		if strings.HasPrefix(m, "qwen") {
			return "realtime"
		}
		return "stream"
	case strings.Contains(m, "filetrans") || dashscopeFileModel.MatchString(m):
		return "file"
	case dashscopeAudioModel.MatchString(m):
		return "qwen-audio-asr"
	}
	return "qwen-asr"
}

func dsFail(msg string, status int) error { return &ProviderError{"DashScope", status, msg} }

// joinTruthy is [a, b].filter(Boolean).join(': ').
func joinTruthy(vals ...any) string {
	var parts []string
	for _, v := range vals {
		if jsonx.Truthy(v) {
			parts = append(parts, jsonx.ToString(v))
		}
	}
	return strings.Join(parts, ": ")
}

// dsObj is an object literal: keys and values in turn.
func dsObj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// first is v?.[0]: an array's first item, an object's "0".
func first(v any) any {
	switch x := v.(type) {
	case []any:
		if len(x) > 0 {
			return x[0]
		}
	case *jsonx.Object:
		if x != nil {
			return x.Val("0")
		}
	}
	return nil
}

// jsonHeaders is dashscope.ts jsonHeaders.
func jsonHeaders(key string, extra ...string) []providers.Header {
	return hdr(append([]string{"Authorization", "Bearer " + key, "Content-Type", "application/json"}, extra...)...)
}

// dashscopeError is dashscope.ts dashscopeError.
func dashscopeError(res *providers.FetchResult, model string) error {
	body := res.Text()
	msg := "HTTP " + strconv.Itoa(res.Status)
	j, err := jsonx.Parse([]byte(body))
	switch {
	case err == nil && j != nil:
		if code, m := opt(j, "code"), opt(j, "message"); jsonx.Truthy(code) || jsonx.Truthy(m) {
			msg += " " + joinTruthy(code, m)
		}
	default: // a body that is not JSON, or null (null.code throws)
		if t := jsonx.TrimJS(body); t != "" {
			s, _ := sliceJS(t, 300)
			msg += " " + s
		}
	}
	if model != "" && (res.Status == 400 || res.Status == 404) && dashscopeModelHint.MatchString(msg) {
		msg += " (model " + model + ")"
	}
	return dsFail(msg, res.Status)
}

// nullRead is the TypeError of reading k off null.
func nullRead(k string) error {
	return errors.New("Cannot read properties of null (reading '" + k + "')")
}

// textOf is x.text ?? ” for an item that must not be null.
func textOf(x any) (any, error) {
	if x == nil {
		return nil, nullRead("text")
	}
	if t := opt(x, "text"); t != nil {
		return t, nil
	}
	return "", nil
}

// sentenceTexts is items.map(x => x.text ?? ”) for joinSentences, whose
// trim throws on anything but a string.
func sentenceTexts(items []any) ([]string, error) {
	out := make([]string, 0, len(items))
	for _, x := range items {
		t, err := textOf(x)
		if err != nil {
			return nil, err
		}
		s, ok := t.(string)
		if !ok {
			return nil, errors.New("s.trim is not a function")
		}
		out = append(out, s)
	}
	return out, nil
}

// outputText is dashscope.ts outputText: a string, or what JS would have
// returned in its place.
func outputText(j any) (any, error) {
	if j == nil {
		return nil, nullRead("output")
	}
	o := opt(j, "output")
	switch choice := opt(opt(first(opt(o, "choices")), "message"), "content").(type) {
	case []any:
		if len(choice) > 0 {
			parts := make([]string, len(choice))
			for i, c := range choice {
				t, err := textOf(c)
				if err != nil {
					return nil, err
				}
				parts[i] = jsonx.ToString(t)
			}
			return strings.Join(parts, ""), nil
		}
	case string:
		if choice != "" {
			return nil, errors.New("choice.map is not a function")
		}
	case *jsonx.Object:
		if jsonx.Truthy(opt(choice, "length")) {
			return nil, errors.New("choice.map is not a function")
		}
	}
	if t, ok := opt(o, "text").(string); ok {
		return t, nil
	}
	s := opt(o, "sentence")
	if items, ok := s.([]any); ok {
		parts, err := sentenceTexts(items)
		if err != nil {
			return nil, err
		}
		return joinSentences(parts), nil
	}
	if t := opt(s, "text"); t != nil {
		return t, nil
	}
	return "", nil
}

// trimmed is v.trim() on outputText's answer.
func trimmed(v any, what string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errors.New(what + ".trim is not a function")
	}
	return jsonx.TrimJS(s), nil
}

// dashscope is dashscopeTranscribe.
func (c *client) dashscope(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	model := cfg.STTModel
	if model == "" {
		model = dashscopeSTTModel
	}
	var text string
	var err error
	switch dashscopeSTTRoute(model) {
	case "stream":
		text, err = c.dashscopeStream(ctx, cfg, model, req)
	case "realtime":
		text, err = c.dashscopeRealtime(ctx, cfg, model, req)
	case "file":
		text, err = c.dashscopeFile(ctx, cfg, model, req)
	case "qwen-audio-asr":
		var v any
		if v, err = c.qwenAudio(ctx, cfg, model, req); err == nil {
			text, err = trimmed(v, "(intermediate value)")
		}
	default:
		return c.qwenASR(ctx, cfg, model, req)
	}
	if err != nil {
		return nil, err
	}
	return &Result{Text: jsonx.TrimJS(text), Language: req.Language}, nil
}

// qwenASR is the multimodal endpoint with the recording as a data URI.
func (c *client) qwenASR(ctx context.Context, cfg *Config, model string, req *Request) (*Result, error) {
	asr := dsObj("enable_itn", false)
	if req.Language != "" {
		asr.Set("language", req.Language)
	}
	item := dsObj("audio", "data:"+req.MimeType+";base64,"+base64.StdEncoding.EncodeToString(req.Audio))
	body := dsObj(
		"model", model,
		"input", dsObj("messages", []any{dsObj("role", "user", "content", []any{item})}),
		"parameters", dsObj("asr_options", asr),
	)
	res, err := c.do(ctx, "POST", dashscopeHost(cfg.Region)+dashscopePath, jsonHeaders(cfg.APIKey), jsonBody(body))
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
	v, err := outputText(j)
	if err != nil {
		return nil, err
	}
	text, err := trimmed(v, "outputText(...)")
	if err != nil {
		return nil, err
	}
	lang := primaryLanguage(opt(first(opt(opt(first(opt(opt(j, "output"), "choices")), "message"), "annotations")), "language"))
	if lang == "" {
		lang = req.Language
	}
	return &Result{Text: text, Language: lang}, nil
}

// dashscopeFormat is dashscope.ts audioFormat: wav, mp3, opus or "".
func dashscopeFormat(req *Request) string {
	m := strings.ToLower(req.MimeType)
	name := strings.ToLower(req.FileName)
	switch {
	case (len(req.Audio) >= 4 && asciiIs(req.Audio[:4], "RIFF")) || strings.Contains(m, "wav") || strings.HasSuffix(name, ".wav"):
		return "wav"
	case strings.Contains(m, "mpeg") || strings.Contains(m, "mp3") || strings.HasSuffix(name, ".mp3"):
		return "mp3"
	case strings.Contains(m, "ogg") || strings.Contains(m, "opus") || strings.HasSuffix(name, ".ogg") || strings.HasSuffix(name, ".opus") || strings.HasSuffix(name, ".oga"):
		return "opus"
	}
	return ""
}

// whatAudio is req.mimeType || req.fileName.
func whatAudio(req *Request) string {
	if req.MimeType != "" {
		return req.MimeType
	}
	return req.FileName
}

// qwenAudio is qwenAudioTranscribe: input_audio and a format; refused as
// a data URI (400), the recording again through temporary storage.
func (c *client) qwenAudio(ctx context.Context, cfg *Config, model string, req *Request) (any, error) {
	format := dashscopeFormat(req)
	if format == "" {
		return nil, dsFail(model+" takes WAV, MP3 or Ogg/Opus recordings, not "+whatAudio(req)+"; qwen3-asr-flash takes any", 0)
	}
	audio := req.Audio
	params := dsObj("format", format)
	if format == "wav" {
		w, err := parseWav(audio)
		if err != nil {
			return nil, err
		}
		if w.audioFormat == 1 && w.bitsPerSample == 16 {
			pcm, err := pcm16Mono(w.data, w.sampleRate, w.channels, 16000)
			if err != nil {
				return nil, err
			}
			audio = pcm16ToWav(pcm, 16000)
		}
		params.Set("sample_rate", "16000")
	}
	if req.Language != "" {
		params.Set("language_hints", []any{req.Language})
	}
	mt := map[string]string{"wav": "audio/wav", "mp3": "audio/mpeg", "opus": "audio/ogg"}[format]
	call := func(data string, extra ...string) (*providers.FetchResult, error) {
		item := dsObj("type", "input_audio", "input_audio", dsObj("data", data))
		body := dsObj(
			"model", model,
			"input", dsObj("messages", []any{dsObj("role", "user", "content", []any{item})}),
			"parameters", params,
		)
		return c.do(ctx, "POST", dashscopeHost(cfg.Region)+dashscopePath, jsonHeaders(cfg.APIKey, extra...), jsonBody(body))
	}
	res, err := call("data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(audio))
	if err != nil {
		return nil, err
	}
	if res.Status == 400 {
		url, err := c.dashscopeUpload(ctx, cfg, model, &Request{Audio: audio, MimeType: mt, FileName: req.FileName, Language: req.Language})
		if err != nil {
			return nil, err
		}
		if res, err = call(url, "X-DashScope-OssResourceResolve", "enable"); err != nil {
			return nil, err
		}
	}
	if !res.OK() {
		return nil, dashscopeError(res, model)
	}
	j, err := jsonOf(res)
	if err != nil {
		return nil, err
	}
	return outputText(j)
}

// undiciEscape is how undici writes a form field's name or filename.
func undiciEscape(s string) string {
	return strings.NewReplacer("\n", "%0A", "\r", "%0D", `"`, "%22").Replace(s)
}

var lineBreaks = lazyre.New(`\r?\n|\r`)

// dashscopeForm is the upload's FormData as undici sends it.
func dashscopeForm(fields [][2]string, fileName, mimeType string, data []byte) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range fields {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="`+undiciEscape(f[0])+`"`)
		p, err := w.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := p.Write([]byte(lineBreaks.ReplaceAllString(f[1], "\r\n"))); err != nil {
			return nil, "", err
		}
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+undiciEscape(fileName)+`"`)
	t := blobType(mimeType)
	if t == "" {
		t = "application/octet-stream"
	}
	h.Set("Content-Type", t)
	p, err := w.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := p.Write(data); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// encodeURIComponent is JS encodeURIComponent over valid UTF-8.
func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.IndexByte("-_.!~*'()", ch) >= 0 {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[ch>>4])
		b.WriteByte(hex[ch&15])
	}
	return b.String()
}

// dashscopeUpload is dashscopeUpload: the recording in DashScope's
// temporary storage, as an oss:// URL.
func (c *client) dashscopeUpload(ctx context.Context, cfg *Config, model string, req *Request) (string, error) {
	res, err := c.do(ctx, "GET", dashscopeHost(cfg.Region)+"/api/v1/uploads?action=getPolicy&model="+encodeURIComponent(model), jsonHeaders(cfg.APIKey), nil)
	if err != nil {
		return "", err
	}
	if !res.OK() {
		return "", dashscopeError(res, model)
	}
	j, err := jsonOf(res)
	if err != nil {
		return "", err
	}
	p, err := field(j, "data")
	if err != nil {
		return "", err
	}
	s := func(k string) string {
		v := opt(p, k)
		if v == nil {
			return ""
		}
		return jsonx.ToString(v)
	}
	if s("upload_host") == "" || s("upload_dir") == "" || s("policy") == "" {
		return "", dsFail("no upload policy in the answer", res.Status)
	}
	ext := map[string]string{"wav": "wav", "mp3": "mp3", "opus": "ogg"}[dashscopeFormat(req)]
	if ext == "" {
		ext = req.FileName[strings.LastIndex(req.FileName, ".")+1:]
		if ext == "" {
			ext = "bin"
		}
	}
	key := s("upload_dir") + "/alma-" + randomUUID() + "." + ext
	body, ct, err := dashscopeForm([][2]string{
		{"OSSAccessKeyId", s("oss_access_key_id")},
		{"Signature", s("signature")},
		{"policy", s("policy")},
		{"x-oss-object-acl", s("x_oss_object_acl")},
		{"x-oss-forbid-overwrite", s("x_oss_forbid_overwrite")},
		{"key", key},
		{"success_action_status", "200"},
	}, key[strings.LastIndex(key, "/")+1:], req.MimeType, req.Audio)
	if err != nil {
		return "", err
	}
	up, err := c.do(ctx, "POST", s("upload_host"), hdr("Content-Type", ct), body)
	if err != nil {
		return "", err
	}
	if !up.OK() {
		detail, _ := sliceJS(jsonx.TrimJS(up.Text()), 200)
		return "", dsFail(jsonx.TrimJS("upload HTTP "+strconv.Itoa(up.Status)+" "+detail), up.Status)
	}
	return "oss://" + key, nil
}

// dashscopeFile is fileTranscribe: the recording to temporary storage, an
// async task, its status polled, the result file read.
func (c *client) dashscopeFile(ctx context.Context, cfg *Config, model string, req *Request) (string, error) {
	host := dashscopeHost(cfg.Region)
	url, err := c.dashscopeUpload(ctx, cfg, model, req)
	if err != nil {
		return "", err
	}
	single := dashscopeQwen.MatchString(model)
	params := jsonx.NewObject()
	input := dsObj("file_urls", []any{url})
	if single {
		params = dsObj("channel_id", []any{float64(0)}, "enable_itn", false)
		input = dsObj("file_url", url)
	}
	if req.Language != "" {
		if single {
			params.Set("language", req.Language)
		} else {
			params.Set("language_hints", []any{req.Language})
		}
	}
	res, err := c.do(ctx, "POST", host+dashscopeFilePath,
		jsonHeaders(cfg.APIKey, "X-DashScope-Async", "enable", "X-DashScope-OssResourceResolve", "enable"),
		jsonBody(dsObj("model", model, "input", input, "parameters", params)))
	if err != nil {
		return "", err
	}
	if !res.OK() {
		return "", dashscopeError(res, model)
	}
	j, err := jsonOf(res)
	if err != nil {
		return "", err
	}
	if j == nil {
		return "", nullRead("output")
	}
	taskID := idOf(opt(opt(j, "output"), "task_id"))
	if taskID == "" {
		return "", dsFail("no task id in the answer", res.Status)
	}
	deadline := c.now().Add(c.timeout)
	for {
		c.sleep(time.Second)
		st, err := c.do(ctx, "GET", host+"/api/v1/tasks/"+encodeURIComponent(taskID), hdr("Authorization", "Bearer "+cfg.APIKey), nil)
		if err != nil {
			return "", err
		}
		if !st.OK() {
			return "", dashscopeError(st, model)
		}
		j, err := jsonOf(st)
		if err != nil {
			return "", err
		}
		if j == nil {
			return "", nullRead("output")
		}
		out := opt(j, "output")
		if out == nil {
			out = jsonx.NewObject()
		}
		status := opt(out, "task_status")
		if status == "SUCCEEDED" || status == "FAILED" {
			text, done, err := c.dashscopeTaskDone(ctx, out, status.(string))
			if done || err != nil {
				return text, err
			}
		}
		if status == "CANCELED" || status == "UNKNOWN" {
			return "", dsFail("task "+status.(string), 0)
		}
		if c.pastDeadline(deadline) {
			return "", dsFail("transcription timed out", 0)
		}
	}
}

// dashscopeTaskDone reads a finished task: its text, or its failure.
func (c *client) dashscopeTaskDone(ctx context.Context, out any, status string) (string, bool, error) {
	sub, _ := opt(out, "results").([]any)
	if len(sub) > 0 {
		all := true
		for _, r := range sub {
			if r == nil {
				return "", true, nullRead("code")
			}
			if opt(r, "code") != dashscopeNoSpeech {
				all = false
				break
			}
		}
		if all {
			return "", true, nil
		}
	}
	resultURL := opt(opt(out, "result"), "transcription_url")
	if resultURL == nil {
		for _, r := range sub {
			if r == nil {
				return "", true, nullRead("transcription_url")
			}
			if u := opt(r, "transcription_url"); jsonx.Truthy(u) {
				resultURL = u
				break
			}
		}
	}
	if status == "SUCCEEDED" && jsonx.Truthy(resultURL) {
		text, err := c.readTranscription(ctx, jsonx.ToString(resultURL))
		return text, true, err
	}
	bad := out
	for _, r := range sub {
		if r == nil {
			return "", true, nullRead("code")
		}
		if jsonx.Truthy(opt(r, "code")) || jsonx.Truthy(opt(r, "message")) {
			bad = r
			break
		}
	}
	if opt(bad, "code") == dashscopeNoSpeech {
		return "", true, nil
	}
	msg := joinTruthy(opt(bad, "code"), opt(bad, "message"))
	if msg == "" {
		msg = "task " + status
	}
	return "", true, dsFail(msg, 0)
}

// readTranscription is readTranscription: a signed OSS link, fetched as it
// is, without the key.
func (c *client) readTranscription(ctx context.Context, url string) (string, error) {
	res, err := c.do(ctx, "GET", url, nil, nil)
	if err != nil {
		return "", err
	}
	if !res.OK() {
		return "", dsFail("result download HTTP "+strconv.Itoa(res.Status), res.Status)
	}
	j, err := jsonOf(res)
	if err != nil {
		return "", err
	}
	if j == nil {
		return "", nullRead("transcripts")
	}
	ts, _ := opt(j, "transcripts").([]any)
	parts, err := sentenceTexts(ts)
	if err != nil {
		return "", err
	}
	return joinSentences(parts), nil
}

// isCJK is dashscope-ws.ts CJK for one character.
func isCJK(r rune) bool {
	return r >= 0x3000 && r <= 0x9fff || r >= 0xac00 && r <= 0xd7af || r >= 0xff00 && r <= 0xffef
}

// joinSentences is dashscope-ws.ts joinSentences: a space between Latin
// words, none beside CJK.
func joinSentences(parts []string) string {
	out := ""
	for _, p := range parts {
		p = jsonx.TrimJS(p)
		if p == "" {
			continue
		}
		if out != "" {
			last := []rune(out)[len([]rune(out))-1]
			if !isCJK(last) && !isCJK([]rune(p)[0]) {
				out += " "
			}
		}
		out += p
	}
	return out
}

// dsChunks is dashscope-ws.ts chunks: none for no data.
func dsChunks(data []byte, size int) [][]byte {
	var out [][]byte
	for i := 0; i < len(data); i += size {
		out = append(out, data[i:min(i+size, len(data))])
	}
	return out
}

// wsAudio is dashscopeWsAudio: a WAV as mono PCM at rate; Ogg/Opus and
// MP3 as they are (pcmOnly: only a WAV).
func wsAudio(model string, req *Request, rate uint32, pcmOnly bool) (format string, data []byte, err error) {
	m := strings.ToLower(req.MimeType)
	name := strings.ToLower(req.FileName)
	if (len(req.Audio) >= 12 && asciiIs(req.Audio[:4], "RIFF")) || strings.Contains(m, "wav") || strings.HasSuffix(name, ".wav") {
		w, err := parseWav(req.Audio)
		if err != nil {
			return "", nil, err
		}
		if w.audioFormat != 1 || w.bitsPerSample != 16 {
			return "", nil, dsFail(model+" takes 16-bit PCM WAV, not format "+strconv.Itoa(w.audioFormat)+" at "+strconv.Itoa(w.bitsPerSample)+" bits", 0)
		}
		pcm, err := pcm16Mono(w.data, w.sampleRate, w.channels, rate)
		if err != nil {
			return "", nil, err
		}
		return "pcm", pcm, nil
	}
	if !pcmOnly {
		if strings.Contains(m, "ogg") || strings.Contains(m, "opus") || strings.HasSuffix(name, ".ogg") || strings.HasSuffix(name, ".opus") || strings.HasSuffix(name, ".oga") {
			return "opus", req.Audio, nil
		}
		if strings.Contains(m, "mpeg") || strings.Contains(m, "mp3") || strings.HasSuffix(name, ".mp3") {
			return "mp3", req.Audio, nil
		}
	}
	takes := "WAV, Ogg/Opus or MP3"
	if pcmOnly {
		takes = "WAV"
	}
	return "", nil, dsFail(model+" takes "+takes+" recordings, not "+whatAudio(req)+"; qwen3-asr-flash takes any", 0)
}

// DashscopeSocket is the little of a WebSocket DashScope's recognizers
// need: text and binary messages. Read answers errSocketClosed once the
// socket closed.
type DashscopeSocket interface {
	Write(ctx context.Context, binary bool, data []byte) error
	Read(ctx context.Context) (binary bool, data []byte, err error)
	Close()
}

// DashscopeOpener dials a DashScope socket; a refused handshake is a
// *HandshakeError.
type DashscopeOpener func(ctx context.Context, url string, headers []providers.Header) (DashscopeSocket, error)

type dsSocket struct{ c *websocket.Conn }

func (w dsSocket) Write(ctx context.Context, binary bool, data []byte) error {
	t := websocket.MessageText
	if binary {
		t = websocket.MessageBinary
	}
	return w.c.Write(ctx, t, data)
}

func (w dsSocket) Read(ctx context.Context) (bool, []byte, error) {
	t, b, err := wsSocket(w).Read2(ctx)
	return t == websocket.MessageBinary, b, err
}

func (w dsSocket) Close() { wsSocket(w).Close() }

// dialDashscope is openDashscopeSocket.
func (s *Service) dialDashscope(ctx context.Context, url string, headers []providers.Header) (DashscopeSocket, error) {
	conn, err := s.dialWS(ctx, url, headers)
	if err != nil {
		return nil, err
	}
	return dsSocket{conn}, nil
}

// dsSession is runSession's session: event answers done with the text or
// an error; onClose the text when the socket closes first (ok=false: an
// error).
type dsSession struct {
	start func(send func(binary bool, data []byte))
	event func(ev any, send func(binary bool, data []byte)) (done bool, text string, err error)
	// binary takes a binary frame (a voice's PCM); nil drops them.
	binary  func(data []byte)
	onClose func() (string, bool)
}

// dashscopeSession is runSession over one socket.
func (c *client) dashscopeSession(ctx context.Context, url string, headers []providers.Header, what string, s dsSession) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, c.dsTimeout)
	defer cancel()
	c.sent = true
	timedOut := func() bool { return tctx.Err() != nil && ctx.Err() == nil }
	sock, err := c.dsOpen(tctx, url, headers)
	if err != nil {
		if timedOut() {
			return "", dsFail("no answer from "+what, 0)
		}
		var he *HandshakeError
		if errors.As(err, &he) {
			if he.Status == 401 || he.Status == 403 {
				return "", dsFail("HTTP "+strconv.Itoa(he.Status)+": the key was refused (is it for this region?)", he.Status)
			}
			return "", dsFail(err.Error(), he.Status)
		}
		return "", dsFail(err.Error(), 0)
	}
	defer sock.Close()
	// A send the socket refuses shows up as the read's close or error.
	send := func(binary bool, data []byte) { _ = sock.Write(tctx, binary, data) }
	if s.start != nil {
		s.start(send)
	}
	for {
		binary, b, err := sock.Read(tctx)
		if err != nil {
			switch {
			case timedOut():
				return "", dsFail("no answer from "+what, 0)
			case errors.Is(err, errSocketClosed):
				if text, ok := s.onClose(); ok {
					return text, nil
				}
				return "", dsFail(what+" closed without a result", 0)
			}
			return "", dsFail(err.Error(), 0)
		}
		if binary {
			if s.binary != nil {
				s.binary(b)
			}
			continue
		}
		ev, perr := jsonx.Parse(b)
		if perr != nil || ev == nil {
			continue
		}
		if done, text, err := s.event(ev, send); done {
			return text, err
		}
	}
}

func wsURL(httpHost string) string { return "ws" + strings.TrimPrefix(httpHost, "http") }

// dashscopeStream is dashscopeStreamTranscribe: Paraformer / Fun-ASR
// real-time recognition of a whole recording over the inference socket.
func (c *client) dashscopeStream(ctx context.Context, cfg *Config, model string, req *Request) (string, error) {
	rate := uint32(16000)
	if strings.Contains(model, "8k") {
		rate = 8000
	}
	format, data, err := wsAudio(model, req, rate, false)
	if err != nil {
		return "", err
	}
	taskID := strings.ReplaceAll(randomUUID(), "-", "")
	header := func(action string) *jsonx.Object {
		return dsObj("action", action, "task_id", taskID, "streaming", "duplex")
	}
	params := dsObj("format", format, "sample_rate", float64(rate))
	if req.Language != "" {
		params.Set("language_hints", []any{req.Language})
	}
	var keys []string
	sentences := map[string]string{}
	joined := func() string {
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = sentences[k]
		}
		return joinSentences(parts)
	}
	finished := false
	return c.dashscopeSession(ctx, wsURL(dashscopeHost(cfg.Region))+"/api-ws/v1/inference/", hdr("Authorization", "Bearer "+cfg.APIKey), model, dsSession{
		start: func(send func(bool, []byte)) {
			send(false, jsonBody(dsObj("header", header("run-task"), "payload", dsObj(
				"task_group", "audio", "task", "asr", "function", "recognition", "model", model, "parameters", params, "input", jsonx.NewObject()))))
		},
		event: func(ev any, send func(bool, []byte)) (bool, string, error) {
			switch opt(opt(ev, "header"), "event") {
			case "task-started":
				for _, p := range dsChunks(data, dashscopePacket) {
					send(true, p)
				}
				send(false, jsonBody(dsObj("header", header("finish-task"), "payload", dsObj("input", jsonx.NewObject()))))
			case "result-generated":
				s := opt(opt(opt(ev, "payload"), "output"), "sentence")
				text, isStr := opt(s, "text").(string)
				if !jsonx.Truthy(s) || jsonx.Truthy(opt(s, "heartbeat")) || !isStr {
					break
				}
				id := opt(s, "sentence_id")
				if id == nil {
					id = opt(s, "begin_time")
				}
				k := strconv.Itoa(len(keys))
				if id != nil {
					k = jsonx.ToString(id)
				}
				if _, has := sentences[k]; !has {
					keys = append(keys, k)
				}
				sentences[k] = text
			case "task-finished":
				finished = true
				return true, joined(), nil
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
		onClose: func() (string, bool) { return joined(), finished },
	})
}

// dashscopeRealtime is dashscopeRealtimeTranscribe: Qwen3-ASR-Flash-Realtime,
// the recording in one manual (no VAD) turn.
func (c *client) dashscopeRealtime(ctx context.Context, cfg *Config, model string, req *Request) (string, error) {
	_, data, err := wsAudio(model, req, 16000, true)
	if err != nil {
		return "", err
	}
	transcription := jsonx.NewObject()
	if req.Language != "" {
		transcription.Set("language", req.Language)
	}
	ev := func(typ string, rest ...any) []byte {
		return jsonBody(dsObj(append([]any{"event_id", "event_" + strings.ReplaceAll(randomUUID(), "-", ""), "type", typ}, rest...)...))
	}
	var texts []string
	finished := false
	url := wsURL(dashscopeHost(cfg.Region)) + "/api-ws/v1/realtime?model=" + encodeURIComponent(model)
	return c.dashscopeSession(ctx, url, hdr("Authorization", "Bearer "+cfg.APIKey, "OpenAI-Beta", "realtime=v1"), model, dsSession{
		event: func(e any, send func(bool, []byte)) (bool, string, error) {
			switch typ := opt(e, "type"); typ {
			case "session.created":
				send(false, ev("session.update", "session", dsObj(
					"modalities", []any{"text"},
					"input_audio_format", "pcm",
					"sample_rate", float64(16000),
					"input_audio_transcription", transcription,
					"turn_detection", nil,
				)))
				for _, p := range dsChunks(data, dashscopePacket) {
					send(false, ev("input_audio_buffer.append", "audio", base64.StdEncoding.EncodeToString(p)))
				}
				send(false, ev("input_audio_buffer.commit"))
				send(false, ev("session.finish"))
			case "conversation.item.input_audio_transcription.completed":
				if t, ok := opt(e, "transcript").(string); ok {
					texts = append(texts, t)
				}
			case "conversation.item.input_audio_transcription.failed", "error":
				er := opt(e, "error")
				msg := joinTruthy(opt(er, "code"), opt(er, "message"))
				if msg == "" {
					msg = typ.(string)
				}
				return true, "", dsFail(msg, 0)
			case "session.finished":
				finished = true
				return true, joinSentences(texts), nil
			}
			return false, "", nil
		},
		onClose: func() (string, bool) { return joinSentences(texts), finished || len(texts) > 0 },
	})
}
