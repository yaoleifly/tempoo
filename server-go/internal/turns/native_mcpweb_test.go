package turns

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	_ "github.com/ncruces/go-sqlite3/embed"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
)

// G267 tests: a fake MCP manager only; no MCP server, no network.

func g267DB(t *testing.T, settings string) func() *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT)`); err != nil {
		t.Fatal(err)
	}
	if settings != "" {
		if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data) VALUES ('default', ?)`, settings); err != nil {
			t.Fatal(err)
		}
	}
	return func() *sql.DB { return db }
}

func g267View(t *testing.T, tools ...string) *mcpclient.Snapshot {
	var objs []*jsonx.Object
	for _, s := range tools {
		objs = append(objs, mustObj(t, s))
	}
	return &mcpclient.Snapshot{Servers: []mcpclient.ServerState{
		{Name: "other", Initialized: true, Tools: []*jsonx.Object{mustObj(t, `{"name":"web_search"}`)}},
		{Name: "magpie", Initialized: true, Tools: objs},
	}}
}

func g267Turn(t *testing.T, settings string, h *fakeMCP) *turn {
	r := &Runner{DB: g267DB(t, settings), MCP: func() MCPHost { return h }}
	return &turn{r: r, p: &nodebridge.TurnPrepareResponse{MCPDirect: &nodebridge.TurnMCPDirect{TimeoutMs: 300000}}}
}

const g267MCPSettings = `{"webSearch":{"engine":"mcp","mcpServer":"  magpie "}}`

func TestG267ServerName(t *testing.T) {
	ctx := context.Background()
	for s, want := range map[string]string{
		g267MCPSettings: "magpie",
		`{"webSearch":{"engine":"google","mcpServer":"magpie"}}`: "",
		`{"webSearch":{"engine":"mcp","mcpServer":"   "}}`:       "",
		`{"webSearch":{"engine":"mcp","mcpServer":5}}`:           "",
		`{"webSearch":{"engine":"mcp"}}`:                         "",
		`{}`:                                                     "",
		`not json`:                                               "",
		``:                                                       "",
	} {
		if got := mcpWebServerName(ctx, g267DB(t, s)); got != want {
			t.Errorf("%q: %q", s, got)
		}
	}
	if mcpWebServerName(ctx, nil) != "" {
		t.Error("nil db")
	}
}

func TestG267PickTools(t *testing.T) {
	tools := func(names ...string) []mcpWebTool {
		var out []mcpWebTool
		for _, n := range names {
			out = append(out, mcpWebTool{name: n})
		}
		return out
	}
	name := func(m *mcpWebTool) string {
		if m == nil {
			return "-"
		}
		return m.name
	}
	for _, c := range []struct {
		names        []string
		search, find string
	}{
		{[]string{"search", "memory_web_search", "Web-Search", "web_fetch"}, "Web-Search", "web_fetch"},
		{[]string{"search_memories", "Search", "fetch_url"}, "Search", "fetch_url"},
		{[]string{"google_search_x", "fetchit", "read_url"}, "-", "read_url"},
		{[]string{"MEMORY_websearch"}, "-", "-"},
		{[]string{"bing_search", "WEBFETCH"}, "bing_search", "WEBFETCH"},
		// JS /i without the u flag does not fold U+017F onto s.
		{[]string{"web_" + string(rune(0x17F)) + "earch"}, "-", "-"},
	} {
		ts := tools(c.names...)
		if got := name(mcpWebPickSearch(ts)); got != c.search {
			t.Errorf("%v search = %s", c.names, got)
		}
		if got := name(mcpWebPickFetch(ts)); got != c.find {
			t.Errorf("%v fetch = %s", c.names, got)
		}
	}
}

func TestG267ArgKey(t *testing.T) {
	tool := func(schema string) *mcpWebTool {
		m := &mcpWebTool{name: "x"}
		if schema != "" {
			m.schema = mustObj(t, schema)
		}
		return m
	}
	qs := []string{"query", "q", "search", "keywords"}
	for schema, want := range map[string]string{
		``:                                      "query",
		`{"properties":{"q":{},"keywords":{}}}`: "q",
		`{"properties":{"keywords":{}}}`:        "keywords",
		`{"properties":[]}`:                     "query",
		`{"properties":null}`:                   "query",
		`{"properties":{}}`:                     "query",
	} {
		if got, err := mcpWebArgKey(tool(schema), qs, "query"); err != nil || got != want {
			t.Errorf("%s: %q %v", schema, got, err)
		}
	}
	if got, _ := mcpWebArgKey(tool(`{"properties":{}}`), []string{"limit"}, ""); got != "" {
		t.Errorf("no count key: %q", got)
	}
	for _, schema := range []string{`{"properties":"x"}`, `{"properties":3}`, `{"properties":true}`} {
		if _, err := mcpWebArgKey(tool(schema), qs, "query"); err == nil {
			t.Errorf("%s: in on a primitive must throw", schema)
		}
	}
}

func g267Res(t *testing.T, s string) any {
	v, err := jsjson.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestG267Parse(t *testing.T) {
	for _, c := range []struct{ res, want string }{
		// structuredContent rows; title falls back to the url, text keys pick markdown.
		{`{"structuredContent":{"results":[{"link":" https://a.example.invalid/x ","name":"A","description":"da","raw_content":"md"},{"url":"https://b.example.invalid"},{"title":"no url"},5,null]},"content":[{"type":"text","text":"ignored"}]}`,
			`A|https://a.example.invalid/x|da|md;https://b.example.invalid|https://b.example.invalid||`},
		// web.results nesting
		{`{"structuredContent":{"web":{"results":[{"href":"https://c.example.invalid","title":"C","summary":"s"}]}}}`,
			`C|https://c.example.invalid|s|`},
		// JSON text when no structured rows
		{`{"content":[{"type":"text","text":"  [{\"source\":\"https://d.example.invalid\",\"title\":\"D\",\"snippet\":\"  sn  \"}]"}]}`,
			`D|https://d.example.invalid|sn|`},
		// plain text: one result titled by the query
		{`{"content":[{"type":"text","text":"line one"},{"type":"image","data":"x"},{"type":"text","text":"line two "}]}`,
			`q1||line one\n\nline two|`},
		// JSON text with no linked rows falls back to the text
		{`{"content":[{"type":"text","text":"{\"items\":[{\"title\":\"x\"}]}"}]}`,
			`q1||{"items":[{"title":"x"}]}|`},
		// bad JSON text is just text
		{`{"content":[{"type":"text","text":"[oops"}]}`, `q1||[oops|`},
		// a text that lists its pages: "1. Title — URL" and the page's text
		{`{"content":[{"type":"text","text":"1. A — https://a.example.invalid\nabout a\n\n2. B — https://b.example.invalid"}]}`,
			`A|https://a.example.invalid|about a|;B|https://b.example.invalid||`},
		// an answer and its sources: the words last, without an address
		{`{"content":[{"type":"text","text":"It rains.\n\nSources:\n- A — https://a.example.invalid"}]}`,
			`A|https://a.example.invalid||;q1||It rains.|`},
		// nothing at all
		{`{"content":[]}`, ``},
		{`{}`, ``},
	} {
		got, err := mcpWebParse(g267Res(t, c.res), "q1")
		if err != nil {
			t.Fatalf("%s: %v", c.res, err)
		}
		var parts []string
		for _, r := range got {
			parts = append(parts, r.title+"|"+r.url+"|"+r.snippet+"|"+r.markdown)
		}
		if s := strings.Join(parts, ";"); s != strings.ReplaceAll(c.want, `\n`, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", c.res, s, c.want)
		}
	}
	if _, err := mcpWebParse(g267Res(t, `{"isError":true,"content":[{"type":"text","text":"quota"}]}`), "q"); err == nil || err.Error() != "quota" {
		t.Fatalf("isError = %v", err)
	}
	if _, err := mcpWebParse(g267Res(t, `{"isError":1}`), "q"); err == nil || err.Error() != "The MCP tool returned an error." {
		t.Fatalf("isError empty = %v", err)
	}
	// A lone surrogate escape in JSON text is left to Node.
	lone := `{"content":[{"type":"text","text":"[{\"url\":\"https://e.example.invalid\",\"title\":\"` + `\\` + `ud800\"}]"}]}`
	if _, err := mcpWebParse(g267Res(t, lone), "q"); !errors.Is(err, errNativeFallback) {
		t.Fatalf("lone surrogate = %v", err)
	}
}

// g267Search runs perform with the MCP engine; the default search's fetches
// fail at once and are counted.
func g267Search(t *testing.T, h *fakeMCP, query string) (string, int, error) {
	tr := g267Turn(t, g267MCPSettings, h)
	gets := 0
	ws := &webSearcher{userAgent: "UA", engine: "mcp", mcpWeb: tr.newMCPWeb}
	ws.get = func(context.Context, string, []providers.Header) (*providers.FetchResult, error) {
		gets++
		return nil, &nativeToolError{Msg: "no network in tests"}
	}
	out, err := ws.perform(context.Background(), query, nil, []string{"blocked.example.invalid"}, 3, false)
	var parts []string
	for _, o := range out {
		if at, _ := o.Get("fetchedAt"); at == nil {
			t.Errorf("no fetchedAt: %s", jsjson.MarshalString(o))
		}
		o.Delete("fetchedAt")
		parts = append(parts, jsjson.MarshalString(o))
	}
	return strings.Join(parts, "\n"), gets, err
}

func TestG267Search(t *testing.T) {
	view := g267View(t, `{"name":"memory_search"}`, `{"name":"web_search","inputSchema":{"properties":{"q":{"type":"string"},"num_results":{"type":"number"}}}}`)
	h := &fakeMCP{view: view, result: `{"structuredContent":{"results":[` +
		`{"url":"https://a.example.invalid/1","title":"A1","snippet":"first"},` +
		`{"url":"https://blocked.example.invalid/x","title":"B"},` +
		`{"url":"https://a.example.invalid/1","title":"A1 again","snippet":"  again   here ","markdown":"# body"},` +
		`{"url":"https://c.example.invalid","title":"C"},` +
		`{"url":"https://d.example.invalid","title":"D"},` +
		`{"url":"https://e.example.invalid","title":"E"}]}}`}
	got, gets, err := g267Search(t, h, "go news")
	if err != nil || gets != 0 {
		t.Fatalf("err = %v, gets = %d", err, gets)
	}
	if len(h.calls) != 1 || h.calls[0] != `magpie/web_search {"q":"go news","num_results":3}` {
		t.Fatalf("calls = %v", h.calls)
	}
	// The MCP results are cut to 3 first; the blocked one goes; a URL's last row stands for it.
	want := `{"title":"A1 again","url":"https://a.example.invalid/1","snippet":"again   here","markdown":"# body","summary":"again   here"}`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}

	// Plain text answers as one result titled by the query.
	h = &fakeMCP{view: g267View(t, `{"name":"search"}`), result: `{"content":[{"type":"text","text":"the answer"}]}`}
	if got, _, err := g267Search(t, h, "q2"); err != nil || got != `{"title":"q2","url":"","snippet":"the answer","summary":"the answer"}` {
		t.Fatalf("text: %s %v", got, err)
	}
	if h.calls[0] != `magpie/search {"query":"q2"}` {
		t.Fatalf("calls = %v", h.calls)
	}

	// An answer with a list of sources: the pages, at most 3 of them and
	// none of a blocked site, and the answer last; the answer goes too when
	// no page is left.
	h = &fakeMCP{view: g267View(t, `{"name":"search"}`), result: `{"content":[{"type":"text","text":"It rains.\n\nSources:\n` +
		`- A — https://a.example.invalid\n- X — https://blocked.example.invalid/x\n- B — https://b.example.invalid\n- C — https://c.example.invalid"}]}`}
	if got, _, err := g267Search(t, h, "q5"); err != nil || got != `{"title":"A","url":"https://a.example.invalid"}`+"\n"+
		`{"title":"B","url":"https://b.example.invalid"}`+"\n"+`{"title":"q5","url":"","snippet":"It rains.","summary":"It rains."}` {
		t.Fatalf("sources: %s %v", got, err)
	}
	h = &fakeMCP{view: g267View(t, `{"name":"search"}`), result: `{"content":[{"type":"text","text":"It rains.\n\nSources:\n- X — https://blocked.example.invalid/x"}]}`}
	if got, _, err := g267Search(t, h, "q6"); err != nil || got != `` {
		t.Fatalf("blocked sources: %s %v", got, err)
	}

	// No search tool, an error result and a failed call search as before.
	for _, h := range []*fakeMCP{
		{view: g267View(t, `{"name":"web_fetch"}`)},
		{view: g267View(t, `{"name":"web_search"}`), result: `{"isError":true,"content":[{"type":"text","text":"quota"}]}`},
		{view: g267View(t, `{"name":"web_search"}`), err: errors.New("not connected")},
		{view: g267View(t, `{"name":"web_search","inputSchema":{"properties":"x"}}`)},
	} {
		if _, gets, err := g267Search(t, h, "q3"); gets == 0 {
			t.Fatalf("%+v: the default search did not run (%v)", h.view.Servers[1].Tools, err)
		}
	}

	// A cancelled search stops.
	h = &fakeMCP{view: g267View(t, `{"name":"web_search"}`), block: true}
	tr := g267Turn(t, g267MCPSettings, h)
	ws := &webSearcher{userAgent: "UA", engine: "mcp", mcpWeb: tr.newMCPWeb}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := ws.perform(ctx, "q4", nil, nil, 3, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled = %v", err)
	}
}

func TestG267FetchURLs(t *testing.T) {
	view := g267View(t, `{"name":"web_fetch_exa","inputSchema":{"properties":{"urls":{"type":"array","items":{"type":"string"}}},"required":["urls"]}}`)
	h := &fakeMCP{view: view, result: `{"content":[{"type":"text","text":"# Page"}]}`}
	tr := g267Turn(t, g267MCPSettings, h)
	ctx := context.Background()
	m, err := tr.newMCPWeb(ctx)
	if err != nil || m == nil {
		t.Fatalf("newMCPWeb = %v %v", m, err)
	}
	if text, ok, err := m.fetch(ctx, "https://a.example.invalid/p"); err != nil || !ok || text != "# Page" {
		t.Fatalf("fetch = %q %v %v", text, ok, err)
	}
	if len(h.calls) != 1 || h.calls[0] != `magpie/web_fetch_exa {"urls":["https://a.example.invalid/p"]}` {
		t.Fatalf("calls = %v", h.calls)
	}
}

func TestG267Fetch(t *testing.T) {
	view := g267View(t, `{"name":"web_fetch","inputSchema":{"properties":{"uri":{}}}}`)
	long := strings.Repeat("word ", 20)
	h := &fakeMCP{view: view, result: `{"content":[{"type":"text","text":"# Page\n\n` + long + `"}]}`}
	tr := g267Turn(t, g267MCPSettings, h)
	out, err := tr.nativeWebFetch(context.Background(), jsjson.Obj("url", "https://a.example.invalid/p", "prompt", "page"))
	if err != nil {
		t.Fatal(err)
	}
	o := out.(*jsjson.Object)
	if o.GetString("contentType") != "text/markdown" || !strings.HasPrefix(o.GetString("markdown"), "# Page") || o.GetString("url") != "https://a.example.invalid/p" {
		t.Fatalf("out = %s", jsjson.MarshalString(o))
	}
	if len(h.calls) != 1 || h.calls[0] != `magpie/web_fetch {"uri":"https://a.example.invalid/p"}` {
		t.Fatalf("calls = %v", h.calls)
	}

	// Sites Alma holds cookies for, non-http URLs, an empty answer and an
	// error result are left to the direct fetch (ok=false, no error).
	skip := func(tr *turn, url string) {
		t.Helper()
		tr.r.ToolCookies = func(_, host, _ string) (string, error) {
			if host == "signed-in.example.invalid" {
				return "sid=1", nil
			}
			return "", nil
		}
		m, err := tr.newMCPWeb(context.Background())
		if err != nil || m == nil {
			t.Fatalf("newMCPWeb = %v %v", m, err)
		}
		if out, ok, err := tr.fetchViaMCP(context.Background(), m, url, ""); ok || err != nil || out != nil {
			t.Fatalf("%s: %v %v %v", url, out, ok, err)
		}
	}
	h = &fakeMCP{view: view, result: `{"content":[{"type":"text","text":"x"}]}`}
	tr = g267Turn(t, g267MCPSettings, h)
	skip(tr, "https://signed-in.example.invalid/a")
	skip(tr, "file:///etc/hosts")
	skip(tr, "ftp://a.example.invalid/x")
	if len(h.calls) != 0 {
		t.Fatalf("calls = %v", h.calls)
	}
	m0, _ := tr.newMCPWeb(context.Background())
	if out, ok, err := tr.fetchViaMCP(context.Background(), m0, "HTTPS://a.example.invalid/x", ""); !ok || err != nil || out == nil || len(h.calls) != 1 {
		t.Fatalf("HTTPS: %v %v %v %v", out, ok, err, h.calls)
	}
	for _, res := range []string{`{"content":[]}`, `{"isError":true}`} {
		h = &fakeMCP{view: view, result: res}
		tr = g267Turn(t, g267MCPSettings, h)
		tr.r.ToolCookies = nil
		m, _ := tr.newMCPWeb(context.Background())
		if out, ok, err := tr.fetchViaMCP(context.Background(), m, "https://a.example.invalid/q", ""); ok || err != nil || out != nil || len(h.calls) != 1 {
			t.Fatalf("%s: %v %v %v %v", res, out, ok, err, h.calls)
		}
	}
	h = &fakeMCP{view: view, block: true}
	tr = g267Turn(t, g267MCPSettings, h)
	m, _ := tr.newMCPWeb(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := tr.fetchViaMCP(ctx, m, "https://a.example.invalid/q", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled = %v", err)
	}

	// A bad max_bytes is Node's before anything is asked.
	h = &fakeMCP{view: view, result: `{"content":[{"type":"text","text":"x"}]}`}
	tr = g267Turn(t, g267MCPSettings, h)
	if _, err := tr.nativeWebFetch(context.Background(), jsjson.Obj("url", "https://a.example.invalid", "max_bytes", "big")); !errors.Is(err, errNativeFallback) || len(h.calls) != 0 {
		t.Fatalf("max_bytes: %v %v", err, h.calls)
	}
}

func TestG267Dispatch(t *testing.T) {
	h := &fakeMCP{}
	web := &nodebridge.TurnNativeWeb{Engine: "mcp"}
	tr := g267Turn(t, g267MCPSettings, h)
	if tr.webViaNode(web) {
		t.Fatal("mcp with Go's MCP servers must stay in Go")
	}
	if tr.webViaNode(&nodebridge.TurnNativeWeb{Engine: "deepseek"}) || tr.webViaNode(&nodebridge.TurnNativeWeb{Engine: "google"}) || tr.webViaNode(nil) {
		t.Fatal("deepseek and google are Go's")
	}
	t.Setenv("ALMA_NODE_WEB_MCP", "1")
	if !tr.webViaNode(web) {
		t.Fatal("kill switch")
	}
	t.Setenv("ALMA_NODE_WEB_MCP", "")
	tr.p.MCPDirect = nil
	if !tr.webViaNode(web) {
		t.Fatal("MCP servers in Node: the engine is Node's")
	}
	// The setting turned to MCP mid-turn while the MCP servers are Node's.
	if _, err := tr.newMCPWeb(context.Background()); !errors.Is(err, errNativeFallback) {
		t.Fatalf("newMCPWeb = %v", err)
	}
	tr = g267Turn(t, `{"webSearch":{"engine":"google"}}`, h)
	if m, err := tr.newMCPWeb(context.Background()); m != nil || err != nil {
		t.Fatalf("google: %v %v", m, err)
	}
}
