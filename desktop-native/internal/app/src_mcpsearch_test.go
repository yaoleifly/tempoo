package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func srcSearchPart(typ, name, output string) api.Part {
	return api.Part{Type: typ, ToolName: name, ToolCallID: "c-" + typ + name, State: "output-available",
		Input: json.RawMessage(`{"query":"rain"}`), Output: json.RawMessage(output)}
}

func srcShown(tt *ui.Tester, s string) bool {
	_, ok := tt.Find(s)
	return ok
}

func srcTitles(rs []srcResult) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Title+" "+r.URL)
	}
	return strings.Join(out, "; ")
}

// With the web search engine set to an MCP server, a search that answered in
// words showed "Used 1 sources" with one row: the query, and an empty link
// that opened a folder (Discord: Freedom).
func TestSrcWordsAreNoSource(t *testing.T) {
	a, ts := liveApp()
	m := mustMsg("a1", "assistant", "It rains [2].", 1)
	m.Message.Parts = append([]api.Part{
		srcSearchPart("tool-WebSearch", "", `{"query":"rain","results":[{"title":"rain","url":"","snippet":"It rains today.","citationIndex":1},`+
			`{"title":"Weather","url":"https://w.example.invalid/today","citationIndex":2},{"title":"Folder","url":"C:\\Users","citationIndex":3}]}`),
	}, m.Message.Parts...)
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "weather?", 0), m}
	mc := a.srcCites(&ts.data.Messages[1])
	if got := srcTitles(mc.results); got != "Weather https://w.example.invalid/today" {
		t.Fatalf("sources = %s", got)
	}
	if mc.byIndex[1] != nil || mc.byIndex[3] != nil || mc.byIndex[2] == nil || mc.byIndex[2].Title != "Weather" {
		t.Fatalf("cited = %+v", mc.byIndex)
	}
	if _, sources := a.srcResources(); len(sources) != 1 {
		t.Fatalf("resources = %+v", sources)
	}

	// Words alone: no source list; the tool's own result says them.
	words := srcSearchPart("tool-WebSearch", "", `{"query":"rain now","results":[{"title":"rain now","url":"","snippet":"It rains today."}]}`)
	var pt *api.Part = &words
	tt := ui.NewTester(func(c *ui.Context) {
		if !a.srcWebSearchResult(c, theme.Light(), pt) {
			t.Error("the result was left to the plain one")
		}
	}, 600, 400)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if !srcShown(tt, "It rains today.") || srcShown(tt, mzUsedSources(1)) {
		t.Fatalf("drawn: %q", tt.Texts())
	}
	pt = &ts.data.Messages[1].Message.Parts[0]
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if !srcShown(tt, "It rains today.") || !srcShown(tt, mzUsedSources(1)) {
		t.Fatalf("drawn: %q", tt.Texts())
	}
}

// A search tool the model called by its own name lists its pages with the
// sources; numbers in the reply are not made its citations.
func TestSrcMCPSearchPages(t *testing.T) {
	text := func(s string) string {
		b, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}, "isError": false})
		return string(b)
	}
	list := "1. A — https://a.example.invalid\nabout a\n\n2. B — https://b.example.invalid"
	const both = "A https://a.example.invalid; B https://b.example.invalid"
	bare, _ := json.Marshal(list)
	for _, c := range []struct{ typ, name, out, want string }{
		{"tool-magpie-web-search__web_search", "", text(list), both},
		{"dynamic-tool", "mcp__magpie__web_search", text(list), both},
		{"dynamic-tool", "brave__brave_web_search", string(bare), both},
		{"tool-tavily__tavily-search", "", `[{"type":"text","text":"Title: A\nURL: https://a.example.invalid\n\nTitle: B\nURL: https://b.example.invalid"}]`, both},
		{"tool-x__web_search", "", text(`{"results":[{"title":"A","url":"https://a.example.invalid","score":1},{"name":"B","link":"https://b.example.invalid"},{"title":"no address"}]}`), both},
		{"tool-x__web_search", "", `{"structuredContent":{"web":{"results":[{"url":"https://a.example.invalid"}]}},"content":[]}`, "https://a.example.invalid https://a.example.invalid"},
		{"tool-x__web_search", "", text("It rains."), ""},
		{"tool-x__web_search", "", `{"isError":true,"content":[{"type":"text","text":"1. A — https://a.example.invalid"}]}`, ""},
		{"tool-x__web_search", "", ``, ""},
		{"tool-notes__search", "", text(list), ""},
		{"tool-Bash", "", text(list), ""},
	} {
		pt := srcSearchPart(c.typ, c.name, c.out)
		if got := srcTitles(srcSearchPages(&pt)); got != c.want {
			t.Errorf("%s%s %s:\n got %s\nwant %s", c.typ, c.name, c.out, got, c.want)
		}
	}

	a, ts := liveApp()
	m := mustMsg("a1", "assistant", "See [1].", 1)
	m.Message.Parts = append([]api.Part{srcSearchPart("tool-magpie-web-search__web_search", "", text(list))}, m.Message.Parts...)
	ts.data.Messages = []api.Message{mustMsg("u1", "user", "a or b?", 0), m}
	mc := a.srcCites(&ts.data.Messages[1])
	if len(mc.results) != 0 || len(mc.byIndex) != 0 || srcTitles(mc.pages) != both {
		t.Fatalf("cites = %+v", mc)
	}
	tt := ui.NewTester(func(c *ui.Context) { a.srcMessageSources(c, theme.Light(), &ts.data.Messages[1], false) }, 600, 400)
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if !srcShown(tt, mzUsedSources(2)) {
		t.Fatalf("drawn: %q", tt.Texts())
	}
	if _, sources := a.srcResources(); len(sources) != 2 {
		t.Fatalf("resources = %+v", sources)
	}
}
