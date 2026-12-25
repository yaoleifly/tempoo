package system

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// site-icon.ts limits.
const (
	iconPx       = 64
	maxHTMLBytes = 1024 * 1024
	maxIconBytes = 2 * 1024 * 1024
	maxSVGBytes  = 100 * 1024
	// UA is site-icon.ts's User-Agent.
	UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"
)

// Fetched is fetchLimited's answer.
type Fetched struct {
	Body     []byte
	Type     string // content-type, lowercased
	FinalURL string // res.url
}

// FetchFunc is fetchLimited(url, maxBytes): nil for a network error, a
// timeout, a non-2xx answer or a body over maxBytes. ok=false is an answer
// this port does not read as undici does (a br body, say): the request is
// left to Node.
type FetchFunc func(ctx context.Context, url string, maxBytes int) (f *Fetched, ok bool)

func (s *Service) fetch(ctx context.Context, u string, max int) (*Fetched, error) {
	f, ok := s.Fetch(ctx, u, max)
	if !ok {
		return nil, errUnported
	}
	return f, nil
}

// errUnported: an input whose WHATWG URL handling this port does not
// reproduce; the request is left to Node.
var errUnported = errors.New("system: unported URL")

// webURL is a parsed http(s) URL of the subset whose WHATWG parse and
// serialization this port reproduces.
type webURL struct {
	scheme, host, port, path, query, fragment string // query/fragment include ? and #
}

func (u *webURL) origin() string {
	s := u.scheme + "://" + u.host
	if u.port != "" {
		s += ":" + u.port
	}
	return s
}

// href is url.href.
func (u *webURL) href() string { return u.origin() + u.path + u.query + u.fragment }

// hostRe is a hostname that WHATWG keeps as is once lowercased: ASCII
// letters, digits, hyphens and dots, not punycode.
var hostRe = lazyre.New(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.?$`)

var dottedQuad = lazyre.New(`^(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])(\.(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}$`)

// urlByte is the ASCII WHATWG copies unchanged into a special URL's path,
// query and fragment.
func urlByte(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	return strings.IndexByte("-._~!$&()*+,;=:@/%", c) >= 0
}

// parseHost checks an authority's host and port. ok=false: not
// reproduced.
func parseAuthority(auth, scheme string) (host, port string, ok bool) {
	if strings.ContainsAny(auth, "@[]") {
		return "", "", false
	}
	host = auth
	if i := strings.IndexByte(auth, ':'); i >= 0 {
		host, port = auth[:i], auth[i+1:]
		if port == "" || len(port) > 5 || strings.Trim(port, "0123456789") != "" || (port[0] == '0' && len(port) > 1) {
			return "", "", false
		}
		n, _ := strconv.Atoi(port)
		if n > 65535 {
			return "", "", false
		}
		if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
			port = ""
		}
	}
	if !hostRe.MatchString(host) {
		return "", "", false
	}
	host = strings.ToLower(host)
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	for _, l := range labels {
		if strings.HasPrefix(l, "xn--") {
			return "", "", false
		}
	}
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		// A host ending in a number is IPv4 to WHATWG (octal, hex and
		// short forms included): only a plain dotted quad is kept.
		if !dottedQuad.MatchString(host) {
			return "", "", false
		}
	}
	return host, port, true
}

// splitTail cuts "path?query#fragment".
func splitTail(s string) (path, query, fragment string, ok bool) {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !urlByte(c) && c != '?' && c != '#' {
			return "", "", "", false
		}
	}
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s, fragment = s[:i], s[i:]
	}
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s, query = s[:i], s[i:]
	}
	return s, query, fragment, true
}

// normalizePath is the path through WHATWG's dot-segment handling, for
// paths without percent-encoded dots.
func normalizePath(p string) (string, bool) {
	if strings.Contains(strings.ToLower(p), "%2e") {
		return "", false
	}
	if p == "" {
		return "/", true
	}
	segs := strings.Split(p[1:], "/")
	var out []string
	for i, s := range segs {
		lastSeg := i == len(segs)-1
		switch s {
		case ".":
			if lastSeg {
				out = append(out, "")
			}
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if lastSeg {
				out = append(out, "")
			}
		default:
			out = append(out, s)
		}
	}
	return "/" + strings.Join(out, "/"), true
}

// parseAbsolute is new URL(s) for an absolute http(s) URL. err is
// errUnported where this port does not reproduce WHATWG; u=nil, err=nil
// is a URL that parses to some other scheme (or throws).
func parseAbsolute(s string) (*webURL, error) {
	scheme, rest, found := strings.Cut(s, "://")
	if !found {
		return nil, errUnported
	}
	scheme = strings.ToLower(scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errUnported
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	host, port, ok := parseAuthority(rest[:end], scheme)
	if !ok {
		return nil, errUnported
	}
	path, query, fragment, ok := splitTail(rest[end:])
	if !ok {
		return nil, errUnported
	}
	if path, ok = normalizePath(path); !ok {
		return nil, errUnported
	}
	return &webURL{scheme: scheme, host: host, port: port, path: path, query: query, fragment: fragment}, nil
}

var schemeStart = lazyre.New(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// resolveRef is site-icon.ts resolve(href, base): the http(s) href, or ""
// when the URL is malformed or of another scheme. err is errUnported for
// an href this port does not resolve as WHATWG does.
func resolveRef(href string, base *webURL) (string, error) {
	for i := 0; i < len(href); i++ {
		if c := href[i]; c <= 0x20 || c == '\\' || c >= 0x7f {
			return "", errUnported // stripping, backslashes, encoding
		}
	}
	if m := schemeStart.FindString(href); m != "" {
		scheme := strings.ToLower(m[:len(m)-1])
		if scheme != "http" && scheme != "https" {
			// Another scheme: a URL of that protocol or a throw, null
			// either way.
			return "", nil
		}
		if !strings.HasPrefix(href[len(m):], "//") {
			return "", errUnported // "http:x" is relative to an http base
		}
		u, err := parseAbsolute(href)
		if err != nil {
			return "", err
		}
		return u.href(), nil
	}
	if strings.HasPrefix(href, "//") {
		u, err := parseAbsolute(base.scheme + ":" + href)
		if err != nil {
			return "", err
		}
		return u.href(), nil
	}
	path, query, fragment, ok := splitTail(href)
	if !ok {
		return "", errUnported
	}
	u := *base
	u.fragment = fragment
	switch {
	case path == "" && query == "":
		// "#x": the base with its fragment replaced.
	case path == "":
		u.query = query
	default:
		u.query = query
		if !strings.HasPrefix(path, "/") {
			path = base.path[:strings.LastIndexByte(base.path, '/')+1] + path
		}
		if u.path, ok = normalizePath(path); !ok {
			return "", errUnported
		}
	}
	return u.href(), nil
}

// normalizeSiteURL is normalizeSiteUrl: nil, nil for an input that is not
// an http(s) site.
func normalizeSiteURL(input string) (*webURL, error) {
	trimmed := jsonx.TrimJS(input)
	if trimmed == "" {
		return nil, nil
	}
	with := trimmed
	if m := schemeStart.FindString(trimmed); m == "" || !strings.HasPrefix(trimmed[len(m):], "//") {
		with = "https://" + trimmed
	}
	for i := 0; i < len(with); i++ {
		if c := with[i]; c <= 0x20 || c == '\\' || c >= 0x7f {
			return nil, errUnported
		}
	}
	// Another scheme parses to that protocol or throws: null either way.
	if scheme := strings.ToLower(with[:strings.IndexByte(with, ':')]); scheme != "http" && scheme != "https" {
		return nil, nil
	}
	u, err := parseAbsolute(with)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(u.host, ".") && u.host != "localhost" {
		return nil, nil
	}
	return u, nil
}

// candidate is site-icon.ts Candidate.
type candidate struct {
	url  string
	size float64
	svg  bool
}

// jsSpace is \s in a JS regular expression.
const jsSpace = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var (
	linkTag  = lazyre.New(`(?i)<link\b[^>]*>`)
	attrRes  = map[string]*regexp.Regexp{}
	sizeTok  = lazyre.New(`(?i)^(\d+)x(\d+)$`)
	svgURL   = lazyre.New(`(?i)\.svg(?:$|\?)`)
	jsSpaces = lazyre.New(jsSpace + `+`)
)

func init() {
	for _, n := range []string{"rel", "href", "type", "sizes"} {
		attrRes[n] = regexp.MustCompile(`(?i)` + jsSpace + n + jsSpace + `*=` + jsSpace + `*(?:"([^"]*)"|'([^']*)'|([^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}>]+))`)
	}
}

// attr is site-icon.ts attr: ok=false when the attribute is absent.
func attr(tag, name string) (string, bool) {
	m := attrRes[name].FindStringSubmatch(tag)
	if m == nil {
		return "", false
	}
	return m[1] + m[2] + m[3], true
}

// splitJS is s.split(/\s+/).
func splitJS(s string) []string { return jsSpaces.Split(s, -1) }

// largestSize is site-icon.ts largestSize for a string sizes.
func largestSize(sizes string) float64 {
	if sizes == "" {
		return 0
	}
	best := 0.0
	for _, tok := range splitJS(sizes) {
		if m := sizeTok.FindStringSubmatch(tok); m != nil {
			a, _ := strconv.ParseFloat(m[1], 64)
			b, _ := strconv.ParseFloat(m[2], 64)
			best = math.Max(best, math.Min(a, b))
		}
	}
	return best
}

func hasTok(list []string, t string) bool {
	for _, s := range list {
		if s == t {
			return true
		}
	}
	return false
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// parseIconLinks is site-icon.ts parseIconLinks.
func parseIconLinks(html string, base *webURL) (icons []candidate, manifest string, err error) {
	// Go's (?i) folds U+017F to s and U+212A (Kelvin) to k; a JS regexp without
	// the u flag does not.
	if strings.ContainsAny(html, "\u017f\u212a") {
		return nil, "", errUnported
	}
	for _, tag := range linkTag.FindAllString(html, -1) {
		relRaw, _ := attr(tag, "rel")
		if !isASCII(relRaw) {
			return nil, "", errUnported // toLowerCase beyond ASCII
		}
		rel := splitJS(strings.ToLower(relRaw))
		href, _ := attr(tag, "href")
		if href == "" {
			continue
		}
		u, err := resolveRef(href, base)
		if err != nil {
			return nil, "", err
		}
		if u == "" {
			continue
		}
		if hasTok(rel, "manifest") {
			if manifest == "" {
				manifest = u
			}
			continue
		}
		if hasTok(rel, "mask-icon") {
			continue
		}
		touch := hasTok(rel, "apple-touch-icon") || hasTok(rel, "apple-touch-icon-precomposed")
		if !touch && !hasTok(rel, "icon") {
			continue
		}
		typ, _ := attr(tag, "type")
		svg := strings.Contains(typ, "svg") || svgURL.MatchString(u)
		sizes, _ := attr(tag, "sizes")
		size := largestSize(sizes)
		if size == 0 && touch {
			size = 180
		}
		icons = append(icons, candidate{url: u, size: size, svg: svg})
	}
	return icons, manifest, nil
}

// manifestIcons is site-icon.ts manifestIcons.
func manifestIcons(text string, base *webURL) ([]candidate, error) {
	v, perr := jsonx.Parse([]byte(text))
	if perr != nil {
		return nil, nil
	}
	data, ok := jsonx.AsObject(v)
	if !ok {
		return nil, nil // null (a caught TypeError) or no icons property
	}
	var list []any
	switch x := data.Val("icons").(type) {
	case nil:
		return nil, nil
	case []any:
		list = x
	case string:
		return nil, nil // characters: none has a src
	default:
		return nil, nil // not iterable (a number, an object): caught
	}
	var out []candidate
	for _, item := range list {
		if item == nil {
			return nil, nil // icon.src of null: caught, nothing kept
		}
		icon, ok := jsonx.AsObject(item)
		if !ok {
			continue // a string, number, boolean or array has no src
		}
		src := icon.Val("src")
		if !jsonx.Truthy(src) {
			continue
		}
		s, ok := src.(string)
		if !ok {
			return nil, errUnported // String(src) as a URL
		}
		if p := icon.Val("purpose"); jsonx.Truthy(p) {
			ps, ok := p.(string)
			if !ok {
				return nil, nil // purpose.split: TypeError, caught
			}
			if !hasTok(splitJS(ps), "any") {
				continue
			}
		}
		u, err := resolveRef(s, base)
		if err != nil {
			return nil, err
		}
		if u == "" {
			continue
		}
		size := 0.0
		if sz := icon.Val("sizes"); jsonx.Truthy(sz) {
			ss, ok := sz.(string)
			if !ok {
				return nil, nil // sizes.split: TypeError, caught
			}
			size = largestSize(ss)
		}
		svg := false
		switch t := icon.Val("type").(type) {
		case nil:
		case string:
			svg = strings.Contains(t, "svg")
		default:
			return nil, errUnported // includes() of another type
		}
		out = append(out, candidate{url: u, size: size, svg: svg || svgURL.MatchString(u)})
	}
	return out, nil
}

// rankCandidates is site-icon.ts rankCandidates.
func rankCandidates(list []candidate) []candidate {
	seen := map[string]bool{}
	var out []candidate
	for _, c := range list {
		if !seen[c.url] {
			seen[c.url] = true
			out = append(out, c)
		}
	}
	score := func(c candidate) float64 {
		if c.svg {
			return iconPx - 1
		}
		return c.size
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	return out
}

// svgDataURL is toDataUrl on the headless server: an SVG becomes a data
// URL, and a raster is empty to the nativeImage shim ("" for both).
func svgDataURL(f *Fetched, u string) string {
	head := f.Body
	if len(head) > 256 {
		head = head[:256]
	}
	if !strings.Contains(f.Type, "svg") && !svgURL.MatchString(u) && !bytes.Contains(head, []byte("<svg")) {
		return ""
	}
	if len(f.Body) > maxSVGBytes {
		return ""
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(f.Body)
}

// finalBase is res.url as a parsed URL.
func finalBase(f *Fetched) (*webURL, error) {
	u, err := parseAbsolute(f.FinalURL)
	if err != nil {
		return nil, err
	}
	u.fragment = ""
	return u, nil
}

// findIcon is siteIcon(input): "" when none is found.
func (s *Service) findIcon(ctx context.Context, input string) (string, error) {
	site, err := normalizeSiteURL(input)
	if err != nil || site == nil {
		return "", err
	}
	var cands []candidate
	page, err := s.fetch(ctx, site.href(), maxHTMLBytes)
	if err != nil {
		return "", err
	}
	base := site
	if page != nil {
		if base, err = finalBase(page); err != nil {
			return "", err
		}
	}
	if page != nil && strings.Contains(page.Type, "html") {
		html := jsonx.DecodeUTF8(page.Body)
		icons, manifest, err := parseIconLinks(html, base)
		if err != nil {
			return "", err
		}
		cands = append(cands, icons...)
		if manifest != "" {
			m, err := s.fetch(ctx, manifest, maxHTMLBytes)
			if err != nil {
				return "", err
			}
			if m != nil {
				mu, err := parseAbsolute(manifest)
				if err != nil {
					return "", err
				}
				more, err := manifestIcons(jsonx.DecodeUTF8(m.Body), mu)
				if err != nil {
					return "", err
				}
				cands = append(cands, more...)
			}
		}
	}
	cands = append(cands, candidate{url: base.origin() + "/favicon.ico"})
	ranked := rankCandidates(cands)
	if len(ranked) > 6 {
		ranked = ranked[:6]
	}
	for _, c := range ranked {
		got, err := s.fetch(ctx, c.url, maxIconBytes)
		if err != nil {
			return "", err
		}
		if got != nil {
			if d := svgDataURL(got, c.url); d != "" {
				return d, nil
			}
		}
	}
	google := "https://www.google.com/s2/favicons?domain=" + url.QueryEscape(base.host) + "&sz=128"
	got, err := s.fetch(ctx, google, maxIconBytes)
	if err != nil || got == nil {
		return "", err
	}
	return svgDataURL(got, ""), nil
}

// siteIcon is GET /api/system/site-icon.
func (s *Service) siteIcon(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Fetch == nil {
		return httpx.ErrDefer
	}
	raw := r.URL.RawQuery
	if strings.Count(raw, "&") >= 999 || strings.Contains(raw, ";") {
		return httpx.ErrDefer
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		return httpx.ErrDefer
	}
	input := ""
	if v := vals["url"]; len(v) == 1 {
		if !utf8.ValidString(v[0]) {
			return httpx.ErrDefer
		}
		input = v[0]
	} else if len(v) > 1 {
		input = "" // an array: not a string, so null
	}
	icon := ""
	if input != "" {
		if icon, err = s.findIcon(r.Context(), input); err != nil {
			return httpx.ErrDefer
		}
	}
	if icon == "" {
		httpx.Error(w, r, 404, "No icon found")
		return nil
	}
	out := jsonx.NewObject()
	out.Set("dataUrl", icon)
	httpx.JSON(w, r, 200, out)
	return nil
}
