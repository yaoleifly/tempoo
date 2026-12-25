// Package capturehost is the Go port of the window-capture group
// (electron/window-capture-native-host.ts and POST /api/window-capture,
// /api/window-capture/native-host in electron/server.ts). The native
// desktop app registers its loopback capture endpoint; POST
// /api/window-capture asks it for the composed PNG and writes the file.
//
// Go owns the registration and the capture. Node still needs the host for
// what is not ported (keep-awake posts, desktop capture sources), so every
// registration Go accepts is handed to Node's registry too
// (/__alma_go/capture-host), and a host Go drops is dropped there.
//
// G23: a registration while the lazy Node child is not up (NodeUp false)
// stays in Go: mirroring it would start Node at every launch of the native
// app. Go posts the keep-awake blockers on a change as Node would (a Node
// that is not running holds none), and Resync hands the host to Node each
// time a child becomes ready.
//
// As in updatehost, a registration whose URL Go does not parse exactly as
// WHATWG URL does (anything but http://127.0.0.1, http://[::1] or
// http://localhost with an optional port and plain path), or a body Go does
// not read as express.json does, goes to Node, and the group is Node's for
// the life of the process from then on.
package capturehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/linuxscreen"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "window-capture"

// TokenHeader carries the token to the native app.
const TokenHeader = "X-Alma-Capture-Token"

// Timeout is TIMEOUT_MS: the renderer bridge's timeout plus slack.
const Timeout = 25 * time.Second

// NoWindow is captureComposedViaRenderer's error headless.
const NoWindow = "Alma main window is not available"

type host struct{ url, token string }

// Service holds the registration.
type Service struct {
	// Node mirrors a registration into Node's registry (op "set", with the
	// app's graphical session) or drops it there ("drop"); an error leaves
	// the group to Node.
	Node func(ctx context.Context, op, url, token string, session map[string]string) error
	// NodeUp reports a running Node child; nil means always up.
	NodeUp func() bool
	// Client reaches the native app (nil: direct, no proxy).
	Client *http.Client
	// Now and TempDir are new Date() and os.tmpdir() (tests set them).
	Now     func() time.Time
	TempDir func() string

	mu        sync.Mutex
	host      *host
	session   map[string]string
	nodeOwned bool
}

// Session is the graphical session the native app reported it runs in
// (nativeHostSession: Linux; DISPLAY, WAYLAND_DISPLAY, XAUTHORITY…), nil
// when it reported none or no app is registered.
func (s *Service) Session() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host == nil || s.session == nil {
		return nil
	}
	out := make(map[string]string, len(s.session))
	for k, v := range s.session {
		out[k] = v
	}
	return out
}

// Register adds the routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/window-capture/native-host", Group, true, s.register)
	r.Handle(http.MethodPost, "/api/window-capture", Group, true, s.capture)
}

func isLoopback(remoteAddr string) bool {
	h, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	return h == "127.0.0.1" || h == "::1" || h == "::ffff:127.0.0.1"
}

var plainURL = lazyre.New(`^http://(?:127\.0\.0\.1|\[::1\]|localhost)(?::([0-9]{1,5}))?(/[A-Za-z0-9._~/-]*)?$`)

func jsLength(s string) int { return len(utf16.Encode([]rune(s))) }

func (s *Service) register(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nodeOwned {
		return httpx.ErrDefer
	}
	if !isLoopback(r.RemoteAddr) {
		httpx.Error(w, r, 403, "loopback only")
		return nil
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		s.nodeOwned = true
		return httpx.ErrDefer
	}
	u, uok := in.Val("url").(string)
	tok, tok2 := in.Val("token").(string)
	if !uok || !tok2 || !utf8.ValidString(tok) || jsLength(tok) < 16 {
		httpx.Error(w, r, 400, "url and token (16+ characters) are required")
		return nil
	}
	m := plainURL.FindStringSubmatch(u)
	if m != nil && m[1] != "" {
		if p, _ := strconv.Atoi(m[1]); p > 65535 {
			m = nil
		}
	}
	if m == nil && !nodeMayAccept(u) {
		// Node rejects it with a 400 and keeps no host: nothing changes.
		return httpx.ErrDefer
	}
	if m == nil || s.Node == nil {
		s.nodeOwned = true
		s.host, s.session = nil, nil
		return httpx.ErrDefer
	}
	next := &host{url: strings.TrimRight(u, "/"), token: tok}
	session := linuxscreen.SessionEnvFrom(in.Val("session"))
	if !s.nodeUp() {
		if s.host == nil || *s.host != *next {
			go s.postKeepAwake(next)
		}
		s.host, s.session = next, session
		out := jsonx.NewObject()
		out.Set("success", true)
		httpx.JSON(w, r, 200, out)
		return nil
	}
	// Node keeps the raw url (its own replace(/\/+$/, '')), posts keep-awake
	// on a change and lists capture sources from it.
	if err := s.Node(r.Context(), "set", u, tok, session); err != nil {
		s.nodeOwned = true
		s.host, s.session = nil, nil
		return httpx.ErrDefer
	}
	s.host, s.session = next, session
	out := jsonx.NewObject()
	out.Set("success", true)
	httpx.JSON(w, r, 200, out)
	return nil
}

// nodeMayAccept is false only when registerCaptureNativeHost surely
// refuses u (an invalid URL, another scheme, a host that is not
// 127.0.0.1, [::1] or localhost). Anything Go is not sure of is true.
func nodeMayAccept(u string) bool {
	u = strings.TrimFunc(u, func(r rune) bool { return r <= ' ' })
	u = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, u)
	scheme, rest, ok := strings.Cut(u, ":")
	if !ok || !strings.EqualFold(scheme, "http") {
		return false // no scheme (invalid) or not http: (either rejects)
	}
	rest = strings.TrimLeft(rest, "/\\")
	if i := strings.IndexAny(rest, "/\\?#"); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.LastIndexByte(rest, '@'); i >= 0 {
		rest = rest[i+1:]
	}
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return false // invalid
		}
		ip := net.ParseIP(rest[1:end])
		if ip == nil {
			return true // Go's parser is not WHATWG's
		}
		return ip.To4() == nil && ip.Equal(net.IPv6loopback)
	}
	host := rest
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-') {
			return true // percent-escapes, IDNA: Go is not sure
		}
	}
	if host == "" {
		return false // http needs a host
	}
	host = strings.ToLower(host)
	if v, num, ok := ipv4(host); num {
		return ok && v == 0x7f000001
	}
	return host == "localhost"
}

// ipv4 is the WHATWG IPv4 parser: num reports an ends-in-a-number host
// (which must then parse), v the address.
func ipv4(host string) (v uint64, num, ok bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if _, okNum := ipv4Part(last); !okNum && !isDecimal(last) {
		if !(strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "") {
			return 0, false, false
		}
	}
	if len(parts) > 4 {
		return 0, true, false
	}
	nums := make([]uint64, len(parts))
	for i, p := range parts {
		n, ok := ipv4Part(p)
		if !ok {
			return 0, true, false
		}
		nums[i] = n
	}
	for _, n := range nums[:len(nums)-1] {
		if n > 255 {
			return 0, true, false
		}
	}
	lastN := nums[len(nums)-1]
	if lastN >= 1<<(8*(5-len(nums))) {
		return 0, true, false
	}
	v = lastN
	for i, n := range nums[:len(nums)-1] {
		v += n << (8 * (3 - i))
	}
	return v, true, true
}

func isDecimal(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

func ipv4Part(p string) (uint64, bool) {
	if p == "" {
		return 0, false
	}
	base, digits := uint64(10), p
	switch {
	case strings.HasPrefix(p, "0x"):
		base, digits = 16, p[2:]
		if digits == "" {
			return 0, true
		}
	case len(p) > 1 && p[0] == '0':
		base, digits = 8, p[1:]
	}
	n, err := strconv.ParseUint(digits, int(base), 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 1 << 40, true // too big for any part: fails the range checks
		}
		return 0, false
	}
	return n, true
}

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, msg string) error {
	if msg == "" {
		msg = "Window capture failed"
	}
	httpx.Error(w, r, 500, msg)
	return nil
}

// capture is POST /api/window-capture.
func (s *Service) capture(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	s.mu.Lock()
	h, nodeOwned := s.host, s.nodeOwned
	s.mu.Unlock()
	if nodeOwned {
		return httpx.ErrDefer
	}
	in := jsonx.NewObject()
	if len(body) > 0 || over {
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		in = o
	}
	opts := jsonx.NewObject()
	if v, ok := in.Val("redact").(bool); ok {
		opts.Set("redact", v)
	}
	if v, ok := in.Val("background").(string); ok {
		opts.Set("background", v)
	}
	if v, ok := in.Val("padding").(float64); ok {
		opts.Set("padding", v)
	}
	if v, ok := in.Val("shadow").(bool); ok {
		opts.Set("shadow", v)
	}
	if h == nil {
		return s.fail(w, r, NoWindow)
	}
	png, msg, gone := s.call(r.Context(), h, opts)
	if gone {
		if r.Context().Err() != nil {
			return nil // the caller left
		}
		s.drop(h)
		return s.fail(w, r, NoWindow)
	}
	if msg != "" || png == nil {
		return s.fail(w, r, msg)
	}
	path := ""
	if o, ok := in.Val("output").(string); ok && o != "" && filepath.IsAbs(o) {
		path = o
	} else {
		path = filepath.Join(s.tempDir(), FileName(s.now()))
	}
	if err := os.WriteFile(path, png, 0o666); err != nil {
		return s.fail(w, r, uvError(err, path))
	}
	out := jsonx.NewObject()
	out.Set("path", path)
	out.Set("bytes", len(png))
	httpx.JSON(w, r, 200, out)
	return nil
}

// drop forgets h here and in Node (if host === h) host = null.
// ErrNoHost: no native app has registered with Go (none runs, or Node
// holds the registration).
var ErrNoHost = errors.New("the Alma app's screen capture is not registered")

// ScreenShot is nativeScreenShot for the primary display: the native
// app's JPEG (POST <url>/screen/shot), its long edge at most maxWidth,
// without the pointer. Windows and Linux X11 serve it (sl_winscreen.go,
// sl_x11screen.go); the headless server has no screen of its own there.
func (s *Service) ScreenShot(ctx context.Context, maxWidth int, quality float64) ([]byte, error) {
	s.mu.Lock()
	h := s.host
	s.mu.Unlock()
	if h == nil {
		return nil, ErrNoHost
	}
	body := fmt.Sprintf(`{"maxWidth":%d,"quality":%s,"cursor":false}`, maxWidth, strconv.FormatFloat(quality, 'f', -1, 64))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/screen/shot", strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(TokenHeader, h.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		var b struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &b) == nil && b.Error != "" {
			return nil, errors.New(b.Error)
		}
		return nil, fmt.Errorf("the Alma app failed (%d)", res.StatusCode)
	}
	return data, nil
}

func (s *Service) nodeUp() bool { return s.NodeUp == nil || s.NodeUp() }

// postKeepAwake is postKeepAwake() with no blockers started: what an
// earlier server started is not held any longer. Errors are dropped.
func (s *Service) postKeepAwake(h *host) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/keep-awake", strings.NewReader(`{"blockers":{}}`))
	if err != nil {
		return
	}
	req.Header.Set(TokenHeader, h.token)
	req.Header.Set("Content-Type", "application/json")
	if res, err := s.client().Do(req); err == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
}

// Resync gives a Node child that just became ready the host Go holds (one
// registered while Node was not up, or one a restarted child lost). A
// failure leaves the host to Go; the next ready child gets it.
func (s *Service) Resync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nodeOwned || s.host == nil || s.Node == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Node(ctx, "set", s.host.url, s.host.token, s.session); err != nil {
		log.Printf("[capturehost] handing the host to Node: %v", err)
	}
}

func (s *Service) drop(h *host) {
	s.mu.Lock()
	mine := s.host == h
	if mine {
		s.host, s.session = nil, nil
	}
	s.mu.Unlock()
	if mine && s.Node != nil && s.nodeUp() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Node(ctx, "drop", h.url, h.token, nil)
	}
}

var errTimeout = errors.New("TimeoutError")

// call is captureViaNativeHost: the PNG, or the error message, or gone when
// the host did not answer (Node returns null and falls back).
func (s *Service) call(ctx context.Context, h *host, opts *jsonx.Object) (png []byte, msg string, gone bool) {
	ctx, cancel := context.WithTimeoutCause(ctx, Timeout, errTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/capture", bytes.NewReader(jsonx.Marshal(opts)))
	if err != nil {
		return nil, "", true
	}
	req.Header.Set(TokenHeader, h.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client().Do(req)
	if err != nil {
		if errors.Is(context.Cause(ctx), errTimeout) {
			return nil, "Timed out waiting for the window capture to complete", false
		}
		return nil, "", true
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if res.StatusCode < 200 || res.StatusCode > 299 {
		fallback := fmt.Sprintf("Window capture failed (%d)", res.StatusCode)
		if err != nil {
			return nil, fallback, false
		}
		v, perr := jsonx.Parse([]byte(jsonx.DecodeUTF8(bytes.TrimPrefix(b, []byte("\xEF\xBB\xBF")))))
		if perr != nil {
			return nil, fallback, false
		}
		if o, ok := jsonx.AsObject(v); ok && jsonx.Truthy(o.Val("error")) {
			return nil, jsString(o.Val("error")), false
		}
		return nil, fallback, false
	}
	if err != nil {
		if errors.Is(context.Cause(ctx), errTimeout) {
			return nil, "The operation was aborted due to timeout", false
		}
		return nil, "terminated", false
	}
	if b == nil {
		b = []byte{}
	}
	return b, "", false
}

// jsString is String(v).
func jsString(v any) string {
	if a, ok := v.([]any); ok {
		parts := make([]string, len(a))
		for i, e := range a {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return jsonx.ToString(v)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) tempDir() string {
	if s.TempDir != nil {
		return s.TempDir()
	}
	return os.TempDir()
}

// FileName is defaultCaptureFileName: local time.
func FileName(t time.Time) string {
	return t.Format("Alma 2006-01-02 at 15.04.05.png")
}

var uvErrors = map[syscall.Errno]string{
	syscall.ENOENT:       "ENOENT: no such file or directory",
	syscall.EISDIR:       "EISDIR: illegal operation on a directory",
	syscall.ENOTDIR:      "ENOTDIR: not a directory",
	syscall.EACCES:       "EACCES: permission denied",
	syscall.EROFS:        "EROFS: read-only file system",
	syscall.ENOSPC:       "ENOSPC: no space left on device",
	syscall.ENAMETOOLONG: "ENAMETOOLONG: name too long",
	syscall.ELOOP:        "ELOOP: too many symbolic links encountered",
	syscall.EPERM:        "EPERM: operation not permitted",
	syscall.EEXIST:       "EEXIST: file already exists",
}

// uvError is fs.promises.writeFile's message: "CODE: desc, open '<path>'".
func uvError(err error, path string) string {
	desc := "UNKNOWN: unknown error"
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if d, ok := uvErrors[errno]; ok {
			desc = d
		}
	}
	// libuv reads Windows' ERROR_PATH_NOT_FOUND (a missing parent) as
	// ENOENT; Go's syscall names that errno ENOTDIR.
	if errors.Is(err, fs.ErrNotExist) {
		desc = uvErrors[syscall.ENOENT]
	}
	return desc + ", open '" + path + "'"
}
