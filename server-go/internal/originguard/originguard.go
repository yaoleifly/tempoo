// Package originguard keeps web pages out of the local API.
//
// The server listens on 127.0.0.1 without a password: whoever can run a
// program on this computer may use it. A web page is not that. The browser
// runs on this computer, though, so every page it opens can send requests
// here, and one POST to /api/terminal/exec runs a command, whether or not
// the page may read the answer. So the check is on the request, not on the
// CORS headers of its answer, and it covers WebSockets, which CORS does not.
//
// What tells a page from a program is what the browser adds and a page
// cannot change:
//
//   - Origin (every POST, fetch across origins and WebSocket): it must be
//     the server's own address, the one the request itself went to;
//   - Host: a name anyone can register (evil.example resolving to
//     127.0.0.1, DNS rebinding) would make the page same-origin;
//   - Sec-Fetch-Site, for the requests that carry no Origin: a page of
//     another site may show a picture or a clip and open a link to a page
//     (the web client, a sign-in's way back), no more.
//
// What the API answers is data, whatever its type says: Seal marks it so
// that a browser never runs it as a page of Alma's own.
//
// Programs (the apps, `alma`, curl, Node, Bun) send none of these.
// ALMA_ALLOWED_ORIGINS lets in the address of a reverse proxy, or a page
// that is meant to use the API. Node's copy is electron/origin-guard.ts;
// testdata/cases.json holds both to the same answers.
package originguard

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/httpx"
)

// EnvAllowed lists the origins (https://alma.example.com) or hosts
// (alma.example.com) let in besides the server's own, comma-separated.
const EnvAllowed = "ALMA_ALLOWED_ORIGINS"

// Message is the 403's error.
const Message = "This page may not use Alma's local API. To allow its address, set " + EnvAllowed + " on the server."

// extensionPaths are what Alma's browser extension uses: the socket's token
// and the socket, which checks it.
var extensionPaths = map[string]bool{"/api/browser-relay/config": true, "/ws/browser-relay": true}

// callbackPath is the one answer under /api that is a page: the relay
// sign-in's way back.
const callbackPath = "/api/mobile-relay/oauth-callback"

// serverPaths are the first segments that are the server's own; anything
// else is the web client or a callback page.
var serverPaths = map[string]bool{
	"api": true, "ws": true, "v1": true, "proxy": true, "anthropic-proxy": true,
	"iab-rtc-bridge": true, "__alma_go": true,
}

// The headers of an API answer: no other type than the one it names, and as
// a page no script, no request and no origin.
const (
	NoSniff   = "nosniff"
	SealedCSP = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
)

var allowedOnce = sync.OnceValue(func() []string { return parseAllowed(os.Getenv(EnvAllowed)) })

// Refuse answers r with 403 when it comes from a web page that may not use
// the API, and reports whether it did. For a page of ALMA_ALLOWED_ORIGINS it
// sets the CORS header that lets the page read the answer.
func Refuse(w http.ResponseWriter, r *http.Request) bool {
	ok, cors := check(r, allowedOnce())
	if !ok {
		httpx.Error(w, r, http.StatusForbidden, Message)
		return true
	}
	if cors != "" {
		w.Header().Set("Access-Control-Allow-Origin", cors)
		w.Header().Add("Vary", "Origin")
	}
	return false
}

// Seal marks the answer to r as data when r is for the API.
func Seal(h http.Header, r *http.Request) {
	if Sealed(r.URL.Path) {
		h.Set("X-Content-Type-Options", NoSniff)
		h.Set("Content-Security-Policy", SealedCSP)
	}
}

// Sealed reports a path whose answers Seal marks.
func Sealed(p string) bool { return cleanPath(p) != callbackPath && firstSegment(p) == "api" }

// cleanPath is p as every router here could read it: one slash between
// segments, no dots, lowercase.
func cleanPath(p string) string { return strings.ToLower(path.Clean("/" + p)) }

func firstSegment(p string) string {
	first, _, _ := strings.Cut(cleanPath(p)[1:], "/")
	return first
}

// Preview is the check for a page's own preview server, which serves one
// folder to whatever browser opens it: ok is false for a Host someone else
// can have made its own, and cors names the asking page when that page is on
// this computer too (another development server). Any other page gets no
// CORS header, so it cannot read the folder.
func Preview(r *http.Request) (ok bool, cors string) {
	host, _ := splitHost(r.Host)
	if !hostOK(host) {
		return false, ""
	}
	o := r.Header.Get("Origin")
	if _, from, _, valid := splitOrigin(o); valid && loopback(from) {
		return true, o
	}
	return true, ""
}

// StripBrowser drops what a browser says about a page from the headers of a
// request that reached Alma another way (a paired phone's tunnel): its
// sender is known already, and the page's origin is the relay's.
func StripBrowser(h http.Header) {
	h.Del("Origin")
	h.Del("Sec-Fetch-Site")
}

// check reports whether r may use the API, and the origin to name in
// Access-Control-Allow-Origin ("" for none).
func check(r *http.Request, allowed []string) (ok bool, cors string) {
	host, port := splitHost(r.Host)
	if !hostOK(host) && !listed(allowed, "", host, port) {
		return false, ""
	}
	asked := false
	for _, o := range r.Header.Values("Origin") {
		if o == "" {
			continue
		}
		asked = true
		if strings.HasPrefix(o, "chrome-extension://") {
			if !extensionPaths[r.URL.Path] {
				return false, ""
			}
			continue
		}
		scheme, oh, op, valid := splitOrigin(o)
		if !valid {
			return false, "" // null, file://, an app's own scheme
		}
		if sameHost(oh, host) && op == port {
			continue
		}
		if !listed(allowed, scheme, oh, op) {
			return false, ""
		}
		cors = o
	}
	if asked {
		return true, cors
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "cross-site", "same-site":
		return passive(r), ""
	}
	return true, ""
}

// passive reports a request a page of another site may make: opening a page
// (the web client, a sign-in's way back) and showing media.
func passive(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
	case "document":
		return strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate") &&
			(cleanPath(r.URL.Path) == callbackPath || !serverPaths[firstSegment(r.URL.Path)])
	case "image", "audio", "video":
		return true
	}
	return false
}

// hostOK reports a Host no web page can have made its own: an address, or a
// name public DNS does not hand out.
func hostOK(host string) bool {
	if host == "" {
		return true // HTTP/1.0; every browser sends one
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if !strings.Contains(host, ".") {
		return true // localhost, a container's or a computer's name
	}
	for _, suffix := range []string{".localhost", ".local", ".internal"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func sameHost(a, b string) bool { return a == b || loopback(a) && loopback(b) }

func loopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// splitHost is a Host header's name, lowercase and without brackets or the
// last dot, and its port ("" for a scheme's own).
func splitHost(s string) (host, port string) {
	host = s
	if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if port == "80" || port == "443" {
		port = ""
	}
	return host, port
}

func splitOrigin(o string) (scheme, host, port string, ok bool) {
	u, err := url.Parse(o)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", "", "", false
	}
	host, port = splitHost(u.Host)
	return u.Scheme, host, port, host != ""
}

// parseAllowed reads ALMA_ALLOWED_ORIGINS into "scheme://host:port" entries
// (no scheme: either one).
func parseAllowed(v string) []string {
	var out []string
	for _, e := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if scheme, host, port, ok := splitOrigin(e); ok {
			out = append(out, scheme+"://"+host+":"+port)
		} else if !strings.Contains(e, "://") {
			if host, port := splitHost(e); host != "" {
				out = append(out, "://"+host+":"+port)
			}
		}
	}
	return out
}

// listed reports host:port in allowed; scheme "" matches an entry of any.
func listed(allowed []string, scheme, host, port string) bool {
	for _, e := range allowed {
		s, rest, _ := strings.Cut(e, "://")
		if rest == host+":"+port && (s == "" || scheme == "" || s == scheme) {
			return true
		}
	}
	return false
}
