package acp

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// ToolProxyServerConfig builds the MCP server entry the agent launches for
// the tool proxy, given the proxy's name, its TCP port and the token the
// server sends along with every request.
type ToolProxyServerConfig func(name string, port int, token string) *jsjson.Object

// NodeToolProxyServer is the library's getServerConfig: `node -e
// RuntimeCode` with ACP_TOOL_PROXY_PORT and ACP_TOOL_PROXY_TOKEN. node is the one the app ships
// (NodeBinary), not a bare "node" the agent may not find on its PATH: a
// Finder launch with node only under nvm failed session/new with ENOENT
// (GitHub #308).
func NodeToolProxyServer(name string, port int, token string) *jsjson.Object {
	return jsjson.Obj(
		"name", name,
		"command", NodeBinary(),
		"args", []any{"-e", RuntimeCode},
		"env", []any{
			jsjson.Obj("name", "ACP_TOOL_PROXY_PORT", "value", strconv.Itoa(port)),
			jsjson.Obj("name", "ACP_TOOL_PROXY_TOKEN", "value", token),
		},
	)
}

// NodeBinary is the node the tool proxy runs on: ALMA_NODE_BIN (the app's
// bundled node, set by the desktop launcher), else node as this server's PATH
// finds it, else "node".
func NodeBinary() string {
	if p := os.Getenv("ALMA_NODE_BIN"); p != "" && filepath.IsAbs(p) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := LookPath("node", os.Environ()); err == nil && filepath.IsAbs(p) {
		return p
	}
	return "node"
}

// ToolProxyHost is the tool proxy's host side: a TCP server on 127.0.0.1
// that the MCP runtime the agent launched connects to, answering getTools
// and callHandler with newline-delimited JSON-RPC. It serves only the
// runtime it was started for: a request without its token ends the connection.
type ToolProxyHost struct {
	name string
	// ServerConfig overrides NodeToolProxyServer.
	ServerConfig ToolProxyServerConfig

	mu     sync.Mutex
	order  []string
	tools  map[string]Tool
	ln     net.Listener
	conns  map[net.Conn]bool
	port   int
	token  string
	ctx    context.Context
	cancel context.CancelFunc
}

// NewToolProxyHost is new ToolProxyHost(name) ("acp-tool-proxy" when empty).
func NewToolProxyHost(name string) *ToolProxyHost {
	if name == "" {
		name = "acp-tool-proxy"
	}
	return &ToolProxyHost{name: name, token: rand.Text(), tools: map[string]Tool{}, conns: map[net.Conn]bool{}}
}

// RegisterTool adds or replaces a tool.
func (h *ToolProxyHost) RegisterTool(t Tool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.tools[t.Name]; !ok {
		h.order = append(h.order, t.Name)
	}
	h.tools[t.Name] = t
}

// ToolDefinitions is getToolDefinitions.
func (h *ToolProxyHost) ToolDefinitions() []any {
	h.mu.Lock()
	defer h.mu.Unlock()
	defs := []any{}
	for _, name := range h.order {
		t := h.tools[name]
		desc := t.Description
		if desc == "" {
			desc = "Tool: " + name
		}
		schema := t.InputSchema
		if schema == nil {
			schema = jsjson.Obj("type", "object", "properties", jsjson.NewObject())
		}
		defs = append(defs, jsjson.Obj("name", name, "description", desc, "inputSchema", schema))
	}
	return defs
}

// Port is the listening port (0 when stopped).
func (h *ToolProxyHost) Port() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.port
}

// Start listens (once) and returns the MCP server config for session/new.
func (h *ToolProxyHost) Start() (*jsjson.Object, error) {
	h.mu.Lock()
	if h.ln == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
		h.ln = ln
		h.port = ln.Addr().(*net.TCPAddr).Port
		h.ctx, h.cancel = context.WithCancel(context.Background())
		go h.accept(ln)
	}
	port := h.port
	h.mu.Unlock()
	return h.serverConfig(port), nil
}

func (h *ToolProxyHost) serverConfig(port int) *jsjson.Object {
	if h.ServerConfig != nil {
		return h.ServerConfig(h.name, port, h.token)
	}
	return NodeToolProxyServer(h.name, port, h.token)
}

// GetServerConfig is getServerConfig.
func (h *ToolProxyHost) GetServerConfig() *jsjson.Object { return h.serverConfig(h.Port()) }

func (h *ToolProxyHost) accept(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		if h.ln != ln {
			h.mu.Unlock()
			c.Close()
			return
		}
		h.conns[c] = true
		ctx := h.ctx
		h.mu.Unlock()
		go h.handleConnection(ctx, c)
	}
}

func (h *ToolProxyHost) handleConnection(ctx context.Context, c net.Conn) {
	defer func() {
		h.mu.Lock()
		delete(h.conns, c)
		h.mu.Unlock()
		c.Close()
	}()
	var wmu sync.Mutex
	send := func(msg *jsjson.Object) {
		b, _ := jsjson.Marshal(msg)
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = c.Write(append(b, '\n'))
	}
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		msg := parseProxyMessage(line)
		if msg == nil || subtle.ConstantTimeCompare([]byte(msg.GetString("token")), []byte(h.token)) != 1 {
			return
		}
		if !msg.Has("method") {
			continue
		}
		go func() { send(h.handleRequest(ctx, msg)) }()
	}
}

// parseProxyMessage is json-rpc.js parseMessage: nil unless JSON-RPC 2.0.
func parseProxyMessage(line string) *jsjson.Object {
	v, err := jsjson.DecodeString(strings.TrimSpace(line))
	if err != nil {
		return nil
	}
	o, _ := v.(*jsjson.Object)
	if o == nil || o.GetString("jsonrpc") != "2.0" {
		return nil
	}
	return o
}

func proxyResponse(id, result any) *jsjson.Object {
	return jsjson.Obj("jsonrpc", "2.0", "id", id, "result", result)
}

func proxyError(id any, code int, message string) *jsjson.Object {
	return jsjson.Obj("jsonrpc", "2.0", "id", id, "error", jsjson.Obj("code", code, "message", message))
}

func (h *ToolProxyHost) handleRequest(ctx context.Context, req *jsjson.Object) (resp *jsjson.Object) {
	id, _ := req.Get("id")
	defer func() {
		if p := recover(); p != nil {
			resp = proxyError(id, -32603, panicText(p))
		}
	}()
	switch method := req.GetString("method"); method {
	case "callHandler":
		params, _ := req.Get("params")
		po, _ := params.(*jsjson.Object)
		name := po.GetString("name")
		args, _ := po.Get("args")
		h.mu.Lock()
		t, ok := h.tools[name]
		h.mu.Unlock()
		if !ok {
			return proxyError(id, -32601, "Tool not found: "+name)
		}
		if t.Execute == nil {
			text := jsjson.MarshalString(jsjson.Obj("isClientTool", true, "toolName", name, "args", argOrUndefined(po)))
			return proxyResponse(id, jsjson.Obj("content", []any{jsjson.Obj("type", "text", "text", text)}, "isError", false))
		}
		result, err := t.Execute(args, ai.ToolExecutionOptions{ToolCallID: name, Messages: []ai.ModelMessage{}, Ctx: ctx})
		if err != nil {
			return proxyError(id, -32603, err.Error())
		}
		return proxyResponse(id, NormalizeCallToolResult(result))
	case "getTools":
		return proxyResponse(id, h.ToolDefinitions())
	default:
		return proxyError(id, -32601, "Unknown method: "+method)
	}
}

func argOrUndefined(po *jsjson.Object) any {
	if v, ok := po.Get("args"); ok {
		return v
	}
	return jsjson.Undefined
}

// Stop closes the server and its connections.
func (h *ToolProxyHost) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		c.Close()
	}
	h.conns = map[net.Conn]bool{}
	if h.ln != nil {
		h.ln.Close()
		h.ln = nil
	}
	if h.cancel != nil {
		h.cancel()
	}
	h.port = 0
}

// NormalizeCallToolResult is the host's CallToolResultSchema.safeParse: a
// valid MCP CallToolResult (any object whose optional fields are well
// formed; content defaults to []) is returned as parsed, anything else
// becomes {content: [{type: "text", text: <string or JSON>}]}.
func NormalizeCallToolResult(result any) any {
	if parsed, ok := parseCallToolResult(result); ok {
		return parsed
	}
	text := any(jsjson.Undefined)
	switch r := result.(type) {
	case nil:
		// JSON.stringify(undefined): no text.
	case string:
		text = r
	default:
		text = jsjson.MarshalString(r)
	}
	return jsjson.Obj("content", []any{jsjson.Obj("type", "text", "text", text)})
}

func toJS(v any) (any, bool) {
	switch v.(type) {
	case nil:
		return nil, true
	case *jsjson.Object, []any, string, float64, bool:
		return v, true
	}
	out, err := jsjson.ToValue(v)
	return out, err == nil
}

func parseCallToolResult(result any) (*jsjson.Object, bool) {
	v, ok := toJS(result)
	if !ok {
		return nil, false
	}
	o, _ := v.(*jsjson.Object)
	if o == nil {
		return nil, false
	}
	out := jsjson.NewObject()
	if m, ok := o.Get("_meta"); ok {
		mo, isObj := m.(*jsjson.Object)
		if !isObj || mo == nil {
			return nil, false
		}
		if t, has := mo.Get("io.modelcontextprotocol/related-task"); has {
			to, _ := t.(*jsjson.Object)
			if to == nil {
				return nil, false
			}
			if _, isStr := mustGet(to, "taskId").(string); !isStr {
				return nil, false
			}
		}
		out.Set("_meta", mo)
	}
	content := []any{}
	if c, ok := o.Get("content"); ok {
		arr, isArr := c.([]any)
		if !isArr {
			return nil, false
		}
		for _, b := range arr {
			blk, ok := parseContentBlock(b)
			if !ok {
				return nil, false
			}
			content = append(content, blk)
		}
	}
	out.Set("content", content)
	if sc, ok := o.Get("structuredContent"); ok {
		if so, isObj := sc.(*jsjson.Object); !isObj || so == nil {
			return nil, false
		}
		out.Set("structuredContent", sc)
	}
	if ie, ok := o.Get("isError"); ok {
		if _, isBool := ie.(bool); !isBool {
			return nil, false
		}
		out.Set("isError", ie)
	}
	for _, k := range o.Keys() {
		switch k {
		case "_meta", "content", "structuredContent", "isError":
			continue
		}
		val, _ := o.Get(k)
		out.Set(k, val)
	}
	return out, true
}

func mustGet(o *jsjson.Object, k string) any {
	v, _ := o.Get(k)
	return v
}

// shape copies the listed keys present in o, in shape order, after each
// check passes (z.object strips unknown keys).
type field struct {
	key      string
	required bool
	check    func(any) (any, bool)
}

func shape(o *jsjson.Object, fields []field) (*jsjson.Object, bool) {
	out := jsjson.NewObject()
	for _, f := range fields {
		v, ok := o.Get(f.key)
		if !ok {
			if f.required {
				return nil, false
			}
			continue
		}
		nv, valid := f.check(v)
		if !valid {
			return nil, false
		}
		out.Set(f.key, nv)
	}
	return out, true
}

func isString(v any) (any, bool) { _, ok := v.(string); return v, ok }

func literal(s string) func(any) (any, bool) {
	return func(v any) (any, bool) { return v, v == s }
}

func isRecord(v any) (any, bool) {
	o, ok := v.(*jsjson.Object)
	return v, ok && o != nil
}

func stringArray(v any) (any, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	for _, x := range arr {
		if _, ok := x.(string); !ok {
			return nil, false
		}
	}
	return v, true
}

// isBase64 is Base64Schema's atob check: the base64 alphabet, ASCII
// whitespace ignored, padding optional, length%4 != 1.
func isBase64(v any) (any, bool) {
	s, ok := v.(string)
	if !ok {
		return nil, false
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\f', '\r':
			continue
		}
		b.WriteRune(r)
	}
	t := b.String()
	if len(t)%4 == 0 && strings.HasSuffix(t, "=") {
		t = strings.TrimRight(t, "=")
		if len(b.String())-len(t) > 2 {
			return nil, false
		}
	}
	if len(t)%4 == 1 {
		return nil, false
	}
	if _, err := base64.RawStdEncoding.DecodeString(t); err != nil {
		// RawStdEncoding rejects non-zero trailing bits, atob does not.
		if _, err2 := base64.RawStdEncoding.Strict().DecodeString(t); err2 != nil && strings.ContainsFunc(t, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/')
		}) {
			return nil, false
		}
	}
	return v, true
}

func annotations(v any) (any, bool) {
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return nil, false
	}
	return shape(o, []field{
		{"audience", false, func(a any) (any, bool) {
			arr, ok := a.([]any)
			if !ok {
				return nil, false
			}
			for _, x := range arr {
				if x != "user" && x != "assistant" {
					return nil, false
				}
			}
			return a, true
		}},
		{"priority", false, func(p any) (any, bool) {
			f, ok := p.(float64)
			return p, ok && f >= 0 && f <= 1
		}},
		{"lastModified", false, func(t any) (any, bool) {
			s, ok := t.(string)
			if !ok {
				return nil, false
			}
			_, err := time.Parse(time.RFC3339Nano, s)
			return t, err == nil
		}},
	})
}

func icons(v any) (any, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := []any{}
	for _, x := range arr {
		o, ok := x.(*jsjson.Object)
		if !ok || o == nil {
			return nil, false
		}
		ic, ok := shape(o, []field{{"src", true, isString}, {"mimeType", false, isString}, {"sizes", false, stringArray}})
		if !ok {
			return nil, false
		}
		out = append(out, ic)
	}
	return out, true
}

func resourceContents(v any) (any, bool) {
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return nil, false
	}
	base := []field{{"uri", true, isString}, {"mimeType", false, isString}, {"_meta", false, isRecord}}
	if r, ok := shape(o, append(base, field{"text", true, isString})); ok {
		return r, true
	}
	return shape(o, append(base, field{"blob", true, isBase64}))
}

// parseContentBlock is ContentBlockSchema (text | image | audio |
// resource_link | resource), the first that fits.
func parseContentBlock(v any) (*jsjson.Object, bool) {
	o, ok := v.(*jsjson.Object)
	if !ok || o == nil {
		return nil, false
	}
	tail := []field{{"annotations", false, annotations}, {"_meta", false, isRecord}}
	candidates := [][]field{
		append([]field{{"type", true, literal("text")}, {"text", true, isString}}, tail...),
		append([]field{{"type", true, literal("image")}, {"data", true, isBase64}, {"mimeType", true, isString}}, tail...),
		append([]field{{"type", true, literal("audio")}, {"data", true, isBase64}, {"mimeType", true, isString}}, tail...),
		{
			{"name", true, isString}, {"title", false, isString}, {"icons", false, icons}, {"uri", true, isString},
			{"description", false, isString}, {"mimeType", false, isString}, {"annotations", false, annotations},
			{"_meta", false, isRecord}, {"type", true, literal("resource_link")},
		},
		append([]field{{"type", true, literal("resource")}, {"resource", true, resourceContents}}, tail...),
	}
	for _, fields := range candidates {
		if out, ok := shape(o, fields); ok {
			return out, true
		}
	}
	return nil, false
}

// RunToolProxyRuntime is a Go port of RuntimeCode, the MCP stdio server the
// agent launches: it fetches the tool list from the host at port (none when
// port is 0), then answers initialize, tools/list and tools/call on
// stdin/stdout, forwarding calls to the host. It returns when stdin ends.
func RunToolProxyRuntime(ctx context.Context, port int, token string, stdin io.Reader, stdout, stderr io.Writer) error {
	const mcpVersion = "2024-11-05"
	var (
		wmu     sync.Mutex
		hmu     sync.Mutex
		pending = map[string]chan rpcResult{}
		rid     int
		host    net.Conn
		tools   []any
	)
	write := func(m *jsjson.Object) {
		b, _ := jsjson.Marshal(m)
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = stdout.Write(append(b, '\n'))
	}
	send := func(id any, hasID bool, result any, rerr *jsjson.Object) {
		m := jsjson.Obj("jsonrpc", "2.0")
		if hasID {
			m.Set("id", id)
		}
		if rerr != nil {
			m.Set("error", rerr)
		} else {
			m.Set("result", result)
		}
		write(m)
	}
	hostReq := func(method string, params any) (any, error) {
		hmu.Lock()
		rid++
		id := "r-" + strconv.Itoa(rid)
		ch := make(chan rpcResult, 1)
		pending[id] = ch
		hmu.Unlock()
		m := jsjson.Obj("jsonrpc", "2.0", "id", id, "method", method, "params", jsjson.Undefined, "token", token)
		if params != nil {
			m.Set("params", params)
		} else {
			m.Delete("params")
		}
		b, _ := jsjson.Marshal(m)
		if host != nil {
			_, _ = host.Write(append(b, '\n'))
		}
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case r := <-ch:
			return r.result, r.err
		case <-timer.C:
			hmu.Lock()
			delete(pending, id)
			hmu.Unlock()
			return nil, errors.New("timeout")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if port != 0 {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return err
		}
		host = c
		defer c.Close()
		go func() {
			br := bufio.NewReader(c)
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimSpace(line) == "" {
					continue
				}
				v, derr := jsjson.DecodeString(strings.TrimSpace(line))
				r, _ := v.(*jsjson.Object)
				if derr != nil || r == nil {
					continue
				}
				id, _ := r.Get("id")
				key, _ := id.(string)
				hmu.Lock()
				ch := pending[key]
				delete(pending, key)
				hmu.Unlock()
				if ch == nil {
					continue
				}
				if e, ok := r.Get("error"); ok && e != nil {
					eo, _ := e.(*jsjson.Object)
					ch <- rpcResult{err: errors.New(eo.GetString("message"))}
				} else {
					res, _ := r.Get("result")
					ch <- rpcResult{result: res}
				}
			}
		}()
		res, err := hostReq("getTools", nil)
		if err != nil {
			fmt.Fprintf(stderr, "Failed to get tools: %s\n", err.Error())
		} else if arr, ok := res.([]any); ok {
			tools = arr
		}
	}
	findTool := func(name string) *jsjson.Object {
		for _, t := range tools {
			if o, ok := t.(*jsjson.Object); ok && o.GetString("name") == name {
				return o
			}
		}
		return nil
	}
	handle := func(line string) {
		v, err := jsjson.DecodeString(line)
		m, _ := v.(*jsjson.Object)
		if err != nil || m == nil || m.GetString("jsonrpc") != "2.0" {
			return
		}
		id, hasID := m.Get("id")
		switch m.GetString("method") {
		case "initialize":
			send(id, hasID, jsjson.Obj("protocolVersion", mcpVersion, "capabilities", jsjson.Obj("tools", jsjson.NewObject()), "serverInfo", jsjson.Obj("name", "proxy", "version", "1.0")), nil)
		case "notifications/initialized":
		case "tools/list":
			list := []any{}
			for _, t := range tools {
				o, _ := t.(*jsjson.Object)
				list = append(list, jsjson.Obj("name", mustGet(o, "name"), "description", undefinedIfAbsent(o, "description"), "inputSchema", undefinedIfAbsent(o, "inputSchema")))
			}
			send(id, hasID, jsjson.Obj("tools", list), nil)
		case "tools/call":
			p, _ := mustGet(m, "params").(*jsjson.Object)
			name := p.GetString("name")
			if findTool(name) == nil {
				send(id, hasID, nil, jsjson.Obj("code", -32601, "message", "Not found"))
				return
			}
			args, ok := p.Get("arguments")
			if !ok || !jsTruthy(args) {
				args = jsjson.NewObject()
			}
			r, err := hostReq("callHandler", jsjson.Obj("name", name, "args", args))
			if err != nil {
				send(id, hasID, jsjson.Obj("content", []any{jsjson.Obj("type", "text", "text", "Error: "+err.Error())}, "isError", true), nil)
				return
			}
			send(id, hasID, r, nil)
		default:
			send(id, hasID, nil, jsjson.Obj("code", -32601, "message", "Unknown"))
		}
	}
	br := bufio.NewReader(stdin)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			handle(line)
		}()
	}
}

func undefinedIfAbsent(o *jsjson.Object, k string) any {
	if v, ok := o.Get(k); ok {
		return v
	}
	return jsjson.Undefined
}

func jsTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	}
	return !jsjson.IsUndefined(v)
}
