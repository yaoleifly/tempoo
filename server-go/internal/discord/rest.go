package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The REST runtime: @discordjs/rest 2.6.0's REST.queueRequest with its
// SequentialHandler and BurstHandler, makeNetworkRequest and handleErrors,
// over Go's HTTP client in place of undici.request.

// The defaults discord.js runs with (DefaultRestOptions).
const (
	restRetries         = 3
	restOffset          = 50 // ms
	globalPerSecond     = 50
	burstMajorParameter = "burst"
)

type restRequest struct {
	method    string
	url       string
	headers   [][2]string
	body      []byte
	timeout   time.Duration
	fullRoute string
}

type restResult struct {
	status int
	header http.Header
	body   []byte
}

func (r *restResult) ok() bool { return r.status >= 200 && r.status < 300 }

// restError is a request that failed before any response: kind "abort"
// (the timeout fired; an AbortError) or "net" (a socket error, code
// ECONNRESET, ECONNREFUSED, …).
type restError struct {
	kind, code, msg string
}

func (e *restError) Error() string { return e.msg }

// routeData is generateRouteData's result.
type routeData struct {
	majorParameter, bucketRoute, original string
}

var (
	reMajor     = lazyre.New(`(?:^/webhooks/(\d{17,19}/[^/?]+))|(?:^/(?:channels|guilds|webhooks)/(\d{17,19}))`)
	reSnowflake = lazyre.New(`\d{17,19}`)
	reReaction  = lazyre.New(`/reactions/(.*)`)
	reWebhook   = lazyre.New(`^/webhooks/(\d+)/[^/?]+`)
	reTailID    = lazyre.New(`\d{17,19}$`)
)

// discordEpoch is DiscordSnowflake's epoch (2015-01-01).
const discordEpoch = 1420070400000

// generateRouteData is REST.generateRouteData.
func generateRouteData(endpoint, method string, now time.Time) routeData {
	if strings.HasPrefix(endpoint, "/interactions/") && strings.HasSuffix(endpoint, "/callback") {
		return routeData{burstMajorParameter, "/interactions/:id/:token/callback", endpoint}
	}
	major := "global"
	if m := reMajor.FindStringSubmatch(endpoint); m != nil {
		if m[2] != "" {
			major = m[2]
		} else if m[1] != "" {
			major = m[1]
		}
	}
	base := reSnowflake.ReplaceAllString(endpoint, ":id")
	if loc := reReaction.FindStringIndex(base); loc != nil {
		base = base[:loc[0]] + "/reactions/:reaction"
	}
	if m := reWebhook.FindStringSubmatchIndex(base); m != nil {
		base = "/webhooks/" + base[m[2]:m[3]] + "/:token" + base[m[1]:]
	}
	exceptions := ""
	if method == "DELETE" && base == "/channels/:id/messages/:id" {
		if id := reTailID.FindString(endpoint); id != "" {
			if n, err := strconv.ParseUint(id, 10, 64); err == nil {
				ts := int64(n>>22) + discordEpoch
				if now.UnixMilli()-ts > 1000*60*60*24*14 {
					exceptions += "/Delete Old Message"
				}
			}
		}
	}
	return routeData{major, base + exceptions, endpoint}
}

// hasSublimit is the helper of the same name.
func hasSublimit(bucketRoute string, body []byte, method string) bool {
	if bucketRoute == "/channels/:id" {
		var obj map[string]json.RawMessage
		if len(body) == 0 || json.Unmarshal(body, &obj) != nil || obj == nil {
			return false
		}
		if method != "PATCH" {
			return false
		}
		_, name := obj["name"]
		_, topic := obj["topic"]
		return name || topic
	}
	return true
}

// restManager is one REST instance: its bucket hashes, handlers and the
// global limit. One mutex guards all of it (JS is single-threaded); no
// lock is held across a wait or a request.
type restManager struct {
	rt *Runtime

	mu              sync.Mutex
	hashes          map[string]string
	handlers        map[string]restHandler
	globalRemaining int
	globalReset     int64 // ms; 0 = unset
	globalDelay     chan struct{}

	now func() time.Time
}

type restHandler interface {
	queue(ctx context.Context, route routeData, req *restRequest) (*restResult, error)
}

func newRestManager(rt *Runtime) *restManager {
	return &restManager{rt: rt, hashes: map[string]string{}, handlers: map[string]restHandler{}, globalRemaining: globalPerSecond, now: time.Now}
}

func (m *restManager) nowMS() int64 { return m.now().UnixMilli() }

// queue is REST.queueRequest.
func (m *restManager) queue(ctx context.Context, req *restRequest) (*restResult, error) {
	route := generateRouteData(req.fullRoute, req.method, m.now())
	m.mu.Lock()
	hash, ok := m.hashes[req.method+":"+route.bucketRoute]
	if !ok {
		hash = "Global(" + req.method + ":" + route.bucketRoute + ")"
	}
	key := hash + ":" + route.majorParameter
	h := m.handlers[key]
	if h == nil {
		if route.majorParameter == burstMajorParameter {
			h = &burstHandler{m: m}
		} else {
			h = &seqHandler{m: m, hash: hash, reset: -1, remaining: 1, limit: math.Inf(1), asyncQueue: &asyncQueue{}}
		}
		m.handlers[key] = h
	}
	m.mu.Unlock()
	return h.queue(ctx, route, req)
}

// globalLimited is SequentialHandler.globalLimited (m.mu held).
func (m *restManager) globalLimitedLocked() bool {
	return m.globalRemaining <= 0 && m.nowMS() < m.globalReset
}

// --- SequentialHandler ---

type seqHandler struct {
	m    *restManager
	hash string

	// Guarded by m.mu.
	reset          int64 // ms
	remaining      float64
	limit          float64
	asyncQueue     *asyncQueue
	sublimitQueue  *asyncQueue
	sublimitSignal *signal
	shiftSublimit  bool
}

func (h *seqHandler) localLimitedLocked() bool {
	return h.remaining <= 0 && h.m.nowMS() < h.reset
}

func (h *seqHandler) queue(ctx context.Context, route routeData, req *restRequest) (*restResult, error) {
	m := h.m
	m.mu.Lock()
	q := h.asyncQueue
	sublimit := false
	if h.sublimitQueue != nil && hasSublimit(route.bucketRoute, req.body, req.method) {
		q, sublimit = h.sublimitQueue, true
	}
	m.mu.Unlock()
	if err := q.wait(ctx); err != nil {
		return nil, err
	}
	if !sublimit {
		m.mu.Lock()
		if h.sublimitQueue != nil && hasSublimit(route.bucketRoute, req.body, req.method) {
			q = h.sublimitQueue
			wait := q.enqueue()
			standard := h.asyncQueue
			m.mu.Unlock()
			standard.shift()
			if err := q.await(ctx, wait); err != nil {
				return nil, err
			}
		} else if sig := h.sublimitSignal; sig != nil {
			m.mu.Unlock()
			select {
			case <-sig.ch:
			case <-ctx.Done():
				q.shift()
				return nil, ctx.Err()
			}
		} else {
			m.mu.Unlock()
		}
	}
	defer func() {
		q.shift()
		m.mu.Lock()
		if h.shiftSublimit {
			h.shiftSublimit = false
			if h.sublimitQueue != nil {
				h.sublimitQueue.shift()
			}
		}
		if h.sublimitQueue != nil && h.sublimitQueue.remaining() == 0 {
			if h.sublimitSignal != nil {
				h.sublimitSignal.resolve()
			}
			h.sublimitQueue = nil
		}
		m.mu.Unlock()
	}()
	return h.run(ctx, route, req, 0)
}

func (h *seqHandler) run(ctx context.Context, route routeData, req *restRequest, retries int) (*restResult, error) {
	m := h.m
	for {
		// Wait out the limits.
		for {
			m.mu.Lock()
			global := m.globalLimitedLocked()
			if !global && !h.localLimitedLocked() {
				break
			}
			var wait <-chan struct{}
			if global {
				if m.globalDelay == nil {
					d := m.globalReset + restOffset - m.nowMS()
					ch := make(chan struct{})
					m.globalDelay = ch
					time.AfterFunc(time.Duration(d)*time.Millisecond, func() {
						m.mu.Lock()
						m.globalDelay = nil
						m.mu.Unlock()
						close(ch)
					})
				}
				wait = m.globalDelay
			} else {
				d := h.reset + restOffset - m.nowMS()
				wait = after(d)
			}
			m.mu.Unlock()
			select {
			case <-wait:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		// m.mu held.
		if now := m.nowMS(); m.globalReset == 0 || m.globalReset < now {
			m.globalReset = now + 1000
			m.globalRemaining = globalPerSecond
		}
		m.globalRemaining--
		m.mu.Unlock()

		res, err := m.network(ctx, req, retries)
		if err != nil {
			return nil, err
		}
		if res == nil {
			retries++
			continue
		}

		m.mu.Lock()
		now := m.nowMS()
		hd := res.header
		if v := hd.Get("X-RateLimit-Limit"); v != "" {
			h.limit = jsNumber(v)
		} else {
			h.limit = math.Inf(1)
		}
		if v := hd.Get("X-RateLimit-Remaining"); v != "" {
			h.remaining = jsNumber(v)
		} else {
			h.remaining = 1
		}
		if v := hd.Get("X-RateLimit-Reset-After"); v != "" {
			h.reset = int64(jsNumber(v)*1000) + now + restOffset
		} else {
			h.reset = now
		}
		retryAfter := 0.0
		if v := hd.Get("Retry-After"); v != "" {
			retryAfter = jsNumber(v)*1000 + restOffset
		}
		if hash := hd.Get("X-RateLimit-Bucket"); hash != "" && hash != h.hash {
			m.hashes[req.method+":"+route.bucketRoute] = hash
		}
		var sublimitTimeout float64
		if retryAfter > 0 {
			if _, global := hd[http.CanonicalHeaderKey("X-RateLimit-Global")]; global {
				m.globalRemaining = 0
				m.globalReset = now + int64(retryAfter)
			} else if !h.localLimitedLocked() {
				sublimitTimeout = retryAfter
			}
		}
		m.mu.Unlock()

		if res.ok() {
			return res, nil
		}
		if res.status == http.StatusTooManyRequests {
			if sublimitTimeout > 0 && !math.IsNaN(sublimitTimeout) {
				m.mu.Lock()
				first := h.sublimitQueue == nil
				var standard *asyncQueue
				if first {
					h.sublimitQueue = &asyncQueue{}
					h.sublimitQueue.enqueue() // void sublimitedQueue.wait(): it holds the head
					standard = h.asyncQueue
				}
				if h.sublimitSignal != nil {
					h.sublimitSignal.resolve()
				}
				h.sublimitSignal = nil
				m.mu.Unlock()
				if first {
					standard.shift()
				}
				select {
				case <-after(int64(sublimitTimeout)):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				m.mu.Lock()
				h.sublimitSignal = &signal{ch: make(chan struct{})}
				m.mu.Unlock()
				if first {
					if err := standard.wait(ctx); err != nil {
						return nil, err
					}
					m.mu.Lock()
					h.shiftSublimit = true
					m.mu.Unlock()
				}
			}
			continue // same retries count
		}
		if retry := handleErrors(res, retries); retry {
			retries++
			continue
		}
		return res, nil
	}
}

// handleErrors: a 5xx is retried while retries are left; anything else
// goes back to Node, whose own handleErrors throws HTTPError /
// DiscordAPIError from it.
func handleErrors(res *restResult, retries int) bool {
	return res.status >= 500 && res.status < 600 && retries != restRetries
}

// --- BurstHandler ---

type burstHandler struct{ m *restManager }

func (h *burstHandler) queue(ctx context.Context, route routeData, req *restRequest) (*restResult, error) {
	retries := 0
	for {
		res, err := h.m.network(ctx, req, retries)
		if err != nil {
			return nil, err
		}
		if res == nil {
			retries++
			continue
		}
		if res.ok() {
			return res, nil
		}
		if res.status == http.StatusTooManyRequests {
			retryAfter := 0.0
			if v := res.header.Get("Retry-After"); v != "" {
				retryAfter = jsNumber(v)*1000 + restOffset
			}
			select {
			case <-after(int64(retryAfter)):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		if handleErrors(res, retries) {
			retries++
			continue
		}
		return res, nil
	}
}

// --- makeNetworkRequest ---

// network makes one attempt: nil, nil means "retry" (an abort or a
// connection reset with retries left).
func (m *restManager) network(ctx context.Context, req *restRequest, retries int) (*restResult, error) {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	timedOut := make(chan struct{})
	var timer *time.Timer
	if req.timeout > 0 {
		timer = time.AfterFunc(req.timeout, func() { close(timedOut); cancel() })
	}
	var body io.Reader
	if req.body != nil && req.method != http.MethodGet && req.method != http.MethodHead {
		body = bytes.NewReader(req.body)
	}
	// authbase: the contract suite's mock stands in for discord.com.
	hr, err := http.NewRequestWithContext(actx, req.method, authbase.URL(req.url), body)
	if err != nil {
		return nil, &restError{kind: "net", msg: err.Error()}
	}
	for _, kv := range req.headers {
		if strings.EqualFold(kv[0], "Content-Length") || strings.EqualFold(kv[0], "Host") {
			continue
		}
		hr.Header.Add(kv[0], kv[1])
	}
	resp, err := m.rt.cfg.HTTP.Do(hr)
	if timer != nil {
		timer.Stop() // clearTimeout: the body is read without it
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		re := classify(err, timedOut)
		if shouldRetry(re) && retries != restRetries {
			return nil, nil
		}
		return nil, re
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// discord.js reads the body after makeNetworkRequest: a failure
		// there is not retried.
		return nil, classify(err, timedOut)
	}
	return &restResult{status: resp.StatusCode, header: resp.Header, body: data}, nil
}

func classify(err error, timedOut <-chan struct{}) *restError {
	select {
	case <-timedOut:
		return &restError{kind: "abort", code: "ABORT_ERR", msg: "This operation was aborted"}
	default:
	}
	code := ""
	switch {
	case errnoIs(err, syscall.ECONNRESET, wsaeConnReset):
		code = "ECONNRESET"
	case errnoIs(err, syscall.ECONNREFUSED, wsaeConnRefused):
		code = "ECONNREFUSED"
	case errnoIs(err, syscall.ETIMEDOUT, wsaeTimedOut):
		code = "ETIMEDOUT"
	case errors.Is(err, syscall.EPIPE):
		code = "EPIPE"
	}
	var dns *net.DNSError
	if code == "" && errors.As(err, &dns) {
		if dns.IsTemporary {
			code = "EAI_AGAIN"
		} else {
			code = "ENOTFOUND"
		}
	}
	if code == "" && (errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)) {
		code = "UND_ERR_SOCKET"
	}
	return &restError{kind: "net", code: code, msg: err.Error()}
}

// Windows' WSA codes, which syscall.Errno.Is does not equate with the
// POSIX ones there (Node reports them as ECONNRESET etc. on every OS).
const (
	wsaeConnReset   = syscall.Errno(10054)
	wsaeTimedOut    = syscall.Errno(10060)
	wsaeConnRefused = syscall.Errno(10061)
)

func errnoIs(err error, posix, wsa syscall.Errno) bool {
	return errors.Is(err, posix) || (runtime.GOOS == "windows" && errors.Is(err, wsa))
}

// shouldRetry: an AbortError, or ECONNRESET in the code or the message.
func shouldRetry(e *restError) bool {
	return e.kind == "abort" || e.code == "ECONNRESET" || strings.Contains(e.msg, "ECONNRESET")
}

// --- small pieces ---

// jsNumber is Number(header): NaN for junk.
func jsNumber(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

// after is sleep(ms) (≤ 0: next tick).
func after(ms int64) <-chan struct{} {
	ch := make(chan struct{})
	if ms <= 0 {
		close(ch)
		return ch
	}
	time.AfterFunc(time.Duration(ms)*time.Millisecond, func() { close(ch) })
	return ch
}

// signal is a resolvable promise.
type signal struct {
	ch   chan struct{}
	once sync.Once
}

func (s *signal) resolve() { s.once.Do(func() { close(s.ch) }) }

// asyncQueue is @sapphire/async-queue: a FIFO where wait() resolves once
// every earlier entry has been shifted.
type asyncQueue struct {
	mu      sync.Mutex
	entries []chan struct{}
}

// enqueue adds an entry and returns it; the head entry is already open.
func (q *asyncQueue) enqueue() chan struct{} {
	ch := make(chan struct{})
	q.mu.Lock()
	q.entries = append(q.entries, ch)
	if len(q.entries) == 1 {
		close(ch)
	}
	q.mu.Unlock()
	return ch
}

func (q *asyncQueue) wait(ctx context.Context) error { return q.await(ctx, q.enqueue()) }

// await waits for an entry's turn; an abort before it removes the entry.
func (q *asyncQueue) await(ctx context.Context, ch chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, e := range q.entries {
		if e == ch {
			if i == 0 {
				return nil // granted at the same moment: the caller owns it
			}
			q.entries = append(q.entries[:i], q.entries[i+1:]...)
			return ctx.Err()
		}
	}
	return ctx.Err()
}

// shift releases the head.
func (q *asyncQueue) shift() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.entries) == 0 {
		return
	}
	q.entries = q.entries[1:]
	if len(q.entries) > 0 {
		close(q.entries[0])
	}
}

func (q *asyncQueue) remaining() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.entries)
}
