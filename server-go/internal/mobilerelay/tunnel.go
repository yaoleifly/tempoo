package mobilerelay

// Pieces the relay client (client.go) and the E2E responder (responder.go)
// share, as electron/mobile-relay-client.ts and relay-e2e-responder.ts
// each carry their own copy: a request body the phone streams in, an
// ordered writer for a WebSocket (ws.send never blocks the caller in Node),
// the local fetch, and the relay log.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/originguard"
)

const (
	// chunkSize: response bodies travel in frames this big (CHUNK_SIZE).
	chunkSize = 32 * 1024
	// bodyAckBytes: a streamed request body is acknowledged in batches of
	// about this much (BODY_ACK_BYTES).
	bodyAckBytes = 256 * 1024
	// localReadLimit is ws's default maxPayload for the local sockets.
	localReadLimit = 100 * 1024 * 1024
)

// ---- streamed request bodies ---------------------------------------------

// streamedBody is a request body the phone is still sending (`hbody` /
// binary HBODY frames up to `hreqend`). The local request reads from it;
// what it takes is acknowledged through ack, so a slow handler slows the
// phone's upload instead of piling up here.
type streamedBody struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   [][]byte
	cur     []byte
	ended   bool
	failed  error
	unacked int
	ack     func(n int)
	// cancel is the ReadableStream cancel: the reader gave up.
	cancel func(b *streamedBody)
}

func newStreamedBody(ack func(int), cancel func(*streamedBody)) *streamedBody {
	b := &streamedBody{ack: ack, cancel: cancel}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// push queues body bytes; false once the body ended or failed.
func (b *streamedBody) push(p []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended || b.failed != nil {
		return false
	}
	b.queue = append(b.queue, p)
	b.cond.Broadcast()
	return true
}

// end is `hreqend`.
func (b *streamedBody) end() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failed == nil {
		b.ended = true
		b.cond.Broadcast()
	}
}

// fail is failStreamedBody.
func (b *streamedBody) fail(message string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended || b.failed != nil {
		return
	}
	b.failed = errors.New(message)
	b.cond.Broadcast()
}

// usable is `body && !body.ended && !body.failed`.
func (b *streamedBody) usable() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.ended && b.failed == nil
}

// Read is the stream's pull: one queued chunk at a time, acknowledged as
// it is taken.
func (b *streamedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	if len(b.cur) == 0 {
		for len(b.queue) == 0 && !b.ended && b.failed == nil {
			b.cond.Wait()
		}
		if b.failed != nil {
			err := b.failed
			b.mu.Unlock()
			return 0, err
		}
		if len(b.queue) == 0 {
			b.mu.Unlock()
			return 0, io.EOF
		}
		b.cur = b.queue[0]
		b.queue = b.queue[1:]
		b.unacked += len(b.cur)
		if b.unacked >= bodyAckBytes || len(b.queue) == 0 {
			n := b.unacked
			b.unacked = 0
			b.mu.Unlock()
			if n > 0 && b.ack != nil {
				b.ack(n)
			}
			b.mu.Lock()
		}
	}
	n := copy(p, b.cur)
	b.cur = b.cur[n:]
	b.mu.Unlock()
	return n, nil
}

// Close is the reader letting go (fetch finished or gave up).
func (b *streamedBody) Close() error {
	b.mu.Lock()
	done := b.ended && len(b.queue) == 0 && len(b.cur) == 0
	b.mu.Unlock()
	if !done && b.cancel != nil {
		b.cancel(b)
	}
	return nil
}

// gather is relay-e2e-responder.ts gather: a small body read whole; past
// limit the rest is dropped (the handler's own size check then refuses it).
func gather(b *streamedBody, limit int) []byte {
	out := []byte{}
	buf := make([]byte, 64*1024)
	for {
		n, err := b.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			return out
		}
		if len(out) > limit {
			b.mu.Lock()
			b.failed = errors.New("Request body cancelled")
			b.mu.Unlock()
			if b.cancel != nil {
				b.cancel(b)
			}
			return out
		}
	}
}

// ---- an ordered WebSocket writer ------------------------------------------

type outMsg struct {
	typ  websocket.MessageType
	data []byte
}

// wsWriter sends one socket's messages in order from its own goroutine, so
// the caller never waits on the network (ws.send in Node only buffers).
// queued is the bufferedAmount the drain waits read.
type wsWriter struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []outMsg
	queued  int
	closed  bool
	drained chan struct{}
}

func newWSWriter() *wsWriter {
	w := &wsWriter{drained: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	return w
}

func (w *wsWriter) wakeDrainedLocked() {
	close(w.drained)
	w.drained = make(chan struct{})
}

// waitDrained waits until buffered bytes drop to or below limit, the writer
// closes, or ctx is done (zero-polling event wakeup).
func (w *wsWriter) waitDrained(ctx context.Context, limit int) {
	for {
		w.mu.Lock()
		if w.closed || w.queued <= limit {
			w.mu.Unlock()
			return
		}
		ch := w.drained
		w.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
	}
}

// enqueue queues a message; dropped once the writer closed.
func (w *wsWriter) enqueue(typ websocket.MessageType, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	w.queue = append(w.queue, outMsg{typ, data})
	w.queued += len(data)
	w.cond.Broadcast()
}

// buffered is the bytes queued and not yet written.
func (w *wsWriter) buffered() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.queued
}

func (w *wsWriter) close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		w.cond.Broadcast()
		w.wakeDrainedLocked()
	}
	w.mu.Unlock()
}

// run writes until the writer closes or a write fails.
func (w *wsWriter) run(ctx context.Context, conn *websocket.Conn) {
	w.runWith(ctx, conn.Write)
}

// runWith is run with any writer (the WebRTC data channel's).
func (w *wsWriter) runWith(ctx context.Context, write func(ctx context.Context, typ websocket.MessageType, data []byte) error) {
	stop := context.AfterFunc(ctx, w.close)
	defer stop()
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.cond.Wait()
		}
		if w.closed {
			w.queue = nil
			w.queued = 0
			w.mu.Unlock()
			return
		}
		m := w.queue[0]
		w.queue[0] = outMsg{}
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = w.queue[:0]
		}
		w.mu.Unlock()
		err := write(ctx, m.typ, m.data)
		w.mu.Lock()
		w.queued -= len(m.data)
		w.wakeDrainedLocked()
		w.mu.Unlock()
		if err != nil {
			w.close()
			return
		}
	}
}

// ---- local sockets ----------------------------------------------------------

// localSocket is one phone socket bridged to a local WebSocket. ws is nil
// while it connects (readyState CONNECTING: messages are dropped).
type localSocket struct {
	ws  *websocket.Conn
	out *wsWriter
	ctx context.Context
	end context.CancelFunc
}

func newLocalSocket() *localSocket {
	ctx, cancel := context.WithCancel(context.Background())
	return &localSocket{ctx: ctx, end: cancel}
}

// send is socket.send while OPEN.
func (s *localSocket) send(text bool, data []byte) {
	if s.ws == nil {
		return
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	s.out.enqueue(typ, data)
}

// close is socket.close(): a close frame without waiting for the answer.
func (s *localSocket) close() {
	ws := s.ws
	if s.out != nil {
		s.out.close()
	}
	if ws == nil {
		s.end() // still dialing: the dial is abandoned
		return
	}
	go func() {
		_ = ws.Close(websocket.StatusNormalClosure, "")
		s.end()
	}()
}

// dialError is what ws's 'error' event said about a failed dial.
func dialError(resp *http.Response, err error) string {
	if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Sprintf("Unexpected server response: %d", resp.StatusCode)
	}
	return err.Error()
}

// wsURLError is the SyntaxError `new WebSocket(url)` throws for the local
// socket's URL ("" when it builds): ws refuses a non-empty fragment. A
// throw is the only failure Node reports as werr; a dial that fails later
// (refused, a 401, a bad upgrade) reaches its 'error' handler in CLOSING,
// so the phone hears only the 'close' that follows: wclose 1006 "".
func wsURLError(path string) string {
	if !localPath(path) {
		return badPath
	}
	if i := strings.IndexByte(path, '#'); i >= 0 && i < len(path)-1 {
		return "The URL contains a fragment identifier"
	}
	return ""
}

// closeOf is a 'close' event's code and reason: a socket that ended
// without a close frame is 1006.
func closeOf(err error) (int, string) {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return int(ce.Code), ce.Reason
	}
	return 1006, ""
}

// badPath answers a request or a socket whose path is none.
const badPath = "Bad path"

// localPath reports a path that stays on the local server: joined to its
// address, anything that does not begin with a slash can name another one.
func localPath(path string) bool { return strings.HasPrefix(path, "/") }

// ---- local fetch --------------------------------------------------------------

// localHTTP is the fetch() the tunnels use for 127.0.0.1: no proxy, no
// redirects followed (redirect: 'manual'), no decompression (the request
// asks for identity anyway).
var localHTTP = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		DisableCompression:  true,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     60 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// requestHeaders is the tunnel's header filter: lowercase string values,
// without host/connection/content-length/accept-encoding, then
// accept-encoding: identity so the backend's content-length stays valid,
// and the headers undici's fetch adds when absent. A page opened through
// the relay has the relay's origin, which the local API would refuse; the
// tunnel is what lets it in.
func requestHeaders(raw any) http.Header {
	h := http.Header{}
	set := map[string]bool{}
	if o, ok := jsonx.AsObject(raw); ok {
		for _, key := range o.Keys() {
			k := strings.ToLower(key)
			if k == "host" || k == "connection" || k == "content-length" || k == "accept-encoding" {
				continue
			}
			if v, ok := o.Val(key).(string); ok {
				h[http.CanonicalHeaderKey(k)] = []string{v}
				set[k] = true
			}
		}
	}
	originguard.StripBrowser(h)
	h.Set("Accept-Encoding", "identity")
	for k, v := range map[string]string{"accept": "*/*", "accept-language": "*", "sec-fetch-mode": "cors", "user-agent": "node"} {
		if !set[k] {
			h.Set(k, v)
		}
	}
	return h
}

// responseHeaders is response.headers.forEach into a plain object: names
// lowercased and sorted (undici's iteration order), repeated values joined
// with ", " except set-cookie (each one assigned in turn: the last wins),
// hop-by-hop headers dropped.
func responseHeaders(h http.Header) *jsonx.Object {
	keys := make([]string, 0, len(h))
	vals := map[string][]string{}
	for k, v := range h {
		lk := strings.ToLower(k)
		if lk == "connection" || lk == "keep-alive" || lk == "transfer-encoding" {
			continue
		}
		if _, seen := vals[lk]; !seen {
			keys = append(keys, lk)
		}
		vals[lk] = append(vals[lk], v...)
	}
	sort.Strings(keys)
	out := jsonx.NewObject()
	for _, k := range keys {
		v := vals[k]
		if len(v) == 0 {
			continue
		}
		if k == "set-cookie" {
			out.Set(k, v[len(v)-1])
		} else {
			out.Set(k, strings.Join(v, ", "))
		}
	}
	return out
}

// fetchError is the message of a rejected fetch: undici says "fetch
// failed" for anything before the response, "terminated" for a body cut off.
const (
	fetchFailed = "fetch failed"
	terminated  = "terminated"
)

// logPath is a request path for the relay log: the query may carry a token.
func logPath(path string) string {
	p, _, _ := strings.Cut(path, "?")
	return p
}

// failure is the herr message for a local request that failed: undici's word
// for it, then what actually went wrong. The word alone ("terminated") told
// neither the phone nor the relay log what ended the stream (alma-relay#31).
func failure(kind string, err error) string {
	if err == nil {
		return kind
	}
	msg := kind + ": " + err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// ---- strings like JS ----------------------------------------------------------

// jsField is String(frame[k]) (undefined for a missing key).
func jsField(o *jsonx.Object, k string) string {
	v, ok := o.Get(k)
	if !ok {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// orDefault is String(frame[k] || def).
func orDefault(o *jsonx.Object, k, def string) string {
	v := o.Val(k)
	if !jsonx.Truthy(v) {
		return def
	}
	return jsonx.ToString(v)
}

// ---- the relay log ------------------------------------------------------------

// logMaxBytes rotates mobile-relay.log to .1 past this size.
const logMaxBytes = 1024 * 1024

// Logger is electron/mobile-relay-log.ts relayLog: every line on stderr,
// and appended to Node's userData/logs/mobile-relay.log when Node said
// where that is.
type Logger struct {
	mu   sync.Mutex
	file string
	fh   *os.File
	size int64
}

// SetFile sets (or clears) the log file.
func (l *Logger) SetFile(file string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.fh != nil {
		_ = l.fh.Close()
		l.fh = nil
		l.size = 0
	}
	l.file = file
	l.mu.Unlock()
}

// Log writes one line at level log, warn or error.
func (l *Logger) Log(level string, parts ...string) {
	line := strings.Join(parts, " ")
	log.Printf("[MobileRelay] %s", line)
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == "" {
		return
	}
	if l.fh != nil && l.size > logMaxBytes {
		_ = l.fh.Close()
		l.fh = nil
		l.size = 0
		_ = os.Rename(l.file, l.file+".1")
	}
	if l.fh == nil {
		_ = os.MkdirAll(filepath.Dir(l.file), 0o755)
		if fi, err := os.Stat(l.file); err == nil {
			if fi.Size() > logMaxBytes {
				_ = os.Rename(l.file, l.file+".1")
			} else {
				l.size = fi.Size()
			}
		}
		f, err := os.OpenFile(l.file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		l.fh = f
	}
	prefix := ""
	if level != "log" {
		prefix = strings.ToUpper(level) + " "
	}
	n, err := l.fh.WriteString(time.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " " + prefix + line + "\n")
	if err != nil {
		_ = l.fh.Close()
		l.fh = nil
		l.size = 0
		return
	}
	l.size += int64(n)
}

// b64Decode is Buffer.from(s, 'base64'): standard or URL-safe alphabet,
// padding optional, anything else skipped, stopping at the first '='.
func b64Decode(s string) []byte {
	clean := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '=':
			i = len(s)
		case c == '-':
			clean = append(clean, '+')
		case c == '_':
			clean = append(clean, '/')
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			clean = append(clean, c)
		}
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(string(clean))
	return out
}

var errNoNode = errors.New("Node server is not reachable")

// b64Std is Buffer.toString('base64').
func b64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
