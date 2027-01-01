package turns

// B7 (server-go PLAN.md, "B7 design"): a Go turn runs its MCP tool calls on
// the Go server's own connections (mcpclient.Manager) instead of sending them
// through /turn/tool, where Node would only forward them back to Go. What
// runs here is wrapToolExecute (toolHooks.ts) around the MCP execute and its
// toModelOutput (mcp-client.ts), for a turn Node marked mcpDirect: no tool
// hooks, not the personal agent's main thread, not a background turn.

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// MCPHost is the Go server's MCP manager as a turn uses it.
type MCPHost interface {
	CallTool(ctx context.Context, serverName, toolName string, args any, hasArgs bool) (any, error)
	ReadResource(ctx context.Context, serverName, uri string) (*jsonx.Object, error)
	View() *mcpclient.Snapshot
}

const (
	rearviewOK   = "\u2713"
	rearviewFail = "!"
)

// visit queues a rearview.visit; the next Node call of the turn carries it.
func (t *turn) visit(tool, mark string) {
	t.mu.Lock()
	t.rearview = append(t.rearview, nodebridge.RearviewVisit{Tool: tool, Mark: mark})
	t.mu.Unlock()
}

func (t *turn) takeRearview() []nodebridge.RearviewVisit {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.rearview
	t.rearview = nil
	return v
}

func (t *turn) mcpHost() MCPHost {
	if t.p.MCPDirect == nil || t.r.MCP == nil {
		return nil
	}
	return t.r.MCP()
}

// execMCP runs an MCP tool call in Go. handled=false: the call goes through
// Node (/turn/tool) as any other tool.
func (t *turn) execMCP(def nodebridge.TurnTool, input any, opts ai.ToolExecutionOptions) (out any, handled bool, err error) {
	m := def.MCP
	if m == nil || (m.Resource == "" && (m.Server == "" || m.Tool == "")) || (m.Resource != "" && m.Resource != "list" && m.Resource != "read") {
		return nil, false, nil
	}
	host := t.mcpHost()
	if host == nil {
		return nil, false, nil
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = t.ctx
	}
	name := def.Name
	isTool := m.Resource == ""
	finish := func(v any) (any, bool, error) {
		if isTool {
			t.setModelOutput(opts.ToolCallID, mcpModelOutput(v))
		}
		return v, true, nil
	}

	if reason := visionBlockReason(name, t.p.TurnVisionInput); reason != "" {
		t.visit(name, rearviewFail)
		return finish(reason)
	}

	md := t.p.MCPDirect
	timeoutMs := resolveToolTimeoutMs(name, input, md)
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	var raw any
	var callErr error
	if isTool {
		raw, callErr = t.callMCPTool(callCtx, host, m.Server, m.Tool, input)
	} else {
		raw, callErr = t.callMCPResource(callCtx, host, m.Resource, input)
	}
	if callErr != nil && ctx.Err() != nil {
		// The turn was stopped (Node raced on and dropped the result).
		return nil, true, errors.New("Generation stopped")
	}
	if callErr != nil && callCtx.Err() == context.DeadlineExceeded {
		t.visit(name, rearviewFail)
		return finish("Error: tool '" + name + "' timed out after " + formatToolDuration(timeoutMs) + " and was terminated. The tool may have hung or the operation is taking too long. Consider a narrower request, a shorter input, or splitting the work — then try again.")
	}
	t.visit(name, rearviewOK)

	mode := m.SafetyMode
	if mode == "" {
		mode = toolResultSafetyMode(name)
	}
	c := &resultCleaner{tool: name, dir: t.p.OverflowDir, spill: md.Overflow}
	cleaned := c.clean(raw, mode)
	if c.fallback {
		return t.cleanInNode(ctx, name, input, raw, opts.ToolCallID)
	}
	return finish(cleaned)
}

func (t *turn) setModelOutput(id string, mo provider.ToolResultOutput) {
	t.mu.Lock()
	t.modelOutputs[id] = &mo
	t.mu.Unlock()
}

// cleanInNode hands the raw result to Node (/turn/tool-result), which runs
// cleanToolResult and toModelOutput in the turn's context: the result may hold
// a secret (the masks are Node's process-local references) or a cut that
// would split a surrogate pair.
func (t *turn) cleanInNode(ctx context.Context, name string, input, raw any, toolCallID string) (any, bool, error) {
	res, err := jsjson.Marshal(raw)
	if err != nil {
		return nil, true, err
	}
	return t.cleanJSONInNode(ctx, name, input, res, toolCallID)
}

// cleanJSONInNode is cleanInNode for a result already in JSON (one that
// holds what a Go string cannot, a lone surrogate's escape).
func (t *turn) cleanJSONInNode(ctx context.Context, name string, input any, res json.RawMessage, toolCallID string) (any, bool, error) {
	in, err := jsjson.Marshal(input)
	if err != nil || input == nil || jsjson.IsUndefined(input) {
		in = json.RawMessage("{}")
	}
	resp, err := t.bridge().TurnToolResult(ctx, nodebridge.TurnToolResultRequest{TurnID: t.p.TurnID, ToolCallID: toolCallID, ToolName: name, Input: in, Result: res, Rearview: t.takeRearview()})
	if err != nil {
		return nil, true, err
	}
	if resp.Aborted {
		t.abort()
		return nil, true, errors.New("Generation stopped")
	}
	t.setInjected(resp.InjectedParts)
	if len(resp.ModelOutput) > 0 && string(resp.ModelOutput) != "null" {
		var mo provider.ToolResultOutput
		if json.Unmarshal(resp.ModelOutput, &mo) == nil {
			t.setModelOutput(toolCallID, mo)
		}
	}
	if resp.Error != "" {
		return nil, true, errors.New(resp.Error)
	}
	return decodeOrNil(resp.Output), true, nil
}

// fromJSONX converts an mcpclient value to the AI SDK's.
func fromJSONX(v any) any {
	out, err := jsjson.Decode(jsonx.Marshal(v))
	if err != nil {
		return nil
	}
	return out
}

// callMCPTool is the MCP execute: callTool with the arguments healed against
// the server's current inputSchema (normalizeMCPToolArgs); it never throws.
func (t *turn) callMCPTool(ctx context.Context, host MCPHost, server, tool string, input any) (any, error) {
	args := input
	hasArgs := input != nil && !jsjson.IsUndefined(input)
	if o, ok := input.(*jsjson.Object); ok && o != nil {
		if schema := mcpToolSchema(host.View(), server, tool); schema != nil {
			if healed, changed, _, err := healToolInput(schema, jsjson.MarshalString(o), ""); err == nil && changed && healed != nil {
				args = healed
			}
		}
	}
	var callArgs any
	if hasArgs {
		parsed, err := jsonx.Parse(jsjson.MustMarshal(args))
		if err == nil {
			callArgs = parsed
		}
	}
	res, err := host.CallTool(mcpclient.WithSession(ctx, turnSession(t.p)), server, tool, callArgs, hasArgs)
	if err != nil {
		return jsjson.Obj("__mcp_error", true, "message", err.Error()), err
	}
	return fromJSONX(res), nil
}

// turnSession is the x-session-id the turn's model calls carry
// (turnHeaders): its MCP calls name the same chat (Discord: xinmm).
func turnSession(p *nodebridge.TurnPrepareResponse) string {
	if p == nil {
		return ""
	}
	for k, v := range p.RequestHeaders {
		if strings.EqualFold(k, "x-session-id") && v != "" {
			return v
		}
	}
	return p.ThreadID
}

// CallMCPHealed is callTool from outside a turn (G343: the MCP memory
// search): args healed against the tool's inputSchema, as callMCPTool does.
func CallMCPHealed(ctx context.Context, host MCPHost, server, tool string, args *jsonx.Object) (any, error) {
	var callArgs any = args
	if schema := mcpToolSchema(host.View(), server, tool); schema != nil && args != nil {
		if healed, changed, _, err := healToolInput(schema, jsonx.MarshalString(args), ""); err == nil && changed && healed != nil {
			if parsed, err := jsonx.Parse(jsjson.MustMarshal(healed)); err == nil {
				callArgs = parsed
			}
		}
	}
	return host.CallTool(ctx, server, tool, callArgs, args != nil)
}

func mcpToolSchema(s *mcpclient.Snapshot, server, tool string) any {
	if s == nil {
		return nil
	}
	for _, sv := range s.Servers {
		if sv.Name != server {
			continue
		}
		for _, tl := range sv.Tools {
			if n, _ := tl.Val("name").(string); n == tool {
				if is, ok := tl.Get("inputSchema"); ok {
					return fromJSONX(is)
				}
				return nil
			}
		}
		return nil
	}
	return nil
}

// callMCPResource is mcp_list_resources / mcp_read_resource.
func (t *turn) callMCPResource(ctx context.Context, host MCPHost, op string, input any) (any, error) {
	o, _ := input.(*jsjson.Object)
	str := func(k string) (string, any) {
		if o == nil {
			return "", nil
		}
		v, _ := o.Get(k)
		s, _ := v.(string)
		return s, v
	}
	if op == "list" {
		server, _ := str("server_name")
		return listMCPResources(host.View(), server), nil
	}
	server, _ := str("server_name")
	uri, _ := str("uri")
	content, err := host.ReadResource(ctx, server, uri)
	if err != nil {
		return "Error reading resource: " + err.Error(), err
	}
	if content.Has("text") {
		return jsonx.ToString(content.Val("text")), nil
	}
	mt, _ := content.Val("mimeType").(string)
	if mt == "" {
		mt = "unknown type"
	}
	blob, ok := content.Val("blob").(string)
	if !ok {
		return "Error reading resource: Cannot read properties of undefined (reading 'length')", nil
	}
	return "[Binary content: " + mt + ", " + strconv.Itoa(utf16Len(blob)) + " bytes base64 encoded]", nil
}

func listMCPResources(s *mcpclient.Snapshot, server string) string {
	if s == nil {
		s = &mcpclient.Snapshot{}
	}
	pick := func(r *jsonx.Object, into *jsonx.Object) {
		for _, k := range []string{"uri", "name", "description", "mimeType"} {
			if v, ok := r.Get(k); ok {
				into.Set(k, v)
			}
		}
	}
	list := []any{}
	if server != "" {
		for _, sv := range s.Servers {
			if sv.Name != server {
				continue
			}
			for _, r := range sv.Resources {
				o := jsonx.NewObject()
				pick(r, o)
				list = append(list, o)
			}
			break
		}
		if len(list) == 0 {
			return "No resources found for server: " + server
		}
	} else {
		for _, sv := range s.Servers {
			if !sv.Initialized {
				continue
			}
			for _, r := range sv.Resources {
				o := jsonx.NewObject()
				o.Set("server", sv.Name)
				pick(r, o)
				list = append(list, o)
			}
		}
		if len(list) == 0 {
			return "No resources available from any MCP server."
		}
	}
	return indentJSON(jsonx.Marshal(list))
}

// indentJSON is JSON.stringify(v, null, 2) of compact JSON.stringify output.
func indentJSON(b []byte) string {
	var sb strings.Builder
	depth := 0
	inStr := false
	nl := func() {
		sb.WriteByte('\n')
		sb.WriteString(strings.Repeat("  ", depth))
	}
	for i := 0; i < len(b); i++ {
		ch := b[i]
		if inStr {
			sb.WriteByte(ch)
			if ch == '\\' && i+1 < len(b) {
				i++
				sb.WriteByte(b[i])
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
			sb.WriteByte(ch)
		case '{', '[':
			if i+1 < len(b) && (b[i+1] == '}' || b[i+1] == ']') {
				sb.WriteByte(ch)
				i++
				sb.WriteByte(b[i])
				continue
			}
			sb.WriteByte(ch)
			depth++
			nl()
		case '}', ']':
			depth--
			nl()
			sb.WriteByte(ch)
		case ',':
			sb.WriteByte(ch)
			nl()
		case ':':
			sb.WriteString(": ")
		default:
			sb.WriteByte(ch)
		}
	}
	return sb.String()
}

// visionBlockReason is visionToolBlockReason for an MCP tool or
// BrowserScreenshot (the Read branch never applies to either).
func visionBlockReason(name string, visionInput *bool) string {
	if visionInput != nil && *visionInput {
		return ""
	}
	if !strings.Contains(asciiLower(name), "screenshot") {
		return ""
	}
	capability := "is not confirmed to support"
	if visionInput != nil && !*visionInput {
		capability = "does not support"
	}
	return "Image inspection is unavailable because the active model " + capability + " image input. Use DOM/text reading tools instead and tell the user that visual verification was not performed. Do not retry screenshots."
}

// asciiLower lowercases A-Z only: JS's non-unicode /i never folds a
// non-ASCII character onto an ASCII letter (Go's (?i) folds U+017F and U+212A).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// asciiFold reports whether s has a character Go's (?i) folds onto an ASCII
// letter but JS's non-unicode /i does not (ſ → s, K → k).
func asciiFold(s string) bool { return strings.ContainsAny(s, "\u017f\u212a") }

// resolveToolTimeoutMs is toolHooks.ts resolveToolTimeoutMs with the limits
// Node read from its environment. A call's own limit is Bash's and
// run_script's `timeout_ms`, or an MCP tool's `timeout`.
func resolveToolTimeoutMs(name string, input any, md *nodebridge.TurnMCPDirect) float64 {
	o, _ := input.(*jsjson.Object)
	if o != nil {
		own := func(ms float64) float64 { return math.Min(ms+15000, md.MaxTimeoutMs) }
		if v, _ := o.Get("timeout_ms"); v != nil {
			if n, ok := v.(float64); ok && n > 0 {
				return own(n)
			}
		}
		// An MCP tool's `timeout` has no unit in its name: under 1000 it is
		// seconds, from 10000 milliseconds, and between them it may be
		// either, so the default stands.
		if v, _ := o.Get("timeout"); v != nil {
			if n, ok := v.(float64); ok && n > 0 {
				if n < 1000 {
					return own(n * 1000)
				}
				if n >= 10_000 {
					return own(n)
				}
			}
		}
	}
	l := asciiLower(name)
	long := l == "task" || strings.Contains(l, "agent") || strings.Contains(l, "workflow")
	if !long && o != nil {
		if v, ok := o.Get("run_in_background"); ok && v == true {
			long = true
		}
	}
	if long {
		return md.LongTimeoutMs
	}
	return md.TimeoutMs
}

// formatToolDuration is toolHooks.ts formatDuration.
func formatToolDuration(ms float64) string {
	if ms >= 60000 {
		return jsjson.FormatNumber(jsRound(ms/6000)/10) + "m"
	}
	return jsjson.FormatNumber(jsRound(ms/1000)) + "s"
}

// jsRound is Math.round (half up toward +Infinity).
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

// mcpModelOutput is getMCPToolSet's toModelOutput.
func mcpModelOutput(output any) provider.ToolResultOutput {
	jsonText := func() provider.ToolResultOutput {
		return provider.ToolResultOutput{Type: "text", Value: jsjson.MarshalString(output)}
	}
	o, isObj := output.(*jsjson.Object)
	if isObj && o != nil && o.Has("__mcp_error") {
		msg, _ := o.Get("message")
		s := "MCP tool error"
		if jsTruthy(msg) {
			s = jsToString(msg)
		}
		return provider.ToolResultOutput{Type: "error-text", Value: s}
	}
	var content []any
	if isObj && o != nil {
		c, _ := o.Get("content")
		content, _ = c.([]any)
	}
	if len(content) == 0 {
		return jsonText()
	}
	parts := []provider.ToolResultContent{}
	for _, item := range content {
		c, ok := item.(*jsjson.Object)
		if !ok || c == nil {
			continue
		}
		get := func(o *jsjson.Object, k string) any { v, _ := o.Get(k); return v }
		typ, _ := get(c, "type").(string)
		switch typ {
		case "text":
			// Strict Anthropic-compatible endpoints (Kimi coding plan) reject
			// {type:'text', text:''} inside tool_result.content with HTTP 400
			// "text content is empty" on every later turn. Whitespace stays.
			if s, ok := get(c, "text").(string); ok && s != "" {
				parts = append(parts, provider.ToolResultContent{Type: "text", Text: s})
			}
		case "image", "audio":
			d, ok1 := get(c, "data").(string)
			mt, ok2 := get(c, "mimeType").(string)
			if ok1 && ok2 {
				parts = append(parts, provider.ToolResultContent{Type: "file", Data: provider.DataFromBase64(d), MediaType: mt})
			}
		case "resource":
			resV := get(c, "resource")
			if !jsTruthy(resV) {
				break
			}
			res, ok := resV.(*jsjson.Object)
			if !ok {
				break
			}
			uri := get(res, "uri")
			if s, ok := get(res, "text").(string); ok && s != "" {
				if jsTruthy(uri) {
					s = "[" + jsToString(uri) + "]\n" + s
				}
				parts = append(parts, provider.ToolResultContent{Type: "text", Text: s})
			} else if b, ok := get(res, "blob").(string); ok {
				if mt, ok := get(res, "mimeType").(string); ok {
					fn, _ := uri.(string)
					parts = append(parts, provider.ToolResultContent{Type: "file", Data: provider.DataFromBase64(b), MediaType: mt, Filename: fn})
				} else if u, ok := uri.(string); ok {
					parts = append(parts, provider.ToolResultContent{Type: "text", Text: "[resource: " + u + "]"})
				}
			} else if u, ok := uri.(string); ok {
				parts = append(parts, provider.ToolResultContent{Type: "text", Text: "[resource: " + u + "]"})
			}
		case "resource_link":
			if u, ok := get(c, "uri").(string); ok {
				parts = append(parts, provider.ToolResultContent{Type: "text", Text: "[resource: " + u + "]"})
			}
		default:
			parts = append(parts, provider.ToolResultContent{Type: "text", Text: jsjson.MarshalString(c)})
		}
	}
	if len(parts) == 0 {
		return jsonText()
	}
	return provider.ToolResultOutput{Type: "content", Content: parts}
}

func jsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return !jsjson.IsUndefined(v)
}

// jsToString is String(v) for a JSON value.
func jsToString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return jsjson.FormatNumber(x)
	case []any:
		s := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				s[i] = jsToString(e)
			}
		}
		return strings.Join(s, ",")
	}
	return "[object Object]"
}

// ---- cleanToolResult (toolResultCleaner.ts), for MCP tool names ----

type cleanProfile struct {
	maxSerialized, defaultString, minString int
	stringLimits, lineLimits                map[string]int
	strategies                              map[string]string
}

var defaultCleanProfile = cleanProfile{
	maxSerialized: 6000, defaultString: 900, minString: 220,
	stringLimits: map[string]int{"stdout": 1500, "stderr": 1500, "content": 1800, "markdown": 1500, "elements": 1600, "preview": 500, "summary": 280, "snippet": 280, "result": 1000, "output": 1200, "error": 700, "rawOutput": 1200, "text": 600, "formattedContext": 1000},
	lineLimits:   map[string]int{"stdout": 100, "stderr": 100, "content": 140, "markdown": 120, "elements": 120, "preview": 60, "result": 80, "output": 80, "rawOutput": 80, "formattedContext": 80},
	strategies:   map[string]string{"stdout": "tail", "stderr": "tail", "content": "head-tail", "markdown": "head", "elements": "head", "preview": "head-tail", "result": "head-tail", "output": "head-tail", "rawOutput": "tail", "formattedContext": "head"},
}

var mcpCleanProfile = func() cleanProfile {
	p := defaultCleanProfile
	p.maxSerialized = 2600
	p.defaultString = 1000
	return p
}()

// derivedCleanProfile is `{ ...defaultProfile, maxSerializedChars, stringLimits:
// { ...defaultProfile.stringLimits, ...strs }, lineLimits: { ..., ...lines } }`.
func derivedCleanProfile(maxSerialized int, strs, lines map[string]int) cleanProfile {
	p := defaultCleanProfile
	p.maxSerialized = maxSerialized
	p.stringLimits = map[string]int{}
	for k, v := range defaultCleanProfile.stringLimits {
		p.stringLimits[k] = v
	}
	for k, v := range strs {
		p.stringLimits[k] = v
	}
	p.lineLimits = map[string]int{}
	for k, v := range defaultCleanProfile.lineLimits {
		p.lineLimits[k] = v
	}
	for k, v := range lines {
		p.lineLimits[k] = v
	}
	return p
}

// pageReadProfile (WebFetch) and webSearchProfile in toolResultCleaner.ts.
var (
	pageReadCleanProfile  = derivedCleanProfile(25000, map[string]int{"markdown": 20000, "summary": 240}, map[string]int{"markdown": 1500})
	domCleanProfile       = derivedCleanProfile(25000, map[string]int{"elements": 20000}, map[string]int{"elements": 1500}) // G254: domProfile
	webSearchCleanProfile = derivedCleanProfile(3400, map[string]int{"snippet": 220, "summary": 220, "markdown": 500}, map[string]int{"markdown": 60})
	// runScriptProfile.
	runScriptCleanProfile = derivedCleanProfile(24000, map[string]int{"stdout": 16000, "stderr": 2000}, map[string]int{"stdout": 400, "stderr": 120})
)

// grepProfile and globProfile in toolResultCleaner.ts.
var globCleanProfile = func() cleanProfile {
	p := defaultCleanProfile
	p.maxSerialized = 9000
	p.defaultString = 180
	p.minString = 80
	return p
}()

var grepCleanProfile = func() cleanProfile {
	p := defaultCleanProfile
	p.maxSerialized = 5000
	p.stringLimits = map[string]int{}
	for k, v := range defaultCleanProfile.stringLimits {
		p.stringLimits[k] = v
	}
	p.stringLimits["preview"] = 220
	p.stringLimits["rawOutput"] = 1400
	return p
}()

// bashProfile in toolResultCleaner.ts (Bash, BashOutput).
var bashCleanProfile = func() cleanProfile {
	p := defaultCleanProfile
	p.maxSerialized = 24000
	p.stringLimits = map[string]int{}
	for k, v := range defaultCleanProfile.stringLimits {
		p.stringLimits[k] = v
	}
	p.stringLimits["stdout"] = 12000
	p.stringLimits["stderr"] = 6000
	p.lineLimits = map[string]int{}
	for k, v := range defaultCleanProfile.lineLimits {
		p.lineLimits[k] = v
	}
	p.lineLimits["stdout"] = 400
	p.lineLimits["stderr"] = 200
	return p
}()

// toolResultSafetyMode is getToolResultSafetyMode without the overrides (Node
// sends the mode it resolved at prepare).
func toolResultSafetyMode(name string) string { return turnprep.DefaultSafetyMode(name) }

type resultCleaner struct {
	tool  string
	dir   string // OVERFLOW_DIR
	spill bool
	// fallback: Go cannot reproduce Node's result (a possible secret, a split
	// surrogate pair, no overflow dir); Node cleans it.
	fallback bool
}

var binaryStringKeys = map[string]bool{"image_base64": true, "audio_base64": true, "file_base64": true, "blob": true, "binary": true}
var binaryContentBlockTypes = map[string]bool{"image": true, "audio": true, "file": true, "image-data": true, "file-data": true}

func (c *resultCleaner) clean(result any, mode string) any {
	if mode != "compact" || result == nil || jsjson.IsUndefined(result) {
		return c.redactSecrets(result) // G256
	}
	profile := defaultCleanProfile
	if strings.Contains(c.tool, "__") {
		profile = mcpCleanProfile
		result = dropEchoedStructuredContent(result)
	} else if c.tool == "Grep" {
		profile = grepCleanProfile
	} else if c.tool == "Glob" {
		profile = globCleanProfile
	} else if c.tool == "Bash" || c.tool == "BashOutput" {
		profile = bashCleanProfile
	} else if c.tool == "WebFetch" || c.tool == "BrowserRead" || c.tool == "ChromeRelayRead" {
		profile = pageReadCleanProfile
	} else if c.tool == "BrowserReadDom" || c.tool == "ChromeRelayReadDom" { // G254
		profile = domCleanProfile
	} else if c.tool == "WebSearch" {
		profile = webSearchCleanProfile
	} else if c.tool == "run_script" {
		profile = runScriptCleanProfile
	} else if os.Getenv("ALMA_NODE_CLEAN_DEFAULT_PROFILE") == "1" {
		// G254's kill switch: any other compact tool (BrowserEval,
		// ChromeRelayEval, a tool an override made compact) is Node's.
		c.fallback = true
		return result
	}
	// G254: any other compact tool gets getProfileForTool's defaultProfile.
	scale := 1.0
	cleaned := c.cleanValue(result, &profile, scale, "")
	for serializedLen(cleaned) > profile.maxSerialized && scale > 0.35 {
		scale, _ = strconv.ParseFloat(strconv.FormatFloat(scale*0.8, 'f', 2, 64), 64)
		cleaned = c.cleanValue(result, &profile, scale, "")
	}
	return c.redactSecrets(cleaned) // G256
}

// dropEchoedStructuredContent is toolResultCleaner.ts's: an MCP result whose
// text part already holds structuredContent as JSON loses the copy, which the
// model never sees but the size budget counted twice.
func dropEchoedStructuredContent(result any) any {
	o, ok := result.(*jsjson.Object)
	if !ok || o == nil {
		return result
	}
	sc, _ := o.Get("structuredContent")
	switch sc.(type) {
	case *jsjson.Object, []any:
	default:
		return result
	}
	cv, _ := o.Get("content")
	content, ok := cv.([]any)
	if !ok {
		return result
	}
	var want any
	if json.Unmarshal([]byte(jsjson.MarshalString(sc)), &want) != nil {
		return result
	}
	for _, item := range content {
		part, ok := item.(*jsjson.Object)
		if !ok || part == nil {
			continue
		}
		if t, _ := part.Get("type"); t != "text" {
			continue
		}
		tv, _ := part.Get("text")
		text, ok := tv.(string)
		text = strings.TrimSpace(text)
		if !ok || !(strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) {
			continue
		}
		var got any
		if json.Unmarshal([]byte(text), &got) == nil && reflect.DeepEqual(got, want) {
			out := o.Clone()
			out.Delete("structuredContent")
			return out
		}
	}
	return result
}

func serializedLen(v any) int {
	if s, ok := v.(string); ok {
		return utf16Len(s)
	}
	return utf16Len(jsjson.MarshalString(v))
}

func (c *resultCleaner) cleanValue(v any, p *cleanProfile, scale float64, leaf string) any {
	switch x := v.(type) {
	case string:
		if leaf != "" && binaryStringKeys[leaf] {
			return x
		}
		return c.compactString(leaf, x, p, scale)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = c.cleanValue(e, p, scale, strconv.Itoa(i))
		}
		return out
	case *jsjson.Object:
		if x == nil {
			return x
		}
		get := func(k string) any { v, _ := x.Get(k); return v }
		if typ, ok := get("type").(string); ok && binaryContentBlockTypes[typ] {
			cp := jsjson.NewObject()
			for _, k := range x.Keys() {
				if k == "data" || k == "blob" {
					cp.Set(k, get(k))
				} else {
					cp.Set(k, c.cleanValue(get(k), p, scale, k))
				}
			}
			return cp
		}
		out := jsjson.NewObject()
		for _, k := range x.Keys() {
			out.Set(k, c.cleanValue(get(k), p, scale, k))
		}
		for _, stream := range []string{"stdout", "stderr"} {
			src, ok := get(stream).(string)
			if !ok {
				continue
			}
			if got, ok := func() (string, bool) { v, _ := out.Get(stream); s, ok := v.(string); return s, ok }(); ok && got == normalizeToolText(src) {
				continue
			}
			if _, ok := get(stream + "Complete").(bool); ok {
				out.Set(stream+"Complete", false)
			}
			if _, ok := get(stream + "Truncated").(bool); ok {
				out.Set(stream+"Truncated", true)
			}
		}
		return out
	}
	return v
}

var ansiRe = lazyre.New(`\x1b(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~])`)

func normalizeToolText(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func scaleLimit(limit int, scale float64, min int) int {
	return max(min, int(math.Floor(float64(limit)*scale)))
}

func (c *resultCleaner) compactString(leaf, value string, p *cleanProfile, scale float64) string {
	if value == "" {
		return value
	}
	normalized := normalizeToolText(value)
	limit, ok := p.stringLimits[leaf]
	if !ok {
		limit = p.defaultString
	}
	maxChars := scaleLimit(limit, scale, p.minString)
	maxLines := p.lineLimits[leaf]
	strategy, ok := p.strategies[leaf]
	if !ok {
		strategy = "head-tail"
	}
	n := utf16Len(normalized)
	if (maxLines == 0 || strings.Count(normalized, "\n")+1 <= maxLines) && n <= maxChars {
		return normalized
	}
	removed := max(0, n-maxChars)
	marker := c.compactionMarker(leaf, removed, c.spillOverflow(leaf, normalized, n))
	compacted := normalized
	if maxLines > 0 {
		compacted = compactByLines(compacted, scaleLimit(maxLines, scale, min(12, maxLines)), strategy, marker)
	}
	if utf16Len(compacted) > maxChars {
		compacted = c.compactByChars(compacted, maxChars, strategy, marker)
	}
	return compacted
}

type spillResult struct {
	path         string
	bytes, lines int64
}

func (c *resultCleaner) compactionMarker(leaf string, removed int, spill *spillResult) string {
	if spill != nil {
		return "\n...[alma compacted " + strconv.Itoa(removed) + " chars — INCOMPLETE MODEL-VISIBLE OUTPUT; source EOF/page counts are NOT read coverage. Full output (" + strconv.FormatInt(spill.lines, 10) + " lines, " + strconv.FormatInt(spill.bytes, 10) + " bytes) saved to " + spill.path + ". For full coverage, Read this existing archive with offset/limit through every page; grep/sed only establishes excerpt coverage. Do not re-fetch]...\n"
	}
	hint := ""
	if c.tool == "Read" && leaf == "content" { // G254: Read made compact by an override
		hint = "; use offset/limit for the next slice"
	} else if (c.tool == "Bash" || c.tool == "BashOutput") && (leaf == "stdout" || leaf == "stderr") {
		hint = "; rerun narrower commands or use BashOutput filter"
	} else if c.tool == "WebSearch" && leaf == "markdown" {
		hint = "; reduce max_results or disable include_markdown"
	}
	return "\n...[alma compacted " + strconv.Itoa(removed) + " chars — INCOMPLETE MODEL-VISIBLE OUTPUT; no complete-read claim" + hint + "]...\n"
}

func compactByLines(value string, maxLines int, strategy, marker string) string {
	lines := strings.Split(value, "\n")
	if len(lines) <= maxLines {
		return value
	}
	m := jsonx.TrimJS(marker)
	tail := func(n int) []string { return lines[max(0, len(lines)-n):] }
	var out []string
	switch strategy {
	case "tail":
		out = append([]string{m}, tail(max(1, maxLines-1))...)
	case "head":
		out = append(append([]string{}, lines[:min(maxLines, len(lines))]...), m)
	default:
		head := max(1, int(math.Ceil(float64(maxLines)*0.65)))
		tc := max(1, maxLines-head)
		out = append(append(append([]string{}, lines[:min(head, len(lines))]...), m), tail(tc)...)
	}
	return strings.Join(out, "\n")
}

func (c *resultCleaner) compactByChars(value string, maxChars int, strategy, marker string) string {
	u := utf16.Encode([]rune(value))
	if len(u) <= maxChars {
		return value
	}
	ml := utf16Len(marker)
	if maxChars <= ml+20 {
		// The marker is never cut, even past the budget: it ends in the spill
		// path (toolResultCleaner.ts, Discord: Wakkana).
		return c.u16slice(u, 0, max(0, maxChars-ml)) + marker
	}
	switch strategy {
	case "tail":
		tc := max(1, maxChars-ml)
		return marker + c.u16slice(u, len(u)-tc, len(u))
	case "head":
		return c.u16slice(u, 0, max(1, maxChars-ml)) + marker
	}
	avail := maxChars - ml
	head := max(1, int(math.Floor(float64(avail)*0.65)))
	tc := max(1, avail-head)
	return c.u16slice(u, 0, head) + marker + c.u16slice(u, len(u)-tc, len(u))
}

// u16slice is String#slice on UTF-16 units; a cut through a surrogate pair
// leaves a lone surrogate Go cannot hold, so Node takes over.
func (c *resultCleaner) u16slice(u []uint16, a, b int) string {
	a = min(max(a, 0), len(u))
	b = min(max(b, a), len(u))
	s := u[a:b]
	if len(s) > 0 && (utf16.IsSurrogate(rune(s[0])) && s[0] >= 0xdc00 || utf16.IsSurrogate(rune(s[len(s)-1])) && s[len(s)-1] < 0xdc00) {
		c.fallback = true
	}
	return string(utf16.Decode(s))
}

// ---- spillOverflow (overflowStore.ts) ----

const (
	maxOverflowFiles  = 200
	maxOverflowBytes  = 100 * 1024 * 1024
	overflowNameLimit = 40
)

var nonNameRe = lazyre.New(`[^a-zA-Z0-9_-]`)

func sanitizeOverflowPart(s string) string {
	s = nonNameRe.ReplaceAllString(s, "")
	if len(s) > overflowNameLimit {
		s = s[:overflowNameLimit]
	}
	if s == "" {
		return "field"
	}
	return s
}

func overflowExt(field string) string {
	switch field {
	case "markdown":
		return "md"
	case "stdout", "stderr", "output", "rawOutput":
		return "log"
	}
	return "txt"
}

func (c *resultCleaner) spillOverflow(field, content string, n int) *spillResult {
	if !c.spill || content == "" { // no size floor (overflowStore.ts)
		return nil
	}
	if c.dir == "" {
		c.fallback = true
		return nil
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return nil
	}
	sum := sha1.Sum([]byte(content))
	f := field
	if f == "" {
		f = "field"
	}
	name := sanitizeOverflowPart(c.tool) + "-" + sanitizeOverflowPart(f) + "-" + hex.EncodeToString(sum[:])[:12] + "." + overflowExt(field)
	p := filepath.Join(c.dir, name)
	var size int64
	if st, err := os.Stat(p); err == nil {
		size = st.Size()
	} else {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return nil
		}
		size = int64(len(content))
	}
	scheduleOverflowPrune(c.dir)
	return &spillResult{path: p, bytes: size, lines: int64(strings.Count(content, "\n") + 1)}
}

var (
	pruneMu      sync.Mutex
	prunePending = map[string]bool{}
)

func scheduleOverflowPrune(dir string) {
	pruneMu.Lock()
	if prunePending[dir] {
		pruneMu.Unlock()
		return
	}
	prunePending[dir] = true
	pruneMu.Unlock()
	go func() {
		pruneMu.Lock()
		delete(prunePending, dir)
		pruneMu.Unlock()
		pruneOverflowDir(dir)
	}()
}

func pruneOverflowDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type ent struct {
		full  string
		mtime int64
		size  int64
	}
	var stats []ent
	var total int64
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		st, err := os.Stat(full)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		stats = append(stats, ent{full, st.ModTime().UnixNano(), st.Size()})
		total += st.Size()
	}
	if len(stats) <= maxOverflowFiles && total <= maxOverflowBytes {
		return
	}
	sort.SliceStable(stats, func(i, j int) bool { return stats[i].mtime < stats[j].mtime })
	count := len(stats)
	for _, s := range stats {
		if count <= maxOverflowFiles && total <= maxOverflowBytes {
			break
		}
		if os.Remove(s.full) == nil {
			count--
			total -= s.size
		}
	}
}

// ---- containsSecret (secretRedaction.ts) ----

// jsSpace is JS's \s.
const jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	credentialPatterns = []*lazyre.Regexp{
		lazyre.New(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
		lazyre.New(`\bgh[pousr]_[A-Za-z0-9]{16,}`),
		lazyre.New(`\bsk-ant-[A-Za-z0-9_-]{20,}`),
		lazyre.New(`\bsk-proj-[A-Za-z0-9_-]{20,}`),
		lazyre.New(`\bsk-[A-Za-z0-9]{32,}`),
		lazyre.New(`\bxox[baprs]-[A-Za-z0-9-]{10,}`),
		lazyre.New(`\bAIza[A-Za-z0-9_-]{30,}`),
		lazyre.New(`\bBSA[A-Za-z0-9_-]{20,}`),
		lazyre.New(`\bglpat-[A-Za-z0-9_-]{16,}`),
		lazyre.New(`\bnpm_[A-Za-z0-9]{30,}`),
		lazyre.New(`\bAKIA[0-9A-Z]{16}\b`),
		lazyre.New(`\bey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	}
	keyedSecretRe = lazyre.New(`(?i)(["']?(?:api[_-]?key|apikey|access[_-]?token|auth[_-]?token|token|secret|password|passwd|client[_-]?secret)["']?[` + jsSpace + `]*[:=][` + jsSpace + `]*["']?)([^` + jsSpace + `"',;}]{16,})`)
	base64BlobRe  = lazyre.New(`[A-Za-z0-9+/]{200,}={0,2}`)

	digitRe       = lazyre.New(`\d`)
	dottedIdentRe = lazyre.New(`^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)+$`)
	envNameRe     = lazyre.New(`^[A-Z][A-Z0-9_]*$`)
	literalRe     = lazyre.New(`(?i)^(null|true|false|undefined)$`)
	placeholderRe = lazyre.New(`(?i)^(your[_-]|xxx|\.{3}|<|\$\{)`)
)

func looksLikeCredentialValue(v string) bool {
	return digitRe.MatchString(v) && !dottedIdentRe.MatchString(v) && !envNameRe.MatchString(v) && !literalRe.MatchString(v) && !placeholderRe.MatchString(v)
}

// containsSecret is secretRedaction.ts containsSecret. A string with a
// character Go's (?i) folds differently from JS counts as one (Node decides).
func containsSecret(text string) bool {
	if asciiFold(text) {
		return true
	}
	segment := func(s string) bool {
		if s == "" {
			return false
		}
		for _, re := range credentialPatterns {
			if re.MatchString(s) {
				return true
			}
		}
		for _, m := range keyedSecretRe.FindAllStringSubmatch(s, -1) {
			if looksLikeCredentialValue(m[2]) {
				return true
			}
		}
		return false
	}
	last := 0
	for _, loc := range base64BlobRe.FindAllStringIndex(text, -1) {
		if segment(text[last:loc[0]]) {
			return true
		}
		last = loc[1]
	}
	return segment(text[last:])
}

// checkSecrets walks redactInPlace's path; any secret sends the result to
// Node (G256's kill switch).
func (c *resultCleaner) checkSecrets(v any) {
	if c.fallback {
		return
	}
	switch x := v.(type) {
	case string:
		if containsSecret(x) {
			c.fallback = true
		}
	case []any:
		for _, e := range x {
			c.checkSecrets(e)
		}
	case *jsjson.Object:
		if x == nil {
			return
		}
		typ, _ := x.Get("type")
		data, _ := x.Get("data")
		_, dataStr := data.(string)
		for _, k := range x.Keys() {
			if k == "image_base64" || k == "thumbBase64" || (k == "data" && typ == "image" && dataStr) {
				continue
			}
			nv, _ := x.Get(k)
			c.checkSecrets(nv)
		}
	}
}
