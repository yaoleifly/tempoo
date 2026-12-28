package memories

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
)

// g343Host is a fake MCP host: no real MCP server is reached.
type g343Host struct {
	tools []string // JSON tool objects of the "magpie" server
	res   string   // the call's JSON answer
	err   error
	block bool
	calls []string

	noProject string // the answer to a call that names a project ("" the same)
}

func (h *g343Host) Call(ctx context.Context, server, tool string, args *jsonx.Object) (any, error) {
	h.calls = append(h.calls, server+" "+tool+" "+jsonx.MarshalString(args))
	if h.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if h.err != nil {
		return nil, h.err
	}
	res := h.res
	if h.noProject != "" && args.Has("project") {
		res = h.noProject
	}
	v, err := jsonx.Parse([]byte(res))
	if err != nil {
		panic(err)
	}
	return v, nil
}

func (h *g343Host) View() *mcpclient.Snapshot {
	var tools []*jsonx.Object
	for _, t := range h.tools {
		v, err := jsonx.Parse([]byte(t))
		if err != nil {
			panic(err)
		}
		tools = append(tools, v.(*jsonx.Object))
	}
	return &mcpclient.Snapshot{Servers: []mcpclient.ServerState{{Name: "other"}, {Name: "magpie", Initialized: true, Tools: tools}}}
}

type g343Event struct {
	Type              string   `json:"type"`
	Stage             string   `json:"stage"`
	Message           string   `json:"message"`
	Error             string   `json:"error"`
	RetrievedMemories []Memory `json:"retrievedMemories"`
	Result            struct {
		Context      string   `json:"context"`
		UsedMemories []Memory `json:"usedMemories"`
	} `json:"result"`
}

func g343Events(t *testing.T, lines []string) []g343Event {
	t.Helper()
	out := make([]g343Event, len(lines))
	for i, l := range lines {
		if err := json.Unmarshal([]byte(l), &out[i]); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
	}
	return out
}

func g343Setup(t *testing.T, h *g343Host) *retrieveEnv {
	t.Setenv("ALMA_NODE_MCP_MEMORY", "")
	e := rsetup(t)
	e.svc.MCP = func() MCPMemoryHost { return h }
	e.settings(t, `{"memory":{"source":"mcp","mcpServer":" magpie ","maxRetrievedMemories":3}}`)
	return e
}

func TestG343MCPMemoryRows(t *testing.T) {
	h := &g343Host{
		tools: []string{
			`{"name":"recall"}`,
			`{"name":"memory_search","inputSchema":{"type":"object","properties":{"q":{"type":"string"},"top_k":{"type":"number"}}}}`,
		},
		res: `{"content":[{"type":"text","text":"ignored"}],"structuredContent":{"memories":[
			{"id":7,"content":"  likes tea  "},{"text":"two","content":"   "},"  plain  ",{"value":""},[1],null,
			{"id":"m2","memory":"m two"}]}}`,
	}
	e := g343Setup(t, h)
	ev := g343Events(t, e.run(t, `{"message":"what do I drink","threadId":"t1"}`))
	if len(ev) != 3 || ev[0].Stage != "retrieving" || ev[0].Message != "Retrieving memories..." || ev[0].RetrievedMemories != nil {
		t.Fatalf("%+v", ev)
	}
	want := []Memory{{"7", "likes tea"}, {"mcp-1", "two"}, {"mcp-2", "plain"}}
	if ev[1].Stage != "ready" || ev[1].Message != "Memories retrieved" || !g343Same(ev[1].RetrievedMemories, want) {
		t.Fatalf("ready %+v", ev[1])
	}
	if ev[2].Type != "result" || !g343Same(ev[2].Result.UsedMemories, want) {
		t.Fatalf("result %+v", ev[2])
	}
	ctx := "## Relevant Memories\nThe following are memories from magpie, the memory the user chose, relevant to their message:\n\n" +
		"1. likes tea\n2. two\n3. plain\n\nUse these memories to give more personal and contextual answers. They are only what was found for this message, not everything magpie remembers: when you need more, or something should be remembered, use magpie's own memory tools."
	if ev[2].Result.Context != ctx {
		t.Fatalf("context %q", ev[2].Result.Context)
	}
	if len(h.calls) != 1 || h.calls[0] != `magpie memory_search {"q":"what do I drink","top_k":3}` {
		t.Fatalf("calls %v", h.calls)
	}
	if len(e.rewrites) != 0 || len(e.f.calls) != 0 {
		t.Fatalf("built-in memory asked: %v %v", e.rewrites, e.f.calls)
	}
}

// The search names the chat's project folder when the tool takes one, so
// memories kept for that project are found (Discord: jym).
func TestG343MCPMemoryProject(t *testing.T) {
	const byFolder = `{"name":"memory_search","inputSchema":{"properties":{"query":{},"project":{"type":"string","description":"Another project than the one you work in: its folder on this computer"}}}}`
	const byName = `{"name":"memory_search","inputSchema":{"properties":{"query":{},"project":{"type":"string","description":"Project name"}}}}`
	const byPath = `{"name":"memory_search","inputSchema":{"properties":{"query":{},"project_path":{"type":"string"}}}}`
	const found = `{"structuredContent":{"memories":["kept"]}}`
	const refused = `{"isError":true,"content":[{"type":"text","text":"project isn't a folder on this computer"}]}`
	plain := `magpie memory_search {"query":"hi"}`
	in := func(key, dir string) string {
		return `magpie memory_search {"query":"hi","` + key + `":"` + dir + `"}`
	}
	for _, c := range []struct {
		name, tool, thread, noProject string
		calls                         []string
	}{
		{"project", byFolder, "ta", "", []string{in("project", "/code/a")}},
		{"worktree is its project", byFolder, "tw", "", []string{in("project", "/code/a")}},
		{"path argument", byPath, "ta", "", []string{in("project_path", "/code/a")}},
		{"a name is not a folder", byName, "ta", "", []string{plain}},
		{"folder of a chat of its own", byFolder, "ts", "", []string{plain}},
		{"another computer", byFolder, "tr", "", []string{plain}},
		{"no project", byFolder, "tn", "", []string{plain}},
		{"refused", byFolder, "ta", refused, []string{in("project", "/code/a"), plain}},
	} {
		h := &g343Host{tools: []string{c.tool}, res: found, noProject: c.noProject}
		e := g343Setup(t, h)
		for _, q := range []string{
			`ALTER TABLE chat_threads ADD COLUMN workspace_id TEXT`,
			`CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL DEFAULT '', name TEXT NOT NULL, is_temporary INTEGER NOT NULL DEFAULT 0, is_session INTEGER NOT NULL DEFAULT 0, is_worktree INTEGER NOT NULL DEFAULT 0, parent_workspace_id TEXT, remote_host_id TEXT)`,
			`INSERT INTO workspaces (id, name, path) VALUES ('wa', 'a', '/code/a')`,
			`INSERT INTO workspaces (id, name, path, is_worktree, parent_workspace_id) VALUES ('wt', 'a-fix', '/code/a-fix', 1, 'wa')`,
			`INSERT INTO workspaces (id, name, path, is_session) VALUES ('ws', 'session', '/chats/1', 1)`,
			`INSERT INTO workspaces (id, name, path, remote_host_id) VALUES ('wr', 'r', '/srv/r', 'h1')`,
			`INSERT INTO chat_threads (id, workspace_id) VALUES ('ta', 'wa'), ('tw', 'wt'), ('ts', 'ws'), ('tr', 'wr'), ('tn', NULL)`,
		} {
			if _, err := e.db.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		ev := g343Events(t, e.run(t, `{"message":"hi","threadId":"`+c.thread+`"}`))
		if len(ev) != 3 || ev[1].Error != "" || !g343Same(ev[2].Result.UsedMemories, []Memory{{"mcp-0", "kept"}}) {
			t.Fatalf("%s: %+v", c.name, ev)
		}
		if strings.Join(h.calls, "\n") != strings.Join(c.calls, "\n") {
			t.Fatalf("%s: calls %v, want %v", c.name, h.calls, c.calls)
		}
	}
}

func g343Same(a, b []Memory) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestG343MCPMemoryText(t *testing.T) {
	for _, c := range []struct {
		name, tools, res string
		want             []Memory
		call             string
	}{
		{"json text", `{"name":"recall"}`, `{"content":[{"type":"text","text":" [{\"content\":\"a\",\"id\":1.5}] "}]}`, []Memory{{"1.5", "a"}}, `{"query":"hi"}`},
		{"json results", `{"name":"Search_Memories","inputSchema":{"properties":{"text":{},"limit":{}}}}`, `{"content":[{"type":"text","text":"{\"results\":[\"x\",\" \"]}"}]}`, []Memory{{"mcp-0", "x"}}, `{"text":"hi","limit":3}`},
		{"plain text", `{"name":"memories-search","inputSchema":{"properties":[]}}`, `{"content":[{"type":"text","text":"first"},{"type":"image","text":"no"},{"type":"text","text":"second "}]}`, []Memory{{"mcp-0", "first\n\nsecond"}}, `{"query":"hi"}`},
		{"bad json", `{"name":"recall"}`, `{"content":[{"type":"text","text":"{not json"}]}`, []Memory{{"mcp-0", "{not json"}}, `{"query":"hi"}`},
		{"empty rows", `{"name":"recall"}`, `{"content":[{"type":"text","text":"note"}],"structuredContent":{"items":[]}}`, nil, `{"query":"hi"}`},
		{"nothing", `{"name":"recall"}`, `{"content":[]}`, nil, `{"query":"hi"}`},
	} {
		h := &g343Host{tools: []string{c.tools}, res: c.res}
		e := g343Setup(t, h)
		ev := g343Events(t, e.run(t, `{"message":"hi","threadId":"t1"}`))
		if len(ev) != 3 || ev[2].Type != "result" || !g343Same(ev[2].Result.UsedMemories, c.want) {
			t.Fatalf("%s: %+v", c.name, ev)
		}
		if !strings.HasSuffix(h.calls[0], " "+c.call) {
			t.Fatalf("%s: call %v", c.name, h.calls)
		}
		if len(c.want) == 0 {
			if ev[1].Message != "No memories found" || ev[2].Result.Context != "" {
				t.Fatalf("%s: %+v", c.name, ev)
			}
			continue
		}
		// One memory: its content alone, no "1.".
		if !strings.Contains(ev[2].Result.Context, "relevant to their message:\n\n"+c.want[0].Content+"\n\nUse these") {
			t.Fatalf("%s: context %q", c.name, ev[2].Result.Context)
		}
	}
}

func TestG343MCPMemoryFails(t *testing.T) {
	for _, c := range []struct {
		name string
		h    *g343Host
		msg  string
	}{
		{"no tool", &g343Host{tools: []string{`{"name":"memory_add"}`}}, "magpie is not connected or has no memory search tool"},
		{"tool error", &g343Host{tools: []string{`{"name":"recall"}`}, res: `{"isError":true,"content":[{"type":"text","text":" boom "}]}`}, "boom"},
		{"bare error", &g343Host{tools: []string{`{"name":"recall"}`}, res: `{"isError":true}`}, "The MCP tool returned an error."},
		{"call error", &g343Host{tools: []string{`{"name":"recall"}`}, err: errors.New("MCP server not available: magpie")}, "MCP server not available: magpie"},
		{"timeout", &g343Host{tools: []string{`{"name":"recall"}`}, block: true}, "magpie did not answer within 0s"},
	} {
		e := g343Setup(t, c.h)
		e.svc.mcpWait = 20 * time.Millisecond
		ev := g343Events(t, e.run(t, `{"message":"hi","threadId":"t1"}`))
		if len(ev) != 3 || ev[1].Stage != "ready" || ev[1].Message != "Memory retrieval failed" || ev[1].Error != c.msg ||
			ev[1].RetrievedMemories == nil || len(ev[1].RetrievedMemories) != 0 || ev[2].Type != "result" || ev[2].Result.Context != "" {
			t.Fatalf("%s: %+v", c.name, ev)
		}
	}
}

// Node keeps what Go cannot answer the same way.
func TestG343MCPMemoryDefers(t *testing.T) {
	fallback := func(e *retrieveEnv, what string) {
		t.Helper()
		l := e.run(t, `{"message":"hi","threadId":"t1"}`)
		if len(l) != 1 || !strings.Contains(l[0], `"type":"fallback"`) {
			t.Fatalf("%s: %v", what, l)
		}
	}
	h := &g343Host{tools: []string{`{"name":"recall"}`}, res: `{"content":[]}`}
	e := g343Setup(t, h)
	e.svc.MCP = func() MCPMemoryHost { return nil } // Node owns the connections
	fallback(e, "nil host")
	e = g343Setup(t, h)
	t.Setenv("ALMA_NODE_MCP_MEMORY", "1")
	fallback(e, "kill switch")
	t.Setenv("ALMA_NODE_MCP_MEMORY", "")
	e = g343Setup(t, &g343Host{tools: []string{`{"name":"recall","inputSchema":{"properties":"x"}}`}})
	fallback(e, "primitive properties")
	e = g343Setup(t, h)
	e.settings(t, `{"memory":{"source":"mcp","mcpServer":"magpie","maxRetrievedMemories":"3"}}`)
	fallback(e, "string limit")
	e = g343Setup(t, &g343Host{tools: []string{`{"name":"recall"}`}, res: `{"content":[{"type":"text","text":"[\"\\` + `ud800\"]"}]}`}) // a lone surrogate, escaped
	l := e.run(t, `{"message":"hi","threadId":"t1"}`)
	if len(l) != 2 || !strings.Contains(l[1], `"type":"fallback"`) {
		t.Fatalf("lone surrogate: %v", l)
	}
	if len(h.calls) != 0 {
		t.Fatalf("called: %v", h.calls)
	}
	// Incognito and memory off answer nothing before any search.
	e = g343Setup(t, h)
	if l := e.run(t, `{"message":"hi","threadId":"inc"}`); len(l) != 1 || l[0] != emptyResult {
		t.Fatalf("incognito: %v", l)
	}
	e.settings(t, `{"memory":{"source":"mcp","mcpServer":"magpie","enabled":false}}`)
	if l := e.run(t, `{"message":"hi","threadId":"t1"}`); len(l) != 1 || l[0] != emptyResult || len(h.calls) != 0 {
		t.Fatalf("off: %v %v", l, h.calls)
	}
}

func TestG343Limit(t *testing.T) {
	h := &g343Host{tools: []string{`{"name":"recall"}`}, res: `{"structuredContent":["a","b","c"]}`}
	for _, c := range []struct {
		limit string
		n     int
	}{{"0", 1}, {"2.7", 2}, {"-4", 1}, {"10", 3}} {
		e := g343Setup(t, h)
		e.settings(t, `{"memory":{"source":"mcp","mcpServer":"magpie","maxRetrievedMemories":`+c.limit+`}}`)
		ev := g343Events(t, e.run(t, `{"message":"hi","threadId":"t1"}`))
		if len(ev) != 3 || len(ev[2].Result.UsedMemories) != c.n {
			t.Fatalf("limit %s: %+v", c.limit, ev)
		}
	}
}
