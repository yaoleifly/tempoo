package memories

// G343: Settings → Memory → Memory source → MCP server (Discord: xinmm),
// in Go. A turn's memory retrieval asks that server's memory search tool
// on Go's own MCP connections, so a message no longer wakes Node for it.
// Mirrors mcpMemorySearch, parseMemoryResult and formatMcpMemories in
// electron/mcpMemory.ts and retrieveMcpMemories in electron/server.ts.
// Kill switch ALMA_NODE_MCP_MEMORY=1 (Node asks the server, as before).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mcpclient"
)

// MCPMemoryHost is the MCP connections a retrieval asks: Go's own, when
// Go owns them (nil leaves the retrieval to Node).
type MCPMemoryHost interface {
	// Call is callTool, the arguments healed against the tool's
	// inputSchema (normalizeMCPToolArgs).
	Call(ctx context.Context, server, tool string, args *jsonx.Object) (any, error)
	View() *mcpclient.Snapshot
}

// mcpMemoryWaitDefault is mcpMemorySearch's timeoutMs: the reply waits
// for the search, so a slower server answers nothing.
const mcpMemoryWaitDefault = 8 * time.Second

var (
	mcpMemoryToolRe   = lazyre.New(`(?i)memor(y|ies)[_-]?search|search[_-]?memor`)
	mcpMemoryRecallRe = lazyre.New(`(?i)^(recall|recall_memories|retrieve_memories)$`)
	mcpMemoryFolderRe = lazyre.New(`(?i)folder|director|path`)
	// errMCPMemoryProps: a primitive inputSchema.properties makes Node's
	// `in` throw; Node keeps that case.
	errMCPMemoryProps = errors.New("mcp memory: primitive inputSchema.properties")
)

func mcpMemoryInGo() bool { return os.Getenv("ALMA_NODE_MCP_MEMORY") != "1" }

// mcpMemoryName is mcpMemoryServer()'s name, trimmed.
func mcpMemoryName(db *sql.DB) string {
	name, _ := memSetting(db, "mcpServer", "").(string)
	return jsonx.TrimJS(name)
}

// pickMemoryTool is pickMemorySearchTool: memory_search, search_memories,
// then recall.
func pickMemoryTool(tools []*jsonx.Object) *jsonx.Object {
	for _, re := range []*lazyre.Regexp{mcpMemoryToolRe, mcpMemoryRecallRe} {
		for _, t := range tools {
			if t == nil {
				continue
			}
			if n, ok := t.Val("name").(string); ok && re.MatchString(n) {
				return t
			}
		}
	}
	return nil
}

// mcpMemoryArgKey is the first of names in the tool's
// inputSchema.properties, else fallback ("" none).
func mcpMemoryArgKey(tool *jsonx.Object, names []string, fallback string) (string, error) {
	var props any
	if is, ok := tool.Val("inputSchema").(*jsonx.Object); ok {
		props = is.Val("properties")
	}
	switch p := props.(type) {
	case nil, []any:
	case *jsonx.Object:
		for _, n := range names {
			if p.Has(n) {
				return n, nil
			}
		}
	default:
		return "", errMCPMemoryProps
	}
	return fallback, nil
}

// mcpMemoryProjectKey is the argument that names the project searched for
// as a folder, "" when the tool has none. A bare "project" counts only
// when its description speaks of a folder: elsewhere it is a project's
// name, and a path there finds nothing.
func mcpMemoryProjectKey(tool *jsonx.Object) string {
	is, _ := tool.Val("inputSchema").(*jsonx.Object)
	if is == nil {
		return ""
	}
	props, _ := is.Val("properties").(*jsonx.Object)
	if props == nil {
		return ""
	}
	if p, _ := props.Val("project").(*jsonx.Object); p != nil {
		if d, _ := p.Val("description").(string); mcpMemoryFolderRe.MatchString(d) {
			return "project"
		}
	}
	for _, n := range []string{"project_path", "projectPath", "project_dir", "projectDir", "workspace_path", "workspacePath", "cwd"} {
		if props.Has(n) {
			return n
		}
	}
	return ""
}

// mcpMemoryLate is the error of a server slower than the wait; it isn't
// asked twice.
type mcpMemoryLate string

func (e mcpMemoryLate) Error() string { return string(e) }

func isMCPMemoryLate(err error) bool {
	var l mcpMemoryLate
	return errors.As(err, &l)
}

// mcpMemoryText is mcpText: the result's text parts; an error result fails
// with its text.
func mcpMemoryText(r *jsonx.Object) (string, error) {
	var parts []string
	if r != nil {
		arr, _ := r.Val("content").([]any)
		for _, p := range arr {
			po, _ := p.(*jsonx.Object)
			if po == nil {
				continue
			}
			if s, ok := po.Val("text").(string); ok && po.Val("type") == "text" {
				parts = append(parts, s)
			}
		}
	}
	text := jsonx.TrimJS(strings.Join(parts, "\n\n"))
	if r != nil && jsonx.Truthy(r.Val("isError")) {
		if text == "" {
			text = "The MCP tool returned an error."
		}
		return "", errors.New(text)
	}
	return text, nil
}

// mcpMemoryRows is rowsOf.
func mcpMemoryRows(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case *jsonx.Object:
		for _, k := range []string{"memories", "results", "items", "data"} {
			if arr, ok := x.Val(k).([]any); ok {
				return arr, true
			}
		}
	}
	return nil, false
}

// parseMCPMemories is parseMemoryResult: the answer's rows when it gives
// them (structuredContent, or JSON text), else its text as one memory.
func parseMCPMemories(result any) ([]Memory, error) {
	r, _ := result.(*jsonx.Object)
	var structured any
	if r != nil {
		structured = r.Val("structuredContent")
	}
	text, err := mcpMemoryText(r)
	if err != nil {
		return nil, err
	}
	rows, ok := mcpMemoryRows(structured)
	if !ok && (strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{")) {
		if loneSurrogate.MatchString(text) {
			return nil, errDefer // JSON.parse keeps it, Go would not
		}
		if v, err := jsonx.Parse([]byte(text)); err == nil {
			rows, ok = mcpMemoryRows(v)
		}
	}
	if !ok {
		if text == "" {
			return []Memory{}, nil
		}
		return []Memory{{ID: "mcp-0", Content: text}}, nil
	}
	out := []Memory{}
	for i, row := range rows {
		if s, isStr := row.(string); isStr {
			if t := jsonx.TrimJS(s); t != "" {
				out = append(out, Memory{ID: "mcp-" + strconv.Itoa(i), Content: t})
			}
			continue
		}
		o, _ := row.(*jsonx.Object)
		if o == nil {
			continue
		}
		content := ""
		for _, k := range []string{"content", "text", "memory", "body", "value"} {
			if s, ok := o.Val(k).(string); ok && jsonx.TrimJS(s) != "" {
				content = s
				break
			}
		}
		if content == "" {
			continue
		}
		id := "mcp-" + strconv.Itoa(i)
		switch v := o.Val("id").(type) {
		case string:
			id = v
		case float64:
			id = jsonx.FormatNumber(v)
		}
		out = append(out, Memory{ID: id, Content: jsonx.TrimJS(content)})
	}
	return out, nil
}

// formatMCPMemories is formatMcpMemories: the memories as the turn's
// context, framed the way Alma's own are.
func formatMCPMemories(server string, ms []Memory) string {
	if len(ms) == 0 {
		return ""
	}
	lines := ms[0].Content
	if len(ms) > 1 {
		ls := make([]string, len(ms))
		for i, m := range ms {
			ls[i] = strconv.Itoa(i+1) + ". " + m.Content
		}
		lines = strings.Join(ls, "\n")
	}
	return "## Relevant Memories\nThe following are memories from " + server +
		", the memory the user chose, relevant to their message:\n\n" + lines +
		"\n\nUse these memories to give more personal and contextual answers. They are only what was found for this message, not everything " +
		server + " remembers: when you need more, or something should be remembered, use " + server + "'s own memory tools."
}

// retrieveMCP is retrieveMcpMemories, after the incognito and enabled
// checks: the chosen server's memory search with the user's message.
// errDefer leaves it to Node.
func (s *Service) retrieveMCP(ctx context.Context, db *sql.DB, req retrieveRequest, progress func(stage, message string, used []Memory, note ...any)) (retrieval, error) {
	none := retrieval{used: []Memory{}}
	var host MCPMemoryHost
	if s.MCP != nil {
		host = s.MCP()
	}
	if host == nil || !mcpMemoryInGo() {
		return none, errDefer
	}
	limit, ok := memSetting(db, "maxRetrievedMemories", 5.0).(float64)
	if !ok {
		return none, errDefer
	}
	server := mcpMemoryName(db)
	// mcpMemorySearch's tool and arguments, before anything is said.
	var tool *jsonx.Object
	if view := host.View(); view != nil {
		for _, sv := range view.Servers {
			if sv.Name == server {
				tool = pickMemoryTool(sv.Tools)
				break
			}
		}
	}
	var args *jsonx.Object
	toolName, projectKey := "", ""
	if tool != nil {
		toolName, _ = tool.Val("name").(string)
		qk, err := mcpMemoryArgKey(tool, []string{"query", "q", "text", "search"}, "query")
		if err != nil {
			return none, errDefer
		}
		args = obj(qk, req.Message)
		lk, err := mcpMemoryArgKey(tool, []string{"limit", "max_results", "maxResults", "top_k", "topK", "count"}, "")
		if err != nil {
			return none, errDefer
		}
		if lk != "" {
			args.Set(lk, limit)
		}
		if projectKey = mcpMemoryProjectKey(tool); projectKey != "" {
			if dir := threadProjectFolder(db, req.ThreadID); dir != "" {
				args.Set(projectKey, dir)
			} else {
				projectKey = ""
			}
		}
	}
	progress("retrieving", "Retrieving memories...", nil)
	beside := s.activityBeside(ctx, db, req, server)
	found, err := func() ([]Memory, error) {
		if tool == nil {
			return nil, fmt.Errorf("%s is not connected or has no memory search tool", server)
		}
		log.Printf("[Memory] Using MCP server %s: %s", server, toolName)
		ask := func() ([]Memory, error) {
			res, err := s.mcpMemoryCall(ctx, host, server, toolName, args)
			if err != nil {
				return nil, err
			}
			return parseMCPMemories(res)
		}
		ms, err := ask()
		// A server that can't take the folder (one on another computer)
		// still has the memories that belong to no project.
		if err != nil && projectKey != "" && ctx.Err() == nil && !errors.Is(err, errDefer) && !isMCPMemoryLate(err) {
			log.Printf("[Memory] %s didn't take the project folder, asking without it: %v", server, err)
			args.Delete(projectKey)
			ms, err = ask()
		}
		if err != nil {
			return nil, err
		}
		if n := math.Max(limit, 1); n < float64(len(ms)) {
			ms = ms[:int(n)]
		}
		return ms, nil
	}()
	if errors.Is(err, errDefer) {
		return none, errDefer
	}
	if err != nil {
		log.Printf("[Memory] MCP memory search on %s failed: %v", server, err)
		act := beside()
		progress("ready", "Memory retrieval failed", act.used, "error", err.Error())
		return act, nil
	}
	act := beside()
	text := formatMCPMemories(server, found)
	if act.context != "" {
		if text != "" {
			text += "\n\n"
		}
		text += act.context
		found = append(found, act.used...)
	}
	msg := "No memories found"
	if len(found) > 0 {
		msg = "Memories retrieved"
	}
	progress("ready", msg, found)
	return retrieval{context: text, used: found}, nil
}

// mcpMemoryCall is the search's call, raced against its timeout.
func (s *Service) mcpMemoryCall(ctx context.Context, host MCPMemoryHost, server, tool string, args *jsonx.Object) (any, error) {
	wait := s.mcpWait
	if wait <= 0 {
		wait = mcpMemoryWaitDefault
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		v   any
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		v, err := host.Call(cctx, server, tool, args)
		ch <- answer{v, err}
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case a := <-ch:
		return a.v, a.err
	case <-timer.C:
		return nil, mcpMemoryLate(fmt.Sprintf("%s did not answer within %ds", server, int(math.Floor(wait.Seconds()+0.5))))
	}
}
