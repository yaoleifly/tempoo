package turns

// WebSearch in a Go turn: webSearch.ts's headless branch (ALMA_HEADLESS=1),
// which reads the SERP over plain HTTP -- DuckDuckGo's HTML endpoint, then
// Bing -- with the in-page extractors run against domino, and fetches each
// result page like headless WebFetch. The DOM is htmlmd's (domino's parse),
// the selectors are domino's matcher for the fixed set the extractors use,
// and URLs go through jsurl. Whatever this cannot vouch for goes to Node.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/net/html"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
)

// The search's hard timeout and each request's (vars for tests).
var (
	webSearchHardTimeout  = 90 * time.Second
	webSearchVisitTimeout = 30 * time.Second
)

const (
	webSearchMaxMarkdown     = 6000
	webSearchMaxForModel     = 1500
	webSearchMaxBody         = 2_000_000
	webSearchTurnKeysMax     = 500
	webSearchTimeoutAbortMsg = "The operation was aborted due to timeout"
	webSearchAbortMsg        = "This operation was aborted"
)

var webSearchDefaultSkipped = []string{"reddit.com", "x.com", "twitter.com", "youtube.com"}

// serpURL is collectSerpResultsHttp's engine URL.
func serpURL(engine, q string) string {
	enc := jsEncodeURIComponent(q)
	switch engine {
	case "DuckDuckGo":
		return "https://html.duckduckgo.com/html/?q=" + enc
	case "360 Search":
		return "https://www.so.com/s?q=" + enc
	}
	return "https://www.bing.com/search?q=" + enc
}

// jsEncodeURIComponent is encodeURIComponent for a string with no lone
// surrogates (Go strings cannot hold them).
func jsEncodeURIComponent(s string) string {
	const keep = "-_.!~*'()"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(strconv.FormatUint(uint64(c)>>4, 16)) + strings.ToUpper(strconv.FormatUint(uint64(c)&15, 16)))
	}
	return b.String()
}

// Per-turn running citation count (reserveCitationBlock), keyed by the
// assistant message id, oldest key evicted past 500.
var webSearchCitations = struct {
	sync.Mutex
	m     map[string]int
	order []string
}{m: map[string]int{}}

func reserveCitationBlock(turnKey string, history, count int) int {
	if turnKey == "" {
		return history + 1
	}
	c := &webSearchCitations
	c.Lock()
	defer c.Unlock()
	base, has := c.m[turnKey]
	if !has {
		base = history
		c.order = append(c.order, turnKey)
	}
	c.m[turnKey] = base + count
	if len(c.m) > webSearchTurnKeysMax {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.m, oldest)
	}
	return base + 1
}

// countPreviousWebSearchResults counts WebSearch json results already in
// the prompt.
func countPreviousWebSearchResults(msgs []ai.ModelMessage) int {
	n := 0
	for _, m := range msgs {
		if m.Role != "tool" || m.Parts == nil {
			continue
		}
		for _, p := range m.Parts {
			if p.Type != "tool-result" || p.ToolName != "WebSearch" || p.Output == nil || p.Output.Type != "json" {
				continue
			}
			var results any
			switch v := p.Output.Value.(type) {
			case *jsjson.Object:
				if v != nil {
					results, _ = v.Get("results")
				}
			case map[string]any:
				results = v["results"]
			}
			if arr, ok := results.([]any); ok {
				n += len(arr)
			}
		}
	}
	return n
}

// webSearcher holds what one search needs from the turn.
type webSearcher struct {
	get       func(ctx context.Context, rawURL string, headers []providers.Header) (*providers.FetchResult, error)
	userAgent string
	// engine is Settings → Web Search's engine; "google" reads Google's
	// page in the app's web view through host (native_websearch_google.go),
	// and redirect resolves its /goto links.
	engine   string
	host     IABHost
	redirect func(ctx context.Context, rawURL string) string
	// mcpWeb is the MCP server Settings → Web Search chose, read when the
	// search runs (native_mcpweb.go); nil: none.
	mcpWeb func(ctx context.Context) (*mcpWeb, error)
	// deepSeekDB reads Settings → Web Search → DeepSeek and the DeepSeek
	// provider when the search runs (native_deepseekweb.go); nil: never.
	deepSeekDB func() *sql.DB
	// proxy is Settings → Web Search's own proxy (webSearchProxy), for
	// Google in the app's web view; "" for Settings → Network's.
	proxy string
}

func (t *turn) nativeWebSearch(ctx context.Context, in *jsjson.Object, web *nodebridge.TurnNativeWeb, msgs []ai.ModelMessage) (any, error) {
	ws := &webSearcher{get: t.webGet, userAgent: web.UserAgent, engine: web.Engine, mcpWeb: t.newMCPWeb, proxy: webSearchProxy(ctx, t.r.DB)}
	if webDeepSeekInGo() {
		ws.deepSeekDB = t.r.DB
	}
	if (web.Engine == "google" || web.Engine == "deepseek") && t.r.IAB != nil {
		if h := t.r.IAB(); h != nil {
			ws.host = h
			ws.redirect = googleRedirectTarget(t.r.DB, web.UserAgent, ws.proxy)
		}
	}
	return ws.run(ctx, in, msgs, t.messageStorageID(), time.Now())
}

func (ws *webSearcher) run(ctx context.Context, in *jsjson.Object, msgs []ai.ModelMessage, turnKey string, now time.Time) (any, error) {
	query, ok := stringField(in, "query")
	if !ok {
		return nil, errNativeFallback
	}
	if htmlmd.JSTrim(query) == "" {
		return nil, &nativeToolError{Msg: "Search query cannot be empty."}
	}
	normalized, ok := normalizeTimeSensitiveQuery(query, now)
	if !ok {
		return nil, errNativeFallback
	}
	maxResults := 5
	if n, has, ok := intField(in, "max_results"); !ok {
		return nil, errNativeFallback
	} else if has {
		if n < 1 || n > 10 {
			return nil, errNativeFallback // zod's error is Node's
		}
		maxResults = n
	}
	includeMarkdown, ok := boolField(in, "include_markdown", false)
	if !ok {
		return nil, errNativeFallback
	}
	allowed, ok1 := stringList(in, "allowed_domains")
	blocked, ok2 := stringList(in, "blocked_domains")
	if !ok1 || !ok2 {
		return nil, errNativeFallback
	}
	previous := countPreviousWebSearchResults(msgs)

	sctx, cancel := context.WithTimeout(ctx, webSearchHardTimeout)
	defer cancel()
	results, err := ws.perform(sctx, normalized, allowed, blocked, maxResults, includeMarkdown)
	if err != nil {
		if errors.Is(err, errNativeFallback) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if sctx.Err() != nil {
			return nil, &nativeToolError{Msg: "Search timed out after 90s."}
		}
		return nil, err
	}
	start := reserveCitationBlock(turnKey, previous, len(results))
	arr := make([]any, len(results))
	for i, r := range results {
		r.Set("citationIndex", start+i)
		arr[i] = r
	}
	out := jsjson.NewObject()
	out.Set("query", normalized)
	out.Set("results", arr)
	return out, nil
}

func stringList(in *jsjson.Object, key string) ([]string, bool) {
	v, has := in.Get(key)
	if !has || v == nil {
		return nil, true
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(arr))
	for i, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// JavaScript's /i (no u flag) folds U+212A and U+017F differently from
// Go's (?i); queries and pages holding them go to Node.
func hasJSFoldOutlier(s string) bool { return strings.ContainsAny(s, "Kſ") }

var (
	yearRe            = lazyre.New(`\b(?:19|20)\d{2}\b`)
	relativeTimeRe    = lazyre.New(`(?i)\b(today|latest|this year|current year|now|recent|breaking)\b|今天|最新|今年|当前年份|最近|近日`)
	freshnessIntentRe = lazyre.New(`(?i)\b(news|headlines|updates?)\b|新闻|资讯|快讯|动态`)
	historicalRe      = lazyre.New(`(?i)\b(history|historical|archive|from|since|during|between|retrospective)\b|历史|回顾|档案|过去|往年`)
)

// normalizeTimeSensitiveQuery is webSearch.ts's; ok=false sends it to Node.
func normalizeTimeSensitiveQuery(query string, now time.Time) (string, bool) {
	if hasJSFoldOutlier(query) {
		return "", false
	}
	trimmed := htmlmd.JSTrim(query)
	if trimmed == "" {
		return trimmed, true
	}
	year := strconv.Itoa(now.Year())
	if !(relativeTimeRe.MatchString(trimmed) || freshnessIntentRe.MatchString(trimmed)) || historicalRe.MatchString(trimmed) {
		return trimmed, true
	}
	years := yearRe.FindAllString(trimmed, -1)
	if len(years) == 0 {
		return trimmed + " " + year, true
	}
	for _, y := range years {
		if y == year {
			return trimmed, true
		}
	}
	return yearRe.ReplaceAllLiteralString(trimmed, year), true
}

// normalizeDomain is webSearch.ts's; ok=false when jsurl cannot vouch.
func normalizeDomain(input string) (string, bool) {
	cand := input
	if !strings.Contains(input, "://") {
		cand = "https://" + input
	}
	u, ok, sure := jsurl.Parse(cand)
	if !sure {
		return "", false
	}
	if ok {
		h := u.Hostname
		if !isASCIIString(h) {
			return "", false
		}
		h = strings.ToLower(h)
		return strings.TrimPrefix(h, "www."), true
	}
	if !isASCIIString(input) {
		return "", false
	}
	s := strings.ToLower(input)
	if strings.HasPrefix(s, "http://") {
		s = s[len("http://"):]
	} else if strings.HasPrefix(s, "https://") {
		s = s[len("https://"):]
	}
	s, _, _ = strings.Cut(s, "/")
	return strings.TrimPrefix(s, "www."), true
}

func domainMatches(domain string, patterns []string) bool {
	for _, p := range patterns {
		if p == "" {
			continue
		}
		if domain == p || strings.HasSuffix(domain, "."+p) {
			return true
		}
	}
	return false
}

func normalizeDomains(lists ...[]string) ([]string, bool) {
	var out []string
	for _, l := range lists {
		for _, d := range l {
			n, ok := normalizeDomain(d)
			if !ok {
				return nil, false
			}
			if n != "" {
				out = append(out, n)
			}
		}
	}
	return out, true
}

// serpResult is BaseResult; snippet nil is undefined.
type serpResult struct {
	title, url string
	snippet    *string
}

func (ws *webSearcher) perform(ctx context.Context, query string, allowedIn, blockedIn []string, maxResults int, includeMarkdown bool) ([]*jsjson.Object, error) {
	allowed, ok1 := normalizeDomains(allowedIn)
	blocked, ok2 := normalizeDomains(webSearchDefaultSkipped, blockedIn)
	if !ok1 || !ok2 {
		return nil, errNativeFallback
	}
	if ws.mcpWeb != nil {
		m, err := ws.mcpWeb(ctx)
		if err != nil {
			return nil, err
		}
		if m != nil {
			out, ok, err := m.searchResults(ctx, query, allowed, blocked, maxResults, time.Now)
			if err != nil || ok {
				return out, err
			}
		}
	}
	if ws.deepSeekDB != nil && webEngineIsDeepSeek(ctx, ws.deepSeekDB) {
		cfg, err := deepSeekWebConfig(ctx, ws.deepSeekDB)
		if err != nil {
			return nil, err
		}
		if cfg != nil {
			log.Printf("[WebSearch] Using search engine: DeepSeek Search API (%s)", cfg.base)
			return searchWithDeepSeek(ctx, ws.deepSeekDB, cfg, query, allowed, blocked, maxResults, includeMarkdown, time.Now)
		}
		log.Printf("[WebSearch] DeepSeek is the engine but no enabled DeepSeek provider has a key; using the default search")
	}
	serp, err := ws.collectSerp(ctx, query)
	if err != nil {
		return nil, err
	}
	filtered, ok := filterSerpResults(serp, allowed, blocked)
	if !ok {
		return nil, errNativeFallback
	}
	if len(filtered) > maxResults {
		filtered = filtered[:maxResults]
	}

	enriched := make([]*jsjson.Object, len(filtered))
	errs := make([]error, len(filtered))
	var wg sync.WaitGroup
	for i, r := range filtered {
		wg.Add(1)
		go func() {
			defer wg.Done()
			enriched[i], errs[i] = ws.visit(ctx, query, r)
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	if includeMarkdown {
		return enriched, nil
	}
	out := make([]*jsjson.Object, len(enriched))
	for i, e := range enriched {
		o := jsjson.NewObject()
		for _, k := range []string{"title", "url", "snippet", "summary", "fetchedAt", "truncated", "wordCount", "error"} {
			if v, has := e.Get(k); has {
				o.Set(k, v)
			}
		}
		out[i] = o
	}
	return out, nil
}

// httpGet is webSearch.ts httpGet: the page text, its content type and the
// URL it came from. A rejection is a *nativeToolError carrying Node's
// message; errNativeFallback and the search's own ctx error pass through.
func (ws *webSearcher) httpGet(ctx context.Context, rawURL string) (page, contentType, final string, err error) {
	gctx, cancel := context.WithTimeout(ctx, webSearchVisitTimeout)
	defer cancel()
	res, err := ws.get(gctx, rawURL, []providers.Header{
		{Name: "User-Agent", Value: ws.userAgent},
		{Name: "Accept", Value: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"},
		{Name: "Accept-Language", Value: "en-US,en;q=0.9"},
	})
	if err != nil {
		if errors.Is(err, errNativeFallback) {
			return "", "", "", err
		}
		var te *nativeToolError
		if errors.As(err, &te) {
			return "", "", "", err
		}
		if ctx.Err() != nil {
			return "", "", "", &nativeToolError{Msg: webSearchAbortMsg}
		}
		if gctx.Err() != nil {
			return "", "", "", &nativeToolError{Msg: webSearchTimeoutAbortMsg}
		}
		return "", "", "", errNativeFallback
	}
	if !res.OK() {
		return "", "", "", &nativeToolError{Msg: htmlmd.JSTrim("HTTP " + strconv.Itoa(res.Status) + " " + res.StatusText)}
	}
	if vals, has := res.Header["Content-Type"]; has && len(vals) > 0 {
		contentType = strings.Join(vals, ", ")
		if !isASCIIString(contentType) {
			return "", "", "", errNativeFallback
		}
	}
	body := res.Body
	if len(body) > webSearchMaxBody {
		body = body[:webSearchMaxBody]
	}
	final = res.FinalURL
	if final == "" {
		final = rawURL
	}
	return jsurl.TextDecode(body), contentType, final, nil
}

// collectSerp is collectSerpResultsHttp.
func (ws *webSearcher) collectSerp(ctx context.Context, query string) ([]serpResult, error) {
	if google := ws.googleViaHost(ctx, query); len(google) > 0 {
		var results []serpResult
		for _, r := range google {
			if u, ok, sure := jsurl.Parse(r.url); sure && ok && (isGoogleGotoURL(r.url) || !isGoogleHost(u.Hostname)) {
				results = append(results, r)
			}
		}
		if relevant, ok := serpLooksRelevant(query, results); ok && relevant && len(results) > 0 {
			return results, nil
		}
		log.Printf("[WebSearch] Google (app web view) results look unrelated; searching over HTTP")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var errs []string
	cjk := strings.IndexFunc(query, isCJK) >= 0
	for _, engine := range httpSerpEngines {
		if ctx.Err() != nil {
			break
		}
		if engine.cjkOnly && !cjk {
			continue
		}
		page, _, final, err := ws.httpGet(ctx, serpURL(engine.name, query))
		var results []serpResult
		if err == nil {
			doc := htmlmd.Parse(page)
			d := &domDoc{root: doc, address: final}
			var raw []serpResult
			var ok bool
			switch engine.name {
			case "DuckDuckGo":
				raw, ok = duckDuckGoSerp(d)
			case "360 Search":
				raw, ok = so360Serp(d)
			default:
				raw, ok = bingSerp(d)
			}
			if !ok {
				return nil, errNativeFallback
			}
			sanitized, ok := sanitizeSerpResults(raw)
			if !ok {
				return nil, errNativeFallback
			}
			for _, r := range sanitized {
				u, ok, sure := jsurl.Parse(r.url)
				if !sure || !ok || !isASCIIString(u.Hostname) {
					return nil, errNativeFallback
				}
				if !strings.HasSuffix(strings.ToLower(u.Hostname), engine.host) {
					results = append(results, r)
				}
			}
		}
		if err != nil {
			if errors.Is(err, errNativeFallback) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, err
			}
			var te *nativeToolError
			if !errors.As(err, &te) {
				return nil, errNativeFallback
			}
			errs = append(errs, engine.name+": "+te.Msg)
			continue
		}
		if len(results) > 0 {
			relevant, ok := serpLooksRelevant(query, results)
			if !ok {
				return nil, errNativeFallback
			}
			if !relevant {
				errs = append(errs, engine.name+": results unrelated to the query (a bot-check page)")
				continue
			}
			return results, nil
		}
		errs = append(errs, engine.name+": no results")
	}
	if len(errs) > 0 {
		all := true
		for _, e := range errs {
			if strings.HasSuffix(e, "no results") {
				all = false
				break
			}
		}
		if all {
			return nil, &nativeToolError{Msg: "Web search failed (" + strings.Join(errs, "; ") + ")."}
		}
	}
	return nil, nil
}

// httpSerpEngines is HTTP_SERP_ENGINES: 360 Search is tried for CJK queries
// only, where DuckDuckGo is often unreachable.
var httpSerpEngines = []struct {
	name, host string
	cjkOnly    bool
}{{"DuckDuckGo", "duckduckgo.com", false}, {"360 Search", "so.com", true}, {"Bing", "bing.com", false}}

// isCJK is a rune of CJK_RE.
func isCJK(r rune) bool {
	return r >= 0x3040 && r <= 0x30ff || r >= 0x3400 && r <= 0x4dbf || r >= 0x4e00 && r <= 0x9fff || r >= 0xac00 && r <= 0xd7af
}

var queryStopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a an and are as at be by did do does for from how in is it of on or the to was were what when where which who whom why will with") {
		queryStopwords[w] = true
	}
}

// serpLower is toLowerCase; ok=false for a capital sigma, whose final form
// JS picks by context and Go does not.
func serpLower(s string) (string, bool) {
	if strings.ContainsRune(s, '\u03a3') {
		return "", false
	}
	return jsLower(s), true
}

// queryTerms is queryTerms: latin/digit words of two or more characters that
// are not stopwords, and CJK character bigrams (a lone CJK character as is).
func queryTerms(query string) ([]string, bool) {
	lower, ok := serpLower(query)
	if !ok {
		return nil, false
	}
	var terms []string
	seen := map[string]bool{}
	add := func(t string) {
		if !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	isWordStart := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }
	isWord := func(c byte) bool { return isWordStart(c) || c == '.' || c == '+' || c == '#' || c == '-' }
	for i := 0; i < len(lower); {
		if !isWordStart(lower[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(lower) && isWord(lower[j]) {
			j++
		}
		if w := lower[i:j]; len(w) >= 2 && !queryStopwords[w] {
			add(w)
		}
		i = j
	}
	var run []rune
	flush := func() {
		if len(run) == 1 {
			add(string(run))
		}
		for i := 0; i+1 < len(run); i++ {
			add(string(run[i : i+2]))
		}
		run = run[:0]
	}
	for _, r := range lower {
		if isCJK(r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	return terms, true
}

// serpLooksRelevant is serpLooksRelevant: a result page where hardly any
// result shares a term with the query is the unrelated page an engine serves
// a scraper (a bot check), not an answer.
func serpLooksRelevant(query string, results []serpResult) (relevant, ok bool) {
	terms, ok := queryTerms(query)
	if !ok {
		return false, false
	}
	if len(terms) == 0 || len(results) == 0 {
		return true, true
	}
	matching := 0
	for _, r := range results {
		text := r.title + " "
		if r.snippet != nil {
			text += *r.snippet
		}
		lower, ok := serpLower(text)
		if !ok {
			return false, false
		}
		for _, t := range terms {
			if strings.Contains(lower, t) {
				matching++
				break
			}
		}
	}
	return matching > 0 && matching*3 >= len(results), true
}

func decodeDuckDuckGoRedirect(input string) (string, bool) {
	if input == "" {
		return input, true
	}
	u, ok, sure := jsurl.Parse(input)
	if !sure {
		return "", false
	}
	if !ok {
		return input, true
	}
	if !isASCIIString(u.Hostname) {
		return "", false
	}
	if !strings.HasSuffix(strings.ToLower(u.Hostname), "duckduckgo.com") {
		return input, true
	}
	target, has := u.Get("uddg")
	if !has {
		target, has = u.Get("u")
	}
	if has && target != "" && strings.HasPrefix(u.Pathname, "/l") {
		if d, ok := jsurl.DecodeURIComponent(target); ok {
			return d, true
		}
		return target, true
	}
	return input, true
}

var httpSchemeSlashes = lazyre.New(`(?i)^https?://`)

func decodeBingRedirect(input string) (string, bool) {
	u, ok, sure := jsurl.Parse(input)
	if !sure {
		return "", false
	}
	if !ok {
		return input, true
	}
	if !isASCIIString(u.Hostname) {
		return "", false
	}
	if !strings.HasSuffix(strings.ToLower(u.Hostname), "bing.com") || u.Pathname != "/ck/a" {
		return input, true
	}
	p, has := u.Get("u")
	if !has || !strings.HasPrefix(p, "a1") {
		return input, true
	}
	decoded, sure := jsurl.DecodeBase64URLUTF8(p[2:])
	if !sure {
		return "", false
	}
	if httpSchemeSlashes.MatchString(decoded) {
		return decoded, true
	}
	return input, true
}

var httpSchemeRe = lazyre.New(`(?i)^https?:`)

func sanitizeSerpResults(raw []serpResult) ([]serpResult, bool) {
	var out []serpResult
	seen := map[string]bool{}
	for _, r := range raw {
		d, ok := decodeDuckDuckGoRedirect(r.url)
		if !ok {
			return nil, false
		}
		d, ok = decodeBingRedirect(d)
		if !ok {
			return nil, false
		}
		if d == "" || !httpSchemeRe.MatchString(d) {
			continue
		}
		u, ok, sure := jsurl.Parse(d)
		if !sure {
			return nil, false
		}
		if !ok {
			continue
		}
		norm := u.Href()
		if seen[norm] {
			continue
		}
		seen[norm] = true
		r.url = norm
		out = append(out, r)
	}
	return out, true
}

func jsCollapse(s string) string { return htmlmd.JSTrim(htmlmd.CollapseSpace(s)) }

func filterSerpResults(cands []serpResult, allowed, blocked []string) ([]serpResult, bool) {
	var out []serpResult
	seen := map[string]bool{}
	for _, c := range cands {
		if c.url == "" || c.title == "" || seen[c.url] {
			continue
		}
		seen[c.url] = true
		domain, ok := normalizeDomain(c.url)
		if !ok {
			return nil, false
		}
		if domain == "" || domainMatches(domain, blocked) {
			continue
		}
		if len(allowed) > 0 && !domainMatches(domain, allowed) {
			continue
		}
		r := serpResult{title: c.title, url: c.url}
		if c.snippet != nil && *c.snippet != "" {
			s := jsCollapse(*c.snippet)
			r.snippet = &s
		}
		out = append(out, r)
	}
	return out, true
}

func baseObject(r serpResult) *jsjson.Object {
	o := jsjson.NewObject()
	o.Set("title", r.title)
	o.Set("url", r.url)
	if r.snippet != nil {
		o.Set("snippet", *r.snippet)
	}
	return o
}

var (
	visitRemoveSelectors = []*selGroup{
		mustSel("script,noscript,style,link,svg,img,video,iframe,canvas"),
		mustSel(".reflist"),
		mustSel("nav,header,footer,aside,form"),
	}
	mainSelector = mustSel(`article, main, [role="main"]`)
)

// visit is visitAndExtractHttp: a page's own failure becomes the result's
// error; only errNativeFallback (or the turn's stop) is returned as err.
func (ws *webSearcher) visit(ctx context.Context, query string, r serpResult) (*jsjson.Object, error) {
	if isGoogleGotoURL(r.url) {
		// A /goto link that did not resolve: a visit would only spend
		// another redirect and read Google's "Verifying your request" page.
		return baseObject(r), nil
	}
	page, ct, _, err := ws.httpGet(ctx, r.url)
	if err != nil {
		var te *nativeToolError
		if errors.As(err, &te) {
			o := baseObject(r)
			o.Set("error", te.Msg)
			return o, nil
		}
		return nil, err
	}
	if ct != "" && !strings.Contains(strings.ToLower(ct), "html") {
		return enrichFromMarkdown(r, query, htmlmd.JSTrim(page), nil)
	}
	doc := htmlmd.Parse(page)
	d := &domDoc{root: doc}
	for _, g := range visitRemoveSelectors {
		for _, n := range d.querySelectorAll(doc, g) {
			htmlmd.Remove(n)
		}
	}
	root := htmlmd.Body(doc)
	if m := d.querySelector(doc, mainSelector); m != nil && htmlmd.UTF16Len(htmlmd.JSTrim(htmlmd.TextContent(m))) > 200 {
		root = m
	}
	inner := ""
	if root != nil {
		inner = htmlmd.InnerHTML(root)
	}
	md, err := htmlmd.ToMarkdown(inner)
	if err != nil {
		var je *htmlmd.JSError
		if errors.As(err, &je) {
			o := baseObject(r)
			o.Set("error", je.Msg)
			return o, nil
		}
		return nil, errNativeFallback
	}
	title := htmlmd.Title(doc)
	return enrichFromMarkdown(r, query, md, &title)
}

var jsS = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

var blockedPatterns = []*lazyre.Regexp{
	lazyre.New(`浏览器版本过低|浏览器兼容模式|请升级(您的)?浏览器|升级您的浏览器`),
	lazyre.New(`(?i)请(开启|打开)` + jsS + `*JavaScript|enable JavaScript|JavaScript is (required|disabled)`),
	lazyre.New(`(?i)人机验证|验证码|滑动验证|captcha|are you a (human|robot)|verify you are human`),
	lazyre.New(`(?i)访问(被)?拒绝|access denied|\b403\b|forbidden|您的访问出现异常`),
	lazyre.New(`(?i)unusual traffic|检测到异常|安全验证`),
}

func looksLikeBlockedContent(text string) bool {
	if text == "" || htmlmd.UTF16Len(text) > 1500 {
		return false
	}
	head, _ := htmlmd.UTF16Prefix(text, 500) // a split pair's half cannot match a BMP pattern
	for _, re := range blockedPatterns {
		if re.MatchString(head) {
			return true
		}
	}
	return false
}

var mdLinkRe = lazyre.New(`\[([^\]]+)\]\([^)]+\)`)
var tagRe = lazyre.New(`<[^>]*>`)

// ellipsize is `s.length > max ? s.slice(0, cut) + '…' : s`.
func ellipsize(s string, max, cut int) (string, bool) {
	if htmlmd.UTF16Len(s) <= max {
		return s, true
	}
	p, ok := htmlmd.UTF16Prefix(s, cut)
	if !ok {
		return "", false
	}
	return p + "…", true
}

func buildSnippet(fallback *string, markdown string) (*string, bool) {
	if fallback != nil && htmlmd.UTF16Len(htmlmd.JSTrim(*fallback)) > 0 {
		cleaned := jsCollapse(tagRe.ReplaceAllString(*fallback, " "))
		if cleaned != "" {
			s, ok := ellipsize(cleaned, 280, 277)
			return &s, ok
		}
	}
	if markdown == "" {
		return nil, true
	}
	cleaned := jsCollapse(mdLinkRe.ReplaceAllString(markdown, "$1"))
	if cleaned == "" {
		return nil, true
	}
	s, ok := ellipsize(cleaned, 280, 277)
	return &s, ok
}

var newlinesRe = lazyre.New(`\n+`)

// splitSentences is s.split(/(?<=[.!?])\s+/).
func splitSentences(s string) []string {
	var out []string
	start := 0
	rs := []rune(s)
	pos := 0 // byte offset of rs[i]
	offs := make([]int, len(rs)+1)
	for i, r := range rs {
		offs[i] = pos
		pos += len(string(r))
	}
	offs[len(rs)] = pos
	for i := 0; i < len(rs); i++ {
		if i > 0 && htmlmd.IsJSSpace(rs[i]) && (rs[i-1] == '.' || rs[i-1] == '!' || rs[i-1] == '?') {
			j := i
			for j < len(rs) && htmlmd.IsJSSpace(rs[j]) {
				j++
			}
			out = append(out, s[start:offs[i]])
			start = offs[j]
			i = j - 1
		}
	}
	return append(out, s[start:])
}

func buildSummary(markdown string) (*string, bool) {
	if markdown == "" {
		return nil, true
	}
	var sentences []string
	for _, p := range splitSentences(newlinesRe.ReplaceAllString(markdown, " ")) {
		if p != "" {
			sentences = append(sentences, p)
			if len(sentences) == 2 {
				break
			}
		}
	}
	summary := strings.Join(sentences, " ")
	if summary == "" {
		return nil, true
	}
	s, ok := ellipsize(summary, 400, 397)
	return &s, ok
}

const (
	excerptMaxChars        = 1200
	excerptMinPassageChars = 30
)

// buildExcerpt is buildExcerpt: the page's passages that share the most terms
// with the query, in page order, up to excerptMaxChars (UTF-16 units). nil
// when no passage matches; ok false when JS semantics cannot be vouched for.
func buildExcerpt(markdown, query string) (*string, bool) {
	terms, ok := queryTerms(query)
	if !ok {
		return nil, false
	}
	if len(terms) == 0 {
		return nil, true
	}
	type passage struct {
		text         string
		index, score int
	}
	var scored []passage
	for i, line := range newlinesRe.Split(markdown, -1) {
		text := jsCollapse(mdLinkRe.ReplaceAllString(line, "$1"))
		lower, ok := serpLower(text)
		if !ok {
			return nil, false
		}
		score := 0
		for _, t := range terms {
			if strings.Contains(lower, t) {
				score++
			}
		}
		if score > 0 && htmlmd.UTF16Len(text) >= excerptMinPassageChars {
			scored = append(scored, passage{text, i, score})
		}
	}
	sort.SliceStable(scored, func(a, b int) bool {
		if scored[a].score != scored[b].score {
			return scored[a].score > scored[b].score
		}
		return scored[a].index < scored[b].index
	})
	var picked []passage
	used := 0
	for _, p := range scored {
		room := excerptMaxChars - used
		if room < 80 {
			break
		}
		text := p.text
		if n := htmlmd.UTF16Len(text); n > room {
			pre, ok := htmlmd.UTF16Prefix(text, room-1)
			if !ok {
				return nil, false
			}
			text = pre + "…"
		}
		picked = append(picked, passage{text: text, index: p.index})
		used += htmlmd.UTF16Len(text) + 1
	}
	if len(picked) == 0 {
		return nil, true
	}
	sort.SliceStable(picked, func(a, b int) bool { return picked[a].index < picked[b].index })
	parts := make([]string, len(picked))
	for i, p := range picked {
		parts[i] = p.text
	}
	s := strings.Join(parts, "\n")
	return &s, true
}

func jsWordCount(s string) int {
	n := 0
	for _, f := range strings.FieldsFunc(s, htmlmd.IsJSSpace) {
		if f != "" {
			n++
		}
	}
	return n
}

// enrichFromMarkdown is webSearch.ts's.
func enrichFromMarkdown(r serpResult, query, markdown string, pageTitle *string) (*jsjson.Object, error) {
	if hasJSFoldOutlier(markdown) {
		return nil, errNativeFallback
	}
	title := r.title
	if pageTitle != nil {
		if t := htmlmd.JSTrim(*pageTitle); t != "" {
			title = t
		}
	}
	now := jsISOTime(time.Now())
	if looksLikeBlockedContent(markdown) {
		o := jsjson.NewObject()
		o.Set("title", title)
		o.Set("url", r.url)
		if r.snippet != nil {
			o.Set("snippet", *r.snippet)
		}
		o.Set("fetchedAt", now)
		o.Set("error", "Blocked/compatibility interstitial — no article content extracted")
		return o, nil
	}
	truncated := htmlmd.UTF16Len(markdown) > webSearchMaxMarkdown
	limited := markdown
	if truncated {
		p, ok := htmlmd.UTF16Prefix(markdown, webSearchMaxMarkdown)
		if !ok {
			return nil, errNativeFallback
		}
		limited = p + "\n…"
	}
	summaryInput := limited
	if htmlmd.UTF16Len(limited) > webSearchMaxForModel {
		p, ok := htmlmd.UTF16Prefix(limited, webSearchMaxForModel)
		if !ok {
			return nil, errNativeFallback
		}
		summaryInput = p + "\n…"
	}
	snippet, ok := buildSnippet(r.snippet, summaryInput)
	if !ok {
		return nil, errNativeFallback
	}
	summary, ok := buildExcerpt(limited, query)
	if !ok {
		return nil, errNativeFallback
	}
	if summary == nil {
		if summary, ok = buildSummary(summaryInput); !ok {
			return nil, errNativeFallback
		}
	}
	o := jsjson.NewObject()
	o.Set("title", title)
	o.Set("url", r.url)
	o.Set("markdown", limited)
	if summary != nil {
		o.Set("summary", *summary)
	}
	if snippet != nil {
		o.Set("snippet", *snippet)
	}
	o.Set("fetchedAt", now)
	o.Set("truncated", truncated)
	if limited != "" {
		o.Set("wordCount", jsWordCount(limited))
	}
	return o, nil
}

// ---- the extractors ----

var (
	ddgSnippetSelectors = []*selGroup{
		mustSel(`[data-testid="result-snippet"]`),
		mustSel(`[data-testid="result-extras"]`),
		mustSel(`[data-testid="result-description"]`),
		mustSel(`.result__snippet`),
		mustSel(`.result__body`),
		mustSel(`.result__summary`),
		mustSel(`.result__description`),
	}
	ddgAdContainer  = mustSel(`#ads, #ads_wrapper, .results--ads, .result--ad`)
	ddgTestidSel    = mustSel(`[data-testid]`)
	ddgLayoutSel    = mustSel(`[data-layout]`)
	ddgScopeSel     = mustSel(`[data-testid="result"], article[data-nrn="result"], .result, li`)
	ddgLinksAdSel   = mustSel(`#ads, #ads_wrapper, .results--ads`)
	ddgResultAnchor = mustSel(`a.result__a`)
	ddgLinksArticle = mustSel(`#links article a[href]`)
	ddgScoped       = []struct{ container, anchor *selGroup }{
		{mustSel(`[data-testid="result"]`), mustSel(`a[data-testid="result-title-a"], a[data-testid="result-title"], a[href]`)},
		{mustSel(`article[data-nrn="result"]`), mustSel(`a[data-testid="result-title-a"], a[data-testid="result-title"], a.result__a`)},
		{mustSel(`.result`), mustSel(`a.result__a`)},
	}

	bingAlgo          = mustSel(`li.b_algo`)
	bingAnchor        = mustSel(`h2 > a, a[data-bm]`)
	bingSnippetSelect = []*selGroup{mustSel(`.b_caption p`), mustSel(`.b_snippet`), mustSel(`.b_lineclamp2`), mustSel(`.b_paractl`)}
)

func duckDuckGoSerp(d *domDoc) ([]serpResult, bool) {
	var results []serpResult
	seen := map[string]bool{}
	fail := false

	extractSnippet := func(scope *html.Node) *string {
		if scope == nil {
			return nil
		}
		for _, sel := range ddgSnippetSelectors {
			if n := d.querySelector(scope, sel); n != nil {
				if s := jsCollapse(htmlmd.TextContent(n)); s != "" {
					return &s
				}
			}
		}
		return nil
	}
	isAd := func(el *html.Node) bool { return el != nil && d.closest(el, ddgAdContainer) != nil }
	isSponsored := func(el *html.Node) bool {
		if el == nil {
			return false
		}
		var vals []string
		add := func(v string, has bool) {
			if has && v != "" {
				vals = append(vals, v)
			}
		}
		add(htmlmd.Attr(el, "data-testid"))
		add(htmlmd.Attr(el, "data-layout"))
		if c := d.closest(el, ddgTestidSel); c != nil {
			add(htmlmd.Attr(c, "data-testid"))
		}
		if c := d.closest(el, ddgLayoutSel); c != nil {
			add(htmlmd.Attr(c, "data-layout"))
		}
		for _, v := range vals {
			if !isASCIIString(v) {
				fail = true
			}
			v = strings.ToLower(v)
			if strings.Contains(v, "sponsored") || v == "ad" || strings.Contains(v, "ads") {
				return true
			}
		}
		return isAd(el)
	}
	push := func(anchor, scope *html.Node) {
		if anchor == nil {
			return
		}
		href, ok := d.anchorHref(anchor)
		if !ok {
			fail = true
			return
		}
		title := jsCollapse(htmlmd.TextContent(anchor))
		if title == "" || href == "" || seen[href] {
			return
		}
		if scope == nil {
			scope = d.closest(anchor, ddgScopeSel)
			if scope == nil {
				scope = anchor
			}
		}
		if isAd(scope) || isSponsored(scope) {
			return
		}
		seen[href] = true
		snippet := extractSnippet(scope)
		if snippet == nil && anchor.Parent != nil && anchor.Parent.Type == html.ElementNode {
			snippet = extractSnippet(anchor.Parent)
		}
		results = append(results, serpResult{title: title, url: href, snippet: snippet})
	}
	for _, sc := range ddgScoped {
		for _, c := range d.querySelectorAll(d.root, sc.container) {
			push(d.querySelector(c, sc.anchor), c)
		}
	}
	if len(results) == 0 {
		for _, a := range d.querySelectorAll(d.root, ddgResultAnchor) {
			push(a, nil)
		}
	}
	if len(results) == 0 {
		for _, a := range d.querySelectorAll(d.root, ddgLinksArticle) {
			if d.closest(a, ddgLinksAdSel) != nil {
				continue
			}
			push(a, nil)
		}
	}
	return results, !fail
}

func bingSerp(d *domDoc) ([]serpResult, bool) {
	var results []serpResult
	seen := map[string]bool{}
	for _, li := range d.querySelectorAll(d.root, bingAlgo) {
		a := d.querySelector(li, bingAnchor)
		if a == nil {
			continue
		}
		title := jsCollapse(htmlmd.TextContent(a))
		href, ok := d.anchorHref(a)
		if !ok {
			return nil, false
		}
		if title == "" || href == "" || seen[href] {
			continue
		}
		seen[href] = true
		var snippet *string
		for _, sel := range bingSnippetSelect {
			n := d.querySelector(li, sel)
			if n == nil {
				continue
			}
			if text := jsCollapse(htmlmd.TextContent(n)); text != "" {
				s, ok := ellipsize(text, 280, 277)
				if !ok {
					return nil, false
				}
				snippet = &s
				break
			}
		}
		results = append(results, serpResult{title: title, url: href, snippet: snippet})
	}
	return results, true
}

// so360Serp is so360SerpExtractor: organic results (li.res-list) only, the
// target taken from data-mdurl (href is an opaque so.com/link redirect).
func so360Serp(d *domDoc) ([]serpResult, bool) {
	var results []serpResult
	seen := map[string]bool{}
	for _, li := range d.querySelectorAll(d.root, so360List) {
		a := d.querySelector(li, so360Anchor)
		if a == nil {
			continue
		}
		title := jsCollapse(htmlmd.TextContent(a))
		href, _ := htmlmd.Attr(a, "data-mdurl")
		if href == "" {
			h, ok := d.anchorHref(a)
			if !ok {
				return nil, false
			}
			href = h
		}
		if title == "" || href == "" || seen[href] {
			continue
		}
		seen[href] = true
		var snippet *string
		for _, sel := range so360SnippetSelect {
			n := d.querySelector(li, sel)
			if n == nil {
				continue
			}
			if text := jsCollapse(htmlmd.TextContent(n)); text != "" {
				s, ok := ellipsize(text, 280, 277)
				if !ok {
					return nil, false
				}
				snippet = &s
				break
			}
		}
		results = append(results, serpResult{title: title, url: href, snippet: snippet})
	}
	return results, true
}

var (
	so360List          = mustSel(`li.res-list`)
	so360Anchor        = mustSel(`h3.res-title a`)
	so360SnippetSelect = []*selGroup{mustSel(`[data-result-summary]`), mustSel(`.res-desc`), mustSel(`.res-rich`)}
)

// ---- a DOM view with domino's selector semantics ----

type domDoc struct {
	root    *html.Node
	address string
	base    *string
	baseSet bool
}

// anchorHref is HTMLAnchorElement.href: the href attribute resolved against
// the document base URL, ” when absent. ok=false for an element domino
// would not give an anchor's href (a foreign-namespace <a>).
func (d *domDoc) anchorHref(a *html.Node) (string, bool) {
	if a.Namespace != "" {
		return "", false
	}
	v, has := htmlmd.Attr(a, "href")
	if !has {
		return "", true
	}
	if !d.baseSet {
		d.baseSet = true
		if b := d.querySelector(d.root, baseHrefSel); b != nil {
			h, _ := htmlmd.Attr(b, "href")
			d.base = &h
		}
	}
	return jsurl.Resolve(jsurl.DocumentBaseURL(d.address, d.base), v), true
}

var baseHrefSel = mustSel(`base[href]`)

func (d *domDoc) querySelectorAll(scope *html.Node, g *selGroup) []*html.Node {
	var out []*html.Node
	htmlmd.Walk(scope, func(n *html.Node) bool {
		if n.Type == html.ElementNode && g.matchQuery(n) {
			out = append(out, n)
		}
		return true
	})
	return out
}

func (d *domDoc) querySelector(scope *html.Node, g *selGroup) *html.Node {
	var hit *html.Node
	htmlmd.Walk(scope, func(n *html.Node) bool {
		if n.Type == html.ElementNode && g.matchQuery(n) {
			hit = n
			return false
		}
		return true
	})
	return hit
}

// closest is Element.closest.
func (d *domDoc) closest(el *html.Node, g *selGroup) *html.Node {
	for n := el; n != nil && n.Type == html.ElementNode; n = n.Parent {
		if g.match(n) {
			return n
		}
	}
	return nil
}

// selGroup is a parsed selector list in domino's matcher: compounds of a
// type, #ids, .classes (`~=` on single spaces) and [attr] / [attr="v"],
// joined by descendant and child combinators. A lone `.name` query takes
// domino's getElementsByClassName shortcut (classList: any ASCII space).
type selGroup struct {
	list       []selComplex
	classQuery string // set for a lone .name: querySelector(All)'s shortcut
}

type selComplex struct {
	// compounds right to left; combs[i] joins compounds[i] to compounds[i+1]
	compounds []selCompound
	combs     []byte
}

type selAttr struct {
	name  string
	value *string
}

type selCompound struct {
	tag     string
	ids     []string
	classes []string
	attrs   []selAttr
}

var classQueryRe = lazyre.New(`^\.\w+$`)

func mustSel(s string) *selGroup {
	g := &selGroup{}
	if !strings.Contains(s, " ") && classQueryRe.MatchString(s) {
		g.classQuery = s[1:]
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		var compounds []selCompound
		var combs []byte
		toks := strings.Fields(strings.ReplaceAll(part, ">", " > "))
		pending := byte(' ')
		for i, tk := range toks {
			if tk == ">" {
				pending = '>'
				continue
			}
			if i > 0 {
				combs = append(combs, pending)
			}
			pending = ' '
			compounds = append(compounds, parseCompound(tk))
		}
		// store right to left
		for l, r := 0, len(compounds)-1; l < r; l, r = l+1, r-1 {
			compounds[l], compounds[r] = compounds[r], compounds[l]
		}
		for l, r := 0, len(combs)-1; l < r; l, r = l+1, r-1 {
			combs[l], combs[r] = combs[r], combs[l]
		}
		g.list = append(g.list, selComplex{compounds: compounds, combs: combs})
	}
	return g
}

func parseCompound(s string) selCompound {
	var c selCompound
	i := 0
	ident := func() string {
		j := i
		for j < len(s) && (s[j] == '-' || s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9') {
			j++
		}
		v := s[i:j]
		i = j
		return v
	}
	if i < len(s) && s[i] != '.' && s[i] != '#' && s[i] != '[' {
		c.tag = ident()
	}
	for i < len(s) {
		switch s[i] {
		case '.':
			i++
			c.classes = append(c.classes, ident())
		case '#':
			i++
			c.ids = append(c.ids, ident())
		case '[':
			end := strings.IndexByte(s[i:], ']')
			body := s[i+1 : i+end]
			i += end + 1
			if k, v, ok := strings.Cut(body, "="); ok {
				v = strings.Trim(v, `"`)
				c.attrs = append(c.attrs, selAttr{name: k, value: &v})
			} else {
				c.attrs = append(c.attrs, selAttr{name: body})
			}
		default:
			panic("websearch selector: unsupported " + s)
		}
	}
	return c
}

func (g *selGroup) matchQuery(n *html.Node) bool {
	if g.classQuery != "" {
		v, has := htmlmd.Attr(n, "class")
		if !has {
			return false
		}
		for _, f := range strings.FieldsFunc(v, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
		}) {
			if f == g.classQuery {
				return true
			}
		}
		return false
	}
	return g.match(n)
}

func (g *selGroup) match(n *html.Node) bool {
	for _, c := range g.list {
		if c.matchAt(n, 0) {
			return true
		}
	}
	return false
}

func (c selComplex) matchAt(n *html.Node, i int) bool {
	if !c.compounds[i].match(n) {
		return false
	}
	if i == len(c.compounds)-1 {
		return true
	}
	if c.combs[i] == '>' {
		p := n.Parent
		return p != nil && p.Type == html.ElementNode && c.matchAt(p, i+1)
	}
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && c.matchAt(p, i+1) {
			return true
		}
	}
	return false
}

func (c selCompound) match(n *html.Node) bool {
	if c.tag != "" && strings.ToLower(n.Data) != c.tag {
		return false
	}
	for _, id := range c.ids {
		if v, has := htmlmd.Attr(n, "id"); !has || v != id {
			return false
		}
	}
	for _, cl := range c.classes {
		v, has := htmlmd.Attr(n, "class")
		if !has || !tildeEq(v, cl) {
			return false
		}
	}
	for _, a := range c.attrs {
		v, has := htmlmd.Attr(n, a.name)
		if !has || (a.value != nil && v != *a.value) {
			return false
		}
	}
	return true
}

// tildeEq is domino's `~=`: val delimited by single spaces or the ends.
func tildeEq(attr, val string) bool {
	for s := 0; ; {
		i := strings.Index(attr[s:], val)
		if i < 0 {
			return false
		}
		i += s
		if (i == 0 || attr[i-1] == ' ') && (i+len(val) == len(attr) || attr[i+len(val)] == ' ') {
			return true
		}
		s = i + 1
	}
}
