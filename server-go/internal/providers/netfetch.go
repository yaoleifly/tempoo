package providers

// netfetch is the Go side of electron/network.ts networkFetch, the fetch
// every provider model listing goes through: the user's network settings
// (proxy, request timeout, retries, user agent, IPv4 preference, custom CA)
// applied the way Node applies them, on top of what undici's fetch does by
// itself (default request headers, gzip/deflate decoding, redirects).
//
// Known differences, all on paths that do not change what the routes answer
// for a working provider:
//   - TLS trusts the OS root store (plus the custom CA bundle) where Node
//     trusts its bundled Mozilla roots (plus the bundle).
//   - Accept-Encoding is "gzip, deflate" for https too (undici adds br); a
//     br-encoded answer defers to Node.
//   - The "system" proxy type is Chromium's PAC lookup in Node; Go defers
//     those requests to Node (errSystemProxy).

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// proxySettings is normalizeProxySettings' result.
type proxySettings struct {
	Enabled  bool
	Explicit bool   // true when `enabled` was explicitly set in settings JSON
	Type     string // http, https, socks5, system
	Host     string
	Port     int
	Username string
	Password string
	Bypass   string
}

// netSettings is normalizeNetworkSettings' result (the fields fetch uses).
type netSettings struct {
	Proxy      proxySettings
	TimeoutMs  float64
	Retries    float64
	UserAgent  string
	PreferIPv4 bool
	CACertPath string
	// LLMTimeoutMs is network.llmTimeout (normalizeLlmTimer: 0 = none,
	// else 10s–1h); RequestLog is network.requestLog.
	LLMTimeoutMs float64
	RequestLog   bool
	// LANFallback is the proxy a LAN host was bypassed around
	// (bypassProxy): the dial goes direct first and through it when
	// direct does not connect.
	LANFallback proxySettings
}

func defaultNetSettings() netSettings {
	return netSettings{Proxy: proxySettings{Type: "http", Port: 8080}, TimeoutMs: 30000, Retries: 3, LLMTimeoutMs: defaultLLMTimeoutMs}
}

// jsClamp is network.ts clamp: a non-finite value becomes min.
func jsClamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	return math.Min(hi, math.Max(lo, v))
}

func normalizeProxy(v any) proxySettings {
	o, ok := jsonx.AsObject(v)
	if !ok {
		// `!proxy || typeof proxy !== 'object'`; an array is an object
		// whose fields are all undefined.
		if _, isArr := v.([]any); isArr {
			return proxySettings{Type: "http", Port: 1}
		}
		return defaultNetSettings().Proxy
	}
	p := proxySettings{Enabled: jsonx.Truthy(o.Val("enabled")), Type: "http"}
	if rawEnabled, has := o.Get("enabled"); has && rawEnabled != nil {
		p.Explicit = true
	}
	switch t := o.Val("type"); t {
	case "https", "socks5", "system":
		p.Type = t.(string)
	}
	if h, ok := o.Val("host").(string); ok {
		p.Host = h
	}
	var port float64
	if n, ok := o.Val("port").(float64); ok {
		port = n
	} else {
		port = jsNumber(o.Val("port"))
	}
	// clamp(…, 1, 65535) || 8080: the clamp never yields 0, so 8080 is
	// unreachable; NaN clamps to 1.
	port = jsClamp(port, 1, 65535)
	p.Port = int(port)
	if float64(p.Port) != port {
		p.Port = -1 // a fractional port: undici would reject it; defer
	}
	if u, ok := o.Val("username").(string); ok && u != "" {
		p.Username = u
	}
	if pw, ok := o.Val("password").(string); ok && pw != "" {
		p.Password = pw
	}
	if b, ok := o.Val("bypass").(string); ok && jsonx.TrimJS(b) != "" {
		p.Bypass = jsonx.TrimJS(b)
	} else if b, ok := o.Val("noProxy").(string); ok && jsonx.TrimJS(b) != "" {
		p.Bypass = jsonx.TrimJS(b)
	}
	return p
}

// jsNumber is Number(v) for JSON values (undefined → NaN).
func jsNumber(v any) float64 {
	if v == nil {
		return 0 // Number(null) === 0
	}
	return jsonx.ToNumber(v)
}

func normalizeNetwork(raw any, present bool) netSettings {
	if !present {
		return defaultNetSettings()
	}
	o, ok := jsonx.AsObject(raw)
	if !ok {
		if _, isArr := raw.([]any); !isArr {
			return defaultNetSettings()
		}
		o = jsonx.NewObject() // an array: every field undefined
	}
	s := netSettings{Proxy: normalizeProxy(o.Val("proxy"))}
	num := func(k string) float64 {
		v, has := o.Get(k)
		if !has {
			return math.NaN() // Number(undefined)
		}
		if n, ok := v.(float64); ok {
			return n
		}
		return jsNumber(v)
	}
	t := num("timeout")
	if math.IsNaN(t) || math.IsInf(t, 0) || t <= 0 {
		s.TimeoutMs = 30000
	} else {
		s.TimeoutMs = jsClamp(t, 5000, 120000)
	}
	s.Retries = jsClamp(num("retryAttempts"), 0, 10)
	s.LLMTimeoutMs = normalizeLLMTimer(num("llmTimeout"), defaultLLMTimeoutMs)
	s.RequestLog = o.Val("requestLog") == true
	if ua, ok := o.Val("userAgent").(string); ok && jsonx.TrimJS(ua) != "" {
		s.UserAgent = jsonx.TrimJS(ua)
	}
	if b, ok := o.Val("preferIpv4").(bool); ok {
		s.PreferIPv4 = b
	}
	if ca, ok := o.Val("caCertPath").(string); ok && jsonx.TrimJS(ca) != "" {
		s.CACertPath = jsonx.TrimJS(ca)
	}
	return s
}

// loadNetSettings is loadSettingsFromStore. Read per request: Node caches
// it for 5s but drops the cache on every settings write, so a fresh read
// is what a request right after a write sees there too.
// ProxyPortInvalid is the proxy-port check of the completions and turn
// providerBlocker: `proxy.enabled && proxy.host && !Number.isInteger(proxy.port)`.
func ProxyPortInvalid(ctx context.Context, db *sql.DB) bool {
	p := loadNetSettings(ctx, db).Proxy
	return p.Enabled && p.Host != "" && p.Port == -1
}

func loadNetSettings(ctx context.Context, db *sql.DB) netSettings {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw)
	if err != nil {
		return defaultNetSettings()
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return defaultNetSettings()
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return defaultNetSettings()
	}
	n, has := o.Get("network")
	return normalizeNetwork(n, has && n != nil)
}

// --- CA ---

func expandTilde(p string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// resolveCaCertPath is services/customCa.ts resolveCaCertPath.
func resolveCaCertPath(setting string) string {
	for _, c := range []string{setting, os.Getenv("SSL_CERT_FILE"), os.Getenv("REQUESTS_CA_BUNDLE"), os.Getenv("NODE_EXTRA_CA_CERTS")} {
		if t := jsonx.TrimJS(c); t != "" {
			return expandTilde(t)
		}
	}
	return ""
}

var caCache struct {
	sync.Mutex
	path string
	pool *x509.CertPool
}

// customCAPool returns the roots plus the bundle at path, or nil (default
// trust) when there is none or it does not load.
func customCAPool(path string) *x509.CertPool {
	if path == "" {
		return nil
	}
	caCache.Lock()
	defer caCache.Unlock()
	if caCache.path == path {
		return caCache.pool
	}
	caCache.path, caCache.pool = path, nil
	pem, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(pem, []byte("BEGIN CERTIFICATE")) {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(pem)
	caCache.pool = pool
	return pool
}

// --- transports ---

// errSystemProxy: the "system" proxy is resolved by Chromium in Node.
var errSystemProxy = errors.New("netfetch: system proxy")

type transportKey struct {
	proxy proxySettings
	ipv4  bool
	ca    string
	lan   proxySettings // LANFallback
	web   bool          // the web tools' (webguard.go)
}

var transports struct {
	sync.Mutex
	m map[transportKey]*http.Transport
}

func baseTransport() *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		ForceAttemptHTTP2:   false,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{}, // HTTP/1.1, like undici
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     4 * time.Second, // undici's keepAliveTimeout default
		DisableCompression:  true,
	}
}

// transportFor is getDispatcher: the proxy if one is set up, else an IPv4
// pin, else the custom CA, else plain. loopback targets use plain.
func transportFor(s netSettings, loopback bool) (http.RoundTripper, error) {
	return transportOf(s, loopback, false)
}

func transportOf(s netSettings, loopback, web bool) (http.RoundTripper, error) {
	key := transportKey{web: web}
	if !loopback {
		p := s.Proxy
		if p.Enabled && p.Type == "system" {
			return nil, errSystemProxy
		}
		key.ca = resolveCaCertPath(s.CACertPath)
		if customCAPool(key.ca) == nil {
			key.ca = ""
		}
		if p.Enabled && p.Host != "" && p.Port != 0 {
			if p.Port < 0 {
				return nil, errSystemProxy
			}
			p.Bypass = ""
			p.Explicit = false
			key.proxy = p
		} else {
			key.ipv4 = s.PreferIPv4
			if l := s.LANFallback; l.Enabled && l.Type != "system" && l.Host != "" && l.Port > 0 {
				l.Bypass = ""
				l.Explicit = false
				key.lan = l
			}
		}
	}
	transports.Lock()
	defer transports.Unlock()
	if transports.m == nil {
		transports.m = map[transportKey]*http.Transport{}
	}
	t := transports.m[key]
	if t == nil {
		t = newTransport(key)
		transports.m[key] = t
	}
	if key.lan.Enabled && lanProxyFirst(key.lan) {
		return lanRetry{Transport: t, proxy: proxyHostPort(key.lan)}, nil
	}
	return t, nil
}

// newTransport builds the dispatcher one transportKey names.
func newTransport(key transportKey) *http.Transport {
	t := baseTransport()
	var pool *x509.CertPool
	if key.ca != "" {
		pool = customCAPool(key.ca)
		t.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	dialer := &net.Dialer{Timeout: 0, KeepAlive: 60 * time.Second}
	toProxy := dialer // the proxy itself may be anywhere
	if key.web {
		dialer = &net.Dialer{Timeout: 0, KeepAlive: 60 * time.Second, ControlContext: webDialControl}
	}
	switch {
	case key.proxy.Enabled:
		t.DialContext = proxyDial(toProxy, key.proxy, pool)
	case key.ipv4:
		t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		}
	default:
		t.DialContext = dialer.DialContext
	}
	if key.lan.Enabled {
		viaProxy := proxyDial(toProxy, key.lan, pool)
		if key.web {
			viaProxy = webProxyLeg(viaProxy)
		}
		t.DialContext = lanFallbackDial(t.DialContext, viaProxy, proxyHostPort(key.lan), lanProxyFirst(key.lan))
	}
	return t
}

// proxyDial dials addr through p: SOCKS5, else an HTTP(S) CONNECT tunnel.
func proxyDial(dialer *net.Dialer, p proxySettings, pool *x509.CertPool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.Type == "socks5" {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialSOCKS5(ctx, dialer, p, addr)
		}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialConnect(ctx, dialer, p, pool, addr)
	}
}

// lanDirectTimeout bounds the first try of a LAN host that has a second
// route to fall back on: a server on the LAN answers in milliseconds.
var lanDirectTimeout = 3 * time.Second

// lanSecond remembers, for a while, the LAN addresses only the second
// route reached, so their next connections skip the first try.
var lanSecond struct {
	sync.Mutex
	m map[string]time.Time
}

const lanViaProxyTTL = 10 * time.Minute

// lanProxyFirst is whether a LAN host goes through the proxy before
// direct: a proxy on this computer (Clash, Surge) routes LAN addresses
// itself, so going through it is what the user set up; a proxy elsewhere
// may not reach the LAN, so direct goes first (Discord: TheSiren).
func lanProxyFirst(p proxySettings) bool {
	h := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(p.Host), "["), "]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// lanFallbackDial is the dial of a LAN host Alma bypasses its proxy for:
// one route first and the other when that does not connect — a company
// network reaches its own 10.x or .internal servers only through the
// local proxy (Discord: TheSiren), a LAN model server may sit outside a
// remote proxy's reach. Both failing reports the direct error, as before.
// A local proxy that connects and then only closes is lanRetry's.
func lanFallbackDial(direct, viaProxy func(ctx context.Context, network, addr string) (net.Conn, error), proxy string, proxyFirst bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	first, second := direct, viaProxy
	if proxyFirst {
		first, second = viaProxy, direct
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		k := lanKey(proxy, addr)
		if lanOnSecond(k) {
			sctx, cancel := ctx, context.CancelFunc(func() {})
			if proxyFirst { // the second is direct: a LAN server answers at once
				sctx, cancel = context.WithTimeout(ctx, lanDirectTimeout)
			}
			c, err := second(sctx, network, addr)
			cancel()
			if err == nil {
				return c, nil
			}
			lanForget(k)
		}
		fctx, cancel := context.WithTimeout(ctx, lanDirectTimeout)
		c, err := first(fctx, network, addr)
		cancel()
		if err == nil || ctx.Err() != nil {
			return c, err
		}
		sc, serr := second(ctx, network, addr)
		if serr != nil {
			if proxyFirst {
				return nil, serr
			}
			return nil, err
		}
		lanRemember(k)
		return sc, nil
	}
}

// proxyAuthority is nodeProxyAgent.ts proxyAuthority without credentials.
func proxyHostPort(p proxySettings) string {
	return net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(p.Host, "["), "]"), strconv.Itoa(p.Port))
}

// dialConnect tunnels to addr through an HTTP(S) proxy with CONNECT, as
// undici's ProxyAgent does for every target (plain http included).
func dialConnect(ctx context.Context, d *net.Dialer, p proxySettings, pool *x509.CertPool, addr string) (net.Conn, error) {
	conn, err := d.DialContext(ctx, "tcp", proxyHostPort(p))
	if err != nil {
		return nil, err
	}
	if p.Type == "https" {
		host := strings.TrimSuffix(strings.TrimPrefix(p.Host, "["), "]")
		tc := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: pool})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	var b strings.Builder
	b.WriteString("CONNECT " + addr + " HTTP/1.1\r\nhost: " + addr + "\r\n")
	if p.Username != "" {
		// undici decodes the URL's credentials, which buildProxyUrl encoded.
		cred := p.Username + ":" + p.Password
		b.WriteString("proxy-authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(cred)) + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != 200 {
		conn.Close()
		return nil, &proxyTunnelError{status: resp.StatusCode}
	}
	if br.Buffered() > 0 {
		conn.Close()
		return nil, errors.New("netfetch: proxy sent data after CONNECT")
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}

// proxyTunnelError is undici ProxyAgent's RequestAbortedError for a CONNECT
// the proxy answers with anything but 200.
type proxyTunnelError struct{ status int }

func (e *proxyTunnelError) Error() string {
	return fmt.Sprintf("Proxy response (%d) !== 200 when HTTP Tunneling", e.status)
}

// errRequestCancelled is what fetch makes of that AbortError when the
// request itself was not aborted: the network error DOMException "Request
// was cancelled." (code 0), the cause of its TypeError "fetch failed", which
// the AI SDK's handleFetchError turns into a retryable APICallError "Cannot
// connect to API: Request was cancelled.". It is a net.Error so the Go
// handleFetchError does the same.
type requestCancelledError struct{ cause error }

func (e requestCancelledError) Error() string   { return "Request was cancelled." }
func (e requestCancelledError) Code() string    { return "0" }
func (e requestCancelledError) Timeout() bool   { return false }
func (e requestCancelledError) Temporary() bool { return false }
func (e requestCancelledError) Unwrap() error   { return e.cause }

// dialSOCKS5 is the SocksClient.createConnection of createSocksProxyDispatcher.
func dialSOCKS5(ctx context.Context, d *net.Dialer, p proxySettings, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(portStr)
	conn, err := d.DialContext(ctx, "tcp", proxyHostPort(p))
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	fail := func(e error) (net.Conn, error) { conn.Close(); return nil, e }

	auth := p.Username != "" || p.Password != ""
	greet := []byte{5, 1, 0}
	if auth {
		greet = []byte{5, 2, 0, 2}
	}
	if _, err := conn.Write(greet); err != nil {
		return fail(err)
	}
	var rep [2]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		return fail(err)
	}
	if rep[0] != 5 {
		return fail(errors.New("Received invalid Socks5 initial handshake (invalid socks version)"))
	}
	switch rep[1] {
	case 0:
	case 2:
		if !auth {
			return fail(errors.New("Socks5 Authentication failed"))
		}
		if len(p.Username) > 255 || len(p.Password) > 255 {
			return fail(errors.New("socks5: credentials too long"))
		}
		msg := []byte{1, byte(len(p.Username))}
		msg = append(msg, p.Username...)
		msg = append(msg, byte(len(p.Password)))
		msg = append(msg, p.Password...)
		if _, err := conn.Write(msg); err != nil {
			return fail(err)
		}
		if _, err := io.ReadFull(conn, rep[:]); err != nil {
			return fail(err)
		}
		if rep[1] != 0 {
			return fail(errors.New("Socks5 Authentication failed"))
		}
	default:
		return fail(errors.New("Socks5 no acceptable authentication method"))
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, 1)
			req = append(req, v4...)
		} else {
			req = append(req, 4)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return fail(errors.New("socks5: host too long"))
		}
		req = append(req, 3, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return fail(err)
	}
	if head[0] != 5 || head[1] != 0 {
		return fail(fmt.Errorf("Socks5 proxy rejected connection - %d", head[1]))
	}
	var skip int
	switch head[3] {
	case 1:
		skip = 4
	case 4:
		skip = 16
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return fail(err)
		}
		skip = int(l[0])
	default:
		return fail(errors.New("socks5: bad reply address type"))
	}
	if _, err := io.ReadFull(conn, make([]byte, skip+2)); err != nil {
		return fail(err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(60 * time.Second)
	}
	return conn, nil
}

// --- requests ---

// header is one request header as the caller listed it.
type header struct{ Name, Value string }

// fetchResult is a settled response, its body read and decoded.
type fetchResult struct {
	Status     int
	StatusText string
	Header     http.Header
	Body       []byte
	// FinalURL is the URL of the last request when redirects were
	// followed (response.url), as Go serialized it; "" without a redirect.
	FinalURL string
}

func (r *fetchResult) ok() bool { return r.Status >= 200 && r.Status <= 299 }

// text is response.text(): UTF-8 with the BOM dropped.
func (r *fetchResult) text() string {
	b := bytes.TrimPrefix(r.Body, []byte("\xEF\xBB\xBF"))
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		c, n := utf8.DecodeRune(b)
		sb.WriteRune(c)
		b = b[n:]
	}
	return sb.String()
}

// json is response.json(); ok=false is a SyntaxError.
func (r *fetchResult) json() (any, bool) {
	v, err := jsonx.Parse([]byte(r.text()))
	return v, err == nil
}

// fetchError is a rejected fetch: "fetch failed" or the header timeout.
type fetchError struct{ msg string }

func (e *fetchError) Error() string { return e.msg }

// errUnported marks an input whose Node behavior this port does not
// reproduce (a URL or header undici would reject or rewrite, a br body).
var errUnported = errors.New("netfetch: unported input")

const bodyLimit = 64 << 20

// netFetcher runs networkFetch with the stored network settings.
type netFetcher struct {
	DB    func() *sql.DB
	sleep func(time.Duration) // tests
	// ResolveSystemProxy answers network.proxy type "system" (as
	// LLMFetchOptions does); nil defers such a request (errSystemProxy).
	ResolveSystemProxy func(ctx context.Context, target string) (string, error)
	// Cancelable lets ctx abort the request and its retries (a caller's
	// AbortSignal); by default Node does not abort on a client hang-up.
	Cancelable bool
	// Plain is a bare globalThis.fetch in Node's main process instead of
	// networkFetch: GlobalProxyRoutingDispatcher gives it the same
	// proxy / IPv4 / CA dispatcher, but there is no settings User-Agent,
	// no retry and no header timeout.
	Plain bool
	// Proxy, when it names one (ParseProxy), stands in for the stored
	// network proxy (NetForwardVia).
	Proxy string
	// Web holds the request to the web tools' rules (webguard.go).
	Web bool
}

var allowedURLByte = func() [256]bool {
	var t [256]bool
	for c := 0x21; c < 0x7f; c++ {
		t[c] = true
	}
	for _, c := range "\\\"<>^`{|}#" {
		t[c] = false
	}
	return t
}()

// parseFetchURL accepts the URLs WHATWG and Go parse to the same request
// (ok=false otherwise: undici would reject, normalize or re-encode them).
func parseFetchURL(raw string) (*url.URL, bool) {
	for i := 0; i < len(raw); i++ {
		if !allowedURLByte[raw[i]] {
			return nil, false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.Host == "" {
		return nil, false
	}
	if !strings.HasPrefix(raw, u.Scheme+"://") || strings.Contains(u.RawQuery, "'") {
		return nil, false
	}
	host := u.Hostname()
	if host == "" {
		return nil, false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n > 65535 || (p[0] == '0' && len(p) > 1) {
			return nil, false
		}
		if (u.Scheme == "http" && n == 80) || (u.Scheme == "https" && n == 443) {
			u.Host = strings.TrimSuffix(u.Host, ":"+p)
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	if strings.HasPrefix(u.Host, "[") {
		ip := net.ParseIP(host)
		if ip == nil || !strings.Contains(host, ":") || strings.Contains(host, ".") || ip.String() != strings.ToLower(host) {
			return nil, false
		}
	} else {
		lower := strings.ToLower(host)
		for i := 0; i < len(lower); i++ {
			c := lower[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return nil, false
			}
		}
		if strings.HasPrefix(lower, "xn--") || strings.Contains(lower, ".xn--") {
			return nil, false
		}
		labels := strings.Split(strings.TrimSuffix(lower, "."), ".")
		last := labels[len(labels)-1]
		if last != "" && (strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x")) {
			// WHATWG parses a host ending in a number as IPv4 (octal,
			// hex and short forms included): only a plain dotted quad
			// means the same thing to Go.
			if ip := net.ParseIP(lower); ip == nil || ip.To4() == nil || strings.Contains(lower, ":") {
				return nil, false
			}
		}
	}
	u.Host = strings.ToLower(u.Host)
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		switch strings.ToLower(seg) {
		case ".", "..", "%2e", ".%2e", "%2e.", "%2e%2e":
			return nil, false
		}
	}
	if u.EscapedPath() != pathPart(raw, u) {
		return nil, false
	}
	return u, true
}

// pathPart is the raw path of an absolute URL string.
func pathPart(raw string, u *url.URL) string {
	rest := raw[len(u.Scheme)+3:]
	i := strings.IndexAny(rest, "/?")
	if i < 0 || rest[i] == '?' {
		return ""
	}
	rest = rest[i:]
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		rest = rest[:q]
	}
	return rest
}

func isLoopbackHost(h string) bool {
	switch strings.ToLower(h) {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return false
}

var tokenByte = func() [256]bool {
	var t [256]bool
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
		t[c-32] = true
	}
	for _, c := range "!#$%&'*+-.^_`|~" {
		t[c] = true
	}
	return t
}()

// reservedHeader: names undici's dispatcher refuses or Go's client would
// write itself differently.
var reservedHeader = map[string]bool{
	"host": true, "connection": true, "content-length": true, "transfer-encoding": true,
	"keep-alive": true, "upgrade": true, "expect": true, "te": true, "trailer": true,
	"proxy-connection": true,
}

// buildHeaders is new Headers(record): values trimmed of HTTP whitespace,
// case-insensitive duplicates joined with ", ", then undici fetch's
// defaults for the headers not set.
func buildHeaders(list []header, ua string) (http.Header, error) {
	h := http.Header{}
	var order []string
	for _, kv := range list {
		if kv.Name == "" {
			return nil, unportedBecause("header name")
		}
		for i := 0; i < len(kv.Name); i++ {
			if !tokenByte[kv.Name[i]] {
				return nil, unportedBecause("header name")
			}
		}
		v := strings.Trim(kv.Value, " \t\r\n")
		for i := 0; i < len(v); i++ {
			if c := v[i]; c == 0 || c == '\r' || c == '\n' || c >= 0x80 {
				return nil, unportedBecause("header value")
			}
		}
		lower := strings.ToLower(kv.Name)
		if reservedHeader[lower] {
			return nil, unportedBecause("reserved header")
		}
		ck := http.CanonicalHeaderKey(kv.Name)
		if old, ok := h[ck]; ok {
			h[ck] = []string{old[0] + ", " + v}
		} else {
			h[ck] = []string{v}
			order = append(order, ck)
		}
	}
	if ua != "" {
		h.Set("User-Agent", ua)
	}
	for _, d := range [][2]string{
		{"Accept", "*/*"},
		{"Accept-Language", "*"},
		{"Sec-Fetch-Mode", "cors"},
		{"User-Agent", "node"},
		{"Accept-Encoding", "gzip, deflate"},
	} {
		if _, ok := h[d[0]]; !ok {
			h.Set(d[0], d[1])
		}
	}
	return h, nil
}

func timeoutMessage(ms float64) string {
	return fmt.Sprintf("Request timeout: no response headers within %ds (network.timeout — Settings → Network → Request Timeout, 5–120s)", int(math.Floor(ms/1000+0.5)))
}

// Fetch is networkFetch(rawURL, { headers }) for a GET whose body the
// caller reads whole. It returns a *fetchError for a rejection Node would
// report, errUnported or errSystemProxy for inputs that must go to Node.
func (f *netFetcher) Fetch(ctx context.Context, rawURL string, headers []header) (*fetchResult, error) {
	return f.Do(ctx, http.MethodGet, rawURL, headers, nil)
}

// Do is networkFetch(rawURL, { method, headers, body }) with a string
// body (nil for none), re-sent whole on every retry as undici does.
func (f *netFetcher) Do(ctx context.Context, method, rawURL string, headers []header, body []byte) (*fetchResult, error) {
	u, ok := parseFetchURL(rawURL)
	if !ok {
		return nil, errUnported
	}
	s := defaultNetSettings()
	if f.DB != nil {
		if db := f.DB(); db != nil {
			s = loadNetSettings(ctx, db)
		}
	}
	loopback := isLoopbackHost(u.Hostname())
	if p, ok := ParseProxy(f.Proxy); ok {
		s.Proxy = p.p
	}
	ua := ""
	if !loopback && !f.Plain {
		ua = s.UserAgent
	}
	if !loopback {
		s.bypassProxy(u)
	}
	if !loopback && s.Proxy.Enabled && s.Proxy.Type == "system" && f.ResolveSystemProxy != nil {
		s.Proxy = proxySettings{}
		if uri, err := f.ResolveSystemProxy(ctx, u.Scheme+"://"+u.Host); err == nil && uri != "" {
			if p, ok := proxySettingsFromURI(uri); ok {
				s.Proxy = p
			}
		}
	}
	h, err := buildHeaders(headers, ua)
	if err != nil {
		return nil, err
	}
	if f.Plain {
		s.Retries = 0
	}
	if s.Retries != math.Trunc(s.Retries) {
		// `attempt === retries` never holds: Node's loop ends on a bare
		// "HTTP <status>" error this port does not reproduce.
		return nil, errUnported
	}
	retries := int(s.Retries)
	tr, err := transportOf(s, loopback, f.Web)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: tr, CheckRedirect: checkRedirect}
	timeoutMs := jsClamp(s.TimeoutMs, 1000, 300000)
	if f.Plain {
		timeoutMs = 0 // none
	}
	sleep := f.sleep
	if sleep == nil {
		sleep = time.Sleep
		if f.Cancelable {
			sleep = func(d time.Duration) {
				t := time.NewTimer(d)
				defer t.Stop()
				select {
				case <-t.C:
				case <-ctx.Done():
				}
			}
		}
	}
	if !f.Cancelable {
		ctx = context.WithoutCancel(ctx) // Node does not abort on a client hang-up
	}

	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		actx, guard := ctx, (*webGuard)(nil)
		if f.Web {
			guard = &webGuard{}
			client.CheckRedirect = guard.redirect
			actx = context.WithValue(ctx, webGuardKey{}, guard)
			if err := guard.check(actx, u); err != nil {
				return nil, &fetchError{err.Error()}
			}
		}
		res, err := f.attempt(actx, client, method, u, h, body, timeoutMs)
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr // aborted by the caller: no retry
		}
		if guard != nil && err != nil && guard.refused() != "" {
			return nil, &fetchError{guard.refused()} // the answer will not change
		}
		wait, _ := retryWait(attempt, 0, nil, time.Now())
		if err == nil {
			if !retryable(res.Status) || attempt == retries {
				return res, nil
			}
			w, ok := retryWait(attempt, res.Status, res.Header, time.Now())
			if !ok {
				return res, nil
			}
			wait = w
		} else {
			var fe *fetchError
			if !errors.As(err, &fe) {
				return nil, err
			}
			lastErr = err
			if attempt == retries {
				return nil, err
			}
		}
		sleep(wait)
	}
	if lastErr == nil {
		lastErr = &fetchError{"Network request failed"}
	}
	return nil, lastErr
}

// maxRetryAfter is network.ts MAX_RETRY_AFTER_MS: a longer Retry-After is a
// quota, not a window, and the response goes back instead of waiting it out.
const maxRetryAfter = 5 * time.Minute

var retryAfterNum = lazyre.New(`^\d+(\.\d+)?$`)

// retryAfter is network.ts retryAfterMs: how long the server asked to wait
// (retry-after-ms, or Retry-After as seconds or an HTTP date).
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	if v := strings.TrimSpace(h.Get("Retry-After-Ms")); v != "" && retryAfterNum.MatchString(v) {
		f, _ := strconv.ParseFloat(v, 64)
		return time.Duration(f * float64(time.Millisecond)), true
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if retryAfterNum.MatchString(v) {
		f, _ := strconv.ParseFloat(v, 64)
		return time.Duration(f * float64(time.Second)), true
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(at.Sub(now), 0), true
	}
	return 0, false
}

// retryWait is network.ts retryDelayMs: the wait before retry attempt+1
// (status 0: a network error), false to give up and return the response. A
// 429 backs off from 1s to 30s, anything else from 250ms to 5s; a longer
// Retry-After is waited out (GitHub alma-releases#919, Discord: ziop).
func retryWait(attempt, status int, h http.Header, now time.Time) (time.Duration, bool) {
	var backoff time.Duration
	if status == 429 {
		backoff = time.Duration(jsClamp(1000*math.Pow(2, float64(attempt)), 1000, 30000)) * time.Millisecond
	} else {
		backoff = time.Duration(jsClamp(250*math.Pow(2, float64(attempt)), 250, 5000)) * time.Millisecond
	}
	after, ok := retryAfter(h, now)
	if !ok {
		return backoff, true
	}
	if after > maxRetryAfter {
		return 0, false
	}
	return max(backoff, after), true
}

func retryable(status int) bool {
	if status >= 200 && status <= 299 {
		return false
	}
	return status == 408 || status == 425 || status == 429 || status >= 500
}

func (f *netFetcher) attempt(ctx context.Context, client *http.Client, method string, u *url.URL, h http.Header, body []byte, timeoutMs float64) (*fetchResult, error) {
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The timer covers the wait for the response headers only.
	var mu sync.Mutex
	done, fired := false, false
	stopTimer := func() {}
	if timeoutMs > 0 { // 0: a plain fetch, no header timeout
		timer := time.AfterFunc(time.Duration(timeoutMs*float64(time.Millisecond)), func() {
			mu.Lock()
			if !done {
				fired = true
				cancel()
			}
			mu.Unlock()
		})
		stopTimer = func() { timer.Stop() }
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(actx, method, u.String(), rd)
	if err != nil {
		stopTimer()
		return nil, errUnported
	}
	req.Header = h.Clone()
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "text/plain;charset=UTF-8") // fetch's default for a string body
	}
	resp, err := client.Do(req)
	mu.Lock()
	done = true
	timedOut := fired
	mu.Unlock()
	stopTimer()
	if timedOut {
		if err == nil {
			resp.Body.Close()
		}
		return nil, &fetchError{timeoutMessage(timeoutMs)}
	}
	if err != nil {
		return nil, &fetchError{"fetch failed"}
	}
	defer resp.Body.Close()
	data, err := readBody(resp)
	if err != nil {
		return nil, err
	}
	return &fetchResult{Status: resp.StatusCode, StatusText: statusText(resp.Status, resp.StatusCode), Header: resp.Header, Body: data, FinalURL: finalURL(req, resp)}, nil
}

// finalURL is the redirected-to URL, or "" when resp answers req itself.
func finalURL(req *http.Request, resp *http.Response) string {
	if resp.Request == nil || resp.Request == req || resp.Request.URL == nil {
		return ""
	}
	return resp.Request.URL.String()
}

// readBody reads and decodes the body as undici does for Content-Encoding.
func readBody(resp *http.Response) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	if err != nil {
		return nil, errUnported // Node's body read rejects ("terminated"): not ported
	}
	if len(raw) > bodyLimit {
		return nil, errUnported
	}
	codings := strings.Split(resp.Header.Get("Content-Encoding"), ",")
	if resp.Request != nil && resp.Request.Method == http.MethodHead || resp.StatusCode == 204 || resp.StatusCode == 304 {
		return raw, nil
	}
	data := raw
	for i := len(codings) - 1; i >= 0; i-- {
		c := strings.ToLower(strings.TrimSpace(codings[i]))
		switch c {
		case "", "identity":
		case "gzip", "x-gzip":
			zr, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				return nil, errUnported
			}
			out, err := io.ReadAll(io.LimitReader(zr, bodyLimit+1))
			if err != nil || len(out) > bodyLimit {
				return nil, errUnported
			}
			data = out
		case "deflate":
			var rd io.Reader
			if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
				rd = zr
			} else {
				rd = flate.NewReader(bytes.NewReader(data))
			}
			out, err := io.ReadAll(io.LimitReader(rd, bodyLimit+1))
			if err != nil || len(out) > bodyLimit {
				return nil, errUnported
			}
			data = out
		default:
			return nil, errUnported // br, zstd, …
		}
	}
	return data, nil
}

// statusText is the reason phrase as it came on the wire.
func statusText(status string, code int) string {
	p := strconv.Itoa(code)
	if status == p {
		return ""
	}
	return strings.TrimPrefix(status, p+" ")
}

// checkRedirect follows up to 20 redirects (undici's limit) and, like the
// fetch spec, drops Authorization once a hop leaves the origin.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 20 {
		return errors.New("redirect count exceeded")
	}
	prev := via[0].URL
	cross := false
	for _, r := range append(via[1:], req) {
		if !sameOrigin(prev, r.URL) {
			cross = true
		}
		prev = r.URL
	}
	if cross {
		req.Header.Del("Authorization")
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effPort(a) == effPort(b)
}

func effPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
