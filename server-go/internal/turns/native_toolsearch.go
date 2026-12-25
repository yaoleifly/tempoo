package turns

// ToolSearch in a Go turn: toolSearch.ts's execute. The catalog is the Go
// server's MCP view (what Node mirrors for getAllTools) plus what Node sent
// at prepare (the built-in names, the plugin tools); the tool model answers
// through ToolText (toolgen). What happens before the model is asked can
// still go to Node; once it has answered, Go finishes the call itself, except
// for a reply whose shape JS would iterate in ways not reproduced here.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// ErrToolTextNode: Runner.ToolText sent nothing; the call is Node's.
var ErrToolTextNode = errors.New("turns: tool model call is Node's")

const toolSearchCacheTTL = 30 * time.Minute

// toolSearchBuiltinDescriptions is BUILTIN_TOOL_DESCRIPTIONS.
var toolSearchBuiltinDescriptions = map[string]string{
	"Bash":         "Run shell commands - useful when user asks to run commands, scripts, or system operations",
	"BashOutput":   "Get output from running shell commands - useful for checking command results",
	"KillShell":    "Terminate running shell commands - useful when user wants to stop a process",
	"Read":         "Read file contents - useful when user mentions specific files or asks about file content",
	"Write":        "Create or overwrite files - useful when user asks to create new files",
	"Edit":         "Modify files using structured patches - useful when user asks to modify or edit code/files",
	"Glob":         "Find files matching glob patterns - useful when user mentions file patterns or asks to find files",
	"Grep":         "Search file contents with ripgrep - useful when user asks to search for text in files",
	"Task":         "Launch sub-agents for complex multi-step tasks - useful for complex operations requiring multiple steps",
	"Skill":        "Invoke skills for extended capabilities (web search, memory, voice, todos, notebooks, etc.)",
	"SlashCommand": "Execute custom slash commands - useful when user types slash commands",
	"ToolSearch":   "Search and discover available tools by name or description",
}

// jsObjectProtoKeys are the names `in` finds on Object.prototype.
var jsObjectProtoKeys = map[string]bool{
	"constructor": true, "__defineGetter__": true, "__defineSetter__": true, "hasOwnProperty": true,
	"__lookupGetter__": true, "__lookupSetter__": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toString": true, "valueOf": true, "__proto__": true, "toLocaleString": true,
}

type toolSearchMCP struct {
	id, name, description, serverName string
	inputSchema                       any
	hasSchema                         bool
}

type toolSearchCached struct {
	expires time.Time
	value   string // the result as JSON: each hit decodes a fresh copy
}

var toolSearchCache = struct {
	sync.Mutex
	m map[string]toolSearchCached
}{m: map[string]toolSearchCached{}}

// toolSearchMCPTools is getMCPTools over the Go server's view.
func toolSearchMCPTools(view *mcpclient.Snapshot) []toolSearchMCP {
	var out []toolSearchMCP
	for _, sv := range view.Servers {
		for _, t := range sv.Tools {
			name, _ := t.Val("name").(string)
			m := toolSearchMCP{id: mcpclient.ToolID(sv.Name, name), name: name, description: mcpclient.ToolDescription(t, sv.Name), serverName: sv.Name}
			m.inputSchema, m.hasSchema = t.Get("inputSchema")
			out = append(out, m)
		}
	}
	return out
}

// toolSearchHash stands in for stableToolsSnapshotHash (the cache is Go's own).
func toolSearchHash(mcp []toolSearchMCP, ts *nodebridge.TurnNativeToolSearch) string {
	var parts []string
	for _, t := range mcp {
		parts = append(parts, "m\x00"+t.id+"\x00"+t.name+"\x00"+t.serverName)
	}
	for _, t := range ts.Plugin {
		parts = append(parts, "p\x00"+t.ID+"\x00"+t.PluginID)
	}
	for _, b := range ts.Builtin {
		parts = append(parts, "b\x00"+b)
	}
	sort.Strings(parts)
	h := sha1.Sum([]byte(strings.Join(parts, "\x01")))
	return hex.EncodeToString(h[:])
}

// toolSearchPrompt is buildToolSearchPrompt.
func toolSearchPrompt(mcp []toolSearchMCP, ts *nodebridge.TurnNativeToolSearch, searchType string) string {
	desc := ""
	if searchType == "builtin" || searchType == "all" {
		lines := make([]string, 0, len(ts.Builtin))
		for _, name := range ts.Builtin {
			d, ok := toolSearchBuiltinDescriptions[name]
			if !ok {
				d = "Built-in tool: " + name
			}
			lines = append(lines, "- "+name+": [builtin] "+d)
		}
		desc += "Built-in tools:\n" + strings.Join(lines, "\n")
	}
	if (searchType == "mcp" || searchType == "all") && len(mcp) > 0 {
		lines := make([]string, len(mcp))
		for i, t := range mcp {
			lines[i] = "- " + t.id + ": [MCP:" + t.serverName + "] " + t.description
		}
		if desc != "" {
			desc += "\n\n"
		}
		desc += "MCP tools:\n" + strings.Join(lines, "\n")
	}
	if (searchType == "plugin" || searchType == "all") && len(ts.Plugin) > 0 {
		lines := make([]string, len(ts.Plugin))
		for i, t := range ts.Plugin {
			lines[i] = "- " + t.APIName + ": [plugin:" + t.PluginID + "] " + t.Description
		}
		if desc != "" {
			desc += "\n\n"
		}
		desc += "Plugin tools:\n" + strings.Join(lines, "\n")
	}
	return `You are a tool search assistant. Your task is to find tools that match the user's search query.

Available tools:
` + desc + `

Based on the search query, select all tools that are relevant. Return your response as a JSON object with:
- "tools": an array of tool IDs that match the search query
- "reasoning": a brief explanation of why these tools were selected

Guidelines:
1. Select tools that semantically match what the user is looking for
2. Include tools that could help accomplish the described task
3. If the query is broad, include multiple relevant tools
4. If no tools match, return an empty array
5. For MCP tools, use the full tool ID (e.g., "serverName__toolName")
6. For plugin tools, use the full tool ID exactly as listed (e.g., "plugin--pluginId--toolName")

Example responses:
- Query "file operations": {"tools": ["Read", "Write", "Edit", "Glob"], "reasoning": "These tools handle file reading, writing, editing, and searching"}
- Query "web scraping": {"tools": ["WebFetch", "WebSearch"], "reasoning": "WebFetch retrieves URL contents, WebSearch finds information online"}
- Query "run scripts": {"tools": ["Bash", "BashOutput"], "reasoning": "Bash executes shell commands, BashOutput retrieves their output"}
- Query "nothing related": {"tools": [], "reasoning": "No tools match this query"}`
}

func toolSearchFail(query, msg string) *jsjson.Object {
	return jsjson.Obj("query", query, "found", float64(0), "tools", []any{}, "error", msg)
}

var toolSearchJSONBlock = lazyre.New(`\{[\s\S]*\}`)

type toolSearchEnv struct {
	mcp   []toolSearchMCP
	ts    *nodebridge.TurnNativeToolSearch
	model func() (any, error) // getEffectiveToolModel().model
	text  func(ctx context.Context, providerID, modelID, instructions, prompt string) (string, bool, error)
}

func (t *turn) nativeToolSearch(ctx context.Context, in *jsjson.Object) (any, error) {
	r := t.r
	host := r.MCP()
	if host == nil {
		return nil, errNativeFallback
	}
	view := host.View()
	if view == nil {
		return nil, errNativeFallback
	}
	env := &toolSearchEnv{
		mcp: toolSearchMCPTools(view),
		ts:  t.p.NativeTools.ToolSearch,
		model: func() (any, error) {
			db := r.DB()
			if db == nil {
				return nil, errNativeFallback
			}
			res, err := toolmodel.Resolve(db, false)
			if err != nil {
				return nil, err
			}
			return res.Val("model"), nil
		},
		text: r.ToolText,
	}
	return toolSearchRun(ctx, env, in)
}

func toolSearchRun(ctx context.Context, env *toolSearchEnv, in *jsjson.Object) (any, error) {
	query := in.GetString("query")
	searchType := in.GetString("type")
	limitF, _ := in.Get("limit")
	limit, _ := limitF.(float64)

	cacheKey := searchType + "|" + jsjson.FormatNumber(limit) + "|" + htmlmd.JSTrim(query) + "|" + toolSearchHash(env.mcp, env.ts)
	toolSearchCache.Lock()
	if c, ok := toolSearchCache.m[cacheKey]; ok {
		if time.Now().After(c.expires) {
			delete(toolSearchCache.m, cacheKey)
		} else {
			toolSearchCache.Unlock()
			return jsjson.DecodeString(c.value)
		}
	}
	toolSearchCache.Unlock()

	model, err := env.model()
	if err != nil {
		return nil, errNativeFallback
	}
	modelStr, _ := model.(string)
	if model != nil && !isString(model) {
		return nil, errNativeFallback
	}
	if modelStr == "" {
		return toolSearchFail(query, "No tool model configured"), nil
	}
	providerID, modelID, ok := embeddings.ParseModelString(modelStr)
	if !ok {
		return toolSearchFail(query, "Invalid tool model format"), nil
	}
	text, ok, err := env.text(ctx, providerID, modelID, toolSearchPrompt(env.mcp, env.ts, searchType),
		`Search query: "`+query+`"`+"\n\nFind all tools that match this query and return as JSON.")
	if errors.Is(err, ErrToolTextNode) {
		return nil, errNativeFallback
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return toolSearchFail(query, err.Error()), nil
	}
	if !ok {
		return toolSearchFail(query, "Tool model provider not available"), nil
	}

	responseText := htmlmd.JSTrim(text)
	src := responseText
	if m := toolSearchJSONBlock.FindString(responseText); m != "" {
		src = m
	}
	parsed, perr := jsjson.DecodeString(src)
	if perr != nil {
		return toolSearchFail(query, "Failed to parse search results"), nil
	}
	if parsed == nil {
		return toolSearchFail(query, "Cannot read properties of null (reading 'tools')"), nil
	}
	var ids []any
	var reasoning any
	hasReasoning := false
	if obj, isObj := parsed.(*jsjson.Object); isObj {
		reasoning, hasReasoning = obj.Get("reasoning")
		switch v, _ := obj.Get("tools"); tv := v.(type) {
		case nil, bool:
			if tv == true {
				return nil, errNativeFallback // not iterable: Node's TypeError text
			}
		case []any:
			ids = tv
		case string:
			if !isASCIIString(tv) {
				return nil, errNativeFallback
			}
			for _, c := range tv {
				ids = append(ids, string(c))
			}
		case float64:
			if tv != 0 {
				return nil, errNativeFallback // not iterable
			}
		default:
			return nil, errNativeFallback
		}
	}

	builtin := map[string]bool{}
	for _, b := range env.ts.Builtin {
		builtin[b] = true
	}
	mcpMap := map[string]*toolSearchMCP{}
	for i := range env.mcp {
		mcpMap[env.mcp[i].id] = &env.mcp[i]
	}
	pluginMap := map[string]*nodebridge.TurnNativePluginToolInfo{}
	for i := range env.ts.Plugin {
		p := &env.ts.Plugin[i]
		pluginMap[p.APIName] = p
		pluginMap[p.ID] = p
	}

	var results []*jsjson.Object
	for _, raw := range ids {
		if float64(len(results)) >= limit {
			break
		}
		id, isStr := raw.(string)
		if !isStr {
			switch raw.(type) {
			case nil, bool, float64:
				continue // String(x) names no tool; Map.has is strict
			}
			return nil, errNativeFallback // an array's String() could name one
		}
		if jsObjectProtoKeys[id] {
			return nil, errNativeFallback
		}
		if builtin[id] {
			if searchType == "builtin" || searchType == "all" {
				o := jsjson.Obj("id", id, "name", id, "type", "builtin")
				if d, ok := toolSearchBuiltinDescriptions[id]; ok {
					o.Set("description", d)
				}
				results = append(results, o)
			}
		} else if m, ok := mcpMap[id]; ok {
			if searchType == "mcp" || searchType == "all" {
				o := jsjson.Obj("id", m.id, "name", m.name, "type", "mcp", "description", m.description, "serverName", m.serverName)
				if m.hasSchema {
					o.Set("inputSchema", m.inputSchema)
				}
				results = append(results, o)
			}
		} else if p, ok := pluginMap[id]; ok {
			if searchType == "plugin" || searchType == "all" {
				results = append(results, jsjson.Obj("id", p.APIName, "name", p.Name, "type", "plugin", "description", p.Description, "pluginId", p.PluginID))
			}
		}
	}
	seen := map[string]bool{}
	tools := []any{}
	for _, r := range results {
		id := r.GetString("id")
		if seen[id] {
			continue
		}
		seen[id] = true
		tools = append(tools, r)
	}
	out := jsjson.Obj("query", query, "found", float64(len(tools)), "tools", tools)
	if hasReasoning && !jsjson.IsUndefined(reasoning) {
		out.Set("reasoning", reasoning)
	}
	enc := jsjson.MarshalString(out)
	toolSearchCache.Lock()
	toolSearchCache.m[cacheKey] = toolSearchCached{expires: time.Now().Add(toolSearchCacheTTL), value: enc}
	toolSearchCache.Unlock()
	return jsjson.DecodeString(enc)
}

func isString(v any) bool { _, ok := v.(string); return ok }
