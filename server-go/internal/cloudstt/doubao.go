package cloudstt

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// doubao.ts and doubao-stream.ts: recognition on Volcengine, the flash
// file API first and, for a key without it (a 401 or 403), the streaming
// recognizer over a WebSocket, which such a key then goes to first.

const (
	doubaoASRURL      = "https://openspeech.bytedance.com/api/v3/auc/bigmodel/recognize/flash"
	doubaoASRResource = "volc.bigasr.auc_turbo"
	doubaoOK          = 20000000
	doubaoSilent      = 20000003
	doubaoStreamURL   = "wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream"
	doubaoPacket      = 6400
	doubaoStreamRate  = 16000
	doubaoStreamEmpty = 45000002

	msgFullRequest    = 0b0001
	msgAudio          = 0b0010
	msgServerResponse = 0b1001
	msgServerError    = 0b1111
	flagSequence      = 0b0001
	flagLast          = 0b0010
)

// doubaoStreamResources is DOUBAO_STREAM_RESOURCES.
var doubaoStreamResources = []string{
	"volc.seedasr.sauc.duration",
	"volc.bigasr.sauc.duration",
	"volc.seedasr.sauc.concurrent",
	"volc.bigasr.sauc.concurrent",
}

// doubaoRefusalHint is testSpeechInput's addition to a Doubao failure.
const doubaoRefusalHint = " (Doubao speech input uses Volcengine 录音文件识别极速版 (volc.bigasr.auc_turbo), or else 大模型流式语音识别 (volc.seedasr.sauc.duration or volc.bigasr.sauc.duration): open one of them for this key in the console)"

// streamResourceByKey is doubao.ts streamResourceByKey: the streaming
// resource a key was last taken with.
var streamResourceByKey = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

func doubaoKey(cfg *Config) string { return cfg.AppID + "\n" + cfg.APIKey }

func knownStreamResource(cfg *Config) string {
	streamResourceByKey.Lock()
	defer streamResourceByKey.Unlock()
	return streamResourceByKey.m[doubaoKey(cfg)]
}

func setStreamResource(cfg *Config, resource string) {
	streamResourceByKey.Lock()
	defer streamResourceByKey.Unlock()
	if resource == "" {
		delete(streamResourceByKey.m, doubaoKey(cfg))
	} else {
		streamResourceByKey.m[doubaoKey(cfg)] = resource
	}
}

// randomUUID is crypto.randomUUID().
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// doubaoAuth is authHeaders: the App ID and Access Token, or a
// new-console API key.
func doubaoAuth(cfg *Config, appHeader string) []providers.Header {
	if cfg.AppID != "" {
		return hdr(appHeader, cfg.AppID, "X-Api-Access-Key", cfg.APIKey)
	}
	return hdr("X-Api-Key", cfg.APIKey)
}

// streamRefused is DoubaoStreamRefused: the handshake refused the key or
// resource, so the next resource may be taken.
type streamRefused struct{ *ProviderError }

// streamMessage is a streaming failure's message without "Doubao: ".
func streamMessage(err error) string {
	var r *streamRefused
	if errors.As(err, &r) {
		return r.Msg
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Msg
	}
	return err.Error()
}

// jsSpaces is /\s+/g.
var jsSpaces = lazyre.New(`[\s\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}\x{0b}]+`)

// header is res.headers.get(name): the values joined, nil when absent.
func header(res *providers.FetchResult, name string) *string {
	v := res.Header.Values(name)
	if len(v) == 0 {
		return nil
	}
	s := strings.Join(v, ", ")
	return &s
}

// doubao is doubao.ts doubaoTranscribe.
func (c *client) doubao(ctx context.Context, cfg *Config, req *Request) (*Result, error) {
	language := req.Language
	// The stream's audio is read before anything is sent: a WAV only Node
	// reads leaves the whole request to Node.
	audio, audioErr := doubaoStreamAudio(req)
	if errors.Is(audioErr, errExoticWAV) {
		return nil, errDefer
	}
	if known := knownStreamResource(cfg); known != "" {
		text, _, err := c.doubaoStream(ctx, cfg, audio, audioErr, []string{known})
		if err == nil {
			return &Result{Text: text, Language: language}, nil
		}
		var r *streamRefused
		if !errors.As(err, &r) {
			return nil, err
		}
		setStreamResource(cfg, "")
	}
	headers := append(doubaoAuth(cfg, "X-Api-App-Key"), hdr(
		"X-Api-Resource-Id", doubaoASRResource,
		"X-Api-Request-Id", randomUUID(),
		"X-Api-Sequence", "-1",
		"Content-Type", "application/json",
	)...)
	user := jsonx.NewObject()
	user.Set("uid", "alma")
	data := jsonx.NewObject()
	data.Set("data", base64.StdEncoding.EncodeToString(req.Audio))
	model := jsonx.NewObject()
	model.Set("model_name", "bigmodel")
	body := jsonx.NewObject()
	body.Set("user", user)
	body.Set("audio", data)
	body.Set("request", model)
	res, err := c.do(ctx, "POST", doubaoASRURL, headers, jsonBody(body))
	if err != nil {
		return nil, err
	}
	status := math.NaN()
	if h := header(res, "X-Api-Status-Code"); h != nil {
		status = jsonx.StringToNumber(*h)
	}
	if status == doubaoSilent {
		return &Result{Language: language}, nil
	}
	if !res.OK() || status != doubaoOK {
		message := ""
		if h := header(res, "X-Api-Message"); h != nil {
			message = *h
		}
		if message == "" {
			message, _ = sliceJS(res.Text(), 300)
		}
		code := ""
		if !math.IsNaN(status) {
			code = jsonx.FormatNumber(status)
		}
		flash := jsonx.TrimJS(jsSpaces.ReplaceAllString("HTTP "+strconv.Itoa(res.Status)+" "+code+" "+message, " "))
		if res.Status != 401 && res.Status != 403 {
			return nil, &ProviderError{"Doubao", res.Status, flash}
		}
		text, resource, err := c.doubaoStream(ctx, cfg, audio, audioErr, nil)
		if err != nil {
			return nil, &ProviderError{"Doubao", res.Status, flash + "; streaming: " + streamMessage(err)}
		}
		setStreamResource(cfg, resource)
		return &Result{Text: text, Language: language}, nil
	}
	j, err := jsonOf(res)
	if err != nil {
		return nil, err
	}
	if _, err := field(j, "result"); err != nil {
		return nil, err
	}
	text, err := trimText(opt(opt(j, "result"), "text"))
	if err != nil {
		return nil, err
	}
	return &Result{Text: text, Language: language}, nil
}

// streamAudio is DoubaoStreamAudio.
type streamAudio struct {
	format, codec string
	packets       [][]byte
}

func chunk(data []byte, size int) [][]byte {
	var out [][]byte
	for i := 0; i < len(data); i += size {
		out = append(out, data[i:min(i+size, len(data))])
	}
	if len(out) == 0 {
		out = append(out, []byte{})
	}
	return out
}

// doubaoStreamAudio is doubao-stream.ts doubaoStreamAudio.
func doubaoStreamAudio(req *Request) (*streamAudio, error) {
	mt := strings.ToLower(req.MimeType)
	name := strings.ToLower(req.FileName)
	riff := len(req.Audio) >= 12 && asciiIs(req.Audio[0:4], "RIFF")
	switch {
	case riff || strings.Contains(mt, "wav") || strings.HasSuffix(name, ".wav"):
		w, err := parseWav(req.Audio)
		if err != nil {
			return nil, err
		}
		if w.audioFormat != 1 || w.bitsPerSample != 16 {
			return nil, &ProviderError{"Doubao", 0, "streaming recognition takes 16-bit PCM WAV, not format " + strconv.Itoa(w.audioFormat) + " at " + strconv.Itoa(w.bitsPerSample) + " bits"}
		}
		pcm, err := pcm16Mono(w.data, w.sampleRate, w.channels, doubaoStreamRate)
		if err != nil {
			return nil, err
		}
		return &streamAudio{"pcm", "raw", chunk(pcm, doubaoPacket)}, nil
	case strings.Contains(mt, "ogg") || strings.Contains(mt, "opus") || strings.HasSuffix(name, ".ogg") || strings.HasSuffix(name, ".opus") || strings.HasSuffix(name, ".oga"):
		return &streamAudio{"ogg", "opus", chunk(req.Audio, 16*1024)}, nil
	case strings.Contains(mt, "mpeg") || strings.Contains(mt, "mp3") || strings.HasSuffix(name, ".mp3"):
		return &streamAudio{"mp3", "raw", chunk(req.Audio, 16*1024)}, nil
	}
	what := req.MimeType
	if what == "" {
		what = req.FileName
	}
	return nil, &ProviderError{"Doubao", 0, "streaming recognition takes WAV, Ogg/Opus or MP3, not " + what}
}

// doubaoFrame is doubao-stream.ts doubaoFrame.
func doubaoFrame(typ, flags, serialization byte, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	out[0] = 0x11
	out[1] = typ<<4 | flags
	out[2] = serialization << 4
	binary.BigEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func doubaoStreamSetup(a *streamAudio) []byte {
	user := jsonx.NewObject()
	user.Set("uid", "alma")
	au := jsonx.NewObject()
	au.Set("format", a.format)
	au.Set("codec", a.codec)
	au.Set("rate", float64(doubaoStreamRate))
	au.Set("bits", float64(16))
	au.Set("channel", float64(1))
	rq := jsonx.NewObject()
	rq.Set("model_name", "bigmodel")
	rq.Set("enable_itn", true)
	rq.Set("enable_punc", true)
	rq.Set("enable_ddc", true)
	rq.Set("result_type", "full")
	o := jsonx.NewObject()
	o.Set("user", user)
	o.Set("audio", au)
	o.Set("request", rq)
	return jsonx.Marshal(o)
}

// doubaoReply is one server frame: a result (text nil: none in it) or an
// error.
type doubaoReply struct {
	isError bool
	code    uint32
	message string
	text    *string
	last    bool
}

// parseDoubaoReply is doubao-stream.ts parseDoubaoReply; nil for a frame
// that is neither.
func parseDoubaoReply(b []byte) *doubaoReply {
	if len(b) < 4 {
		return nil
	}
	i := int(b[0]&0x0f) * 4
	typ := b[1] >> 4
	flags := b[1] & 0x0f
	gz := b[2]&0x0f == 1
	u32 := func() (uint32, bool) {
		if i+4 > len(b) {
			return 0, false
		}
		v := binary.BigEndian.Uint32(b[i:])
		i += 4
		return v, true
	}
	body := func(size uint32, ok bool) []byte {
		if !ok || i+int(size) > len(b) {
			return nil
		}
		raw := b[i : i+int(size)]
		if !gz {
			return raw
		}
		r, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
		out, err := io.ReadAll(r)
		if err != nil {
			return nil
		}
		return out
	}
	switch typ {
	case msgServerError:
		code, _ := u32()
		msg := body(u32())
		return &doubaoReply{isError: true, code: code, message: strings.ToValidUTF8(string(msg), "�")}
	case msgServerResponse:
		if flags&flagSequence != 0 {
			u32()
		}
		r := &doubaoReply{last: flags&flagLast != 0}
		if payload := body(u32()); len(payload) > 0 {
			if j, err := jsonx.Parse([]byte(strings.ToValidUTF8(string(payload), "�"))); err == nil {
				if t, ok := opt(opt(j, "result"), "text").(string); ok {
					r.text = &t
				}
			}
		}
		return r
	}
	return nil
}

// errSocketClosed is a socket's close (a close frame or the connection
// ending), which Node's ws reports as 'close' without an 'error'.
var errSocketClosed = errors.New("cloudstt: socket closed")

// DoubaoSocket is the little of a WebSocket the streaming recognizer
// needs. Read answers errSocketClosed once the socket closed.
type DoubaoSocket interface {
	Write(ctx context.Context, data []byte) error
	Read(ctx context.Context) ([]byte, error)
	Close()
}

// DoubaoOpener dials the recognizer; a refused handshake is a
// *HandshakeError.
type DoubaoOpener func(ctx context.Context, url string, headers []providers.Header) (DoubaoSocket, error)

// HandshakeError is ws's "Unexpected server response: <status>".
type HandshakeError struct{ Status int }

func (e *HandshakeError) Error() string {
	return "Unexpected server response: " + strconv.Itoa(e.Status)
}

type wsSocket struct{ c *websocket.Conn }

func (w wsSocket) Write(ctx context.Context, data []byte) error {
	return w.c.Write(ctx, websocket.MessageBinary, data)
}

func (w wsSocket) Read(ctx context.Context) ([]byte, error) {
	_, b, err := w.Read2(ctx)
	return b, err
}

// Read2 is one message and its type; a close is errSocketClosed.
func (w wsSocket) Read2(ctx context.Context) (websocket.MessageType, []byte, error) {
	t, b, err := w.c.Read(ctx)
	if err != nil && ctx.Err() == nil && (websocket.CloseStatus(err) != -1 || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return t, nil, errSocketClosed
	}
	return t, b, err
}

func (w wsSocket) Close() { go func() { _ = w.c.Close(websocket.StatusNormalClosure, "") }() }

// dialDoubao is openDoubaoSocket.
func (s *Service) dialDoubao(ctx context.Context, url string, headers []providers.Header) (DoubaoSocket, error) {
	conn, err := s.dialWS(ctx, url, headers)
	if err != nil {
		return nil, err
	}
	return wsSocket{conn}, nil
}

// dialWS opens a provider socket as Node's ws does here: the network
// settings' proxy and CA, a 10-second handshake.
func (s *Service) dialWS(ctx context.Context, url string, headers []providers.Header) (*websocket.Conn, error) {
	h := http.Header{}
	for _, x := range headers {
		h.Set(x.Name, x.Value)
	}
	hc := &http.Client{
		Transport:     providers.GlobalTransport{DB: s.DB},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dctx, url, &websocket.DialOptions{HTTPClient: hc, HTTPHeader: h, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, &HandshakeError{resp.StatusCode}
		}
		if dctx.Err() != nil && ctx.Err() == nil {
			return nil, errors.New("Opening handshake has timed out")
		}
		return nil, err
	}
	conn.SetReadLimit(64 << 20)
	return conn, nil
}

// doubaoStream is doubaoStreamTranscribe: the resources given, or each
// known one until one is not refused; the text and the resource.
func (c *client) doubaoStream(ctx context.Context, cfg *Config, audio *streamAudio, audioErr error, resources []string) (string, string, error) {
	if audioErr != nil {
		return "", "", audioErr
	}
	if len(resources) == 0 {
		resources = doubaoStreamResources
	}
	var refused error
	for _, resource := range resources {
		text, err := c.doubaoStreamOnce(ctx, cfg, resource, audio)
		if err == nil {
			return jsonx.TrimJS(text), resource, nil
		}
		var r *streamRefused
		if !errors.As(err, &r) {
			return "", "", err
		}
		if refused == nil {
			refused = err
		}
	}
	if refused == nil {
		refused = &ProviderError{"Doubao", 0, "no streaming resource to try"}
	}
	return "", "", refused
}

// doubaoStreamOnce is doubaoStreamOnce: the setup and every packet up,
// then the answers until the last.
func (c *client) doubaoStreamOnce(ctx context.Context, cfg *Config, resource string, audio *streamAudio) (string, error) {
	headers := append(doubaoAuth(cfg, "X-Api-App-Key"), hdr(
		"X-Api-Resource-Id", resource,
		"X-Api-Request-Id", randomUUID(),
		"X-Api-Connect-Id", randomUUID(),
		"X-Api-Sequence", "-1",
	)...)
	tctx, cancel := context.WithTimeout(ctx, c.streamTimeout)
	defer cancel()
	c.sent = true
	sock, err := c.open(tctx, doubaoStreamURL, headers)
	if err != nil {
		var he *HandshakeError
		if errors.As(err, &he) {
			if he.Status == 401 || he.Status == 403 {
				return "", &streamRefused{&ProviderError{"Doubao", he.Status, "HTTP " + strconv.Itoa(he.Status) + " for " + resource}}
			}
			return "", &ProviderError{"Doubao", he.Status, err.Error()}
		}
		if tctx.Err() != nil && ctx.Err() == nil {
			return "", &ProviderError{"Doubao", 0, "no answer from the streaming recognizer"}
		}
		return "", &ProviderError{"Doubao", 0, err.Error()}
	}
	defer sock.Close()
	frames := [][]byte{doubaoFrame(msgFullRequest, 0, 1, doubaoStreamSetup(audio))}
	for n, p := range audio.packets {
		var flags byte
		if n == len(audio.packets)-1 {
			flags = flagLast
		}
		frames = append(frames, doubaoFrame(msgAudio, flags, 0, p))
	}
	// Node queues every frame at once; a write the socket refuses shows
	// up as the read's close or error.
	for _, f := range frames {
		if sock.Write(tctx, f) != nil {
			break
		}
	}
	text, got := "", false
	for {
		b, err := sock.Read(tctx)
		if err != nil {
			switch {
			case tctx.Err() != nil && ctx.Err() == nil:
				if got {
					return text, nil
				}
				return "", &ProviderError{"Doubao", 0, "no answer from the streaming recognizer"}
			case errors.Is(err, errSocketClosed):
				if got {
					return text, nil
				}
				return "", &ProviderError{"Doubao", 0, "the streaming recognizer closed without a result"}
			}
			return "", &ProviderError{"Doubao", 0, err.Error()}
		}
		r := parseDoubaoReply(b)
		if r == nil {
			continue
		}
		if r.isError {
			if r.code == doubaoStreamEmpty {
				return "", nil
			}
			return "", &ProviderError{"Doubao", 0, jsonx.TrimJS(strconv.FormatUint(uint64(r.code), 10) + " " + r.message)}
		}
		if r.text != nil {
			text, got = *r.text, true
		}
		if r.last {
			return text, nil
		}
	}
}
