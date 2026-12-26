package iabfetch

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/encoding/htmlindex"

	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
)

// ToolBrowserUserAgent is network.ts TOOL_BROWSER_USER_AGENT in headless
// Node (no process.versions.chrome).
const ToolBrowserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

// Header is one request header, in the order sent.
type Header struct{ Name, Value string }

// Response is a settled networkFetch response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	// FinalURL is the last request's URL when redirects were followed, as
	// Go serialized it; "" without a redirect.
	FinalURL string
}

// FetchError is a rejection whose message is Node's.
type FetchError struct{ Msg string }

func (e *FetchError) Error() string { return e.Msg }

// HTTPDeps is IabFetchHttpDeps.
type HTTPDeps struct {
	// Fetch is networkFetch(url, {headers, redirect: 'follow', signal}):
	// a *FetchError carries Node's message; httpx.ErrDefer (or anything
	// else while ctx is live) sends the request to Node.
	Fetch func(ctx context.Context, url string, headers []Header) (*Response, error)
	// CookieFor is the tool cookie jar's Cookie header for url.
	CookieFor func(url string) (string, error)
}

// responseURL is response.url: the URL without its fragment.
func responseURL(raw string) (string, error) {
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	u, ok, sure := jsurl.Parse(raw)
	if !ok || !sure {
		return "", httpx.ErrDefer
	}
	href := u.Href()
	if i := strings.IndexByte(href, '#'); i >= 0 {
		href = href[:i]
	}
	return href, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

var (
	headerCharset = lazyre.New(`(?i)charset[` + jsWS + `]*=[` + jsWS + `]*["']?([\w.:-]+)`)
	metaCharset   = lazyre.New(`(?i)<meta[^>]+charset[` + jsWS + `]*=[` + jsWS + `]*["']?([\w.:-]+)`)
)

// charsetOf: the charset the response names, else the one its HTML
// declares near the top (the head read as TextDecoder('latin1'), which is
// windows-1252: of the high bytes only 0xA0 is a \s, and none is ASCII).
func charsetOf(contentType string, head []byte) string {
	if m := headerCharset.FindStringSubmatch(contentType); m != nil {
		return m[1]
	}
	if len(head) > 4096 {
		head = head[:4096]
	}
	var b strings.Builder
	for _, c := range head {
		switch {
		case c < 0x80:
			b.WriteByte(c)
		case c == 0xA0:
			b.WriteRune(0xA0)
		default:
			b.WriteRune(0x80)
		}
	}
	if m := metaCharset.FindStringSubmatch(b.String()); m != nil {
		return m[1]
	}
	return "utf-8"
}

// decode is new TextDecoder(charset).decode(bytes), an unknown label
// read as utf-8. A legacy decode that met bytes it cannot map defers (ICU
// and x/text may replace them differently), as do encodings Go's index
// and Node's TextDecoder treat apart.
func decode(b []byte, charset string) (string, error) {
	enc, err := htmlindex.Get(charset)
	if err != nil {
		return jsurl.TextDecode(b), nil
	}
	name, _ := htmlindex.Name(enc)
	switch name {
	case "utf-8":
		return jsurl.TextDecode(b), nil
	case "utf-16le", "utf-16be", "replacement", "x-user-defined", "":
		return "", httpx.ErrDefer
	}
	s, err := enc.NewDecoder().Bytes(b)
	if err != nil || strings.ContainsRune(string(s), '�') {
		return "", httpx.ErrDefer
	}
	return string(s), nil
}

func msDuration(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }

func timeoutMessage(ms int) string {
	return "The page did not load in " + strconv.Itoa(int(math.Round(float64(ms)/1000))) + "s."
}

// OverHTTP is fetchUrlOverHttp: url over plain HTTP, its text read out of
// the HTML.
func OverHTTP(ctx context.Context, url string, o Options, d HTTPDeps) (*jsonx.Object, error) {
	defaultEnv := o.Env == "" || strings.ToLower(jsonx.TrimJS(o.Env)) == "default"
	cookie := ""
	if defaultEnv && d.CookieFor != nil {
		c, err := d.CookieFor(url)
		if err != nil {
			return nil, httpx.ErrDefer
		}
		cookie = c
	}
	timeoutMs := clampMs(o.TimeoutMs, defaultTimeoutMs, httpMaxTimeoutMs)
	headers := []Header{
		{"User-Agent", ToolBrowserUserAgent},
		{"Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,text/plain;q=0.8,*/*;q=0.5"},
		{"Accept-Language", "en-US,en;q=0.9"},
	}
	if cookie != "" {
		headers = append(headers, Header{"Cookie", cookie})
	}
	tctx, cancel := context.WithTimeout(ctx, msDuration(timeoutMs))
	defer cancel()
	res, err := d.Fetch(tctx, url, headers)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if tctx.Err() != nil {
			return errorResult(url, timeoutMessage(timeoutMs)), nil
		}
		var fe *FetchError
		if errors.As(err, &fe) {
			return errorResult(url, fe.Msg), nil
		}
		return nil, httpx.ErrDefer
	}
	final := res.FinalURL
	if final == "" {
		final = url
	}
	finalURL, err := responseURL(final)
	if err != nil {
		return nil, err
	}
	contentType := ""
	if vals, has := res.Header["Content-Type"]; has && len(vals) > 0 {
		contentType = strings.Join(vals, ", ")
	}
	if !isASCII(contentType) {
		return nil, httpx.ErrDefer
	}
	ct := strings.ToLower(contentType)
	isHTML := ct == "" || strings.Contains(ct, "html")
	isText := isHTML || strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript")
	if !isText {
		mt, _, _ := strings.Cut(contentType, ";")
		return errorResult(url, "Not a page with text ("+jsonx.TrimJS(mt)+")."), nil
	}
	b := res.Body
	if len(b) > httpMaxBytes {
		b = b[:httpMaxBytes]
	}
	source, err := decode(b, charsetOf(contentType, b))
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject()
	out.Set("url", url)
	out.Set("finalUrl", finalURL)
	var title, text string
	if !isHTML {
		if text, err = cut(source, TextMax); err != nil {
			return nil, err
		}
	} else {
		// domino makes a CDATA section of <![CDATA[…]]> in foreign content,
		// which visibleText leaves out; x/net makes it text.
		if strings.Contains(source, "<![CDATA[") {
			return nil, httpx.ErrDefer
		}
		doc := htmlmd.Parse(source)
		title = htmlmd.JSTrim(htmlmd.Title(doc))
		root := htmlmd.Body(doc)
		if root == nil {
			root = documentElement(doc)
		}
		if text, err = cut(VisibleText(root), TextMax); err != nil {
			return nil, err
		}
	}
	out.Set("title", title)
	out.Set("text", text)
	if o.HTML {
		h, err := cut(source, HTMLMax)
		if err != nil {
			return nil, err
		}
		out.Set("html", h)
	}
	return out, nil
}
