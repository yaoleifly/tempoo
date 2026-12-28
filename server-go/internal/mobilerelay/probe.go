package mobilerelay

// POST /api/mobile-relay/probe: Remote Access → Advanced → Check connection
// (Discord: EC). A self-hosted relay that feels slow can be slow in three
// places, and the probe times each one:
//
//   - relay: GET <relay>/healthz on a fresh connection, split into DNS,
//     TCP connect, TLS and first byte, with the version the relay reports
//     (alma-relay answers {ok, edition, version, protocol});
//   - tunnel: the desktop's open socket to the relay, a WebSocket ping's
//     round trip (the median of three);
//   - phone: whether a phone holds a tunnel right now, and when one last
//     sent anything through the relay.
//
// Then what the relay can do (relaycaps.go): push, whether it can deliver
// notifications, and turn, whether it hands out TURN servers.
//
// Every hop answers on its own: one that fails carries "error" and the
// others still report.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ProbePath is the route.
const ProbePath = "/api/mobile-relay/probe"

const (
	probeHealthzTimeout = 10 * time.Second
	probePingTimeout    = 3 * time.Second
	probePings          = 3
)

var errNotConnected = errors.New("not connected")

// PingRTT is one WebSocket ping's round trip on the open relay socket.
func (c *Client) PingRTT(ctx context.Context) (time.Duration, error) {
	c.mu.Lock()
	rc := c.conn
	c.mu.Unlock()
	if rc == nil || !rc.open.Load() {
		return 0, errNotConnected
	}
	t0 := time.Now()
	if err := rc.ws.Ping(ctx); err != nil {
		return 0, err
	}
	return time.Since(t0), nil
}

// PingRTT is the main client's (errNotConnected without one).
func (rt *Runtime) PingRTT(ctx context.Context) (time.Duration, error) {
	rt.mu.Lock()
	c := rt.main
	rt.mu.Unlock()
	if c == nil {
		return 0, errNotConnected
	}
	return c.PingRTT(ctx)
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// healthzURL is the relay's /healthz.
func healthzURL(serverURL string) (string, error) { return relayEndpoint(serverURL, "/healthz") }

// relayEndpoint is path on the stored relay address (which may be ws(s)://
// or carry a path of its own).
func relayEndpoint(serverURL, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Host == "" {
		return "", errors.New("invalid relay address")
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		return "", errors.New("invalid relay address")
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

// probeHealthz times one GET /healthz on a connection of its own.
func probeHealthz(ctx context.Context, hc *http.Client, serverURL string) *jsonx.Object {
	out := jsonx.NewObject()
	target, err := healthzURL(serverURL)
	if err != nil {
		out.Set("error", err.Error())
		return out
	}
	out.Set("host", mustHost(target))
	if hc == nil {
		hc = http.DefaultClient
	}
	// A fresh connection, so DNS, connect and TLS are measured, not skipped
	// by a pooled one.
	fresh := *hc
	if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
		t := tr.Clone()
		t.DisableKeepAlives = true
		fresh.Transport = t
	} else if hc.Transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.DisableKeepAlives = true
		fresh.Transport = t
	}
	ctx, cancel := context.WithTimeout(ctx, probeHealthzTimeout)
	defer cancel()
	var dnsStart, dnsDone, connStart, connDone, tlsStart, tlsDone, firstByte time.Time
	trace := &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { dnsStart = time.Now() },
		DNSDone:              func(httptrace.DNSDoneInfo) { dnsDone = time.Now() },
		ConnectStart:         func(_, _ string) { connStart = time.Now() },
		ConnectDone:          func(_, _ string, _ error) { connDone = time.Now() },
		TLSHandshakeStart:    func() { tlsStart = time.Now() },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { tlsDone = time.Now() },
		GotFirstResponseByte: func() { firstByte = time.Now() },
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, target, nil)
	if err != nil {
		out.Set("error", err.Error())
		return out
	}
	t0 := time.Now()
	res, err := fresh.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("no answer in 10s")
		}
		out.Set("error", err.Error())
		return out
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	_ = res.Body.Close()
	total := time.Since(t0)
	span := func(key string, a, b time.Time) {
		if !a.IsZero() && !b.IsZero() && !b.Before(a) {
			out.Set(key, ms(b.Sub(a)))
		}
	}
	span("dnsMs", dnsStart, dnsDone)
	span("connectMs", connStart, connDone)
	span("tlsMs", tlsStart, tlsDone)
	// First byte: from the request leaving (after TLS, or connect without
	// it) to the answer — the relay's own time plus one round trip.
	sent := tlsDone
	if sent.IsZero() {
		sent = connDone
	}
	if sent.IsZero() {
		sent = t0
	}
	span("firstByteMs", sent, firstByte)
	out.Set("totalMs", ms(total))
	out.Set("status", float64(res.StatusCode))
	if res.StatusCode != http.StatusOK {
		out.Set("error", "HTTP "+res.Status)
		return out
	}
	var h struct {
		OK       bool   `json:"ok"`
		Edition  string `json:"edition"`
		Version  string `json:"version"`
		Protocol any    `json:"protocol"`
	}
	if json.Unmarshal(body, &h) != nil || !h.OK {
		out.Set("error", "not an Alma relay (/healthz)")
		return out
	}
	out.Set("ok", true)
	if h.Version != "" {
		out.Set("version", h.Version)
	}
	if h.Edition != "" {
		out.Set("edition", h.Edition)
	}
	return out
}

func mustHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}

// probeTunnel is the median of a few pings on the relay socket.
func probeTunnel(ctx context.Context, rt *Runtime) *jsonx.Object {
	out := jsonx.NewObject()
	st := rt.Status()
	out.Set("state", st.State)
	out.Set("connectedAt", msOrNil(st.ConnectedAt))
	if st.State != "connected" {
		if st.LastError != nil {
			out.Set("error", *st.LastError)
		}
		return out
	}
	var rtts []time.Duration
	for range probePings {
		pctx, cancel := context.WithTimeout(ctx, probePingTimeout)
		d, err := rt.PingRTT(pctx)
		cancel()
		if err != nil {
			if pctx.Err() != nil {
				err = errors.New("the relay did not answer a ping in 3s")
			}
			out.Set("error", err.Error())
			return out
		}
		rtts = append(rtts, d)
	}
	slices.Sort(rtts)
	out.Set("rttMs", ms(rtts[len(rtts)/2]))
	return out
}

func (s *Service) probe(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Settings == nil {
		return httpx.ErrDefer
	}
	stored, err := s.Settings.Stored(r.Context())
	if err != nil {
		return httpx.ErrDefer
	}
	c, ok := readConfig(stored)
	if !ok {
		return httpx.ErrDefer
	}
	if !c.enabled || c.serverURL == "" {
		e := jsonx.NewObject()
		e.Set("error", "Remote Access is off")
		httpx.JSON(w, r, 400, e)
		return nil
	}
	var hc *http.Client
	if s.Relay != nil && s.Relay.cfg.RelayHTTP != nil {
		hc = s.Relay.cfg.RelayHTTP()
	}
	ctx := r.Context()
	type hop struct {
		key string
		val *jsonx.Object
	}
	hops := []func() hop{
		func() hop { return hop{"relay", probeHealthz(ctx, hc, c.serverURL)} },
		func() hop { return hop{"turn", probeTurn(ctx, hc, c.serverURL, c.registrationKey)} },
	}
	if s.Relay != nil {
		hops = append(hops,
			func() hop { return hop{"tunnel", probeTunnel(ctx, s.Relay)} },
			func() hop { return hop{"push", probePush(ctx, s.Relay)} })
	}
	done := make(chan hop, len(hops))
	for _, run := range hops {
		go func() { done <- run() }()
	}
	out := jsonx.NewObject()
	for range hops {
		h := <-done
		if h.val != nil {
			out.Set(h.key, h.val)
		}
	}
	var live *jsonx.Object
	if l, err := s.live(r, false); err == nil {
		live = l
	}
	phone := jsonx.NewObject()
	var last float64
	if s.Relay != nil {
		st := s.Relay.Status()
		phone.Set("activeTunnels", float64(st.ActiveTunnels))
		if st.LastPhoneActivityAt != nil {
			last = float64(*st.LastPhoneActivityAt)
		}
	}
	if live != nil {
		if !out.Has("tunnel") {
			// Node owns the relay: no ping, its state only.
			t := jsonx.NewObject()
			t.Set("state", live.Val("state"))
			t.Set("connectedAt", live.Val("connectedAt"))
			if e, ok := live.Val("lastError").(string); ok && e != "" {
				t.Set("error", e)
			}
			out.Set("tunnel", t)
		}
		if ph, ok := live.Val("phones").(*jsonx.Object); ok {
			if now, ok := ph.Val("connectedNow").(bool); ok {
				phone.Set("connectedNow", now)
			}
			if seen, ok := ph.Val("lastSeenAt").(float64); ok && seen > last {
				last = seen
			}
		}
	}
	if last > 0 {
		phone.Set("lastActivityAt", last)
	}
	out.Set("phone", phone)
	out.Set("checkedAt", float64(s.clock().UnixMilli()))
	httpx.JSON(w, r, 200, out)
	return nil
}
