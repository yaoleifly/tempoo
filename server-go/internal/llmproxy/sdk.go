package llmproxy

// sdk.go: `client.chat.completions.create(payload, { signal })` of the
// OpenAI SDK (6.x) the converters call: its retries and per-attempt
// timeout (makeRequest / retryRequest), its error messages (APIError),
// the non-stream body parse (defaultParseResponse) and the SSE stream
// (Stream.fromSSEResponse), wrapped in withStreamChunkTimeout.

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

const (
	abortedMessage            = "Request was aborted."
	chatTruncatedMessage      = "Upstream stream ended before a finish reason"
	responsesTruncatedMessage = "Upstream stream ended before response.completed"
)

// chunkTimeout is network.ts's DEFAULT_STREAM_CHUNK_TIMEOUT_MS (tests
// shorten it).
var chunkTimeout = 90 * time.Second

// isStalled reports a stalledError (the TS StreamChunkTimeoutError).
func isStalled(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "Stream stalled: ")
}

func stalledError(d time.Duration) error {
	return newErr("Stream stalled: no data received for " + strconv.FormatInt(int64(math.Round(float64(d.Milliseconds())/1000)), 10) +
		"s. This may indicate the API provider has run out of quota or encountered an internal error.")
}

// upstream is a prepared UpstreamRequest.
type upstream struct {
	req        providers.StreamRequest
	timeoutMs  float64
	maxRetries int
}

func parseUpstream(v any) (*upstream, bool) {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, false
	}
	u, ok1 := o.Val("url").(string)
	body, ok2 := o.Val("body").(string)
	hs, ok3 := o.Val("headers").([]any)
	if !ok1 || !ok2 || !ok3 {
		return nil, false
	}
	up := &upstream{req: providers.StreamRequest{URL: u, Body: []byte(body)}, timeoutMs: 600000, maxRetries: 2}
	for _, h := range hs {
		pair, ok := h.([]any)
		if !ok || len(pair) != 2 {
			return nil, false
		}
		k, ok1 := pair[0].(string)
		val, ok2 := pair[1].(string)
		if !ok1 || !ok2 {
			return nil, false
		}
		up.req.Headers = append(up.req.Headers, [2]string{k, val})
	}
	if t, ok := o.Get("timeoutMs"); ok {
		f, isNum := t.(float64)
		if !isNum || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, false
		}
		up.timeoutMs = f
	}
	if m, ok := o.Get("maxRetries"); ok {
		f, isNum := m.(float64)
		if !isNum || f < 0 || f != math.Trunc(f) || f > 100 {
			return nil, false
		}
		up.maxRetries = int(f)
	}
	return up, true
}

// attemptRequest is the request with the SDK's retry count header.
func (u *upstream) attemptRequest(retryCount int) providers.StreamRequest {
	r := u.req
	r.Headers = make([][2]string, len(u.req.Headers))
	for i, kv := range u.req.Headers {
		if strings.EqualFold(kv[0], "x-stainless-retry-count") {
			kv[1] = strconv.Itoa(retryCount)
		}
		r.Headers[i] = kv
	}
	return r
}

// headerGet is Headers.get: the values joined, ok false when absent.
func headerGet(h http.Header, k string) (string, bool) {
	vs := h.Values(k)
	if len(vs) == 0 {
		return "", false
	}
	return strings.Join(vs, ", "), true
}

var floatPrefix = lazyre.New(`^[+-]?(Infinity|(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?)`)

// parseFloat is JS parseFloat.
func parseFloat(s string) float64 {
	s = strings.TrimLeftFunc(s, jsonx.IsJSSpace)
	m := floatPrefix.FindString(s)
	if m == "" {
		return math.NaN()
	}
	switch strings.TrimLeft(m, "+-") {
	case "Infinity":
		if m[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	f, err := strconv.ParseFloat(m, 64)
	if err != nil {
		var ne *strconv.NumError
		if errors.As(err, &ne) && ne.Err == strconv.ErrRange {
			return f
		}
		return math.NaN()
	}
	return f
}

// retryDelay is retryRequest's wait.
func (c *conv) retryDelay(h http.Header, retriesRemaining, maxRetries int) time.Duration {
	t, set := 0.0, false
	if v, ok := headerGet(h, "retry-after-ms"); ok && v != "" {
		if f := parseFloat(v); !math.IsNaN(f) {
			t, set = f, true
		}
	}
	if v, ok := headerGet(h, "retry-after"); ok && v != "" && !(set && t != 0) {
		if f := parseFloat(v); !math.IsNaN(f) {
			t = f * 1000
		} else if when, err := http.ParseTime(v); err == nil {
			t = float64(when.Sub(c.svc.now()).Milliseconds())
		} else {
			t = math.NaN()
		}
		set = true
	}
	if !(set && t != 0 && !math.IsNaN(t) && 0 <= t && t < 60000) {
		n := float64(maxRetries - retriesRemaining)
		secs := math.Min(0.5*math.Pow(2, n), 8)
		t = secs * (1 - c.svc.random()*0.25) * 1000
	}
	return time.Duration(t * float64(time.Millisecond))
}

// shouldRetry is the SDK's.
func shouldRetry(res *providers.StreamResponse) bool {
	if v, ok := headerGet(res.Header, "x-should-retry"); ok {
		if v == "true" {
			return true
		}
		if v == "false" {
			return false
		}
	}
	s := res.Status
	return s == 408 || s == 409 || s == 429 || s >= 500
}

// apiMessage is APIError.makeMessage (status 0 is undefined).
func apiMessage(status int, apiErr any, message any) string {
	var msg any = undefined
	if em := opt(apiErr, "message"); truthy(em) {
		if s, ok := em.(string); ok {
			msg = s
		} else {
			msg = jsonx.MarshalString(em)
		}
	} else if truthy(apiErr) {
		msg = jsonx.MarshalString(apiErr)
	} else {
		msg = message
	}
	switch {
	case status != 0 && truthy(msg):
		return strconv.Itoa(status) + " " + toStr(msg)
	case status != 0:
		return strconv.Itoa(status) + " status code (no body)"
	case truthy(msg):
		return toStr(msg)
	}
	return "(no status code or body)"
}

// readError is the message a failed body read rejects with.
func (c *conv) readError(err error) string {
	if c.ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return "This operation was aborted"
	}
	if errors.Is(err, providers.ErrTerminated) {
		return "terminated"
	}
	return err.Error()
}

// readText is response.text().
func (c *conv) readText(res *providers.StreamResponse) (string, error) {
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return "", newErr(c.readError(err))
	}
	return decodeText(b), nil
}

// parseJSONText is JSON.parse(text), with V8's message on a failure.
func (c *conv) parseJSONText(text string) (any, error) {
	v, err := jsonx.Parse([]byte(text))
	if err == nil {
		return v, nil
	}
	msg, berr := c.svc.Bridge.ProxyJSONError(context.WithoutCancel(c.ctx), text)
	if berr != nil || msg == "" {
		msg = "Unexpected token in JSON"
	}
	return nil, newErr(msg)
}

// bodyCloser cancels the attempt's context with the body.
type bodyCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b bodyCloser) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// create sends up the way makeRequest does: the response once its headers
// arrived with a 2xx status, or the SDK's error.
func (c *conv) create(up *upstream) (*providers.StreamResponse, error) {
	retriesRemaining := up.maxRetries
	for {
		if c.ctx.Err() != nil {
			return nil, newErr(abortedMessage)
		}
		actx, cancel := context.WithCancel(c.ctx)
		timer := time.AfterFunc(time.Duration(up.timeoutMs*float64(time.Millisecond)), cancel)
		res, err := c.svc.Fetch.Bare(actx, up.attemptRequest(up.maxRetries-retriesRemaining))
		fired := !timer.Stop()
		if err == nil && fired {
			res.Body.Close()
			res, err = nil, context.DeadlineExceeded
		}
		if err != nil {
			cancel()
			if c.ctx.Err() != nil {
				return nil, newErr(abortedMessage)
			}
			if retriesRemaining > 0 {
				c.svc.sleep(c.ctx, c.retryDelay(nil, retriesRemaining, up.maxRetries))
				retriesRemaining--
				continue
			}
			if fired {
				return nil, newErr("Request timed out.")
			}
			return nil, newErr("Connection error.")
		}
		res.Body = bodyCloser{res.Body, cancel}
		if res.OK() {
			return res, nil
		}
		retry := shouldRetry(res)
		if retriesRemaining > 0 && retry {
			res.Body.Close()
			c.svc.sleep(c.ctx, c.retryDelay(res.Header, retriesRemaining, up.maxRetries))
			retriesRemaining--
			continue
		}
		text, rerr := c.readText(res)
		res.Body.Close()
		if rerr != nil {
			text = rerr.Error()
		}
		var errJSON any = undefined
		if v, perr := jsonx.Parse([]byte(text)); perr == nil {
			errJSON = v
		}
		var message any = undefined
		if !truthy(errJSON) {
			message = text
		}
		return nil, newErr(apiMessage(res.Status, opt(errJSON, "error"), message))
	}
}

// createJSON is a non-stream create: defaultParseResponse's value
// (undefined for an empty JSON body, the text for a non-JSON one).
func (c *conv) createJSON(up *upstream) (any, error) {
	res, err := c.create(up)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.Status == 204 {
		return nil, nil
	}
	ct, _ := headerGet(res.Header, "content-type")
	mt := jsonx.TrimJS(strings.SplitN(ct, ";", 2)[0])
	if strings.Contains(mt, "application/json") || strings.HasSuffix(mt, "+json") {
		if cl, ok := headerGet(res.Header, "content-length"); ok && cl == "0" {
			return undefined, nil
		}
		text, err := c.readText(res)
		if err != nil {
			return nil, err
		}
		return c.parseJSONText(text)
	}
	return c.readText(res)
}

// sdkStream is a Stream over an SSE response, read through
// withStreamChunkTimeout.
type sdkStream struct {
	c      *conv
	res    *providers.StreamResponse
	cr     *chunkReader
	parser *sseParser
	queue  []sseEvent
	eof    bool
	done   bool
}

func (c *conv) createStream(up *upstream) (*sdkStream, error) {
	res, err := c.create(up)
	if err != nil {
		return nil, err
	}
	return &sdkStream{c: c, res: res, cr: newChunkReader(res.Body), parser: newSSEParser()}, nil
}

func (s *sdkStream) close() {
	s.cr.stop()
	s.res.Body.Close()
}

// next is the iterator's next value; ok false when the stream ended (or
// was aborted, which ends it quietly).
func (s *sdkStream) next() (v any, ok bool, err error) {
	timer := time.NewTimer(chunkTimeout)
	defer timer.Stop()
	for {
		for len(s.queue) > 0 {
			ev := s.queue[0]
			s.queue = s.queue[1:]
			if s.done {
				continue
			}
			if strings.HasPrefix(ev.data, "[DONE]") {
				s.done = true
				continue
			}
			data, err := s.c.parseJSONText(ev.data)
			if err != nil {
				return nil, false, err
			}
			if !ev.hasEvent || !strings.HasPrefix(ev.event, "thread.") {
				if truthy(data) && truthy(get(data, "error")) {
					return nil, false, newErr(apiMessage(0, get(data, "error"), undefined))
				}
				return data, true, nil
			}
			return obj("event", ev.event, "data", data), true, nil
		}
		if s.eof {
			return nil, false, nil
		}
		select {
		case rr := <-s.cr.ch:
			if rr.err == nil {
				s.queue = s.parser.push(rr.b)
				continue
			}
			if rr.err == io.EOF {
				s.queue = s.parser.end()
				s.eof = true
				continue
			}
			if s.c.ctx.Err() != nil {
				return nil, false, nil
			}
			return nil, false, newErr(s.c.readError(rr.err))
		case <-s.c.ctx.Done():
			return nil, false, nil
		case <-timer.C:
			return nil, false, stalledError(chunkTimeout)
		}
	}
}
