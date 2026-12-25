// Package herdrremote is the server's side of /api/herdr-remote/
// (electron/herdr-remote/index.ts): another computer's herdr, reached
// through the relay under a per-launch token.
//
// Only Electron's in-process server ever configures the tunnels (main.ts
// calls configureHerdrRemote and hands the token to its windows over IPC);
// the server this binary fronts never does, and the native desktop app runs
// its own Go tunnel (desktop-native/internal/herdr/remote_*.go). So every
// request that reaches this server ends in one of Node's refusals, which
// this package answers: an unknown path, or a well-formed path whose host
// cannot be reached because no tunnel is configured.
package herdrremote

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"os"
	"strings"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Prefix is HERDR_REMOTE_PREFIX.
const Prefix = "/api/herdr-remote/"

// Group is the route group's kill-switch name.
const Group = "herdr-remote"

// rawLimit is the route's express.raw limit (30mb).
const rawLimit = 30 * 1024 * 1024

// HTTPEnabled is false under ALMA_NODE_HERDR_REMOTE_HTTP=1.
func HTTPEnabled() bool { return os.Getenv("ALMA_NODE_HERDR_REMOTE_HTTP") != "1" }

// WSEnabled is false under ALMA_NODE_HERDR_REMOTE_WS=1.
func WSEnabled() bool { return os.Getenv("ALMA_NODE_HERDR_REMOTE_WS") != "1" }

// Service holds this launch's token.
type Service struct {
	token string
}

// New makes the per-launch token (Node's randomBytes(24) in base64url), or
// takes ALMA_TEST_HERDR_REMOTE_TOKEN, which the contract suite gives both
// servers so it can send a well-formed path.
func New() *Service {
	tok := os.Getenv("ALMA_TEST_HERDR_REMOTE_TOKEN")
	if tok == "" {
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		tok = base64.RawURLEncoding.EncodeToString(b)
	}
	return &Service{token: tok}
}

var (
	tailRe     = lazyre.New(`^([A-Za-z0-9_-]+)/([a-f0-9]{16})(/.*)$`)
	herdrAPIRe = lazyre.New(`^/api/herdr/[^/]`)
	herdrWSRe  = lazyre.New(`^/ws/herdr(/[a-z]+)?$`)
	simAPIRe   = lazyre.New(`^/api/simulators(/([A-Fa-f0-9-]{36}|android:[A-Za-z0-9._-]{1,128})/(boot|shutdown))?$`)
	simWSRe    = lazyre.New(`^/ws/simulator/([A-Fa-f0-9-]{36}|android:[A-Za-z0-9._-]{1,128})$`)
)

func (s *Service) tokenMatches(candidate string) bool {
	return len(candidate) == len(s.token) && subtle.ConstantTimeCompare([]byte(candidate), []byte(s.token)) == 1
}

// ParseRemotePath is parseRemotePath: the host and the rest of
// `<prefix><token>/<host><rest>`, ok false where Node returns null. The
// input holds no line terminators (callers defer those), where JS's `.`
// and Go's would differ.
func (s *Service) ParseRemotePath(pathAndQuery string) (host, rest string, ok bool) {
	if !strings.HasPrefix(pathAndQuery, Prefix) {
		return "", "", false
	}
	m := tailRe.FindStringSubmatch(pathAndQuery[len(Prefix):])
	if m == nil || !s.tokenMatches(m[1]) {
		return "", "", false
	}
	rest = m[3]
	pathname, _, _ := strings.Cut(rest, "?")
	decoded, good := jsurl.DecodeURIComponent(pathname)
	if !good {
		return "", "", false
	}
	if strings.Contains(decoded, "..") || strings.Contains(decoded, `\`) {
		return "", "", false
	}
	allowed := herdrAPIRe.MatchString(decoded) ||
		herdrWSRe.MatchString(decoded) ||
		decoded == "/api/health" || // whether it has a desktop to show (desktop-native internal/herdr/display.go)
		decoded == "/ws/screen" ||
		decoded == "/ws/chrome" ||
		simAPIRe.MatchString(decoded) ||
		simWSRe.MatchString(decoded)
	if !allowed {
		return "", "", false
	}
	return m[2], rest, true
}

// Register adds the HTTP route (ALMA_NODE_HERDR_REMOTE_HTTP=1 keeps it in
// Node). Express mounts it with app.use, so it takes every method; cors()
// answers OPTIONS before it, and other methods stay with Node.
func (s *Service) Register(r *router.Registry) {
	if !HTTPEnabled() {
		return
	}
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		r.Handle(m, Prefix+"{*rest}", Group, true, s.serveHTTP)
	}
}

// plainTarget reports a request target of printable ASCII with no
// fragment: what Express's originalUrl and the WHATWG parser leave as is.
func plainTarget(t string) bool {
	for i := 0; i < len(t); i++ {
		if c := t[i]; c <= 0x20 || c >= 0x7f || c == '#' {
			return false
		}
	}
	return true
}

func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	// The pattern matched case-insensitively; Node's body parsers skip the
	// route on a case-sensitive req.path match only, and express.raw runs
	// before the handler (inflating, or refusing an encoding or a body over
	// 30mb): those cases stay with Node.
	uri := r.RequestURI
	if !strings.HasPrefix(uri, Prefix) || !plainTarget(uri) {
		return httpx.ErrDefer
	}
	if over || len(body) > rawLimit || len(r.Header.Values("Content-Encoding")) > 0 {
		return httpx.ErrDefer
	}
	errObj := jsonx.NewObject()
	if _, _, ok := s.ParseRemotePath(uri); !ok {
		errObj.Set("code", "not_found")
		errObj.Set("message", "unknown remote path")
	} else {
		// tunnelFor: no tunnel is ever configured in this server.
		errObj.Set("code", "unknown_host")
		errObj.Set("message", "Remote herdr is not available")
	}
	o := jsonx.NewObject()
	o.Set("error", errObj)
	httpx.JSON(w, r, http.StatusNotFound, o)
	return nil
}

// OwnsSocket reports a WebSocket upgrade handleHerdrRemoteSocket takes:
// pathname is `new URL(req.url, base).pathname` of the request. A target
// that is not origin-form, or a Host the URL constructor might reject,
// stays with Node.
func OwnsSocket(r *http.Request, pathname string) bool {
	if !strings.HasPrefix(pathname, Prefix) {
		return false
	}
	t := r.RequestURI
	if !strings.HasPrefix(t, "/") || strings.HasPrefix(t, "//") || !plainTarget(t) {
		return false
	}
	return plainHost(r.Host)
}

func plainHost(h string) bool {
	if h == "" {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == ':') {
			return false
		}
	}
	return true
}

// ServeWS answers a socket OwnsSocket took: Node closes it 4403 for a
// revoked device, else 4404 with the reason. Its search never changes the
// answer (the pathname holds no '?', and the parser's `.*` stops at none
// of the query's characters), so the pathname alone is parsed.
func (s *Service) ServeWS(w http.ResponseWriter, r *http.Request, pathname string, revoked bool) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	if revoked {
		_ = conn.Close(4403, "device_revoked")
		return
	}
	if _, _, ok := s.ParseRemotePath(pathname); !ok {
		_ = conn.Close(4404, "unknown remote path")
		return
	}
	_ = conn.Close(4404, "unknown host")
}
