package raftbridge

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The Raft Agent API as @botiverse/raft-sdk speaks it (createRaftAgent):
// the context read, the inbox, the v2 send and the wake-hint stream, with
// the SDK's headers, error sentences and retries.

const (
	// DefaultServerURL is RAFT_DEFAULT_SERVER_URL.
	DefaultServerURL = "https://api.raft.build"
	wakeStreamPath   = "/internal/agent-api/wake-hints/stream"
	capabilities     = "manual-context-v1,message-resolve-body-pages@1"
)

// requireServerURL is the SDK's requireServerUrl.
func requireServerURL(v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", errors.New("Raft Server URL is required")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("Raft Server URL must be an absolute HTTP(S) URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("Raft Server URL must use HTTP or HTTPS")
	}
	if u.User != nil {
		return "", errors.New("Raft Server URL must not contain credentials")
	}
	return strings.TrimRight(s, "/"), nil
}

// requireCredential is the SDK's requireAgentCredential.
func requireCredential(v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", errors.New("Raft Agent credential is required")
	}
	if !strings.HasPrefix(s, "sk_agent_") || len(s) == len("sk_agent_") {
		return "", errors.New("Raft Agent credential must be a long-lived External Agent credential")
	}
	return s, nil
}

type client struct {
	base string
	cred string
	http *http.Client
}

// opError is the SDK's failure outcome error.
type opError struct {
	code    string
	message string
	status  int
}

func (e *opError) Error() string { return e.message }

var defaultMessages = map[string]string{
	"TRANSPORT_ERROR":           "The request did not reach the Raft Server.",
	"HTTP_ERROR":                "The Raft Server rejected the request.",
	"NOT_FOUND":                 "The target or message does not exist or is not visible to this agent.",
	"CONFLICT":                  "The Raft Server refused the operation because of the current state.",
	"UNAVAILABLE":               "The Raft Server could not serve this operation right now.",
	"CAPABILITY_NOT_AUTHORIZED": "This credential does not carry the capability this operation needs.",
	"SCOPE_DENIED":              "This agent's scope set does not allow this operation.",
	"IDEMPOTENCY_KEY_REUSED":    "This idempotency key was already used for a different request.",
	"INVALID_RESPONSE":          "The Raft Server response did not match the Agent API contract.",
}

func newOpError(code string, status int) *opError {
	return &opError{code: code, message: defaultMessages[code], status: status}
}

var (
	reServerCode = lazyre.New(`^[a-z0-9_]{1,64}$`)
	reScope      = lazyre.New(`^[A-Za-z0-9_.:-]{1,64}$`)
	reTrailPunct = lazyre.New(`[.:;!]+$`)
)

// refusalSentence is the SDK's refusalSentence: a 4xx body's own one-line
// error, else "".
func refusalSentence(body *jsonx.Object) string {
	raw, ok := field(body, "error").(string)
	if !ok {
		return ""
	}
	s := jsonx.TrimJS(raw)
	if strings.ContainsAny(s, "\r\n") || len(utf16.Encode([]rune(s))) > 500 || !strings.ContainsFunc(s, jsonx.IsJSSpace) {
		return ""
	}
	return s
}

// scopeDeniedSentence is the SDK's scopeDeniedSentence.
func scopeDeniedSentence(status int, body *jsonx.Object) string {
	if status != 403 || body == nil {
		return ""
	}
	scope, ok := body.Val("requiredScope").(string)
	if !ok || strings.TrimSpace(scope) == "" {
		return ""
	}
	said := refusalSentence(body)
	if said == "" {
		said = "missing required scope"
	}
	said = reTrailPunct.ReplaceAllString(said, "")
	sc := strings.TrimSpace(scope)
	if reScope.MatchString(sc) && !strings.Contains(said, sc) {
		return said + ": `" + sc + "`"
	}
	return said
}

// httpError is opErrorFromClientError for an HTTP refusal.
func httpError(status int, raw []byte) *opError {
	var body *jsonx.Object
	if v, err := jsonx.Parse(raw); err == nil {
		body, _ = jsonx.AsObject(v)
	}
	serverCode := ""
	if c, ok := field(body, "code").(string); ok && reServerCode.MatchString(strings.ToLower(c)) {
		serverCode = strings.ToLower(c)
	}
	code := "HTTP_ERROR"
	switch {
	case serverCode == "idempotency_key_reused":
		code = "IDEMPOTENCY_KEY_REUSED"
	case serverCode == "capability_not_authorized":
		code = "CAPABILITY_NOT_AUTHORIZED"
	case status == 403 && body != nil && jsonx.Truthy(body.Val("requiredScope")):
		code = "SCOPE_DENIED"
	case status == 404:
		code = "NOT_FOUND"
	case status == 409:
		code = "CONFLICT"
	case status >= 500:
		code = "UNAVAILABLE"
	}
	e := newOpError(code, status)
	if status >= 400 && status < 500 {
		if s := scopeDeniedSentence(status, body); s != "" {
			e.message = s
		} else if s := refusalSentence(body); s != "" {
			e.message = s
		}
	}
	return e
}

func (c *client) headers(h http.Header) {
	h.Set("Authorization", "Bearer "+c.cred)
	h.Set("X-Raft-Client", "sdk")
	h.Set("X-Raft-Client-Capabilities", capabilities)
}

// noRedirect keeps a redirect a refusal (the SDK fetches with redirect
// "manual").
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *client) httpClient() *http.Client {
	h := *c.http
	h.CheckRedirect = noRedirect
	return &h
}

// do is one request; err is a transport failure.
func (c *client) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	rctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, method, c.base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	c.headers(req.Header)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// whoami is identity.whoami: the agent's and its server's names.
func (c *client) whoami(ctx context.Context) (agent, server string, e *opError) {
	status, data, err := c.do(ctx, http.MethodGet, "/internal/agent-api/context", nil)
	if err != nil {
		return "", "", &opError{code: "TRANSPORT_ERROR", message: "Agent context transport failed."}
	}
	if status < 200 || status > 299 {
		return "", "", &opError{code: "HTTP_ERROR", message: "Agent context returned an HTTP error.", status: status}
	}
	bad := &opError{code: "INVALID_RESPONSE", message: "Agent context response did not match the SDK contract.", status: status}
	v, err := jsonx.Parse(data)
	if err != nil {
		return "", "", bad
	}
	o, _ := jsonx.AsObject(v)
	if !contextShape(o) {
		return "", "", bad
	}
	ag, _ := jsonx.AsObject(o.Val("agent"))
	sv, _ := jsonx.AsObject(o.Val("server"))
	return ag.Val("name").(string), sv.Val("name").(string), nil
}

func isStr(o *jsonx.Object, k string) bool { _, ok := o.Val(k).(string); return ok }

func isNullableStr(o *jsonx.Object, k string) bool {
	v, has := o.Get(k)
	if !has {
		return false
	}
	_, ok := v.(string)
	return ok || v == nil
}

// contextShape is the SDK's context projection schema (its required part).
func contextShape(o *jsonx.Object) bool {
	if o == nil {
		return false
	}
	ag, _ := jsonx.AsObject(o.Val("agent"))
	sv, _ := jsonx.AsObject(o.Val("server"))
	cr, _ := jsonx.AsObject(o.Val("credential"))
	if ag == nil || sv == nil || cr == nil {
		return false
	}
	if !isStr(ag, "id") || !isStr(ag, "name") || !isNullableStr(ag, "displayName") || !isNullableStr(ag, "description") || !isStr(ag, "runtime") {
		return false
	}
	if _, ok := ag.Val("external").(bool); !ok {
		return false
	}
	if !isStr(sv, "id") || !isStr(sv, "slug") || !isStr(sv, "name") {
		return false
	}
	caps, ok := cr.Val("capabilities").([]any)
	if !ok {
		return false
	}
	for _, c := range caps {
		if _, ok := c.(string); !ok {
			return false
		}
	}
	p, has := o.Get("prompt")
	if !has {
		return false
	}
	if p != nil {
		po, _ := jsonx.AsObject(p)
		if po == nil || !isStr(po, "text") {
			return false
		}
	}
	return true
}

// batch is a checked inbox page.
type batch struct {
	messages []*message
	cursor   *float64 // last_seen_seq
	ackMode  string
	hasMore  bool
}

// events is the inbox check's GET (one attempt, as the SDK's inbox client).
func (c *client) events(ctx context.Context, since string, limit int) (*batch, *opError) {
	path := "/internal/agent-api/events?since=" + url.QueryEscape(since) + "&limit=" + strconv.Itoa(limit) + "&ack=cursor"
	status, data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, newOpError("TRANSPORT_ERROR", 0)
	}
	if status < 200 || status > 299 {
		return nil, httpError(status, data)
	}
	v, err := jsonx.Parse(data)
	o, _ := jsonx.AsObject(v)
	if err != nil || o == nil {
		return nil, newOpError("INVALID_RESPONSE", status)
	}
	evs, ok := o.Val("events").([]any)
	more, okMore := o.Val("has_more").(bool)
	_, hasMsgID := o.Get("last_seen_msgId")
	seqV, hasSeq := o.Get("last_seen_seq")
	_, hasReply := o.Get("reply_target")
	if !ok || !okMore || !hasMsgID || !hasSeq || !hasReply {
		return nil, newOpError("INVALID_RESPONSE", status)
	}
	b := &batch{hasMore: more, ackMode: "immediate"}
	if m, ok := o.Val("ack_mode").(string); ok {
		b.ackMode = m
	}
	if n, ok := seqV.(float64); ok {
		b.cursor = &n
	}
	for _, e := range evs {
		if m := project(e); m != nil {
			b.messages = append(b.messages, m)
		}
	}
	sortBySeq(b.messages)
	return b, nil
}

// held is a v2 send the Server held (unreadMessagesInterrupt, the part the
// frontier reads).
type held struct {
	idempotencyKey  string
	seenUpToSeq     *float64
	withheld        bool
	contextComplete bool
}

// sendV2 is messages.send's POST: nil held when sent. Transport failures
// retry, three attempts in all (SEND_TRANSPORT_ATTEMPTS).
func (c *client) sendV2(ctx context.Context, target string, body []byte, key string) (*held, *opError) {
	var status int
	var data []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		status, data, err = c.do(ctx, http.MethodPost, "/internal/agent-api/v2/send", body)
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		return nil, newOpError("TRANSPORT_ERROR", 0)
	}
	if status < 200 || status > 299 {
		return nil, httpError(status, data)
	}
	v, perr := jsonx.Parse(data)
	o, _ := jsonx.AsObject(v)
	if perr != nil || o == nil {
		return nil, newOpError("INVALID_RESPONSE", status)
	}
	switch o.Val("state") {
	case "held":
		h := &held{idempotencyKey: key}
		withheld := o.Val("freshnessContextMode") == "withheld"
		h.withheld = withheld
		if n, ok := o.Val("seenUpToSeq").(float64); ok {
			h.seenUpToSeq = &n
		}
		var newCount, omitted float64
		heldMsgs, _ := o.Val("heldMessages").([]any)
		shown := len(projectIn(heldMsgs, target))
		if withheld {
			shown = 0
		}
		if n, ok := o.Val("newMessageCount").(float64); ok {
			newCount = n
		} else {
			newCount = float64(shown)
		}
		if n, ok := o.Val("omittedMessageCount").(float64); ok && !withheld {
			omitted = n
		}
		h.contextComplete = !withheld && float64(shown)+omitted >= newCount
		return h, nil
	case "sent":
		if o.Val("ok") == true {
			if _, ok := o.Val("messageId").(string); ok {
				return nil, nil
			}
		}
	}
	return nil, newOpError("INVALID_RESPONSE", status)
}

// wakeError is RaftWakeStreamError: the stream will not come back.
type wakeError struct{ code, message string }

func (e *wakeError) Error() string { return e.message }

// wakeStream is wake.stream(): it calls wake for each new wake hint until
// ctx ends (nil) or the Server refuses the stream for good (*wakeError).
// Lost connections come back after 1 s doubling to 30 s, at least a
// Retry-After (at most 5 min); 75 s with no data is a lost connection.
func (c *client) wakeStream(ctx context.Context, wake func(), sleep func(context.Context, time.Duration)) error {
	const idleTimeout = 75 * time.Second
	var lastSeq *float64
	seen := map[string]bool{}
	var order []string
	attempt := 0
	for ctx.Err() == nil {
		retryAfter := time.Duration(0)
		err := func() error {
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			idle := time.AfterFunc(idleTimeout, cancel)
			defer idle.Stop()
			u := c.base + wakeStreamPath
			req, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
			if err != nil {
				return nil
			}
			c.headers(req.Header)
			req.Header.Set("Accept", "text/event-stream")
			if lastSeq != nil {
				since := jsonx.FormatNumber(*lastSeq)
				req.URL.RawQuery = "since=" + url.QueryEscape(since)
				req.Header.Set("Last-Event-Id", since)
			}
			resp, err := c.httpClient().Do(req)
			if err != nil {
				return nil
			}
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
					return nil
				}
				attempt = 0
				var p sseParser
				rd := bufio.NewReader(resp.Body)
				buf := make([]byte, 32<<10)
				for {
					n, rerr := rd.Read(buf)
					if n > 0 {
						idle.Reset(idleTimeout)
						for _, ev := range p.push(string(buf[:n])) {
							switch ev.event {
							case "credential-revoked":
								return &wakeError{"credential_revoked", "Raft closed the wake stream: this credential was revoked or the agent was deleted."}
							case "credential-expired":
								return &wakeError{"credential_expired", "Raft closed the wake stream: this credential expired. Renew it, then open a new stream."}
							case "wake-hint":
							default:
								continue
							}
							id, seq, ok := parseWakeHint(ev.data)
							if !ok || seen[id] {
								continue
							}
							seen[id] = true
							order = append(order, id)
							if len(order) > 1000 {
								delete(seen, order[0])
								order = order[1:]
							}
							if seq != nil && (lastSeq == nil || *seq > *lastSeq) {
								lastSeq = seq
							}
							wake()
						}
					}
					if rerr != nil {
						return nil
					}
				}
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			var body *jsonx.Object
			if v, err := jsonx.Parse(raw); err == nil {
				body, _ = jsonx.AsObject(v)
			}
			said := refusalSentence(body)
			if said == "" {
				said = jsonx.TrimJS(str(field(body, "message")))
			}
			st := resp.StatusCode
			switch {
			case st == 401 || st == 403:
				code := "credential_revoked"
				if str(field(body, "code")) == "agent_credential_expired" {
					code = "credential_expired"
				}
				if said == "" {
					said = "Raft refused the wake stream (HTTP " + strconv.Itoa(st) + "): the credential is not valid for this agent."
				}
				return &wakeError{code, said}
			case st == 404 || st == 405 || (st >= 300 && st < 400):
				return &wakeError{"stream_unavailable", "This Raft Server has no wake stream (HTTP " + strconv.Itoa(st) + "). Register a webhook with wake.webhook.register, or poll inbox.list()."}
			case st >= 400 && st < 500 && st != 408 && st != 429:
				if said == "" {
					said = "Raft refused the wake stream request (HTTP " + strconv.Itoa(st) + ")."
				}
				return &wakeError{"invalid_request", said}
			}
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
			return nil
		}()
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		attempt++
		backoff := time.Second << min(attempt-1, 20)
		if backoff > 30*time.Second || backoff <= 0 {
			backoff = 30 * time.Second
		}
		if retryAfter > 5*time.Minute {
			retryAfter = 5 * time.Minute
		}
		sleep(ctx, max(backoff, retryAfter))
	}
	return nil
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
		return time.Duration(n * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// parseWakeHint is the SDK's parseWakeHint: the hint's event id and seq.
func parseWakeHint(data string) (string, *float64, bool) {
	v, err := jsonx.Parse([]byte(data))
	if err != nil {
		return "", nil, false
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return "", nil, false
	}
	ch := str(field(o, "channel_id", "channelId"))
	if ch == "" {
		return "", nil, false
	}
	var seq *float64
	if n, ok := o.Val("seq").(float64); ok && n == float64(int64(n)) {
		seq = &n
	}
	msgID := str(field(o, "message_id", "messageId"))
	id := str(field(o, "event_id", "eventId"))
	if id == "" {
		switch {
		case msgID != "":
			id = "wake-hint:" + msgID
		case seq != nil:
			id = "wake-hint:seq-" + jsonx.FormatNumber(*seq)
		default:
			id = "wake-hint:" + ch
		}
	}
	return id, seq, true
}

type sseEvent struct{ event, data, id string }

// sseParser is the SDK's SseParser.
type sseParser struct {
	buf   string
	event string
	data  []string
	has   bool
	id    string
}

func (p *sseParser) push(chunk string) []sseEvent {
	p.buf += chunk
	var out []sseEvent
	for {
		i := strings.IndexAny(p.buf, "\r\n")
		if i < 0 {
			return out
		}
		line := p.buf[:i]
		rest := p.buf[i+1:]
		if p.buf[i] == '\r' {
			if rest == "" {
				// A CR at the end of a chunk may be half of CRLF.
				return out
			}
			if rest[0] == '\n' {
				rest = rest[1:]
			}
		}
		p.buf = rest
		if line == "" {
			if p.has {
				ev := p.event
				if ev == "" {
					ev = "message"
				}
				out = append(out, sseEvent{event: ev, data: strings.Join(p.data, "\n"), id: p.id})
			}
			p.event, p.data, p.has = "", nil, false
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		name, value := line, ""
		if j := strings.IndexByte(line, ':'); j >= 0 {
			name, value = line[:j], strings.TrimPrefix(line[j+1:], " ")
		}
		switch name {
		case "event":
			p.event = value
		case "data":
			p.data = append(p.data, value)
			p.has = true
		case "id":
			p.id = value
		}
	}
}
