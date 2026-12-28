package turns

// G267: Settings → Web Search → MCP server in Go (electron/tools/mcpWeb.ts,
// Discord: xinmm). WebSearch and WebFetch ask the chosen server's own search
// and fetch tools through Go's MCP manager; whatever it cannot answer (no
// such tool, an error, not connected) is searched or fetched here as
// before. A turn whose MCP servers are not Go's (no direct MCP), and the
// kill switch ALMA_NODE_WEB_MCP=1, leave the engine to Node.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/jsurl"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/searchlist"
)

// webMCPInGo: the "mcp" engine's calls run in Go when the turn's MCP
// servers are Go's.
func webMCPInGo(host MCPHost) bool {
	return host != nil && os.Getenv("ALMA_NODE_WEB_MCP") != "1"
}

// webSearchSettings is JSON.parse(settingsData)?.webSearch, read at the
// call as Node reads it (nil: none, or not an object).
func webSearchSettings(ctx context.Context, dbf func() *sql.DB) *jsonx.Object {
	if dbf == nil {
		return nil
	}
	db := dbf()
	if db == nil {
		return nil
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil || raw == "" {
		return nil
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	ws, _ := jsonx.AsObject(o.Val("webSearch"))
	return ws
}

// mcpWebServerName is mcpWebServer(): the server Settings → Web Search
// names when MCP is the engine ("" none).
func mcpWebServerName(ctx context.Context, dbf func() *sql.DB) string {
	ws := webSearchSettings(ctx, dbf)
	if ws == nil || ws.Val("engine") != "mcp" {
		return ""
	}
	name, _ := ws.Val("mcpServer").(string)
	return htmlmd.JSTrim(name)
}

// mcpWebTool is one of the server's tools: its name and inputSchema.
type mcpWebTool struct {
	name   string
	schema *jsonx.Object
}

func mcpWebTools(host MCPHost, server string) []mcpWebTool {
	var out []mcpWebTool
	for _, sv := range host.View().Servers {
		if sv.Name != server {
			continue
		}
		for _, t := range sv.Tools {
			n, _ := t.Val("name").(string)
			s, _ := jsonx.AsObject(t.Val("inputSchema"))
			out = append(out, mcpWebTool{name: n, schema: s})
		}
		break
	}
	return out
}

var (
	mcpWebMemoryRe      = lazyre.New(`memor`)
	mcpWebSearchRe      = lazyre.New(`web[_-]?search`)
	mcpWebPlainSearchRe = lazyre.New(`^(search|google_search|bing_search|search_web)$`)
	mcpWebFetchRe       = lazyre.New(`web[_-]?fetch`)
	mcpWebPlainFetchRe  = lazyre.New(`^(fetch|fetch_url|read_url|url_fetch)$`)
)

func mcpWebFind(tools []mcpWebTool, re *lazyre.Regexp) *mcpWebTool {
	for i := range tools {
		if re.MatchString(asciiLower(tools[i].name)) {
			return &tools[i]
		}
	}
	return nil
}

// mcpWebPickSearch is pickSearchTool: web_search first, then a plain
// search; never a memory search.
func mcpWebPickSearch(tools []mcpWebTool) *mcpWebTool {
	var ok []mcpWebTool
	for _, t := range tools {
		if !mcpWebMemoryRe.MatchString(asciiLower(t.name)) {
			ok = append(ok, t)
		}
	}
	if t := mcpWebFind(ok, mcpWebSearchRe); t != nil {
		return t
	}
	return mcpWebFind(ok, mcpWebPlainSearchRe)
}

// mcpWebPickFetch is pickFetchTool.
func mcpWebPickFetch(tools []mcpWebTool) *mcpWebTool {
	if t := mcpWebFind(tools, mcpWebFetchRe); t != nil {
		return t
	}
	return mcpWebFind(tools, mcpWebPlainFetchRe)
}

var errMCPWebProps = errors.New("Cannot use 'in' operator to search in inputSchema.properties")

// mcpWebArgKey is argKey: the first of names the tool's
// inputSchema.properties has, else fallback ("" none). Properties that are a
// primitive make `in` throw.
func mcpWebArgKey(t *mcpWebTool, names []string, fallback string) (string, error) {
	var props any
	if t.schema != nil {
		props = t.schema.Val("properties")
	}
	switch p := props.(type) {
	case nil, []any:
	case *jsonx.Object:
		for _, n := range names {
			if _, has := p.Get(n); has {
				return n, nil
			}
		}
	default:
		return "", errMCPWebProps
	}
	return fallback, nil
}

// mcpWebText is mcpText: the result's text parts; an error result fails with
// its text.
func mcpWebText(result any) (string, error) {
	r, _ := result.(*jsjson.Object)
	var parts []string
	if r != nil {
		content, _ := r.Get("content")
		arr, _ := content.([]any)
		for _, p := range arr {
			po, _ := p.(*jsjson.Object)
			if po == nil {
				continue
			}
			typ, _ := po.Get("type")
			text, _ := po.Get("text")
			if s, ok := text.(string); ok && typ == "text" {
				parts = append(parts, s)
			}
		}
	}
	text := htmlmd.JSTrim(strings.Join(parts, "\n\n"))
	if r != nil {
		if e, _ := r.Get("isError"); jsTruthy(e) {
			if text == "" {
				text = "The MCP tool returned an error."
			}
			return "", errors.New(text)
		}
	}
	return text, nil
}

// mcpWebRows is rowsOf.
func mcpWebRows(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case *jsjson.Object:
		for _, k := range []string{"results", "items", "organic", "data", "web"} {
			r, _ := x.Get(k)
			if arr, ok := r.([]any); ok {
				return arr
			}
			if ro, ok := r.(*jsjson.Object); ok {
				if inner, _ := ro.Get("results"); inner != nil {
					if arr, ok := inner.([]any); ok {
						return arr
					}
				}
			}
		}
	}
	return nil
}

func mcpWebStr(o *jsjson.Object, keys ...string) string {
	for _, k := range keys {
		v, _ := o.Get(k)
		if s, ok := v.(string); ok {
			if t := htmlmd.JSTrim(s); t != "" {
				return t
			}
		}
	}
	return ""
}

// mcpWebResult is McpWebResult (snippet and markdown "" when undefined).
type mcpWebResult struct {
	title, url, snippet, markdown string
}

// loneSurrogateEscapeRe: an escape JSON.parse keeps as a lone surrogate,
// which a Go string cannot hold (an escaped pair matches too).
var loneSurrogateEscapeRe = lazyre.New(`\\u[dD][89a-fA-F]`)

// mcpWebParse is parseSearchResult: the tool's structured rows when it gives
// them (structuredContent, or JSON text), else the pages its text lists,
// and last, without an address, the words that are no page's (all of a text
// with no list): what the search says, for the model, and no source to open.
func mcpWebParse(result any, query string) ([]mcpWebResult, error) {
	var structured any
	if r, ok := result.(*jsjson.Object); ok {
		structured, _ = r.Get("structuredContent")
	}
	text, err := mcpWebText(result)
	if err != nil {
		return nil, err
	}
	rows := mcpWebRows(structured)
	if rows == nil && (strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{")) {
		if loneSurrogateEscapeRe.MatchString(text) {
			return nil, errNativeFallback
		}
		if v, err := jsjson.DecodeString(text); err == nil {
			rows = mcpWebRows(v)
		}
	}
	var out []mcpWebResult
	for _, row := range rows {
		o, ok := row.(*jsjson.Object)
		if !ok || o == nil {
			continue
		}
		u := mcpWebStr(o, "url", "link", "href", "source")
		if u == "" {
			continue
		}
		title := mcpWebStr(o, "title", "name")
		if title == "" {
			title = u
		}
		out = append(out, mcpWebResult{title: title, url: u,
			snippet:  mcpWebStr(o, "snippet", "description", "summary"),
			markdown: mcpWebStr(o, "markdown", "content", "text", "raw_content")})
	}
	if len(out) > 0 || text == "" {
		return out, nil
	}
	pages, words := searchlist.Parse(text)
	for _, p := range pages {
		out = append(out, mcpWebResult{title: p.Title, url: p.URL, snippet: p.Text})
	}
	if words != "" {
		out = append(out, mcpWebResult{title: query, snippet: words})
	}
	return out, nil
}

// mcpWebCap is capSearchResults: at most n pages, and the words beside them.
func mcpWebCap(found []mcpWebResult, n int) []mcpWebResult {
	var pages, words []mcpWebResult
	for _, r := range found {
		if r.url == "" {
			words = append(words, r)
		} else if len(pages) < n {
			pages = append(pages, r)
		}
	}
	return append(pages, words...)
}

// mcpWeb is the chosen server as one call sees it.
type mcpWeb struct {
	server string
	host   MCPHost
	call   func(ctx context.Context, tool string, args *jsjson.Object) (any, error)
}

// newMCPWeb is the turn's mcpWeb for this call (nil: no MCP server
// chosen); a server chosen while the turn's MCP servers are not Go's is
// errNativeFallback.
func (t *turn) newMCPWeb(ctx context.Context) (*mcpWeb, error) {
	server := mcpWebServerName(ctx, t.r.DB)
	if server == "" {
		return nil, nil
	}
	host := t.mcpHost()
	if !webMCPInGo(host) {
		return nil, errNativeFallback
	}
	return &mcpWeb{server: server, host: host, call: func(c context.Context, tool string, args *jsjson.Object) (any, error) {
		return t.callMCPTool(c, host, server, tool, args)
	}}, nil
}

// search is mcpWebSearch: nil results and no error when the server has no
// search tool.
func (m *mcpWeb) search(ctx context.Context, query string, maxResults int) ([]mcpWebResult, bool, error) {
	tool := mcpWebPickSearch(mcpWebTools(m.host, m.server))
	if tool == nil {
		return nil, false, nil
	}
	qk, err := mcpWebArgKey(tool, []string{"query", "q", "search", "keywords"}, "query")
	if err != nil {
		return nil, false, err
	}
	args := jsjson.Obj(qk, query)
	ck, err := mcpWebArgKey(tool, []string{"max_results", "maxResults", "count", "limit", "num_results", "numResults"}, "")
	if err != nil {
		return nil, false, err
	}
	if ck != "" {
		args.Set(ck, float64(maxResults))
	}
	log.Printf("[WebSearch] Using MCP server %s: %s", m.server, tool.name)
	res, err := m.call(ctx, tool.name, args)
	if err != nil {
		return nil, false, err
	}
	out, err := mcpWebParse(res, query)
	if err != nil {
		return nil, false, err
	}
	return mcpWebCap(out, max(maxResults, 1)), true, nil
}

// fetch is mcpWebFetch: ok=false when the server has no fetch tool.
func (m *mcpWeb) fetch(ctx context.Context, rawURL string) (string, bool, error) {
	tool := mcpWebPickFetch(mcpWebTools(m.host, m.server))
	if tool == nil {
		return "", false, nil
	}
	log.Printf("[WebFetch] Using MCP server %s: %s", m.server, tool.name)
	k, err := mcpWebArgKey(tool, []string{"url", "uri", "link", "urls"}, "url")
	if err != nil {
		return "", false, err
	}
	var value any = rawURL
	if k == "urls" {
		value = []string{rawURL}
	}
	res, err := m.call(ctx, tool.name, jsjson.Obj(k, value))
	if err != nil {
		return "", false, err
	}
	text, err := mcpWebText(res)
	if err != nil {
		return "", false, err
	}
	if text == "" {
		return "", false, errors.New(m.server + " returned nothing for " + rawURL + ".")
	}
	return text, true, nil
}

// searchResults is performSearch's MCP branch: the results it returns, or
// ok=false to search as before.
func (m *mcpWeb) searchResults(ctx context.Context, query string, allowed, blocked []string, maxResults int, now func() time.Time) ([]*jsjson.Object, bool, error) {
	found, has, err := m.search(ctx, query, maxResults)
	if err == nil && has {
		kept, ok := mcpWebKeep(found, allowed, blocked, maxResults)
		if !ok {
			return nil, false, errNativeFallback
		}
		pages := 0
		for _, r := range found {
			if r.url != "" {
				pages++
			}
		}
		log.Printf("[WebSearch] MCP server %s returned %d pages, %d results kept", m.server, pages, len(kept))
		if len(found) > 0 && pages == 0 {
			log.Printf("[WebSearch] MCP server %s answered with no list of pages: its text goes to the model, with no sources to show", m.server)
		}
		fetchedAt := jsISOTime(now())
		out := make([]*jsjson.Object, len(kept))
		for i, r := range kept {
			o := jsjson.NewObject()
			o.Set("title", r.title)
			o.Set("url", r.url)
			if r.snippet != "" {
				o.Set("snippet", r.snippet)
			}
			if r.markdown != "" {
				o.Set("markdown", r.markdown)
			}
			if r.snippet != "" {
				o.Set("summary", r.snippet)
			}
			o.Set("fetchedAt", fetchedAt)
			out[i] = o
		}
		return out, true, nil
	}
	if err == nil {
		log.Printf("[WebSearch] MCP server %s has no search tool; using the default search", m.server)
		return nil, false, nil
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if errors.Is(err, errNativeFallback) {
		return nil, false, err
	}
	log.Printf("[WebSearch] MCP server %s failed (%s); using the default search", m.server, err.Error())
	return nil, false, nil
}

// mcpWebKeep is the filter performSearch runs on the server's results: the
// linked ones through filterSerpResults (each URL's last row standing for
// it) with the words written from them, or all of them when none is linked.
func mcpWebKeep(found []mcpWebResult, allowed, blocked []string, maxResults int) ([]mcpWebResult, bool) {
	if maxResults < 0 {
		return nil, false
	}
	var linked []serpResult
	var words []mcpWebResult
	byURL := map[string]mcpWebResult{}
	for _, r := range found {
		if r.url == "" {
			words = append(words, r)
			continue
		}
		var snip *string
		if r.snippet != "" {
			s := r.snippet
			snip = &s
		}
		linked = append(linked, serpResult{title: r.title, url: r.url, snippet: snip})
		byURL[r.url] = r
	}
	if len(linked) == 0 {
		return found, true
	}
	filtered, ok := filterSerpResults(linked, allowed, blocked)
	if !ok {
		return nil, false
	}
	if len(filtered) > maxResults {
		filtered = filtered[:maxResults]
	}
	out := make([]mcpWebResult, len(filtered))
	for i, f := range filtered {
		out[i] = byURL[f.url]
	}
	if len(out) > 0 {
		out = append(out, words...)
	}
	return out, true
}

// webSignedIn is !!toolCookieJar.headerFor(url): Alma holds sign-in
// cookies for the site, so only a local fetch may read it.
func (t *turn) webSignedIn(rawURL string) (bool, error) {
	if t.r.ToolCookies == nil {
		return false, nil
	}
	u, ok, sure := jsurl.Parse(rawURL)
	if !sure {
		return false, errNativeFallback
	}
	if !ok || (u.Protocol != "http:" && u.Protocol != "https:") {
		return false, nil
	}
	cookie, err := t.r.ToolCookies(u.Protocol, u.Hostname, u.Pathname)
	if err != nil {
		return false, errNativeFallback
	}
	return cookie != "", nil
}

// httpURLPrefix is /^https?:\/\//i.
func httpURLPrefix(s string) bool {
	l := asciiLower(s[:min(len(s), 8)])
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// fetchViaMCP is WebFetch's MCP branch: the result, or ok=false to fetch
// the page as before. A site Alma holds sign-in cookies for is fetched here.
func (t *turn) fetchViaMCP(ctx context.Context, m *mcpWeb, rawURL, prompt string) (any, bool, error) {
	if !httpURLPrefix(rawURL) {
		return nil, false, nil
	}
	if signed, err := t.webSignedIn(rawURL); err != nil || signed {
		return nil, false, err
	}
	text, ok, err := m.fetch(ctx, rawURL)
	if err == nil {
		if !ok {
			return nil, false, nil
		}
		out, err := webFetchOutput(rawURL, "text/markdown", text, prompt)
		return out, err == nil, err
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	log.Printf("[WebFetch] MCP server %s failed (%s); fetching it directly", m.server, err.Error())
	return nil, false, nil
}
