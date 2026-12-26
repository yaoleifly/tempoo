package turns

// WebFetch in a Go turn: webFetch.ts's headless branch (ALMA_HEADLESS=1,
// where the tool fetches over the network instead of a hidden window). The
// page is read with networkFetch (the stored network settings) and the tool
// cookie jar, and converted by htmlmd, which is Turndown's port. Whatever
// this does not reproduce -- the system proxy, a br body, a page Turndown's
// port refuses, a URL WHATWG and Go might read apart -- goes to Node.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

const (
	webFetchMaxMarkdownChars = 60_000
	webJSWarning             = "[Warning: This page appears to require JavaScript rendering. The extracted content may be incomplete.]\n\n"
)

// webGet is networkFetch(url, {headers}) for the web tools: the result, or
// a nativeToolError carrying Node's rejection message, or errNativeFallback.
func (t *turn) webGet(ctx context.Context, rawURL string, headers []providers.Header) (*providers.FetchResult, error) {
	u, ok, sure := jsurl.Parse(rawURL)
	if !sure || !ok || (u.Protocol != "http:" && u.Protocol != "https:") {
		return nil, errNativeFallback
	}
	if t.r.ToolCookies != nil {
		cookie, err := t.r.ToolCookies(u.Protocol, u.Hostname, u.Pathname)
		if err != nil {
			return nil, errNativeFallback
		}
		if cookie != "" {
			headers = append(headers, providers.Header{Name: "Cookie", Value: cookie})
		}
	}
	res, err := providers.NetForwardVia(ctx, t.r.DB, webSearchProxy(ctx, t.r.DB), "GET", rawURL, headers, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if providers.IsFetchError(err) {
			return nil, &nativeToolError{Msg: err.Error()}
		}
		return nil, errNativeFallback
	}
	return res, nil
}

func (t *turn) nativeWebFetch(ctx context.Context, in *jsjson.Object) (any, error) {
	if _, _, ok := intField(in, "max_bytes"); !ok {
		return nil, errNativeFallback
	}
	m, err := t.newMCPWeb(ctx)
	if err != nil {
		return nil, err
	}
	if m != nil {
		out, ok, err := t.fetchViaMCP(ctx, m, in.GetString("url"), in.GetString("prompt"))
		if err != nil || ok {
			return out, err
		}
	}
	dsErr := ""
	if webDeepSeekInGo() {
		out, ok, msg, err := t.fetchViaDeepSeek(ctx, in.GetString("url"), in.GetString("prompt"))
		if err != nil || ok {
			return out, err
		}
		dsErr = msg
	}
	out, err := webFetchRun(ctx, t.webGet, in)
	return deepSeekThenDirect(dsErr, out, err)
}

// deepSeekThenDirect: a page DeepSeek could not fetch that fails here too
// names both reasons.
func deepSeekThenDirect(dsErr string, out any, err error) (any, error) {
	var te *nativeToolError
	if dsErr != "" && errors.As(err, &te) && !te.Aborted {
		return nil, &nativeToolError{Msg: dsErr + " Fetching it directly failed too: " + te.Msg}
	}
	return out, err
}

func webFetchRun(ctx context.Context, get func(context.Context, string, []providers.Header) (*providers.FetchResult, error), in *jsjson.Object) (any, error) {
	rawURL := in.GetString("url")
	prompt := in.GetString("prompt")
	maxBytes := 200_000
	if n, has, ok := intField(in, "max_bytes"); !ok {
		return nil, errNativeFallback
	} else if has {
		maxBytes = n
	}
	res, err := get(ctx, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, &nativeToolError{Msg: "Failed to fetch " + rawURL + ": " + strconv.Itoa(res.Status) + " " + res.StatusText}
	}
	body := res.Body
	if len(body) > maxBytes {
		body = body[:maxBytes]
	}
	page := jsurl.TextDecode(body)
	var contentType any // headers.get('content-type'): null when absent
	ctHTML := false
	if vals, has := res.Header["Content-Type"]; has && len(vals) > 0 {
		ct := strings.Join(vals, ", ")
		if !isASCIIString(ct) {
			return nil, errNativeFallback
		}
		contentType = ct
		ctHTML = strings.Contains(strings.ToLower(ct), "html")
	}
	markdown := page
	if ctHTML {
		md, err := htmlmd.ToMarkdown(page)
		if err != nil {
			return nil, errNativeFallback
		}
		markdown = md
	}
	return webFetchOutput(rawURL, contentType, markdown, prompt)
}

// webFetchOutput is webFetch.ts webFetchOutput: the page's markdown as the
// tool's result (contentType a string, or nil for null).
func webFetchOutput(rawURL string, contentType any, markdown, prompt string) (any, error) {
	if htmlmd.UTF16Len(jsStripSpace(markdown)) < 50 {
		markdown = webJSWarning + markdown
	}
	truncated := htmlmd.UTF16Len(markdown) > webFetchMaxMarkdownChars
	sliced := markdown
	if truncated {
		p, ok := htmlmd.UTF16Prefix(markdown, webFetchMaxMarkdownChars)
		if !ok {
			return nil, errNativeFallback
		}
		sliced = p + "\n…"
	}
	highlights := webFetchHighlights(sliced, prompt)
	hl := make([]any, len(highlights))
	for i, h := range highlights {
		hl[i] = h
	}
	out := jsjson.NewObject()
	out.Set("url", rawURL)
	out.Set("contentType", contentType)
	out.Set("markdown", sliced)
	out.Set("truncated", truncated)
	out.Set("summary", webFetchSummary(sliced))
	out.Set("highlights", hl)
	out.Set("retrievedAt", jsISOTime(time.Now()))
	return out, nil
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// jsStripSpace is s.replace(/\s+/g, ”).
func jsStripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if htmlmd.IsJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

// webFetchSummary is webFetch.ts buildSummary.
func webFetchSummary(md string) string {
	var lines []string
	for _, l := range strings.Split(md, "\n") {
		if l != "" {
			lines = append(lines, l)
			if len(lines) == 5 {
				break
			}
		}
	}
	return strings.Join(lines, " ")
}

var promptTokenSplit = lazyre.New(`[^a-zA-Z0-9]+`)

// jsLower is String.prototype.toLowerCase where it matters for matching an
// ASCII keyword: U+0130 lowers to "i̇" (Go's simple mapping gives "i").
func jsLower(s string) string {
	if strings.ContainsRune(s, 'İ') {
		s = strings.ReplaceAll(s, "İ", "i̇")
	}
	return strings.ToLower(s)
}

// webFetchHighlights is webFetch.ts extractHighlights.
func webFetchHighlights(md, prompt string) []string {
	seen := map[string]bool{}
	var keywords []string
	for _, tok := range promptTokenSplit.Split(prompt, -1) {
		if len(tok) >= 4 && !seen[tok] {
			seen[tok] = true
			keywords = append(keywords, tok)
		}
	}
	if len(keywords) > 5 {
		keywords = keywords[:5]
	}
	if len(keywords) == 0 {
		return []string{}
	}
	var lines []string
	for _, l := range strings.Split(md, "\n") {
		if l = htmlmd.JSTrim(l); l != "" {
			lines = append(lines, l)
		}
	}
	out := []string{}
	for _, kw := range keywords {
		lk := strings.ToLower(kw)
		for _, l := range lines {
			if strings.Contains(jsLower(l), lk) {
				out = append(out, "("+kw+") "+l)
				break
			}
		}
		if len(out) >= 5 {
			break
		}
	}
	return out
}
