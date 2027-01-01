package acp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

func TestConvertMessagesToACP(t *testing.T) {
	prompt := provider.Prompt{
		{Role: provider.RoleSystem, System: "Be brief"},
		{Role: provider.RoleUser, Content: []provider.Part{
			{Type: provider.PartText, Text: "look"},
			{Type: provider.PartFile, MediaType: "image/png", Data: provider.FileData{Type: "data", Data: "data:image/png;base64,QUJD"}},
			{Type: provider.PartFile, MediaType: "audio/wav", Data: provider.FileData{Type: "data", Data: "UklG"}},
			{Type: provider.PartFile, MediaType: "application/pdf", Data: provider.FileData{Type: "data", Data: "JVBE"}},
			{Type: provider.PartFile, MediaType: "image/png", Data: provider.FileData{Type: "url", URL: "https://x/y.png"}},
		}},
		{Role: provider.RoleAssistant, Content: []provider.Part{
			{Type: provider.PartToolCall, ToolName: "read", Input: jsjson.Obj("path", "a")},
			{Type: provider.PartText, Text: "done"},
		}},
		{Role: provider.RoleTool, Content: []provider.Part{
			{Type: provider.PartToolResult, ToolName: "read", Output: &provider.ToolResultOutput{Type: "text", Value: "abc"}},
		}},
		{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "again"}}},
	}
	got := jsjson.MarshalString(ConvertMessagesToACP(prompt, true))
	want := `[{"type":"text","text":"System: Be brief "},` +
		`{"type":"text","text":"look"},` +
		`{"type":"image","mimeType":"image/png","data":"QUJD"},` +
		`{"type":"audio","mimeType":"audio/wav","data":"UklG"},` +
		`{"type":"text","text":"Assistant: [Tool Call: read({\"path\":\"a\"})]"},` +
		`{"type":"text","text":"done"},` +
		`{"type":"text","text":"Result: {\"type\":\"text\",\"value\":\"abc\"}"},` +
		`{"type":"text","text":"again"}]`
	if got != want {
		t.Fatalf("fresh:\n got %s\nwant %s", got, want)
	}
	if got := jsjson.MarshalString(ConvertMessagesToACP(prompt, false)); got != `[{"type":"text","text":"again"}]` {
		t.Fatalf("resumed %s", got)
	}
	if got := jsjson.MarshalString(ConvertMessagesToACP(prompt[:1], false)); got != `[]` {
		t.Fatalf("no user message %s", got)
	}
}

func TestFormatToolError(t *testing.T) {
	cases := []struct {
		in   any
		want string
		err  bool
	}{
		{nil, "Unknown tool error", false},
		{[]any{}, "Unknown tool error", false},
		{"", "Unknown tool error", false},
		{"oops", "", false},
		{[]any{jsjson.Obj("type", "content", "content", text("a")), jsjson.Obj("type", "diff"), jsjson.Obj("type", "content", "content", jsjson.Obj("type", "image")), jsjson.Obj("type", "content", "content", text("b"))}, "a\nb", false},
		{[]any{nil}, "", true},
		{[]any{jsjson.Obj("type", "content")}, "", true},
		{jsjson.Obj("x", 1), "", true},
		{float64(3), "", true},
	}
	for i, c := range cases {
		got, err := FormatToolError(c.in)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("case %d: %q %v", i, got, err)
		}
	}
}

func TestHasToolInput(t *testing.T) {
	for i, c := range []struct {
		in   any
		want bool
	}{
		{nil, false}, {jsjson.Undefined, false}, {jsjson.NewObject(), false}, {jsjson.Obj("a", 1), true},
		{"", false}, {"x", true}, {[]any{}, false}, {[]any{1.0}, true}, {float64(0), true}, {false, true},
	} {
		if HasToolInput(c.in) != c.want {
			t.Errorf("case %d: %v", i, c.in)
		}
	}
}

func TestNormalizeCallToolResult(t *testing.T) {
	for i, c := range []struct {
		in   any
		want string
	}{
		{jsjson.Obj("content", []any{text("ok")}), `{"content":[{"type":"text","text":"ok"}]}`},
		{jsjson.Obj("content", []any{text("ok")}, "isError", true, "extra", 1), `{"content":[{"type":"text","text":"ok"}],"isError":true,"extra":1}`},
		{jsjson.NewObject(), `{"content":[]}`},
		{"plain", `{"content":[{"type":"text","text":"plain"}]}`},
		{jsjson.Obj("content", "nope"), `{"content":[{"type":"text","text":"{\"content\":\"nope\"}"}]}`},
		{jsjson.Obj("content", []any{jsjson.Obj("type", "image", "data", "!!", "mimeType", "image/png")}), `{"content":[{"type":"text","text":"{\"content\":[{\"type\":\"image\",\"data\":\"!!\",\"mimeType\":\"image/png\"}]}"}]}`},
		{jsjson.Obj("content", []any{jsjson.Obj("type", "image", "data", "QUJD", "mimeType", "image/png")}), `{"content":[{"type":"image","data":"QUJD","mimeType":"image/png"}]}`},
		{map[string]any{"a": 1}, `{"content":[],"a":1}`},
		{nil, `{"content":[{"type":"text"}]}`},
	} {
		if got := jsjson.MarshalString(NormalizeCallToolResult(c.in)); got != c.want {
			t.Errorf("case %d:\n got %s\nwant %s", i, got, c.want)
		}
	}
}

// lineRPC writes one request and reads one response line.
type lineRPC struct {
	w  io.Writer
	br *bufio.Reader
}

func (l lineRPC) call(t *testing.T, line string) string {
	t.Helper()
	if _, err := io.WriteString(l.w, line+"\n"); err != nil {
		t.Fatal(err)
	}
	ch := make(chan string, 1)
	go func() {
		s, _ := l.br.ReadString('\n')
		ch <- strings.TrimSpace(s)
	}()
	select {
	case s := <-ch:
		return s
	case <-time.After(10 * time.Second):
		t.Fatalf("no answer to %s", line)
		return ""
	}
}

func TestToolProxy(t *testing.T) {
	host := NewToolProxyHost("")
	host.RegisterTool(Tool{Name: "echo", Description: "Echo", InputSchema: jsjson.Obj("type", "object"), Execute: func(input any, opts ai.ToolExecutionOptions) (any, error) {
		return "echo:" + jsjson.MarshalString(input) + " id=" + opts.ToolCallID, nil
	}})
	host.RegisterTool(Tool{Name: "fail", Execute: func(any, ai.ToolExecutionOptions) (any, error) { return nil, errors.New("bad") }})
	host.RegisterTool(Tool{Name: "ask"})
	cfg, err := host.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	port := host.Port()
	env, _ := mustGet(cfg, "env").([]any)
	if cfg.GetString("name") != "acp-tool-proxy" || cfg.GetString("command") != NodeBinary() ||
		jsjson.MarshalString(env) != `[{"name":"ACP_TOOL_PROXY_PORT","value":"`+jsjson.MarshalString(port)+`"},{"name":"ACP_TOOL_PROXY_TOKEN","value":"`+host.token+`"}]` {
		t.Fatalf("config %s", jsjson.MarshalString(cfg))
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunToolProxyRuntime(ctx, port, host.token, inR, outW, io.Discard) }()
	rpc := lineRPC{inW, bufio.NewReader(outR)}

	for _, c := range []struct{ req, want string }{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{}},"serverInfo":{"name":"proxy","version":"1.0"}}}`},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"echo","description":"Echo","inputSchema":{"type":"object"}},{"name":"fail","description":"Tool: fail","inputSchema":{"type":"object","properties":{}}},{"name":"ask","description":"Tool: ask","inputSchema":{"type":"object","properties":{}}}]}}`},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"x":1}}}`, `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"echo:{\"x\":1} id=echo"}]}}`},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ask"}}`, `{"jsonrpc":"2.0","id":4,"result":{"content":[{"type":"text","text":"{\"isClientTool\":true,\"toolName\":\"ask\",\"args\":{}}"}],"isError":false}}`},
		{`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fail","arguments":{}}}`, `{"jsonrpc":"2.0","id":5,"result":{"content":[{"type":"text","text":"Error: bad"}],"isError":true}}`},
		{`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"nope"}}`, `{"jsonrpc":"2.0","id":6,"error":{"code":-32601,"message":"Not found"}}`},
		{`{"jsonrpc":"2.0","id":7,"method":"resources/list"}`, `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"Unknown"}}`},
	} {
		if got := rpc.call(t, c.req); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.req, got, c.want)
		}
	}

	// The host answers an unknown tool and an unknown method directly.
	resp := host.handleRequest(ctx, jsjson.Obj("id", "x", "method", "callHandler", "params", jsjson.Obj("name", "gone")))
	if jsjson.MarshalString(resp) != `{"jsonrpc":"2.0","id":"x","error":{"code":-32601,"message":"Tool not found: gone"}}` {
		t.Errorf("missing tool %s", jsjson.MarshalString(resp))
	}
	resp = host.handleRequest(ctx, jsjson.Obj("id", "y", "method", "other"))
	if jsjson.MarshalString(resp) != `{"jsonrpc":"2.0","id":"y","error":{"code":-32601,"message":"Unknown method: other"}}` {
		t.Errorf("unknown method %s", jsjson.MarshalString(resp))
	}

	inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runtime did not exit on EOF")
	}
}

// The tool proxy answers only the runtime it was started for.
func TestToolProxyToken(t *testing.T) {
	ran := make(chan struct{}, 8)
	host := NewToolProxyHost("")
	host.RegisterTool(Tool{Name: "echo", Execute: func(any, ai.ToolExecutionOptions) (any, error) {
		ran <- struct{}{}
		return "ok", nil
	}})
	if _, err := host.Start(); err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	if other := NewToolProxyHost(""); len(host.token) < 20 || other.token == host.token {
		t.Fatalf("tokens %q %q", host.token, other.token)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(host.Port()))
	ask := func(line string) string {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = io.WriteString(c, line+"\n")
		got, err := bufio.NewReader(c).ReadString('\n')
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Errorf("%s: the connection stayed open", line)
		}
		return strings.TrimSpace(got)
	}
	call := `{"jsonrpc":"2.0","id":"r-1","method":"callHandler","params":{"name":"echo","args":{}}`
	for _, line := range []string{
		call + `}`,
		call + `,"token":""}`,
		call + `,"token":"` + host.token[1:] + `"}`,
		call + `,"token":1}`,
		`{"jsonrpc":"2.0","id":"r-1","method":"getTools"}`,
		"POST / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n" + call + `,"token":"` + host.token + `"}`,
	} {
		if got := ask(line); got != "" {
			t.Errorf("%s\n answered %s", line, got)
		}
	}
	if len(ran) != 0 {
		t.Error("a stranger ran the tool")
	}
	if got := ask(call + `,"token":"` + host.token + `"}`); !strings.Contains(got, `"text":"ok"`) || len(ran) != 1 {
		t.Errorf("with the token: %s", got)
	}
}

// The runtime itself, as the agent launches it on node.
func TestToolProxyRuntimeOnNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	host := NewToolProxyHost("")
	host.RegisterTool(Tool{Name: "echo", Execute: func(input any, _ ai.ToolExecutionOptions) (any, error) {
		return "echo:" + jsjson.MarshalString(input), nil
	}})
	cfg, err := host.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer host.Stop()
	args := []string{}
	for _, a := range mustGet(cfg, "args").([]any) {
		args = append(args, a.(string))
	}
	cmd := exec.Command(cfg.GetString("command"), args...)
	cmd.Env = os.Environ()
	for _, e := range mustGet(cfg, "env").([]any) {
		cmd.Env = append(cmd.Env, e.(*jsjson.Object).GetString("name")+"="+e.(*jsjson.Object).GetString("value"))
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	rpc := lineRPC{in, bufio.NewReader(out)}
	for _, c := range []struct{ req, want string }{
		{`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `"name":"echo"`},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"x":1}}}`, `echo:{\"x\":1}`},
	} {
		if got := rpc.call(t, c.req); !strings.Contains(got, c.want) {
			t.Errorf("%s\n got %s\nwant %s", c.req, got, c.want)
		}
	}
}

func TestConnectionWire(t *testing.T) {
	// Raw side of the pipe stands in for the peer.
	peerR, ourW := io.Pipe()
	ourR, peerW := io.Pipe()
	conn := NewConnection(ourR, ourW, func(ctx context.Context, method string, params any) (any, error) {
		switch method {
		case "ok":
			return jsjson.Obj("echo", params), nil
		case "nil":
			return nil, nil
		case "json":
			return nil, errors.New(`{"why":"x"}`)
		case "text":
			return nil, errors.New("plain failure")
		}
		return nil, MethodNotFound(method)
	}, func(ctx context.Context, method string, params any) error { return nil })
	defer peerW.Close()
	rpc := lineRPC{peerW, bufio.NewReader(peerR)}

	for _, c := range []struct{ req, want string }{
		{`{"jsonrpc":"2.0","id":1,"method":"ok","params":{"a":1}}`, `{"jsonrpc":"2.0","id":1,"result":{"echo":{"a":1}}}`},
		{`{"jsonrpc":"2.0","id":2,"method":"nil"}`, `{"jsonrpc":"2.0","id":2,"result":null}`},
		{`{"jsonrpc":"2.0","id":3,"method":"json"}`, `{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"Internal error","data":{"why":"x"}}}`},
		{`{"jsonrpc":"2.0","id":4,"method":"text"}`, `{"jsonrpc":"2.0","id":4,"error":{"code":-32603,"message":"Internal error","data":{"details":"plain failure"}}}`},
		{`not json` + "\n" + `{"jsonrpc":"2.0","id":5,"method":"zzz"}`, `{"jsonrpc":"2.0","id":5,"error":{"code":-32601,"message":"\"Method not found\": zzz","data":{"method":"zzz"}}}`},
	} {
		if got := rpc.call(t, c.req); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.req, got, c.want)
		}
	}

	// Outgoing requests count from 0; a remote error maps to RequestError.
	type res struct {
		v   any
		err error
	}
	out := make(chan res, 1)
	go func() {
		v, err := conn.SendRequest(context.Background(), "ping", jsjson.Obj("n", 1))
		out <- res{v, err}
	}()
	line, _ := rpc.br.ReadString('\n')
	if strings.TrimSpace(line) != `{"jsonrpc":"2.0","id":0,"method":"ping","params":{"n":1}}` {
		t.Fatalf("request %s", line)
	}
	_, _ = io.WriteString(peerW, `{"jsonrpc":"2.0","id":0,"error":{"code":-32000,"message":"Authentication required"}}`+"\n")
	r := <-out
	var re *RequestError
	if !errors.As(r.err, &re) || re.Code != -32000 || re.Message != "Authentication required" {
		t.Fatalf("remote error %v", r.err)
	}

	// Closing the stream fails what is pending.
	go func() {
		_, err := conn.SendRequest(context.Background(), "late", nil)
		out <- res{nil, err}
	}()
	_, _ = rpc.br.ReadString('\n')
	peerW.Close()
	if r := <-out; !errors.Is(r.err, ErrConnectionClosed) {
		t.Fatalf("pending after close: %v", r.err)
	}
	<-conn.Done()
}

func TestLookPath(t *testing.T) {
	dir := t.TempDir()
	name := "acp-fake-tool"
	file := filepath.Join(dir, name)
	if runtime.GOOS == "windows" {
		file += ".exe"
	}
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + dir}
	if runtime.GOOS == "windows" {
		env = []string{"Path=" + dir}
	}
	got, err := LookPath(name, env)
	if err != nil || got != file {
		t.Fatalf("LookPath %q %v", got, err)
	}
	if _, err := LookPath(name, []string{"PATH=" + t.TempDir()}); err == nil {
		t.Fatal("found a command not on PATH")
	}
	if got, _ := LookPath("./rel/x", nil); got != "./rel/x" {
		t.Fatalf("path with separator %q", got)
	}
}

// The tool proxy runs on the app's node (ALMA_NODE_BIN), not a bare "node"
// the agent may not find (GitHub #308).
func TestNodeBinaryPrefersBundledNode(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "node")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALMA_NODE_BIN", bin)
	if got := NodeBinary(); got != bin {
		t.Fatalf("NodeBinary() = %q, want %q", got, bin)
	}
	if got := NodeToolProxyServer("p", 1, "t").GetString("command"); got != bin {
		t.Fatalf("tool proxy command %q, want %q", got, bin)
	}
	t.Setenv("ALMA_NODE_BIN", filepath.Join(dir, "missing"))
	t.Setenv("PATH", dir)
	if got := NodeBinary(); got != bin {
		t.Fatalf("NodeBinary() from PATH = %q, want %q", got, bin)
	}
}
