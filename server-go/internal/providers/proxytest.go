package providers

// POST /api/settings/test-proxy (B58): server.ts testProxy →
// network.ts testProxyConnection. The proxy from the body (not the
// stored one) carries a bare fetch of the test URL, then the country
// lookup of the IP it answered; both share one abortable timer. The
// "system" type resolves each request's proxy through
// Service.ResolveSystemProxy (G359c: the OS settings read in Go), as Node
// runs it through getSystemProxyDispatcher; with none set it stays in Node.

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// ProxyTestGroup is the route's kill-switch name (the settings routes).
const ProxyTestGroup = "settings"

const defaultProxyTestURL = "https://icanhazip.com"

// countryLookupBase is where the IP's country comes from (tests swap it).
var countryLookupBase = "https://api.country.is/"

// RegisterProxyTest adds POST /api/settings/test-proxy.
func (s *Service) RegisterProxyTest(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/settings/test-proxy", ProxyTestGroup, true, s.TestProxy)
}

// A host new URL() takes as is in `http://host:port` (ProxyAgent parses
// it; a host it rejects or rewrites goes to Node).
var plainProxyHost = lazyre.New(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

func proxyHostOK(h string) bool {
	if plainProxyHost.MatchString(h) {
		last := h[strings.LastIndexByte(h, '.')+1:]
		if last == "" || allDigits(last) || strings.HasPrefix(last, "0x") {
			// WHATWG parses it as IPv4: fine only when already canonical.
			ip := net.ParseIP(h)
			return ip != nil && ip.To4() != nil && ip.String() == h
		}
		return true
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		ip := net.ParseIP(h[1 : len(h)-1])
		return ip != nil && ip.To4() == nil && ip.String() == h[1:len(h)-1]
	}
	return false
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// setTimeout's delay: not in [1, TIMEOUT_MAX] → 1ms.
func jsTimerDelay(v float64) time.Duration {
	if !(v >= 1 && v <= 2147483647) {
		v = 1
	}
	return time.Duration(math.Trunc(v)) * time.Millisecond
}

func (s *Service) TestProxy(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return errDefer
	}
	answer := func(o *jsonx.Object) error {
		httpx.JSON(w, r, http.StatusOK, o)
		return nil
	}
	fail := func(msg string) error {
		o := jsonx.NewObject()
		o.Set("ok", false)
		o.Set("error", msg)
		return answer(o)
	}
	p := normalizeProxy(in.Val("proxy"))
	if !p.Enabled {
		return fail("Proxy disabled")
	}
	if p.Type != "system" && p.Host == "" {
		return fail("Proxy host/port required")
	}
	if (p.Type == "system" && s.ResolveSystemProxy == nil) || (p.Type != "system" && p.Port < 0) {
		return errDefer
	}
	if p.Type != "system" && p.Type != "socks5" && !proxyHostOK(strings.ToLower(p.Host)) {
		return errDefer // new URL() would throw (a 500) or rewrite the host
	}
	testURL := defaultProxyTestURL
	if v, present := in.Get("url"); present {
		str, isStr := v.(string)
		if !isStr {
			return errDefer
		}
		testURL = str
	}
	u, ok := parseFetchURL(testURL)
	if !ok || (u.Scheme != "http" && u.Scheme != "https") {
		return errDefer
	}
	delay := 8 * time.Second
	if v, present := in.Get("timeoutMs"); present {
		switch n := v.(type) {
		case nil:
			delay = jsTimerDelay(0)
		case float64:
			delay = jsTimerDelay(n)
		default:
			return errDefer
		}
	}

	key := transportKey{proxy: p}
	preferIPv4 := false
	if s.DB != nil && s.DB() != nil {
		ns := loadNetSettings(r.Context(), s.DB())
		key.ca = resolveCaCertPath(ns.CACertPath)
		if customCAPool(key.ca) == nil {
			key.ca = ""
		}
		preferIPv4 = ns.PreferIPv4
	}
	// A fresh dispatcher, closed after: undici opens a new tunnel for a
	// redirect (the 3xx body is still unread), so no connection is reused.
	var tr http.RoundTripper
	if p.Type == "system" {
		st := &systemProbe{resolve: s.ResolveSystemProxy, ca: key.ca, ipv4: preferIPv4}
		defer st.close()
		tr = st
	} else {
		t := newTransport(key)
		t.DisableKeepAlives = true
		defer t.CloseIdleConnections()
		tr = t
	}
	client := &http.Client{Transport: tr, CheckRedirect: checkRedirect}

	ctx, cancel := context.WithCancelCause(context.WithoutCancel(r.Context()))
	defer cancel(nil)
	errTimeout := errors.New("Proxy test timeout")
	timer := time.AfterFunc(delay, func() { cancel(errTimeout) })
	defer timer.Stop()
	h, _ := buildHeaders(nil, "")
	get := func(raw string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		req.Header = h.Clone()
		return client.Do(req)
	}

	started := time.Now()
	resp, err := get(u.String())
	if err != nil {
		if context.Cause(ctx) == errTimeout {
			return fail("Proxy test timeout")
		}
		return fail("fetch failed")
	}
	latency := time.Since(started).Milliseconds()
	o := jsonx.NewObject()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		resp.Body.Close()
		o.Set("ok", false)
		o.Set("status", resp.StatusCode)
		o.Set("latencyMs", latency)
		o.Set("error", "HTTP "+itoa(resp.StatusCode))
		return answer(o)
	}
	var ip any // undefined when the body read fails
	if data, err := readBody(resp); err == nil {
		ip = jsonx.TrimJS((&fetchResult{Body: data}).text())
	}
	resp.Body.Close()
	var country any = jsUndefined{}
	if str, _ := ip.(string); str != "" {
		if cr, err := get(countryLookupBase + encodeURIComponent(str)); err == nil {
			if cr.StatusCode >= 200 && cr.StatusCode <= 299 {
				if data, err := readBody(cr); err == nil {
					if v, ok := (&fetchResult{Body: data}).json(); ok && v != nil {
						if co, isObj := jsonx.AsObject(v); isObj {
							if c, has := co.Get("country"); has {
								country = c
							}
						}
					}
				}
			}
			cr.Body.Close()
		}
	}
	var flag any
	switch c := country.(type) {
	case string:
		if units := utf16.Encode([]rune(c)); len(units) == 2 {
			var sb strings.Builder
			for _, u := range utf16.Encode([]rune(jsUpper(c))) {
				sb.WriteRune(rune(0x1f1e6 - 65 + int(u)))
			}
			flag = sb.String()
		}
	case []any:
		if len(c) == 2 {
			return fail("countryCode.toUpperCase is not a function")
		}
	case *jsonx.Object:
		if n, isNum := c.Val("length").(float64); isNum && n == 2 {
			return fail("countryCode.toUpperCase is not a function")
		}
	}
	o.Set("ok", true)
	o.Set("status", resp.StatusCode)
	o.Set("latencyMs", latency)
	if ip != nil {
		o.Set("ip", ip)
	}
	if _, undef := country.(jsUndefined); !undef {
		o.Set("countryCode", country)
	}
	if flag != nil {
		o.Set("countryFlag", flag)
	}
	return answer(o)
}

type jsUndefined struct{}

// jsUpper is String.prototype.toUpperCase for the cases a two-unit
// country string meets (ASCII exactly; others through Go's mapping).
func jsUpper(s string) string {
	s = strings.ReplaceAll(s, "ß", "SS")
	return strings.ToUpper(s)
}

func itoa(n int) string { return jsonx.MarshalString(n) }

// encodeURIComponent for a well-formed string.
func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// systemProbe is getSystemProxyDispatcher for one proxy test: each
// request goes through the proxy resolved for its origin, or direct (the
// IPv4 pin and the custom CA kept) when there is none or the lookup fails.
type systemProbe struct {
	resolve func(ctx context.Context, target string) (string, error)
	ca      string
	ipv4    bool
	mu      sync.Mutex
	m       map[transportKey]*http.Transport
}

func (st *systemProbe) RoundTrip(req *http.Request) (*http.Response, error) {
	key := transportKey{ca: st.ca}
	if !isLoopbackHost(req.URL.Hostname()) {
		key.proxy = LLMFetchOptions{ResolveSystemProxy: st.resolve}.systemProxy(req)
	}
	if !key.proxy.Enabled {
		key.ipv4 = st.ipv4
	}
	st.mu.Lock()
	if st.m == nil {
		st.m = map[transportKey]*http.Transport{}
	}
	t := st.m[key]
	if t == nil {
		t = newTransport(key)
		t.DisableKeepAlives = true
		st.m[key] = t
	}
	st.mu.Unlock()
	return t.RoundTrip(req)
}

func (st *systemProbe) close() {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, t := range st.m {
		t.CloseIdleConnections()
	}
}
