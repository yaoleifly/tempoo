package mobilerelay

// Responder is the Go port of electron/relay-e2e-responder.ts: the desktop
// side of one end-to-end encrypted tunnel. It completes the handshake, then
// replays the phone's decrypted inner frames against the local server, the
// same multiplexing the relay does in the clear for plain pairings.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/relaye2e"
)

const (
	// lanInfoPath is answered here: the LAN-direct candidates.
	lanInfoPath = "/__alma_lan__"
	// smallBodyLimit: a streamed body for an in-process handler is gathered up to this.
	smallBodyLimit = 64 * 1024
	// ResponseWindowBytes is the response body in flight to a phone that
	// acknowledges (`rw: 1`), over every request together, at first and at
	// least; responseWindow widens it on a far link that does not queue.
	ResponseWindowBytes = 256 * 1024

	HandoffApprovalPath   = "/api/handoff/tool-approvals"
	HandoffQuestionPath   = "/api/handoff/user-questions"
	HandoffApprovalWSPath = "/ws/handoff/tool-approvals"
	HandoffQuestionWSPath = "/ws/handoff/user-questions"

	// relayMaxMessage is the largest WebSocket message the hosted relay (a
	// Cloudflare Durable Object) takes; a bigger one closes the whole agent
	// socket with 1009, and every phone with it (2026-11-26 08:50).
	relayMaxMessage = 32 * 1024 * 1024
	// tunnelMaxMessage is the largest tunneled socket message: what is left
	// of relayMaxMessage after the sealing and both frame headers.
	tunnelMaxMessage = relayMaxMessage - 64*1024
)

// syncTimeout is how long a resumed tunnel waits for the phone's answer to
// `sync` before it counts the phone as gone (tests shorten it).
var syncTimeout = 20 * time.Second

// ResponderConfig configures a Responder.
type ResponderConfig struct {
	Code      string
	LocalAddr string
	Host      Host
	// Phone: requests carry PhoneProofHeader (ClientConfig.Phone).
	Phone   bool
	Retired bool
	Send    func(data []byte, text bool)
	// Warn logs a line to the relay log (nil: nowhere).
	Warn func(msg string)
	// Drain returns once the relay socket has room.
	Drain func(ctx context.Context)
	// Hold returns once a tunneled socket may be read again (the tunnel's
	// stream has credit); called after each of its messages went out.
	Hold    func(ctx context.Context)
	OnError func(message string)
	// OnBroken: the tunnel failed after its handshake (a lost frame, a
	// phone that did not answer `sync`); the caller closes its socket, so
	// that phone alone redials.
	OnBroken func(message string)
	// Traffic sums what goes to the phone per stream (nil: not counted).
	Traffic *trafficMeter
	// Repeats refuses a chat read in a loop (nil: never refused).
	Repeats *repeatGuard
}

// Responder is RelayE2EResponder.
type Responder struct {
	cfg     ResponderConfig
	session *relaye2e.Session

	mu             sync.Mutex
	destroyed      bool
	httpAborts     map[string]*inflight
	localSockets   map[string]*localSocket
	bodies         map[string]*streamedBody
	window         *responseWindow
	windowChanged  chan struct{}
	destroyedCtx   context.Context
	destroyedClose context.CancelFunc
	ready          bool
	// syncing is the `sync` a resumed tunnel waits on: any frame from the
	// phone stops it, since strict order has then checked everything before.
	syncing *time.Timer
}

// NewResponder makes a responder waiting for the phone's hi.
func NewResponder(cfg ResponderConfig) *Responder {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Responder{
		cfg: cfg, httpAborts: map[string]*inflight{}, localSockets: map[string]*localSocket{},
		bodies: map[string]*streamedBody{}, windowChanged: make(chan struct{}), window: newResponseWindow(nil),
		destroyedCtx: ctx, destroyedClose: cancel,
	}
	r.session = relaye2e.NewSession(relaye2e.Options{
		Role:           relaye2e.Responder,
		Code:           cfg.Code,
		Send:           cfg.Send,
		StreamedBodies: true,
		ResponseWindow: true,
		StrictOrder:    true,
		CompressFrames: os.Getenv("ALMA_NO_RELAY_WS_COMPRESS") != "1",
		Retired:        cfg.Retired,
		OnReady: func() {
			r.mu.Lock()
			r.ready = true
			r.mu.Unlock()
		},
		OnFrame: r.onInnerFrame,
		OnError: r.fail,
	})
	return r
}

// Ready reports whether the handshake has finished.
func (r *Responder) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ready
}

func (r *Responder) fail(msg string) {
	if r.cfg.OnError != nil {
		r.cfg.OnError(msg)
	}
	r.mu.Lock()
	broken := r.ready && !r.destroyed
	r.mu.Unlock()
	r.Destroy()
	if broken && r.cfg.OnBroken != nil {
		r.cfg.OnBroken(msg)
	}
}

// Resumable: the tunnel may outlive its relay link. Only a strict-order
// tunnel is: a frame lost with the old link then fails it instead of
// going unnoticed.
func (r *Responder) Resumable() bool {
	r.mu.Lock()
	ok := r.ready && !r.destroyed
	r.mu.Unlock()
	return ok && r.session.UsesStrictOrder()
}

// Resync runs after the tunnel moved to a new relay link: `sync` proves to
// the phone that nothing it should have got was lost (strict order), and
// its answer proves the same here. No answer within syncTimeout fails the
// tunnel.
func (r *Responder) Resync() {
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return
	}
	if r.syncing != nil {
		r.syncing.Stop()
	}
	var tm *time.Timer
	tm = time.AfterFunc(syncTimeout, func() {
		r.mu.Lock()
		late := r.syncing == tm
		r.mu.Unlock()
		if late {
			r.fail("The phone did not answer after the relay link came back")
		}
	})
	r.syncing = tm
	r.mu.Unlock()
	r.send(frameOf("t", "sync"))
}

// OnMessage is a message from the phone on the bridged socket.
func (r *Responder) OnMessage(data []byte, text bool) { r.session.OnMessage(data, text) }

// Destroy ends every request and socket of the tunnel.
func (r *Responder) Destroy() {
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return
	}
	r.destroyed = true
	if r.syncing != nil {
		r.syncing.Stop()
		r.syncing = nil
	}
	for _, f := range r.httpAborts {
		f.cancel()
	}
	clear(r.httpAborts)
	bodies := make([]*streamedBody, 0, len(r.bodies))
	for _, b := range r.bodies {
		bodies = append(bodies, b)
	}
	clear(r.bodies)
	for _, s := range r.localSockets {
		s.close()
	}
	clear(r.localSockets)
	r.wakeWindowLocked()
	r.mu.Unlock()
	r.destroyedClose()
	for _, b := range bodies {
		b.fail("Tunnel closed")
	}
}

func (r *Responder) wakeWindowLocked() {
	close(r.windowChanged)
	r.windowChanged = make(chan struct{})
}

// waitForWindow waits until the phone has room for another chunk.
func (r *Responder) waitForWindow(ctx context.Context, id string, me *inflight) {
	for {
		r.mu.Lock()
		if !r.session.UsesResponseWindow() || r.window.hasRoom() || r.destroyed || r.httpAborts[id] != me {
			r.mu.Unlock()
			return
		}
		ch := r.windowChanged
		r.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
	}
}

func (r *Responder) send(frame *jsonx.Object) {
	r.mu.Lock()
	dead := r.destroyed
	r.mu.Unlock()
	if !dead {
		r.session.SendFrame(frame)
	}
}

func (r *Responder) onInnerFrame(frame *jsonx.Object) {
	t, _ := frame.Val("t").(string)
	id := jsField(frame, "id")
	r.mu.Lock()
	if r.syncing != nil {
		r.syncing.Stop()
		r.syncing = nil
	}
	r.mu.Unlock()
	switch t {
	case "hreq":
		r.mu.Lock()
		start := r.openHTTPRequestLocked(frame)
		r.mu.Unlock()
		if start != nil {
			go start()
		}
	case "hbody":
		r.mu.Lock()
		body := r.bodies[id]
		r.mu.Unlock()
		b, ok := frame.Val("b").([]byte)
		if body == nil || !ok || !body.usable() {
			return
		}
		body.push(b)
	case "hreqend":
		r.mu.Lock()
		body := r.bodies[id]
		r.mu.Unlock()
		if body != nil {
			body.end()
		}
	case "hrack":
		n := jsonx.ToNumber(frame.Val("n"))
		if !(n > 0) {
			return
		}
		r.mu.Lock()
		r.window.onAck(int(n))
		r.wakeWindowLocked()
		r.mu.Unlock()
	case "hcancel":
		r.mu.Lock()
		body := r.bodies[id]
		delete(r.bodies, id)
		f := r.httpAborts[id]
		if f != nil {
			delete(r.httpAborts, id)
			f.cancel()
			r.wakeWindowLocked()
		}
		r.mu.Unlock()
		if body != nil {
			body.fail("Request cancelled by the phone")
		}
	case "wopen":
		r.openSocket(id, orDefault(frame, "path", "/"))
	case "wmsg":
		r.mu.Lock()
		s := r.localSockets[id]
		if s != nil {
			if str, ok := frame.Val("s").(string); ok {
				s.send(true, []byte(str))
			} else if b, ok := frame.Val("b").([]byte); ok {
				s.send(false, b)
			}
		}
		r.mu.Unlock()
	case "wclose":
		r.mu.Lock()
		s := r.localSockets[id]
		delete(r.localSockets, id)
		if s != nil {
			s.close()
		}
		r.mu.Unlock()
	}
}

func (r *Responder) openStreamedBodyLocked(id string) *streamedBody {
	var body *streamedBody
	body = newStreamedBody(func(n int) {
		r.mu.Lock()
		live := r.bodies[id] == body
		r.mu.Unlock()
		if live {
			r.send(frameOf("t", "hack", "id", id, "n", float64(n)))
		}
	}, func(b *streamedBody) {
		b.fail("Request body cancelled")
		r.mu.Lock()
		if r.bodies[id] == b {
			delete(r.bodies, id)
		}
		r.mu.Unlock()
	})
	r.bodies[id] = body
	return body
}

func (r *Responder) openHTTPRequestLocked(req *jsonx.Object) func() {
	if r.destroyed {
		return nil
	}
	rawID := req.Val("id")
	id := jsonx.ToString(rawID)
	ctx, cancel := context.WithCancel(r.destroyedCtx)
	me := &inflight{cancel: cancel}
	r.httpAborts[id] = me
	method := strings.ToUpper(orDefault(req, "method", "GET"))
	hasBody := method != "GET" && method != "HEAD"
	var streamed *streamedBody
	if jsonx.Truthy(req.Val("stream")) && hasBody {
		streamed = r.openStreamedBodyLocked(id)
	}
	path := jsField(req, "path")
	if _, ok := req.Get("path"); !ok {
		path = "undefined"
	}
	headers := requestHeaders(req.Val("headers"))
	wantsGzip := headers.Get(GzipRequestHeader) == "1"
	headers.Del(GzipRequestHeader)
	wantsETag := os.Getenv("ALMA_NO_RELAY_ETAG") != "1" && (method == "GET" || method == "HEAD") &&
		(headers.Get(ETagRequestHeader) == "1" || headers.Get("If-None-Match") != "")
	ifNoneMatch := headers.Get("If-None-Match")
	headers.Del(ETagRequestHeader)
	inline, _ := req.Val("b").([]byte)
	return func() {
		defer func() {
			r.mu.Lock()
			if r.httpAborts[id] == me {
				delete(r.httpAborts, id)
			}
			body := r.bodies[id]
			delete(r.bodies, id)
			r.mu.Unlock()
			cancel()
			if body != nil {
				body.fail("Response already sent")
			}
		}()
		aborted := func() bool { return ctx.Err() != nil }
		herr := func(msg string) {
			if !aborted() {
				if r.cfg.Warn != nil {
					r.cfg.Warn("e2e request " + id + " " + method + " " + logPath(path) + " failed: " + msg)
				}
				r.send(frameOf("t", "herr", "id", rawID, "message", msg))
			}
		}
		if !localPath(path) {
			herr(badPath)
			return
		}
		inProcess := path == HandoffApprovalPath || path == HandoffQuestionPath
		rtcOffer := method == "POST" && path == rtcSignalPath
		var whole []byte
		switch {
		case !hasBody:
		case streamed != nil && (inProcess || rtcOffer):
			whole = gather(streamed, smallBodyLimit)
		case inline != nil:
			whole = inline
		}

		var status int
		var resHeaders *jsonx.Object
		var resBody io.ReadCloser
		pathOnly, _, _ := strings.Cut(path, "?")
		switch {
		case method == "GET" && pathOnly == lanInfoPath:
			text := "null"
			if r.cfg.Host != nil {
				if s, err := r.cfg.Host.LAN(ctx); err == nil && s != "" {
					text = s
				}
			}
			status, resHeaders, resBody = 200, jsonHeaders(), io.NopCloser(strings.NewReader(text))
		case rtcOffer:
			st, text := 404, `{"error":"WebRTC direct is off"}`
			if h, ok := r.cfg.Host.(rtcHost); ok {
				st, text = h.RTC(ctx, whole)
			}
			status, resHeaders, resBody = st, jsonHeaders(), io.NopCloser(strings.NewReader(text))
		case !r.cfg.Repeats.allow(method, pathOnly, headers.Get("x-alma-device")):
			resHeaders = jsonHeaders()
			resHeaders.Set("retry-after", "60")
			status, resBody = http.StatusTooManyRequests, io.NopCloser(strings.NewReader(`{"error":"This chat was asked for too often; try again in a minute"}`))
		case inProcess:
			if r.cfg.Host == nil {
				herr(fetchFailed)
				return
			}
			st, text, err := r.cfg.Host.Handoff(ctx, path, method, bodyOrNil(hasBody, whole))
			if err != nil {
				herr(err.Error())
				return
			}
			status, resHeaders, resBody = st, jsonHeaders(), io.NopCloser(strings.NewReader(text))
		default:
			var body io.Reader
			switch {
			case whole != nil:
				body = bytes.NewReader(whole)
			case streamed != nil:
				body = streamed
			}
			hreq, err := http.NewRequestWithContext(ctx, method, "http://"+r.cfg.LocalAddr+path, body)
			if err != nil {
				herr(failure(fetchFailed, err))
				return
			}
			hreq.Header = headers
			markPhone(hreq.Header, r.cfg.Phone)
			resp, err := localHTTP.Do(hreq)
			if err != nil {
				herr(failure(fetchFailed, err))
				return
			}
			status, resHeaders, resBody = resp.StatusCode, responseHeaders(resp.Header), resp.Body
		}
		defer resBody.Close()
		doETag := wantsETag && status == http.StatusOK && supportsWeakETag(resHeaders)
		doGzip := GzipsAnswer(wantsGzip, resHeaders)
		if doETag || doGzip {
			raw, err := io.ReadAll(resBody)
			if err != nil {
				herr(failure(terminated, err))
				return
			}
			if doETag && len(raw) >= etagMinBytes && len(raw) <= etagMaxBytes {
				tag := weakETag(raw)
				resHeaders.Set("etag", tag)
				if etagMatches(ifNoneMatch, tag) {
					resHeaders.Delete("content-length")
					resHeaders.Delete("content-encoding")
					r.send(frameOf("t", "hres", "id", rawID, "status", float64(http.StatusNotModified), "headers", resHeaders))
					r.cfg.Traffic.httpReq(method, path)
					r.send(frameOf("t", "hend", "id", rawID))
					return
				}
			}
			if doGzip {
				if packed := gzipBytes(raw); len(packed) < len(raw) {
					resHeaders.Set("content-encoding", "gzip")
					resHeaders.Set("content-length", strconv.Itoa(len(packed)))
					raw = packed
				}
			}
			resBody = io.NopCloser(bytes.NewReader(raw))
		}
		r.send(frameOf("t", "hres", "id", rawID, "status", float64(status), "headers", resHeaders))
		r.cfg.Traffic.httpReq(method, path)
		buf := make([]byte, chunkSize)
		for {
			n, rerr := resBody.Read(buf)
			if n > 0 {
				r.waitForWindow(ctx, id, me)
				if r.cfg.Drain != nil {
					r.cfg.Drain(ctx)
				}
				r.mu.Lock()
				if r.destroyed || r.httpAborts[id] != me {
					r.mu.Unlock()
					return
				}
				if r.session.UsesResponseWindow() {
					r.window.onSent(n)
				}
				r.mu.Unlock()
				r.session.SendFrame(frameOf("t", "hchunk", "id", rawID, "b", append([]byte(nil), buf[:n]...)))
				r.cfg.Traffic.httpChunk(method, path, n)
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				herr(failure(terminated, rerr))
				return
			}
		}
		r.send(frameOf("t", "hend", "id", rawID))
	}
}

func bodyOrNil(hasBody bool, whole []byte) []byte {
	if !hasBody {
		return nil
	}
	return whole
}

func jsonHeaders() *jsonx.Object {
	h := jsonx.NewObject()
	h.Set("content-type", "application/json")
	return h
}

// openSocket bridges a phone socket: the handoff subscriptions to Node's
// (they are Node's turn state), anything else to the local server.
func (r *Responder) openSocket(id, path string) {
	if msg := wsURLError(path); msg != "" {
		r.send(frameOf("t", "werr", "id", id, "message", msg))
		return
	}
	handoff := path == HandoffApprovalWSPath || path == HandoffQuestionWSPath
	r.mu.Lock()
	if r.destroyed {
		r.mu.Unlock()
		return
	}
	if old := r.localSockets[id]; old != nil {
		old.close()
	}
	s := newLocalSocket()
	r.localSockets[id] = s
	r.mu.Unlock()
	go func() {
		var ws *websocket.Conn
		var resp *http.Response
		var err error
		if handoff {
			if r.cfg.Host == nil {
				err = io.ErrUnexpectedEOF
			} else {
				ws, resp, err = r.cfg.Host.HandoffWS(s.ctx, path)
			}
		} else {
			ws, resp, err = websocket.Dial(s.ctx, "ws://"+r.cfg.LocalAddr+path, nil)
		}
		r.mu.Lock()
		if r.localSockets[id] != s {
			r.mu.Unlock()
			if ws != nil {
				_ = ws.CloseNow()
			}
			return
		}
		if err != nil {
			delete(r.localSockets, id)
			r.mu.Unlock()
			s.end()
			if handoff {
				r.send(frameOf("t", "werr", "id", id, "message", dialError(resp, err)))
			} else {
				// As the client's dial (wsURLError).
				r.send(frameOf("t", "wclose", "id", id, "code", float64(1006), "reason", ""))
			}
			return
		}
		ws.SetReadLimit(localReadLimit)
		s.ws = ws
		s.out = newWSWriter()
		go s.out.run(s.ctx, ws)
		r.mu.Unlock()
		r.send(frameOf("t", "wopened", "id", id))
		var coalescer *threadDeltaCoalescer
		if path == "/ws/threads" && os.Getenv("ALMA_NO_RELAY_DELTA_COALESCE") != "1" {
			coalescer = newThreadDeltaCoalescer(deltaCoalesceWindow, func(merged []byte) {
				r.send(frameOf("t", "wmsg", "id", id, "s", jsonx.DecodeUTF8(merged)))
				r.cfg.Traffic.socket(path, merged, true)
			})
		}
		for {
			typ, data, err := ws.Read(s.ctx)
			if err != nil {
				if coalescer != nil {
					coalescer.close()
				}
				code, reason := closeOf(err)
				r.mu.Lock()
				mine := r.localSockets[id] == s
				if mine {
					delete(r.localSockets, id)
				}
				r.mu.Unlock()
				if mine {
					r.send(frameOf("t", "wclose", "id", id, "code", float64(code), "reason", reason))
				}
				s.out.close()
				_ = ws.CloseNow()
				s.end()
				return
			}
			if limit := r.maxMessage(); len(data) > limit {
				if coalescer != nil {
					coalescer.close()
				}
				// Too big for the relay: close this socket alone, before it
				// takes the relay link and every phone down with it.
				r.mu.Lock()
				mine := r.localSockets[id] == s
				if mine {
					delete(r.localSockets, id)
				}
				r.mu.Unlock()
				s.close()
				if mine && r.cfg.OnError != nil {
					r.cfg.OnError(fmt.Sprintf("%s sent %d bytes in one message, over the relay's %d; closing that socket", path, len(data), limit))
				}
				if mine {
					r.send(frameOf("t", "wclose", "id", id, "code", float64(websocket.StatusMessageTooBig), "reason", "Message too big for the relay"))
				}
				return
			}
			if typ == websocket.MessageText {
				if coalescer != nil {
					coalescer.push(data)
				} else {
					r.send(frameOf("t", "wmsg", "id", id, "s", jsonx.DecodeUTF8(data)))
					r.cfg.Traffic.socket(path, data, true)
				}
			} else {
				if coalescer != nil {
					coalescer.flush()
				}
				r.send(frameOf("t", "wmsg", "id", id, "b", data))
				r.cfg.Traffic.socket(path, data, false)
			}
			if r.cfg.Hold != nil {
				r.cfg.Hold(s.ctx)
			}
		}
	}()
}

// maxMessage is the largest message a tunneled socket may pass on: JSON
// inner frames carry bytes as base64, 4 for every 3.
func (r *Responder) maxMessage() int {
	if r.session.UsesBinaryFrames() {
		return tunnelMaxMessage
	}
	return tunnelMaxMessage / 4 * 3
}

// GzipRequestHeader is the request header a phone sends to take a whole
// answer gzipped (electron/relay-e2e-responder.ts).
const GzipRequestHeader = "x-alma-gzip"

// ETagRequestHeader opts a GET/HEAD response into responder-computed weak ETag
// generation and conditional 304 Not Modified short-circuiting so unchanged
// reconnect/bootstrap/tab-switch fetches transfer ~80 B instead of 20-200 KB.
const ETagRequestHeader = "x-alma-etag"

const (
	gzipMinBytes = 2 * 1024
	gzipMaxBytes = 64 * 1024 * 1024
	etagMinBytes = 512
	etagMaxBytes = 8 * 1024 * 1024
)

var (
	gzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
	gzipBufPool = sync.Pool{
		New: func() any { return new(bytes.Buffer) },
	}
)

func headerString(h *jsonx.Object, k string) string {
	if h == nil {
		return ""
	}
	if _, ok := h.Get(k); !ok {
		return ""
	}
	return jsonx.ToString(h.Val(k))
}

func supportsWeakETag(h *jsonx.Object) bool {
	if h == nil || headerString(h, "etag") != "" || headerString(h, "content-encoding") != "" {
		return false
	}
	n, err := strconv.Atoi(headerString(h, "content-length"))
	if err != nil || n < etagMinBytes || n > etagMaxBytes {
		return false
	}
	t := strings.ToLower(headerString(h, "content-type"))
	if strings.HasPrefix(t, "text/event-stream") {
		return false
	}
	return strings.HasPrefix(t, "application/json") || strings.HasPrefix(t, "text/")
}

func weakETag(raw []byte) string {
	sum := sha256.Sum256(raw)
	return `W/"` + hex.EncodeToString(sum[:12]) + `"`
}

func etagMatches(ifNoneMatch, tag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	bare := strings.TrimPrefix(tag, "W/")
	for _, part := range strings.Split(ifNoneMatch, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || p == tag || strings.TrimPrefix(p, "W/") == bare {
			return true
		}
	}
	return false
}

// GzipsAnswer is whether an answer is packed for a phone that asked: nothing
// goes through the tunnel compressed, and a Herdr chat page of 60 turns is
// 0.5 MB of JSON that gzip makes a fifth of (Discord: Sloan). Only an answer
// with a known length, JSON or text, and not already encoded: a stream has
// to arrive as it is written.
func GzipsAnswer(asked bool, h *jsonx.Object) bool {
	if !asked || h == nil {
		return false
	}
	if headerString(h, "content-encoding") != "" {
		return false
	}
	n, err := strconv.Atoi(headerString(h, "content-length"))
	if err != nil || n < gzipMinBytes || n > gzipMaxBytes {
		return false
	}
	t := strings.ToLower(headerString(h, "content-type"))
	if strings.HasPrefix(t, "text/event-stream") {
		return false
	}
	return strings.HasPrefix(t, "application/json") || strings.HasPrefix(t, "text/")
}

func gzipBytes(b []byte) []byte {
	buf := gzipBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	w := gzipWriterPool.Get().(*gzip.Writer)
	w.Reset(buf)
	_, _ = w.Write(b)
	_ = w.Close()
	gzipWriterPool.Put(w)
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	if buf.Cap() <= 4<<20 {
		gzipBufPool.Put(buf)
	}
	return out
}
