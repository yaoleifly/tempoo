// Package idempotent runs a keyed request once. A phone that sends a
// prompt and loses its tunnel before the answer comes back cannot tell
// whether the computer got it; it sends the same request again on the
// next link with the same X-Alma-Idempotency-Key, and this cache answers
// the retry with the first run's response instead of running it twice (an
// agent given the same prompt twice does the work twice). A retry that
// arrives while the first run is still going waits for it.
//
// Streaming responses (SSE, or a handler that flushes) are written and
// flushed straight through to the caller and never cached: a retry runs
// the stream again rather than waiting on a response it cannot replay.
//
// Mirrors electron/idempotent-requests.ts.
package idempotent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Header names the request; the phone makes one per send and keeps it
// across retries.
const Header = "X-Alma-Idempotency-Key"

// ReplayHeader marks a response served from the cache.
const ReplayHeader = "X-Alma-Idempotent-Replay"

const (
	defaultTTL = 10 * time.Minute
	defaultMax = 512
	maxKeyLen  = 200
	// A response larger than this is passed through, not kept: the keyed
	// calls are small JSON answers, and a retry of a big one runs again.
	maxBodyBytes = 1 << 20
	defaultWait  = 120 * time.Second
)

// Applies: the request carries a usable key and can change something.
func Applies(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	k := r.Header.Get(Header)
	return k != "" && len(k) <= maxKeyLen
}

type entry struct {
	done chan struct{}
	// started is when the first run began, at when it finished (zero while
	// running).
	started time.Time
	status  int
	header  http.Header
	body    []byte
	// kept: the response fit and can be replayed.
	kept bool
	at   time.Time
}

// Cache holds finished and running keyed requests for a while.
type Cache struct {
	mu   sync.Mutex
	m    map[string]*entry
	TTL  time.Duration
	Max  int
	Wait time.Duration
	Now  func() time.Time
}

// Default is the server's cache.
var Default = New()

func New() *Cache {
	return &Cache{m: map[string]*entry{}, TTL: defaultTTL, Max: defaultMax, Wait: defaultWait, Now: time.Now}
}

// Serve runs next for the first request with this key and replays its
// response to every later one. A small non-streaming response still runs to
// completion when its caller goes away, so the retry can replay it; once a
// response starts streaming, the caller going away cancels the upstream work.
func (c *Cache) Serve(w http.ResponseWriter, r *http.Request, next http.Handler) {
	key := r.Method + " " + r.URL.Path + " " + r.Header.Get(Header)
	c.mu.Lock()
	c.sweepLocked()
	e := c.m[key]
	if e == nil {
		e = &entry{done: make(chan struct{}), started: c.Now()}
		c.m[key] = e
		c.mu.Unlock()
		c.run(w, r, next, key, e)
		return
	}
	c.mu.Unlock()
	wait := c.Wait
	if wait <= 0 {
		wait = defaultWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-e.done:
	case <-r.Context().Done():
		return
	case <-timer.C:
		// Mirror the TS middleware's 504 rather than waiting forever.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = io.WriteString(w, `{"error":"The first try of this request is still running"}`)
		return
	}
	if !e.kept {
		// Too big or streamed (not kept): run it again rather than answer nothing.
		next.ServeHTTP(w, r)
		return
	}
	h := w.Header()
	for k, v := range e.header {
		h[k] = v
	}
	h.Set(ReplayHeader, "1")
	w.WriteHeader(e.status)
	_, _ = w.Write(e.body)
}

// cancelGate keeps a non-streaming keyed run's context alive after its caller
// drops (so its answer is still cached for the retry), but propagates caller
// cancellation once the response has begun streaming.
type cancelGate struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	stream bool
	gone   bool
}

func (g *cancelGate) markStream() {
	g.mu.Lock()
	g.stream = true
	gone := g.gone
	g.mu.Unlock()
	if gone {
		g.cancel()
	}
}

func (g *cancelGate) clientGone() {
	g.mu.Lock()
	g.gone = true
	stream := g.stream
	g.mu.Unlock()
	if stream {
		g.cancel()
	}
}

func (c *Cache) run(w http.ResponseWriter, r *http.Request, next http.Handler, key string, e *entry) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	gate := &cancelGate{cancel: cancel}
	watchStop := make(chan struct{})
	defer close(watchStop)
	go func() {
		select {
		case <-r.Context().Done():
			gate.clientGone()
		case <-watchStop:
		}
	}()

	rec := &recorder{w: w, header: w.Header(), status: http.StatusOK, gate: gate}
	finished := false
	defer func() {
		c.mu.Lock()
		if !finished {
			if rec.overflow || rec.streaming {
				// A stream aborted partway (e.g. the caller disconnected and
				// the reverse proxy panicked on context cancellation) must
				// never be replayed; the next retry runs it afresh.
				e.kept, e.body = false, nil
			} else {
				// next panicked: the waiting retries get a 500, not a hang.
				e.status, e.header, e.kept, e.body = http.StatusInternalServerError, http.Header{}, true, nil
			}
		}
		e.at = c.Now()
		c.mu.Unlock()
		close(e.done)
	}()
	// rec writes straight through to w, so the caller sees headers, bytes and
	// flushes as they happen; only a small non-streaming body is kept to replay.
	next.ServeHTTP(rec, r.WithContext(ctx))
	finished = true
	c.mu.Lock()
	e.status, e.header = rec.status, rec.header.Clone()
	e.kept = !rec.overflow
	if e.kept {
		e.body = append([]byte(nil), rec.body.Bytes()...)
	}
	c.mu.Unlock()
}

func (c *Cache) sweepLocked() {
	now := c.Now()
	for k, e := range c.m {
		if e.at.IsZero() {
			// A first run that hung forever must not pin its entry forever.
			if now.Sub(e.started) > c.TTL {
				delete(c.m, k)
			}
			continue
		}
		if now.Sub(e.at) > c.TTL {
			delete(c.m, k)
		}
	}
	if len(c.m) <= c.Max {
		return
	}
	// Over the cap: drop the oldest finished ones. One still running stays:
	// without its entry, its retry would run it a second time.
	for len(c.m) > c.Max {
		var oldK string
		var old time.Time
		for k, e := range c.m {
			if e.at.IsZero() {
				continue
			}
			if oldK == "" || e.at.Before(old) {
				oldK, old = k, e.at
			}
		}
		if oldK == "" {
			return
		}
		delete(c.m, oldK)
	}
}

// recorder passes a response through to the real ResponseWriter as it is
// produced and keeps a copy only while it stays small and unflushed. Past
// maxBodyBytes, a flush or an SSE content type it stops buffering at once.
type recorder struct {
	w         http.ResponseWriter
	header    http.Header
	status    int
	wrote     bool
	body      bytes.Buffer
	overflow  bool
	streaming bool
	gate      *cancelGate
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.w }

func (r *recorder) Header() http.Header { return r.w.Header() }

func (r *recorder) WriteHeader(code int) {
	if r.wrote {
		return
	}
	r.wrote = true
	r.status = code
	if ct := r.w.Header().Get("Content-Type"); strings.Contains(strings.ToLower(ct), "text/event-stream") {
		r.markStream()
	}
	r.w.WriteHeader(code)
}

func (r *recorder) Write(p []byte) (int, error) {
	if !r.wrote {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.w.Write(p)
	if err != nil && !r.streaming && !r.overflow {
		// The caller is gone. The run goes on and its whole answer is kept:
		// the retry that follows a dropped link must not run it again.
		n, err = len(p), nil
	}
	if r.overflow || r.streaming {
		return n, err
	}
	if r.body.Len()+len(p) > maxBodyBytes {
		r.overflow = true
		r.body.Reset() // release the buffer; it will not be replayed
		return n, err
	}
	_, _ = r.body.Write(p)
	return n, err
}

func (r *recorder) markStream() {
	r.streaming = true
	r.overflow = true
	r.body.Reset()
	if r.gate != nil {
		r.gate.markStream()
	}
}

// Flush flushes the caller's writer immediately, and marks the response as
// streaming (live only, not replayed from the cache).
func (r *recorder) Flush() {
	r.markStream()
	_ = http.NewResponseController(r.w).Flush()
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := r.w.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("idempotent: underlying ResponseWriter does not support hijacking")
	}
	r.markStream()
	return hj.Hijack()
}
