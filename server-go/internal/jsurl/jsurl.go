// Package jsurl reproduces the two URL parsers Node's web tools read pages
// with: domino's RFC 3986 resolver (an anchor's .href) and a conservative
// subset of WHATWG `new URL()` for http(s) URLs.
//
// The WHATWG side answers only where it is sure to agree with Node; anything
// it does not model (userinfo, IPv6, IDN, percent-encoded or unusual hosts,
// dot segments, …) comes back with sure=false so the caller can hand the
// whole call to Node.
package jsurl

import (
	"encoding/base64"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ---- domino URL.js ----

type dURL struct {
	scheme, username, password, host, port, path, query, fragment *string
}

func sp(s string) *string { return &s }

func trimHTMLSpace(s string) string {
	return strings.Trim(s, " \t\n\r\f")
}

var portPattern = lazyre.New(`:[0-9]+$`)

// parseD is domino's `new URL(url)`.
func parseD(url string) dURL {
	var u dURL
	if url == "" {
		return u
	}
	s := trimHTMLSpace(url)
	// URL.pattern; only a fragment holding a line terminator makes it fail.
	rest := s
	var scheme, auth, path, query, frag string
	var hasAuth, hasQuery, hasFrag bool
	if i := strings.IndexAny(rest, ":/?#"); i > 0 && rest[i] == ':' {
		scheme, rest = rest[:i], rest[i+1:]
	}
	if strings.HasPrefix(rest, "//") {
		hasAuth = true
		rest = rest[2:]
		i := strings.IndexAny(rest, "/?#")
		if i < 0 {
			i = len(rest)
		}
		auth, rest = rest[:i], rest[i:]
	}
	i := strings.IndexAny(rest, "?#")
	if i < 0 {
		i = len(rest)
	}
	path, rest = rest[:i], rest[i:]
	if strings.HasPrefix(rest, "?") {
		hasQuery = true
		rest = rest[1:]
		j := strings.IndexByte(rest, '#')
		if j < 0 {
			j = len(rest)
		}
		query, rest = rest[:j], rest[j:]
	}
	if strings.HasPrefix(rest, "#") {
		hasFrag = true
		frag = rest[1:]
		if strings.ContainsAny(frag, "\n\r  ") {
			return dURL{}
		}
	}
	if scheme != "" {
		u.scheme = sp(scheme)
	}
	if hasAuth && auth != "" {
		// URL.userinfoPattern /^([^@:]*)(:([^@]*))?@/
		if at := strings.IndexByte(auth, '@'); at >= 0 {
			ui := auth[:at]
			c := strings.IndexByte(ui, ':')
			if c < 0 {
				u.username = sp(ui)
				auth = auth[at+1:]
			} else {
				u.username = sp(ui[:c])
				u.password = sp(ui[c+1:])
				auth = auth[at+1:]
			}
		}
		if portPattern.MatchString(auth) {
			pos := strings.LastIndexByte(auth, ':')
			u.host = sp(auth[:pos])
			u.port = sp(auth[pos+1:])
		} else {
			u.host = sp(auth)
		}
	}
	if path != "" {
		u.path = sp(path)
	}
	if hasQuery {
		u.query = sp(query)
	}
	if hasFrag {
		u.fragment = sp(frag)
	}
	return u
}

func truthy(p *string) bool { return p != nil && *p != "" }

func (u dURL) String() string {
	var b strings.Builder
	if u.scheme != nil {
		b.WriteString(*u.scheme + ":")
	}
	if truthy(u.scheme) {
		b.WriteString("//")
		if truthy(u.username) || truthy(u.password) {
			if u.username != nil {
				b.WriteString(*u.username)
			}
			if truthy(u.password) {
				b.WriteString(":" + *u.password)
			}
			b.WriteByte('@')
		}
		if truthy(u.host) {
			b.WriteString(*u.host)
		}
	}
	if u.port != nil {
		b.WriteString(":" + *u.port)
	}
	if u.path != nil {
		b.WriteString(*u.path)
	}
	if u.query != nil {
		b.WriteString("?" + *u.query)
	}
	if u.fragment != nil {
		b.WriteString("#" + *u.fragment)
	}
	return b.String()
}

var lastSegment = lazyre.New(`/?[^/]*$`)

func removeDotSegments(p *string) *string {
	if !truthy(p) {
		return p
	}
	path := *p
	out := ""
	for len(path) > 0 {
		if path == "." || path == ".." {
			break
		}
		switch {
		case strings.HasPrefix(path, "../"):
			path = path[3:]
		case strings.HasPrefix(path, "./"):
			path = path[2:]
		case strings.HasPrefix(path, "/./"):
			path = "/" + path[3:]
		case path == "/.":
			path = "/"
		case strings.HasPrefix(path, "/../") || path == "/..":
			if len(path) > 4 {
				path = "/" + path[4:]
			} else {
				path = "/"
			}
			if loc := lastSegment.FindStringIndex(out); loc != nil {
				out = out[:loc[0]] + out[loc[1]:]
			}
		default:
			seg := path
			start := 0
			if strings.HasPrefix(seg, "/") {
				start = 1
			}
			if j := strings.IndexByte(seg[start:], '/'); j >= 0 {
				seg = seg[:start+j]
			}
			out += seg
			path = path[len(seg):]
		}
	}
	return &out
}

// Resolve is domino's `new URL(base).resolve(relative)`.
func Resolve(base, relative string) string {
	b := parseD(base)
	r := parseD(relative)
	var t dURL
	if r.scheme != nil {
		t = dURL{scheme: r.scheme, username: r.username, password: r.password, host: r.host, port: r.port,
			path: removeDotSegments(r.path), query: r.query}
	} else {
		t.scheme = b.scheme
		if r.host != nil {
			t.username, t.password, t.host, t.port = r.username, r.password, r.host, r.port
			t.path = removeDotSegments(r.path)
			t.query = r.query
		} else {
			t.username, t.password, t.host, t.port = b.username, b.password, b.host, b.port
			if !truthy(r.path) {
				t.path = b.path
				if r.query != nil {
					t.query = r.query
				} else {
					t.query = b.query
				}
			} else {
				if strings.HasPrefix(*r.path, "/") {
					t.path = removeDotSegments(r.path)
				} else {
					var merged string
					if b.host != nil && !truthy(b.path) {
						merged = "/" + *r.path
					} else {
						bp := ""
						if b.path != nil {
							bp = *b.path
						}
						if k := strings.LastIndexByte(bp, '/'); k < 0 {
							merged = *r.path
						} else {
							merged = bp[:k+1] + *r.path
						}
					}
					t.path = removeDotSegments(&merged)
				}
				t.query = r.query
			}
		}
	}
	t.fragment = r.fragment
	return t.String()
}

// DocumentBaseURL is domino's document._documentBaseURL for a document at
// address whose first base[href] (if any) carries baseHref.
func DocumentBaseURL(address string, baseHref *string) string {
	url := address
	if url == "about:blank" {
		url = "/"
	}
	if baseHref != nil {
		return Resolve(url, *baseHref)
	}
	return url
}

// ---- WHATWG new URL() (conservative) ----

// URL is a parsed WHATWG URL. For a non-special scheme only Protocol and
// Href are meaningful (hostname "").
type URL struct {
	Protocol string // "https:"
	Hostname string
	Port     string // "" when default or absent
	Pathname string
	Search   string // "" or "?…" (as URL.search; a bare "?" gives "")
	query    *string
	fragment *string
	opaque   string // non-special: everything after the scheme
}

// Href is url.href (url.toString()).
func (u *URL) Href() string {
	if u.Protocol != "http:" && u.Protocol != "https:" {
		return u.Protocol + u.opaque
	}
	var b strings.Builder
	b.WriteString(u.Protocol + "//" + u.Hostname)
	if u.Port != "" {
		b.WriteString(":" + u.Port)
	}
	b.WriteString(u.Pathname)
	if u.query != nil {
		b.WriteString("?" + *u.query)
	}
	if u.fragment != nil {
		b.WriteString("#" + *u.fragment)
	}
	return b.String()
}

// Get is url.searchParams.get(name): ok=false for null.
func (u *URL) Get(name string) (string, bool) {
	if u.query == nil {
		return "", false
	}
	for _, pair := range strings.Split(*u.query, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		if formDecode(k) == name {
			return formDecode(v), true
		}
	}
	return "", false
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func percentDecodeBytes(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			h, ok1 := unhex(s[i+1])
			l, ok2 := unhex(s[i+2])
			if ok1 && ok2 {
				out = append(out, h<<4|l)
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return out
}

// formDecode is application/x-www-form-urlencoded name/value decoding:
// '+' → space, percent-decode, UTF-8 decode without BOM handling.
func formDecode(s string) string {
	return decodeUTF8Lossy(percentDecodeBytes(strings.ReplaceAll(s, "+", " ")))
}

// decodeUTF8Lossy is the WHATWG "UTF-8 decode without BOM".
func decodeUTF8Lossy(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return whatwgUTF8(b)
}

// DecodeUTF8 is Buffer#toString('utf8') (and StringDecoder's text): no BOM
// dropped, each maximal invalid subpart one U+FFFD.
func DecodeUTF8(b []byte) string { return decodeUTF8Lossy(b) }

// TextDecode is new TextDecoder('utf8').decode(b): a leading BOM dropped,
// each maximal invalid subpart one U+FFFD.
func TextDecode(b []byte) string {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	return decodeUTF8Lossy(b)
}

// whatwgUTF8 is the Encoding Standard's UTF-8 decoder in replacement mode
// (Go's utf8.DecodeRune would give one U+FFFD per byte of a truncated
// sequence; the standard gives one per maximal subpart).
func whatwgUTF8(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b))
	need, seen := 0, 0
	var lower, upper byte = 0x80, 0xBF
	var cp rune
	for i := 0; i < len(b); i++ {
		c := b[i]
		if need == 0 {
			switch {
			case c <= 0x7F:
				sb.WriteByte(c)
			case c >= 0xC2 && c <= 0xDF:
				need, cp = 1, rune(c&0x1F)
			case c >= 0xE0 && c <= 0xEF:
				if c == 0xE0 {
					lower = 0xA0
				} else if c == 0xED {
					upper = 0x9F
				}
				need, cp = 2, rune(c&0xF)
			case c >= 0xF0 && c <= 0xF4:
				if c == 0xF0 {
					lower = 0x90
				} else if c == 0xF4 {
					upper = 0x8F
				}
				need, cp = 3, rune(c&0x7)
			default:
				sb.WriteRune(utf8.RuneError)
			}
			continue
		}
		if c < lower || c > upper {
			need, seen, cp = 0, 0, 0
			lower, upper = 0x80, 0xBF
			sb.WriteRune(utf8.RuneError)
			i-- // reprocess this byte
			continue
		}
		lower, upper = 0x80, 0xBF
		cp = cp<<6 | rune(c&0x3F)
		seen++
		if seen == need {
			sb.WriteRune(cp)
			need, seen, cp = 0, 0, 0
		}
	}
	if need != 0 {
		sb.WriteRune(utf8.RuneError)
	}
	return sb.String()
}

// DecodeURIComponent is JS decodeURIComponent; ok=false where it throws.
func DecodeURIComponent(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			out = append(out, s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", false
		}
		h, ok1 := unhex(s[i+1])
		l, ok2 := unhex(s[i+2])
		if !ok1 || !ok2 {
			return "", false
		}
		out = append(out, h<<4|l)
		i += 2
	}
	if !utf8.Valid(out) {
		return "", false
	}
	return string(out), true
}

func isC0OrSpace(r rune) bool { return r <= 0x20 }

var schemeRe = lazyre.New(`^[a-zA-Z][a-zA-Z0-9+.\-]*:`)

// Parse is `new URL(input)` with no base. ok reports a URL (false: it
// throws); sure=false means the input is outside what this port models.
func Parse(input string) (u *URL, ok, sure bool) {
	if !utf8.ValidString(input) {
		return nil, false, false
	}
	s := strings.TrimFunc(input, isC0OrSpace)
	if strings.ContainsAny(s, "\t\n\r") {
		s = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	}
	m := schemeRe.FindString(s)
	if m == "" {
		// No scheme and no base: a relative reference throws.
		return nil, false, true
	}
	scheme := strings.ToLower(m[:len(m)-1])
	rest := s[len(m):]
	if scheme != "http" && scheme != "https" {
		if strings.HasPrefix(rest, "//") || scheme == "file" || scheme == "ws" || scheme == "wss" || scheme == "ftp" {
			return nil, false, false
		}
		// An opaque path: Node keeps it, percent-encoding only controls and
		// non-ASCII (not modelled: unsure then).
		for i := 0; i < len(rest); i++ {
			if rest[i] < 0x20 || rest[i] >= 0x7F {
				return nil, false, false
			}
		}
		if strings.Contains(rest, "#") || strings.Contains(rest, "?") || strings.HasSuffix(rest, " ") {
			return nil, false, false
		}
		return &URL{Protocol: scheme + ":", opaque: rest}, true, true
	}
	rest = strings.TrimLeft(rest, `/\`)
	end := strings.IndexAny(rest, `/\?#`)
	if end < 0 {
		end = len(rest)
	}
	auth := rest[:end]
	rest = rest[end:]
	if strings.ContainsAny(auth, "@[]") {
		return nil, false, false
	}
	host, port := auth, ""
	if c := strings.LastIndexByte(auth, ':'); c >= 0 {
		host, port = auth[:c], auth[c+1:]
		if strings.Contains(host, ":") {
			return nil, false, false
		}
		for i := 0; i < len(port); i++ {
			if port[i] < '0' || port[i] > '9' {
				return nil, false, true
			}
		}
		if port != "" {
			digits := strings.TrimLeft(port, "0")
			if len(digits) > 5 {
				return nil, false, true
			}
			n := 0
			if digits != "" {
				n, _ = strconv.Atoi(digits)
			}
			if n > 65535 {
				return nil, false, true
			}
			if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
				port = ""
			} else {
				port = strconv.Itoa(n)
			}
		}
	}
	if host == "" {
		return nil, false, true
	}
	h, hostSure := hostOf(host)
	if !hostSure {
		return nil, false, false
	}
	u = &URL{Protocol: scheme + ":", Hostname: h, Port: port}

	pathEnd := strings.IndexAny(rest, "?#")
	if pathEnd < 0 {
		pathEnd = len(rest)
	}
	path := strings.ReplaceAll(rest[:pathEnd], `\`, "/")
	rest = rest[pathEnd:]
	if path == "" {
		path = "/"
	}
	for _, seg := range strings.Split(path[1:], "/") {
		if isDotSeg(strings.ToLower(seg)) {
			return nil, false, false
		}
	}
	enc, pathSure := encodeSet(path, pathSet)
	if !pathSure {
		return nil, false, false
	}
	u.Pathname = enc
	if strings.HasPrefix(rest, "?") {
		q := rest[1:]
		j := strings.IndexByte(q, '#')
		if j < 0 {
			j = len(q)
		}
		qe, _ := encodeSet(q[:j], querySet)
		u.query = &qe
		if qe != "" {
			u.Search = "?" + qe
		}
		rest = q[j:]
	}
	if strings.HasPrefix(rest, "#") {
		fe, _ := encodeSet(rest[1:], fragmentSet)
		u.fragment = &fe
	}
	return u, true, true
}

func isDotSeg(l string) bool {
	switch l {
	case ".", "..", "%2e", ".%2e", "%2e.", "%2e%2e":
		return true
	}
	return false
}

const upperHex = "0123456789ABCDEF"

type encSet int

const (
	pathSet encSet = iota
	querySet
	fragmentSet
)

// encodeSet percent-encodes s with the WHATWG set; sure=false for a
// character whose handling differs across Node versions ('^' in a path).
func encodeSet(s string, set encSet) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		enc := c < 0x21 || c >= 0x7F || c == '"' || c == '<' || c == '>'
		switch set {
		case pathSet:
			if c == '^' || c == '|' {
				return "", false
			}
			enc = enc || c == '`' || c == '{' || c == '}' || c == '#' || c == '?'
		case querySet:
			enc = enc || c == '\'' || c == '#'
		case fragmentSet:
			enc = enc || c == '`'
		}
		if enc {
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&15])
		} else {
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// hostOf lower-cases an ASCII domain; sure=false for anything that would go
// through IDNA, IPv4 number parsing or a forbidden-code-point check.
func hostOf(h string) (string, bool) {
	h = strings.ToLower(h)
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return "", false
		}
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if strings.HasPrefix(l, "xn--") {
			return "", false
		}
	}
	last := labels[len(labels)-1]
	if last == "" && len(labels) > 1 {
		last = labels[len(labels)-2]
	}
	if endsInNumber(last) {
		if canonicalIPv4(h) {
			return h, true
		}
		return "", false
	}
	return h, true
}

func endsInNumber(l string) bool {
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, "0x") {
		return true
	}
	for i := 0; i < len(l); i++ {
		if l[i] < '0' || l[i] > '9' {
			return false
		}
	}
	return true
}

func canonicalIPv4(h string) bool {
	parts := strings.Split(h, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 || (len(p) > 1 && p[0] == '0') {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

// DecodeBase64URLUTF8 is Buffer.from(s, 'base64url').toString('utf8') for
// the inputs it models (sure=false otherwise).
func DecodeBase64URLUTF8(s string) (string, bool) {
	s = strings.TrimRight(s, "=")
	if len(s)%4 == 1 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		// Non-zero trailing bits: Node ignores them, Go refuses.
		return "", false
	}
	if !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

// NodeBase64 is Buffer.from(s, 'base64'): both alphabets, any other
// character skipped, decoding stops at the first '='.
func NodeBase64(s string) []byte {
	vals := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v byte
		switch {
		case c >= 'A' && c <= 'Z':
			v = c - 'A'
		case c >= 'a' && c <= 'z':
			v = c - 'a' + 26
		case c >= '0' && c <= '9':
			v = c - '0' + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		case c == '=':
			i = len(s)
			continue
		default:
			continue
		}
		vals = append(vals, v)
	}
	out := make([]byte, 0, len(vals)*3/4+2)
	i := 0
	for ; i+4 <= len(vals); i += 4 {
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12 | uint32(vals[i+2])<<6 | uint32(vals[i+3])
		out = append(out, byte(n>>16), byte(n>>8), byte(n))
	}
	switch len(vals) - i {
	case 2:
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12
		out = append(out, byte(n>>16))
	case 3:
		n := uint32(vals[i])<<18 | uint32(vals[i+1])<<12 | uint32(vals[i+2])<<6
		out = append(out, byte(n>>16), byte(n>>8))
	}
	return out
}
