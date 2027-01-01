package turnkeys

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/turntools"
)

const turnSchema = `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, enable_artifacts INTEGER, metadata TEXT);
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, timestamp INTEGER, metadata TEXT);`

type turnEnv struct {
	db       *sql.DB
	svc      *Service
	settings string
	agents   string
	snap     *mcpclient.Snapshot
	boundary func() (bool, string, []string, []string, error)
}

func newTurnEnv(t *testing.T) *turnEnv {
	t.Helper()
	e := &turnEnv{db: routetest.DB(t, turnSchema), settings: `{}`, agents: `{"subagents":true}`}
	e.svc = &Service{
		DB: func() *sql.DB { return e.db },
		Settings: func(context.Context) (*jsonx.Object, error) {
			if e.settings == "" {
				return nil, nil
			}
			v, err := jsonx.Parse([]byte(e.settings))
			o, _ := jsonx.AsObject(v)
			return o, err
		},
		Agents: func(context.Context) (*jsonx.Object, error) {
			v, err := jsonx.Parse([]byte(e.agents))
			o, _ := jsonx.AsObject(v)
			return o, err
		},
		Boundary: func(context.Context, string) (bool, string, []string, []string, error) {
			if e.boundary == nil {
				return false, "", nil, nil, nil
			}
			return e.boundary()
		},
		MCP: func() *mcpclient.Snapshot { return e.snap },
	}
	return e
}

func (e *turnEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func tool(name string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("name", name)
	return o
}

func anys(s ...string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func parts(t *testing.T, raw string) []any {
	var v []any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestKeysAutoHistoryMCPArtifactsSearchSkills(t *testing.T) {
	e := newTurnEnv(t)
	e.exec(t, `INSERT INTO chat_threads VALUES ('t1', 1, '{"headless":false}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m2','t1',2,'{"autoSelectedTools":["Grep","srv-a__echo","off__x"]}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m1','t1',1,'{"autoSelectedTools":["WebFetch","PresentationCreate","Grep"]}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m3','t1',3,NULL)`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m4','t1',4,'{"autoSelectedTools":[]}')`)
	e.snap = &mcpclient.Snapshot{Seq: 7, Servers: []mcpclient.ServerState{
		{Name: "srv-b", Tools: []*jsonx.Object{tool("one")}},
		{Name: "srv-a", Initialized: true, Tools: []*jsonx.Object{tool("echo"), tool("count")}},
		{Name: "off", Initialized: true, Tools: []*jsonx.Object{tool("x")}},
	}}
	res, err := e.svc.Keys(context.Background(), KeysRequest{
		ThreadID: "t1", ToolKeys: anys("__auto__"), Auto: true,
		AnalysisTools: anys("Grep", "Bash"), AnalysisMcpTools: anys("srv-b__one"),
		EnabledMCPServerIDs: anys("srv-a", "srv-b"), MCPSeq: 7,
		ToolSearchParts:    parts(t, `[{"type":"tool-ToolSearch","state":"output-available","output":{"tools":[{"id":"Glob"},{"id":"Read"}]}},{"type":"tool-ToolSearch","state":"input-available"}]`),
		SkillRequiredTools: anys("Bash", "Skill", "Task"),
		Catalog:            []string{"Bash", "BashOutput", "KillShell", "Task", "TaskOutput", "run_script", "ToolSearch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantEff := []string{"PresentationCreate", "Grep", "Bash", "srv-b__one", "srv-a__echo", "srv-a__count", "Write", "Edit", "Read", "Glob", "Skill", "Task"}
	if !reflect.DeepEqual(res.EffectiveToolKeys, wantEff) {
		t.Fatalf("eff = %v\nwant %v", res.EffectiveToolKeys, wantEff)
	}
	wantActive := append(append([]string{}, wantEff...), "ToolSearch", "AskUserQuestion", "widgetReadme", "widgetRenderer", "pieChart", "barChart", "run_script", "TaskOutput", "BashOutput", "KillShell")
	if !reflect.DeepEqual(res.InitialActiveTools, wantActive) {
		t.Fatalf("active = %v\nwant %v", res.InitialActiveTools, wantActive)
	}

	// G279c: an ACP turn's keys have no artifact or skill tools and no
	// active set (the agent's own tools run it).
	res, err = e.svc.Keys(context.Background(), KeysRequest{
		ThreadID: "t1", ToolKeys: anys("__auto__"), Auto: true, ACP: true,
		AnalysisTools: anys("Grep", "Bash"), AnalysisMcpTools: anys("srv-b__one"),
		EnabledMCPServerIDs: anys("srv-a", "srv-b"), MCPSeq: 7,
		ToolSearchParts:    parts(t, `[{"type":"tool-ToolSearch","state":"output-available","output":{"tools":[{"id":"Glob"},{"id":"Read"}]}}]`),
		SkillRequiredTools: anys("Bash", "Skill", "Task"),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantACP := []string{"PresentationCreate", "Grep", "Bash", "srv-b__one", "srv-a__echo", "srv-a__count", "Glob", "Read"}
	if !reflect.DeepEqual(res.EffectiveToolKeys, wantACP) || res.InitialActiveTools != nil {
		t.Fatalf("acp: eff = %v active %v\nwant %v", res.EffectiveToolKeys, res.InitialActiveTools, wantACP)
	}
}

// The tools earlier turns ended with active (metadata.loadedTools: a direct
// call, ToolSearch, the overflow Read, a plugin tool) stay active while in
// the catalog, read off the rows (a compacted turn has no ToolSearch parts);
// the selections are unchanged, and a hand-picked turn reads none of it.
func TestKeysLoadedToolsStayActive(t *testing.T) {
	e := newTurnEnv(t)
	e.exec(t, `INSERT INTO chat_threads VALUES ('t1', 0, '{}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m1','t1',1,'{"autoSelectedTools":["Grep"],"loadedTools":["ToolSearch","Grep","WebFetch","plugin_deploy","gone__x",7]}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m2','t1',2,'{"loadedTools":["Read","Bash"]}')`)
	e.exec(t, `INSERT INTO chat_messages VALUES ('m3','t1',3,'{"loadedTools":"Glob"}')`)
	catalog := []string{"Bash", "BashOutput", "KillShell", "Read", "Glob", "Grep", "WebFetch", "ToolSearch", "plugin_deploy"}
	res, err := e.svc.Keys(context.Background(), KeysRequest{ThreadID: "t1", ToolKeys: anys("__auto__"), Auto: true, AnalysisTools: anys(), Catalog: catalog})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.EffectiveToolKeys, []string{"Grep"}) {
		t.Fatalf("eff = %v", res.EffectiveToolKeys)
	}
	want := []string{"Grep", "ToolSearch", "WebFetch", "plugin_deploy", "Read", "Bash", "AskUserQuestion", "widgetReadme", "widgetRenderer", "pieChart", "barChart", "BashOutput", "KillShell"}
	if !reflect.DeepEqual(res.InitialActiveTools, want) {
		t.Fatalf("active = %v\nwant %v", res.InitialActiveTools, want)
	}
	res, err = e.svc.Keys(context.Background(), KeysRequest{ThreadID: "t1", ToolKeys: anys("Read"), Catalog: catalog})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Read", "ToolSearch", "AskUserQuestion", "widgetReadme", "widgetRenderer", "pieChart", "barChart"}; !reflect.DeepEqual(res.InitialActiveTools, want) {
		t.Fatalf("hand-picked active = %v\nwant %v", res.InitialActiveTools, want)
	}
}

func TestKeysExplicitHeadlessNoTools(t *testing.T) {
	e := newTurnEnv(t)
	e.exec(t, `INSERT INTO chat_threads VALUES ('t1', NULL, '{"headless":true}')`)
	res, err := e.svc.Keys(context.Background(), KeysRequest{ThreadID: "t1", ToolKeys: anys("Bash", "Bash"), Catalog: []string{"Bash"}, SkillRequiredTools: []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.EffectiveToolKeys, []string{"Bash", "Bash"}) || !reflect.DeepEqual(res.InitialActiveTools, []string{"Bash", "ToolSearch"}) {
		t.Fatalf("got %+v", res)
	}
	// PTC off: run_script and Task stay out.
	e.settings = `{"advanced":{"programmaticToolCalling":false}}`
	res, _ = e.svc.Keys(context.Background(), KeysRequest{ThreadID: "t1", Catalog: []string{"run_script", "Task"}})
	if !reflect.DeepEqual(res.InitialActiveTools, []string{"ToolSearch"}) {
		t.Fatalf("ptc off: %v", res.InitialActiveTools)
	}
	res, _ = e.svc.Keys(context.Background(), KeysRequest{ThreadID: "t1", NoTools: true, ToolKeys: anys("Read"), SkillRequiredTools: anys("Bash")})
	if res.InitialActiveTools != nil || !reflect.DeepEqual(res.EffectiveToolKeys, []string{"Read"}) {
		t.Fatalf("noTools: %+v", res)
	}
}

func TestKeysFallbacks(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		setup func(e *turnEnv)
		req   KeysRequest
	}{
		"mcp owned by node": {func(e *turnEnv) {}, KeysRequest{ThreadID: "t1", Auto: true, AnalysisMcpTools: anys("a__b"), MCPSeq: -1, Catalog: []string{}}},
		"mcp seq differs":   {func(e *turnEnv) { e.snap = &mcpclient.Snapshot{Seq: 3} }, KeysRequest{ThreadID: "t1", Auto: true, AnalysisMcpTools: anys("a__b"), MCPSeq: 2, Catalog: []string{}}},
		"non-string key":    {func(e *turnEnv) {}, KeysRequest{ThreadID: "t1", ToolKeys: []any{1.0}, Catalog: []string{}}},
		"bad metadata": {func(e *turnEnv) {
			e.exec(t, `INSERT INTO chat_messages VALUES ('m','t1',1,'{nope')`)
		}, KeysRequest{ThreadID: "t1", Auto: true, Catalog: []string{}}},
		"picks not a list": {func(e *turnEnv) {
			e.exec(t, `INSERT INTO chat_messages VALUES ('m','t1',1,'{"autoSelectedTools":"Bash"}')`)
		}, KeysRequest{ThreadID: "t1", Auto: true, Catalog: []string{}}},
		"search tools not a list": {func(e *turnEnv) {}, KeysRequest{ThreadID: "t1", ToolSearchParts: parts(t, `[{"type":"tool-ToolSearch","state":"output-available","output":{"tools":"x"}}]`), Catalog: []string{}}},
		"no catalog":              {func(e *turnEnv) {}, KeysRequest{ThreadID: "t1"}},
		"settings not readable":   {func(e *turnEnv) { e.settings = `[` }, KeysRequest{ThreadID: "t1", Catalog: []string{}}},
	} {
		e := newTurnEnv(t)
		c.setup(e)
		if _, err := e.svc.Keys(ctx, c.req); !errors.Is(err, errNode) {
			t.Errorf("%s: err = %v, want errNode", name, err)
		}
	}
}

func TestCatalog(t *testing.T) {
	e := newTurnEnv(t)
	e.settings = `{"tools":{"hashlineEdit":true}}`
	e.agents = `{"subagents":false}`
	res0 := jsonx.NewObject()
	res0.Set("uri", "x://1")
	e.snap = &mcpclient.Snapshot{Seq: 4, Servers: []mcpclient.ServerState{
		{Name: "down", Tools: []*jsonx.Object{tool("z")}, Resources: []*jsonx.Object{res0}},
		{Name: "srv", Initialized: true, Tools: []*jsonx.Object{tool("echo")}, Resources: []*jsonx.Object{res0}},
		{Name: "other", Initialized: true, Tools: []*jsonx.Object{tool("y")}},
	}}
	e.boundary = func() (bool, string, []string, []string, error) {
		return true, "proj", []string{"Bash", "Edit"}, []string{"srv"}, nil
	}
	res, err := e.svc.Catalog(context.Background(), CatalogRequest{ThreadID: "t1", PluginTools: []string{"plugin--p--do", "Read"}, MCPSeq: 4})
	if err != nil {
		t.Fatal(err)
	}
	names := turntools.BuiltinNames()
	if len(res.All) != len(names)+6 {
		t.Fatalf("all = %+v", res.All)
	}
	for _, e := range res.All {
		switch {
		case e.Name == "Edit" && e.Builtin != turntools.HashlineEditKey:
			t.Fatalf("Edit = %+v", e)
		case e.Name == "Read" && e.From != "plugin":
			t.Fatalf("Read keeps its place but takes the plugin: %+v", e)
		}
	}
	tail := []string{}
	for _, e := range res.All[len(names):] {
		tail = append(tail, e.Name+":"+e.From)
	}
	if want := []string{"srv__echo:mcp", "other__y:mcp", "mcp_list_resources:mcp", "mcp_read_resource:mcp", "plugin--p--do:plugin", "run_script:ptc"}; !reflect.DeepEqual(tail, want) {
		t.Fatalf("tail = %v", tail)
	}
	want := []string{"Bash", "BashOutput", "KillShell", "Edit", "srv__echo"}
	got := res.Tools
	// The boundary keeps the allow-listed tools, their companions, AttemptCompletion and the srv tools.
	for _, n := range got {
		if strings.HasPrefix(n, "other__") || n == "Task" || n == "run_script" || n == "plugin--p--do" {
			t.Fatalf("tools = %v", got)
		}
	}
	for _, w := range want {
		if !contains(got, w) {
			t.Fatalf("tools = %v, missing %s", got, w)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestCatalogSubagentsAndFallbacks(t *testing.T) {
	ctx := context.Background()
	e := newTurnEnv(t)
	e.snap = &mcpclient.Snapshot{Seq: 1}
	res, err := e.svc.Catalog(ctx, CatalogRequest{MCPSeq: 1})
	if err != nil || !contains(res.Tools, "Task") || !contains(res.Tools, "run_script") {
		t.Fatalf("res = %+v err = %v", res, err)
	}
	e.agents = `{"subagents":false}`
	res, _ = e.svc.Catalog(ctx, CatalogRequest{MCPSeq: 1})
	if contains(res.Tools, "Task") {
		t.Fatalf("Task with sub-agents off")
	}
	for name, req := range map[string]CatalogRequest{
		"seq":       {MCPSeq: 2},
		"array key": {MCPSeq: 1, PluginTools: []string{"42"}},
		"node mcp":  {MCPSeq: -1},
	} {
		if _, err := e.svc.Catalog(ctx, req); !errors.Is(err, errNode) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	e.boundary = func() (bool, string, []string, []string, error) { return false, "", nil, nil, errors.New("x") }
	if _, err := e.svc.Catalog(ctx, CatalogRequest{MCPSeq: 1}); !errors.Is(err, errNode) {
		t.Errorf("boundary error: %v", err)
	}
}

func TestTurnChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_TOOLS_KEYS", "1")
	env := TurnChildEnv([]string{KeysEnv + "=old", "A=1"}, "http://x")
	if strings.Join(env, " ") != "A=1 "+CatalogEnv+"=http://x" {
		t.Fatalf("env = %v", env)
	}
}

// A large MCP server sends only its picked tools; a small one comes whole;
// a row that named a large server whole (the old rule) carries none of it
// (Discord: kenton).
func TestKeysLargeServerPicksOnly(t *testing.T) {
	e := newTurnEnv(t)
	e.exec(t, `INSERT INTO chat_threads VALUES ('t1', 0, '{}')`)
	var big []*jsonx.Object
	var all []string
	for i := 0; i < 150; i++ {
		n := "t" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + strings.Repeat("y", i/26)
		big = append(big, tool(n))
		all = append(all, mcpclient.ToolID("big", n))
	}
	old, _ := json.Marshal(map[string]any{"autoSelectedTools": append([]string{"Bash"}, all...), "loadedTools": append([]string{"Bash"}, all...)})
	e.exec(t, `INSERT INTO chat_messages VALUES ('m1','t1',1,?)`, string(old))
	e.exec(t, `INSERT INTO chat_messages VALUES ('m2','t1',2,?)`, `{"autoSelectedTools":["`+all[7]+`"],"loadedTools":["`+all[7]+`"]}`)
	e.snap = &mcpclient.Snapshot{Seq: 3, Servers: []mcpclient.ServerState{
		{Name: "big", Tools: big},
		{Name: "small", Tools: []*jsonx.Object{tool("a"), tool("b")}},
	}}
	catalog := append([]string{"Bash", "BashOutput", "KillShell", "ToolSearch", "small__a", "small__b"}, all...)
	res, err := e.svc.Keys(context.Background(), KeysRequest{
		ThreadID: "t1", ToolKeys: anys("__auto__"), Auto: true, AnalysisTools: anys(),
		AnalysisMcpTools: anys(all[2], "small__a"), EnabledMCPServerIDs: anys("big", "small"), MCPSeq: 3, Catalog: catalog,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Bash", all[2], all[7], "small__a", "small__b"}
	if !reflect.DeepEqual(res.EffectiveToolKeys, want) {
		t.Fatalf("eff = %v\nwant %v", res.EffectiveToolKeys, want)
	}
	n := 0
	for _, a := range res.InitialActiveTools {
		if strings.HasPrefix(a, "big__") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d big tools active: %v", n, res.InitialActiveTools)
	}
}

// A long thread names this turn's new picks instead of loading them: one more
// tool definition makes the provider read the whole conversation again
// (GitHub #670). turn-tool-keys.test.ts has the same cases.
func TestKeysLongThreadHoldsNewPicks(t *testing.T) {
	bigTool := func(n int) string { return mcpclient.ToolID("big", "t"+string(rune('a'+n))) }
	catalog := []string{"Bash", "BashOutput", "KillShell", "Skill", "Read", "Grep", "Glob", "WebFetch", "BrowserOpen", "ToolSearch", "small__a", "small__b"}
	var big []*jsonx.Object
	for i := range 20 {
		big = append(big, tool("t"+string(rune('a'+i))))
		catalog = append(catalog, bigTool(i))
	}
	long := `"usage":{"inputTokens":40000},"loadedTools":["Bash","ToolSearch","Glob","` + bigTool(3) + `"],"autoSelectedTools":["Grep","` + bigTool(4) + `"]`
	keys := func(change func(*KeysRequest), rows ...string) *KeysResult {
		t.Helper()
		e := newTurnEnv(t)
		e.snap = &mcpclient.Snapshot{Seq: 3, Servers: []mcpclient.ServerState{
			{Name: "big", Tools: big},
			{Name: "small", Tools: []*jsonx.Object{tool("a"), tool("b")}},
		}}
		e.exec(t, `INSERT INTO chat_threads VALUES ('t1', 0, '{}')`)
		for i, r := range rows {
			e.exec(t, `INSERT INTO chat_messages VALUES (?,'t1',?,?)`, "m"+string(rune('a'+i)), i, r)
		}
		req := KeysRequest{ThreadID: "t1", ToolKeys: anys("__auto__"), Auto: true, Catalog: catalog,
			AnalysisTools: anys("Glob", "BrowserOpen", "Grep", "Bash"), AnalysisMcpTools: anys(bigTool(3), bigTool(5), "small__a", bigTool(4)),
			EnabledMCPServerIDs: anys("big", "small"), MCPSeq: 3}
		if change != nil {
			change(&req)
		}
		res, err := e.svc.Keys(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	quiet := func(r *KeysRequest) { r.AnalysisTools, r.AnalysisMcpTools = anys(), anys() }

	res := keys(nil, `{`+long+`}`)
	if want := []string{"BrowserOpen", bigTool(5), "small__a"}; !reflect.DeepEqual(res.LaterTools, want) {
		t.Fatalf("later = %v, want %v", res.LaterTools, want)
	}
	// The tool list is what a turn without any pick has.
	had := map[string]bool{}
	for _, n := range keys(quiet, `{`+long+`}`).InitialActiveTools {
		had[n] = true
	}
	for _, n := range res.InitialActiveTools {
		if !had[n] {
			t.Errorf("%s joined the tools of a long thread", n)
		}
	}
	if len(res.InitialActiveTools) != len(had) {
		t.Errorf("%d tools, want %d", len(res.InitialActiveTools), len(had))
	}

	for name, c := range map[string]struct {
		rows   []string
		change func(*KeysRequest)
	}{
		"a short thread":          {[]string{strings.Replace(`{`+long+`}`, "40000", "31999", 1)}, nil},
		"a new thread":            {nil, nil},
		"compacted since":         {[]string{`{` + long + `,"isCompacted":true}`}, nil},
		"last ran on an agent":    {[]string{`{` + long + `}`, `{"usage":{"inputTokens":90000}}`}, nil},
		"no ToolSearch to use":    {[]string{`{` + long + `}`}, func(r *KeysRequest) { r.Catalog = append(append([]string{}, catalog[:9]...), catalog[10:]...) }},
		"nothing new was guessed": {[]string{`{` + long + `}`}, quiet},
	} {
		if res := keys(c.change, c.rows...); len(res.LaterTools) > 0 {
			t.Errorf("%s: later = %v", name, res.LaterTools)
		} else if active := strings.Join(res.InitialActiveTools, " "); c.change == nil && !strings.Contains(active, "BrowserOpen") {
			t.Errorf("%s: the pick isn't loaded: %s", name, active)
		}
	}
	// A row without usage (the user's own message) changes nothing.
	if res := keys(nil, `{`+long+`}`, `{}`); len(res.LaterTools) != 3 {
		t.Errorf("after a message: later = %v", res.LaterTools)
	}
	// A stopped reply has no usage either, but says which tools it ran with:
	// they stay, and the thread is still a long one.
	res = keys(nil, `{`+long+`}`, `{"stopped":true,"turnEndReason":"abort","loadedTools":["ToolSearch","small__b","small__a"]}`)
	if active := strings.Join(res.InitialActiveTools, " "); !strings.Contains(active, "small__a") || !strings.Contains(active, "small__b") ||
		!reflect.DeepEqual(res.LaterTools, []string{"BrowserOpen", bigTool(5)}) {
		t.Errorf("after a stopped reply: later = %v, active = %s", res.LaterTools, active)
	}
}

// On a long thread, tools introduced solely by auto-selected skills'
// allowed-tools (SkillAutoTools) are held back like guessed tools so the
// wire tool list stays stable and keeps its prompt cache. Eager skill tools
// (Bash, Skill, always-inject, presentation, explicit selection) still load
// immediately, and tools the model already loaded via ToolSearch stay active.
func TestKeysLongThreadHoldsAutoSkillTools(t *testing.T) {
	catalog := []string{"Bash", "BashOutput", "KillShell", "Skill", "Read", "Write", "WebFetch", "PresentationCreate", "ToolSearch", "AskUserQuestion"}
	longRow := `{"usage":{"inputTokens":40000},"loadedTools":["Bash","BashOutput","KillShell","Skill","ToolSearch","AskUserQuestion"],"autoSelectedTools":["Bash","Skill"]}`
	run := func(req KeysRequest, rows ...string) *KeysResult {
		t.Helper()
		e := newTurnEnv(t)
		e.exec(t, `INSERT INTO chat_threads VALUES ('t1', 0, '{}')`)
		for i, r := range rows {
			e.exec(t, `INSERT INTO chat_messages VALUES (?,'t1',?,?)`, "m"+string(rune('a'+i)), i, r)
		}
		req.ThreadID = "t1"
		req.ToolKeys = anys("__auto__")
		req.Auto = true
		req.Catalog = catalog
		res, err := e.svc.Keys(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// Long thread: auto-picked skill needs Read (new) and Write (earlier auto pick).
	// Neither joins InitialActiveTools; only the newly picked Read joins LaterTools,
	// deduplicated with AnalysisTools. Eager PresentationCreate loads immediately.
	res := run(KeysRequest{
		AnalysisTools:      anys("Read"),
		SkillRequiredTools: anys("Bash", "Skill", "Write", "Read", "WebFetch", "PresentationCreate"),
		SkillAutoTools:     anys("Write", "Read", "WebFetch"),
		SkillPickedTools:   anys("Read", "WebFetch"),
	}, longRow)
	for _, held := range []string{"Read", "Write", "WebFetch"} {
		if contains(res.InitialActiveTools, held) || contains(res.EffectiveToolKeys, held) {
			t.Fatalf("%s leaked into long thread active=%v eff=%v", held, res.InitialActiveTools, res.EffectiveToolKeys)
		}
	}
	if !contains(res.InitialActiveTools, "PresentationCreate") {
		t.Fatalf("eager skill tool PresentationCreate missing: %v", res.InitialActiveTools)
	}
	if want := []string{"Read", "WebFetch"}; !reflect.DeepEqual(res.LaterTools, want) {
		t.Fatalf("later = %v, want %v", res.LaterTools, want)
	}

	// Once WebFetch was loaded mid-turn (loadedTools), it stays active and out of LaterTools.
	withLoaded := `{"usage":{"inputTokens":45000},"loadedTools":["Bash","BashOutput","KillShell","Skill","ToolSearch","AskUserQuestion","WebFetch"],"autoSelectedTools":["Bash","Skill"]}`
	res = run(KeysRequest{
		AnalysisTools:      anys(),
		SkillRequiredTools: anys("Bash", "Skill", "Write", "WebFetch"),
		SkillAutoTools:     anys("Write", "WebFetch"),
		SkillPickedTools:   anys("WebFetch"),
	}, longRow, withLoaded)
	if !contains(res.InitialActiveTools, "WebFetch") || contains(res.InitialActiveTools, "Write") || len(res.LaterTools) != 0 {
		t.Fatalf("after mid-turn load: active=%v later=%v", res.InitialActiveTools, res.LaterTools)
	}

	// Short thread (< 32k): auto skill tools still load eagerly.
	shortRow := strings.Replace(longRow, "40000", "31999", 1)
	res = run(KeysRequest{
		AnalysisTools:      anys(),
		SkillRequiredTools: anys("Bash", "Skill", "Read", "WebFetch"),
		SkillAutoTools:     anys("Read", "WebFetch"),
		SkillPickedTools:   anys("Read", "WebFetch"),
	}, shortRow)
	if !contains(res.InitialActiveTools, "Read") || !contains(res.InitialActiveTools, "WebFetch") || len(res.LaterTools) != 0 {
		t.Fatalf("short thread: active=%v later=%v", res.InitialActiveTools, res.LaterTools)
	}
}
