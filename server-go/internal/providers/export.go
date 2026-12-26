package providers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The network helpers other groups use: networkFetch for a whole-body GET,
// and the transport undici's global dispatcher routes a bare fetch through
// (GlobalProxyRoutingDispatcher).

// Header is one request header for NetFetch.
type Header = header

// FetchResult is a settled NetFetch response.
type FetchResult = fetchResult

// OK is response.ok.
func (r *fetchResult) OK() bool { return r.ok() }

// JSON is response.json(); ok=false is a SyntaxError.
func (r *fetchResult) JSON() (any, bool) { return r.json() }

// ErrUnportedFetch marks a NetFetch input the caller must defer to Node
// (a URL or header undici treats differently, a br body, the system proxy).
var ErrUnportedFetch = errors.New("netfetch: defer to Node")

// NetFetch is networkFetch(url, { headers }) with the stored network
// settings. A rejection Node reports comes back as an error whose message
// is Node's; inputs this port does not reproduce give ErrUnportedFetch.
func NetFetch(ctx context.Context, db func() *sql.DB, url string, headers []Header) (*FetchResult, error) {
	res, err := (&netFetcher{DB: db}).Fetch(ctx, url, headers)
	if errors.Is(err, errUnported) || errors.Is(err, errSystemProxy) {
		return nil, ErrUnportedFetch
	}
	return res, err
}

// NetFetchVia is NetFetch with network.proxy "system" resolved through
// resolve (G363), as Node's networkFetch asks Go for it (G359); nil
// leaves it to Node (ErrUnportedFetch), as NetFetch does.
func NetFetchVia(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), url string, headers []Header) (*FetchResult, error) {
	res, err := (&netFetcher{DB: db, ResolveSystemProxy: resolve}).Fetch(ctx, url, headers)
	if errors.Is(err, errUnported) || errors.Is(err, errSystemProxy) {
		return nil, ErrUnportedFetch
	}
	return res, err
}

// NetRequest is networkFetch(url, { method, headers, body }) for a caller
// that owns the request (B16's token refresh and account endpoints), so
// it cannot defer to Node: network.proxy "system" resolves through
// resolve (nil = direct). Inputs this port does not reproduce give
// ErrUnportedFetch. The result carries the response headers.
func NetRequest(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), method, url string, headers []Header, body []byte) (*FetchResult, error) {
	return netRequest(ctx, db, resolve, method, url, headers, body, false)
}

// NetRequestAbortable is NetRequest that ends when ctx does. NetRequest
// goes on without its caller, as Node's networkFetch without a signal.
func NetRequestAbortable(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), method, url string, headers []Header, body []byte) (*FetchResult, error) {
	return netRequest(ctx, db, resolve, method, url, headers, body, true)
}

func netRequest(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), method, url string, headers []Header, body []byte, abortable bool) (*FetchResult, error) {
	if resolve == nil {
		resolve = func(context.Context, string) (string, error) { return "", nil }
	}
	res, err := (&netFetcher{DB: db, ResolveSystemProxy: resolve, Cancelable: abortable}).Do(ctx, method, url, headers, body)
	if errors.Is(err, errUnported) || errors.Is(err, errSystemProxy) {
		return nil, ErrUnportedFetch
	}
	return res, err
}

// Text is response.text().
func (r *fetchResult) Text() string { return r.text() }

// GlobalTransport is a bare fetch() in Node's main process: loopback
// targets go direct, everything else through the proxy / IPv4 / CA setup
// of the stored network settings, read per request. The "system" proxy
// (Chromium's PAC lookup in Node) falls back to the proxy environment.
type GlobalTransport struct {
	DB func() *sql.DB
	// Proxy, when it names one (ParseProxy), stands in for the stored
	// network proxy: Settings → Web Search's own proxy (Discord: xinmm).
	Proxy string
}

var envTransport = func() *http.Transport {
	t := baseTransport()
	t.Proxy = http.ProxyFromEnvironment
	return t
}()

// RoundTrip routes one request.
func (g GlobalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	loopback := isLoopbackHost(req.URL.Hostname())
	s := defaultNetSettings()
	if !loopback && g.DB != nil {
		if db := g.DB(); db != nil {
			s = loadNetSettings(req.Context(), db)
		}
	}
	if p, ok := ParseProxy(g.Proxy); ok && !loopback {
		s.Proxy = p.p
	}
	if !loopback {
		s.bypassProxy(req.URL)
	}
	tr, err := transportFor(s, loopback)
	if err != nil {
		return envTransport.RoundTrip(req)
	}
	return tr.RoundTrip(req)
}

// GlobalClient is an http.Client for bare fetch(): GlobalTransport with
// undici's redirect rules. It has no overall timeout (fetch has none).
func GlobalClient(db func() *sql.DB) *http.Client {
	return &http.Client{Transport: GlobalTransport{DB: db}, CheckRedirect: checkRedirect}
}

// AllRows is databaseService.getAllProviders() (stored rows, newest first),
// for GET /api/data/export.
func AllRows(ctx context.Context, db *sql.DB) ([]*jsonx.Object, error) {
	return allProviders(ctx, db)
}

// ReadBody reads a response whole as undici does, decoding gzip and
// deflate (br and other codings give ErrUnportedFetch).
func ReadBody(resp *http.Response) ([]byte, error) {
	data, err := readBody(resp)
	if errors.Is(err, errUnported) {
		return nil, ErrUnportedFetch
	}
	return data, err
}

// NetForward is networkFetch(url, { method, headers, body, signal }) for a
// request Node composed and hands to Go to send (B19's Telegram wire):
// ctx is the caller's signal, so cancelling it aborts the attempt and the
// retries (ctx.Err() is returned). network.proxy "system" and inputs this
// port does not reproduce give ErrUnportedFetch.
func NetForward(ctx context.Context, db func() *sql.DB, method, url string, headers []Header, body []byte) (*FetchResult, error) {
	return NetForwardVia(ctx, db, "", method, url, headers, body)
}

// NetForwardVia is NetForward through proxy (ParseProxy) in place of the
// stored network proxy; "" or one that does not parse is NetForward.
func NetForwardVia(ctx context.Context, db func() *sql.DB, proxy, method, url string, headers []Header, body []byte) (*FetchResult, error) {
	res, err := (&netFetcher{DB: db, Cancelable: true, Proxy: proxy}).Do(ctx, method, url, headers, body)
	if errors.Is(err, errUnported) || errors.Is(err, errSystemProxy) {
		return nil, ErrUnportedFetch
	}
	return res, err
}

// BareFetch is a bare fetch(url, { method, headers, body }) in Node's main
// process: one attempt through GlobalTransport (the proxy dispatcher), with
// undici's default headers and no timeout. ctx is the caller's signal. A
// network error is "fetch failed"; inputs undici treats differently give
// ErrUnportedFetch.
func BareFetch(ctx context.Context, db func() *sql.DB, method, rawURL string, headers []Header, body []byte) (*FetchResult, error) {
	u, ok := parseFetchURL(rawURL)
	if !ok {
		return nil, ErrUnportedFetch
	}
	h, err := buildHeaders(headers, "")
	if err != nil {
		return nil, ErrUnportedFetch
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, ErrUnportedFetch
	}
	req.Header = h
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	}
	resp, err := GlobalClient(db).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &fetchError{"fetch failed"}
	}
	defer resp.Body.Close()
	data, err := readBody(resp)
	if errors.Is(err, errUnported) {
		return nil, ErrUnportedFetch
	}
	if err != nil {
		return nil, &fetchError{"fetch failed"}
	}
	return &fetchResult{Status: resp.StatusCode, StatusText: statusText(resp.Status, resp.StatusCode), Header: resp.Header, Body: data}, nil
}

// IsFetchError reports a rejection Node reports with the error's message
// ("fetch failed", the header timeout).
func IsFetchError(err error) bool {
	var fe *fetchError
	return errors.As(err, &fe)
}

// SystemProxy reports whether a request to host would be routed by the
// "system" proxy (Chromium's PAC lookup in Node), which a caller that owns
// a long-lived connection (B20's Discord gateway) leaves to Node instead
// of GlobalTransport's proxy-environment fallback.
func SystemProxy(ctx context.Context, db func() *sql.DB, host string) bool {
	if isLoopbackHost(host) || db == nil {
		return false
	}
	d := db()
	if d == nil {
		return false
	}
	s := loadNetSettings(ctx, d)
	if shouldBypassProxyHost(host, s.Proxy.Bypass) {
		return false
	}
	_, err := transportFor(s, false)
	return errors.Is(err, errSystemProxy)
}

// ParseFetchURL is parseFetchURL for the other groups: an http(s) URL that
// WHATWG and Go read the same way, normalized as `new URL()` would be
// (lowercase host, default port dropped); ok=false when Go cannot vouch.
func ParseFetchURL(raw string) (*url.URL, bool) { return parseFetchURL(raw) }

// NetFetchJSON is a networkFetch GET of url whose ok answer is parsed as
// JSON, ctx aborting it and its retries (fetchJsonWithDeadline's shape):
// a non-2xx status, a rejection or a body that is not JSON is an error.
// network.proxy "system" resolves through resolve (nil = direct).
func NetFetchJSON(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), url string, headers [][2]string) (any, error) {
	res, err := netFetch(ctx, db, resolve, url, headers)
	if err != nil {
		return nil, err
	}
	if !res.ok() {
		return nil, fmt.Errorf("HTTP %d: %s", res.Status, res.StatusText)
	}
	v, ok := res.json()
	if !ok {
		return nil, errors.New("invalid JSON")
	}
	return v, nil
}

func netFetch(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), url string, headers [][2]string) (*fetchResult, error) {
	if resolve == nil {
		resolve = func(context.Context, string) (string, error) { return "", nil }
	}
	hs := make([]header, len(headers))
	for i, h := range headers {
		hs[i] = header{h[0], h[1]}
	}
	return (&netFetcher{DB: db, ResolveSystemProxy: resolve, Cancelable: true}).Fetch(ctx, url, hs)
}

// NetFetchIfChanged is NetFetchJSON's GET for an answer the caller has seen
// before: tag is the ETag it came with ("" on the first), and same means
// the server still holds that one. body is UTF-8 text, not yet parsed.
func NetFetchIfChanged(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), url, tag string) (body []byte, next string, same bool, err error) {
	var headers [][2]string
	if tag != "" {
		headers = [][2]string{{"If-None-Match", tag}}
	}
	res, err := netFetch(ctx, db, resolve, url, headers)
	if err != nil {
		return nil, "", false, err
	}
	if tag != "" && res.Status == http.StatusNotModified {
		return nil, tag, true, nil
	}
	if !res.ok() {
		return nil, "", false, fmt.Errorf("HTTP %d: %s", res.Status, res.StatusText)
	}
	body = bytes.TrimPrefix(res.Body, []byte("\xEF\xBB\xBF"))
	if !utf8.Valid(body) {
		body = []byte(res.text())
	}
	return body, res.Header.Get("ETag"), false, nil
}

// SystemGlobalTransport is GlobalTransport where network.proxy "system"
// goes through the proxy Chromium resolves for the origin (Resolve:
// nodebridge.Client.ResolveProxy; nil, an error or "" is direct), as Node's
// SystemProxyDispatcher does. G21b: the Discord bot Go owns (its REST
// requests and its gateway socket) would otherwise have no system proxy.
type SystemGlobalTransport struct {
	DB      func() *sql.DB
	Resolve func(ctx context.Context, target string) (string, error)
}

// RoundTrip routes one request.
func (g SystemGlobalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	loopback := isLoopbackHost(req.URL.Hostname())
	s := defaultNetSettings()
	if !loopback && g.DB != nil {
		if db := g.DB(); db != nil {
			s = loadNetSettings(req.Context(), db)
		}
	}
	if !loopback {
		s.bypassProxy(req.URL)
	}
	if !loopback && s.Proxy.Enabled && s.Proxy.Type == "system" {
		s.Proxy = LLMFetchOptions{ResolveSystemProxy: g.Resolve}.systemProxy(req)
	}
	tr, err := transportFor(s, loopback)
	if err != nil {
		return envTransport.RoundTrip(req)
	}
	return tr.RoundTrip(req)
}

// ChildProxyURL is Settings → Network's proxy as the HTTP(S)_PROXY value a
// process Alma starts is given, "" when it is off: its host and port with
// the sign-in, or for "system" what resolve answers for target (nil: none).
// A stdio MCP server inherited only HOME, PATH and the like, so npx and uvx
// fetched its package around the proxy (Discord: xinmm).
func ChildProxyURL(ctx context.Context, db func() *sql.DB, resolve func(ctx context.Context, target string) (string, error), target string) string {
	if db == nil {
		return ""
	}
	d := db()
	if d == nil {
		return ""
	}
	p := loadNetSettings(ctx, d).Proxy
	if !p.Enabled {
		return ""
	}
	if p.Type == "system" {
		if resolve == nil {
			return ""
		}
		u, err := resolve(ctx, target)
		if err != nil {
			return ""
		}
		return u
	}
	host := strings.TrimSpace(p.Host)
	if host == "" || p.Port <= 0 {
		return ""
	}
	u := url.URL{Scheme: p.Type, Host: net.JoinHostPort(host, strconv.Itoa(p.Port))}
	if p.Username != "" {
		u.User = url.UserPassword(p.Username, p.Password)
	}
	return u.String()
}

// ChildNoProxy is the NO_PROXY list given to child processes alongside
// ChildProxyURL: loopback, private LAN CIDRs, .local/.internal, any process
// NO_PROXY, and Settings → Network's network.proxy.bypass (Discord: yuancjun).
func ChildNoProxy(ctx context.Context, db func() *sql.DB) string {
	var custom string
	if db != nil {
		if d := db(); d != nil {
			custom = loadNetSettings(ctx, d).Proxy.Bypass
		}
	}
	return buildChildNoProxy(custom)
}
