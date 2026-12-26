package turns

// G268: Settings → Web Search → DeepSeek in Go (electron/tools/deepseekWeb.ts,
// Discord: me9rez). WebSearch asks DeepSeek's Search API and WebFetch its
// Fetch API with the DeepSeek provider's key and address; a page DeepSeek
// cannot fetch is fetched here as before. Kill switch
// ALMA_NODE_WEB_DEEPSEEK=1 leaves the engine to Node.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

func webDeepSeekInGo() bool { return os.Getenv("ALMA_NODE_WEB_DEEPSEEK") != "1" }

// webEngineIsDeepSeek is deepseekWeb.ts's: Settings → Web Search's engine
// is DeepSeek.
func webEngineIsDeepSeek(ctx context.Context, dbf func() *sql.DB) bool {
	ws := webSearchSettings(ctx, dbf)
	return ws != nil && ws.Val("engine") == "deepseek"
}

// deepSeekCfg is DeepSeekWebConfig.
type deepSeekCfg struct {
	apiKey, base string
}

var deepSeekAPIPathRe = lazyre.New(`(?i)/(anthropic|v1)$`)

// deepSeekWebBase is the provider's address with the API path the model
// clients add removed.
func deepSeekWebBase(baseURL string) string {
	base := strings.TrimRight(htmlmd.JSTrim(baseURL), "/")
	if base == "" {
		return "https://api.deepseek.com"
	}
	base = strings.TrimRight(deepSeekAPIPathRe.ReplaceAllString(base, ""), "/")
	if base == "" {
		return "https://api.deepseek.com"
	}
	return base
}

// deepSeekWebConfig is deepSeekWebConfigFrom(getAllProviders()): the first
// enabled DeepSeek provider with a key (nil: none). A key this port does not
// split as Node does is errNativeFallback.
func deepSeekWebConfig(ctx context.Context, dbf func() *sql.DB) (*deepSeekCfg, error) {
	if dbf == nil {
		return nil, errNativeFallback
	}
	db := dbf()
	if db == nil {
		return nil, errNativeFallback
	}
	rows, err := db.QueryContext(ctx, `SELECT type, enabled, api_key, base_url FROM providers ORDER BY created_at DESC`)
	if err != nil {
		log.Printf("[DeepSeekWeb] Could not read providers: %v", err)
		return nil, nil
	}
	defer rows.Close()
	for rows.Next() {
		var typ string
		var enabled sql.NullInt64
		var key, base sql.NullString
		if err := rows.Scan(&typ, &enabled, &key, &base); err != nil {
			return nil, errNativeFallback
		}
		if typ != "deepseek" || enabled.Valid && enabled.Int64 == 0 {
			continue
		}
		if !isASCIIString(key.String) {
			return nil, errNativeFallback
		}
		if k := providers.PrimaryAPIKey(key.String); k != "" {
			if !isASCIIString(base.String) {
				return nil, errNativeFallback
			}
			return &deepSeekCfg{apiKey: k, base: deepSeekWebBase(base.String)}, nil
		}
	}
	if rows.Err() != nil {
		return nil, errNativeFallback
	}
	return nil, nil
}

// deepSeekWebError is DeepSeekWebError: a message that says what to do.
type deepSeekWebError struct{ msg string }

func (e *deepSeekWebError) Error() string { return e.msg }

// deepSeekWebErrorMessage is deepseekWeb.ts's.
func deepSeekWebErrorMessage(api string, status int, detail, base string) string {
	said := ""
	if detail != "" {
		said = " (" + detail + ")"
	}
	st := strconv.Itoa(status)
	switch status {
	case 401:
		return "DeepSeek " + api + " API: the API key was rejected (401)" + said + ". Check the DeepSeek provider's key in Settings → Providers."
	case 402:
		return "DeepSeek " + api + " API: insufficient balance (402). Top up the DeepSeek account, or switch Settings → Web Search back to Google."
	case 403:
		return "DeepSeek " + api + " API: the request was refused by DeepSeek's security policy (403)" + said + "."
	case 404:
		if api == "Fetch" {
			return "DeepSeek Fetch API: no usable content at this URL (404)" + said + "."
		}
		return "DeepSeek Search API: " + base + " has no Search API (404). It needs DeepSeek's official address or a proxy that forwards /v1/tools/search."
	case 408, 504:
		return "DeepSeek " + api + " API timed out (" + st + "). Try again."
	case 429:
		return "DeepSeek " + api + " API: too many requests (429). Wait a moment and try again."
	}
	return "DeepSeek " + api + " API failed (" + st + ")" + said + "."
}

var deepSeekTimeouts = map[string]time.Duration{"Search": 45 * time.Second, "Fetch": 60 * time.Second}

// deepSeekPost sends a request (tests replace it).
var deepSeekPost = func(ctx context.Context, dbf func() *sql.DB, url string, headers []providers.Header, body []byte) (*providers.FetchResult, error) {
	return providers.NetForward(ctx, dbf, "POST", url, headers, body)
}

// deepSeekCall is call(): the answer's JSON, a *deepSeekWebError, the
// caller's ctx error, or errNativeFallback.
func deepSeekCall(ctx context.Context, dbf func() *sql.DB, api string, cfg *deepSeekCfg, body *jsjson.Object) (any, error) {
	url := cfg.base + "/v1/tools/" + strings.ToLower(api)
	limit := deepSeekTimeouts[api]
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res, err := deepSeekPost(tctx, dbf, url, []providers.Header{
		{Name: "Authorization", Value: "Bearer " + cfg.apiKey},
		{Name: "Content-Type", Value: "application/json"},
	}, jsjson.MustMarshal(body))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if tctx.Err() != nil {
			return nil, &deepSeekWebError{"DeepSeek " + api + " API timed out after " + strconv.Itoa(int(limit/time.Second)) + "s. Try again."}
		}
		if providers.IsFetchError(err) {
			return nil, &deepSeekWebError{"DeepSeek " + api + " API could not be reached at " + cfg.base + ": " + err.Error()}
		}
		return nil, errNativeFallback
	}
	text := decodeTextBody(res.Body)
	if loneSurrogateEscapeRe.MatchString(text) {
		return nil, errNativeFallback
	}
	if !res.OK() {
		detail := ""
		if v, err := jsjson.DecodeString(text); err == nil {
			if o, ok := v.(*jsjson.Object); ok {
				if e, _ := o.Get("error"); e != nil {
					if eo, ok := e.(*jsjson.Object); ok {
						if m, _ := eo.Get("message"); m != nil {
							if ms, ok := m.(string); ok {
								detail = ms
							}
						}
					}
				}
			}
		} else {
			p, ok := htmlmd.UTF16Prefix(text, 200)
			if !ok {
				return nil, errNativeFallback
			}
			detail = htmlmd.JSTrim(p)
		}
		return nil, &deepSeekWebError{deepSeekWebErrorMessage(api, res.Status, detail, cfg.base)}
	}
	v, err := jsjson.DecodeString(text)
	if err != nil {
		return nil, &deepSeekWebError{"DeepSeek " + api + " API answered with something that is not JSON (is " + cfg.base + " DeepSeek's address?)."}
	}
	return v, nil
}

// decodeTextBody is response.text(): UTF-8, a BOM dropped, bad bytes
// replaced.
func decodeTextBody(b []byte) string { return jsurl.TextDecode(b) }

// deepSeekStr is str(): a string with something besides spaces, untrimmed.
func deepSeekStr(o *jsjson.Object, k string) string {
	v, _ := o.Get(k)
	if s, ok := v.(string); ok && htmlmd.JSTrim(s) != "" {
		return s
	}
	return ""
}

// deepSeekResult is DeepSeekSearchResult ("" undefined).
type deepSeekResult struct {
	title, url, snippet, summary, content, date string
}

// deepSeekSearch is deepseekWeb.ts's.
func deepSeekSearch(ctx context.Context, dbf func() *sql.DB, cfg *deepSeekCfg, query string, count int, needContent bool) ([]deepSeekResult, error) {
	// The API takes at most 128 characters.
	if rs := []rune(query); len(rs) > 128 {
		query = string(rs[:128])
	}
	body, err := deepSeekCall(ctx, dbf, "Search", cfg, jsjson.Obj("query", query, "count", float64(min(50, max(1, count))), "need_content", needContent))
	if err != nil {
		return nil, err
	}
	var raw []any
	if o, ok := body.(*jsjson.Object); ok {
		r, _ := o.Get("results")
		raw, _ = r.([]any)
	}
	var out []deepSeekResult
	for _, r := range raw {
		o, ok := r.(*jsjson.Object)
		if !ok || o == nil {
			continue
		}
		u := deepSeekStr(o, "url")
		if u == "" {
			continue
		}
		d := deepSeekResult{url: u, title: deepSeekStr(o, "title"), snippet: deepSeekStr(o, "snippet"),
			summary: deepSeekStr(o, "summary"), content: deepSeekStr(o, "content"), date: deepSeekStr(o, "date")}
		if d.title == "" {
			d.title = u
		}
		out = append(out, d)
	}
	return out, nil
}

// deepSeekFetch is deepseekWeb.ts's: the page's title and Markdown.
func deepSeekFetch(ctx context.Context, dbf func() *sql.DB, cfg *deepSeekCfg, url string) (title, content string, err error) {
	body, err := deepSeekCall(ctx, dbf, "Fetch", cfg, jsjson.Obj("url", url))
	if err != nil {
		return "", "", err
	}
	o, _ := body.(*jsjson.Object)
	if o != nil {
		c, _ := o.Get("content")
		content, _ = c.(string)
	}
	if htmlmd.JSTrim(content) == "" {
		return "", "", &deepSeekWebError{"DeepSeek Fetch API returned no content for this URL."}
	}
	if tv, _ := o.Get("title"); tv != nil {
		title, _ = tv.(string)
	}
	return title, content, nil
}

// uniqueStrings is a Set's members in insertion order.
func uniqueStrings(l []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range l {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// searchWithDeepSeek is webSearch.ts's: DeepSeek's results through the
// domain filters, each with DeepSeek's summary, or its Markdown when asked.
func searchWithDeepSeek(ctx context.Context, dbf func() *sql.DB, cfg *deepSeekCfg, query string, allowed, blocked []string, maxResults int, includeMarkdown bool, now func() time.Time) ([]*jsjson.Object, error) {
	set := uniqueStrings(allowed)
	q := query
	if len(set) == 1 {
		q = "site:" + set[0] + " " + query
	}
	count := min(50, max(10, maxResults*3))
	if len(set) > 1 {
		count = 50
	}
	found, err := deepSeekSearch(ctx, dbf, cfg, q, count, includeMarkdown)
	if err != nil {
		var de *deepSeekWebError
		if errors.As(err, &de) {
			return nil, &nativeToolError{Msg: de.msg}
		}
		return nil, err
	}
	byURL := map[string]deepSeekResult{}
	cands := make([]serpResult, len(found))
	for i, r := range found {
		byURL[r.url] = r
		cands[i] = serpResult{title: r.title, url: r.url}
		if r.snippet != "" {
			s := r.snippet
			cands[i].snippet = &s
		}
	}
	kept, ok := filterSerpResults(cands, allowed, blocked)
	if !ok || maxResults < 0 {
		return nil, errNativeFallback
	}
	if len(kept) > maxResults {
		kept = kept[:maxResults]
	}
	log.Printf("[WebSearch] DeepSeek returned %d results, %d kept", len(found), len(kept))
	fetchedAt := jsISOTime(now())
	out := make([]*jsjson.Object, len(kept))
	for i, r := range kept {
		ds := byURL[r.url]
		if includeMarkdown && ds.content != "" {
			title := ds.title
			enriched, err := enrichFromMarkdown(r, query, ds.content, &title)
			if err != nil {
				return nil, err
			}
			if ds.summary != "" {
				enriched.Set("summary", ds.summary)
			}
			out[i] = enriched
			continue
		}
		o := jsjson.NewObject()
		o.Set("title", r.title)
		o.Set("url", r.url)
		if r.snippet != nil {
			o.Set("snippet", *r.snippet)
		}
		if ds.summary != "" {
			o.Set("summary", ds.summary)
		} else if r.snippet != nil {
			o.Set("summary", *r.snippet)
		}
		o.Set("fetchedAt", fetchedAt)
		out[i] = o
	}
	return out, nil
}

// fetchViaDeepSeek is WebFetch's DeepSeek branch: the result (ok), or the
// reason the page is fetched directly ("" when DeepSeek was not asked).
func (t *turn) fetchViaDeepSeek(ctx context.Context, rawURL, prompt string) (out any, ok bool, dsErr string, err error) {
	if !httpURLPrefix(rawURL) || !webEngineIsDeepSeek(ctx, t.r.DB) {
		return nil, false, "", nil
	}
	if signed, err := t.webSignedIn(rawURL); err != nil || signed {
		return nil, false, "", err
	}
	cfg, err := deepSeekWebConfig(ctx, t.r.DB)
	if err != nil || cfg == nil {
		return nil, false, "", err
	}
	title, content, err := deepSeekFetch(ctx, t.r.DB, cfg, rawURL)
	if err == nil {
		log.Printf("[WebFetch] DeepSeek Fetch API returned %d chars", htmlmd.UTF16Len(content))
		titled := content
		if title != "" && !strings.HasPrefix(htmlmd.JSTrimStart(content), "#") {
			titled = "# " + title + "\n\n" + content
		}
		out, err := webFetchOutput(rawURL, "text/markdown", titled, prompt)
		return out, err == nil, "", err
	}
	var de *deepSeekWebError
	if !errors.As(err, &de) {
		return nil, false, "", err
	}
	log.Printf("[WebFetch] %s Fetching it directly instead.", de.msg)
	return nil, false, de.msg, nil
}
