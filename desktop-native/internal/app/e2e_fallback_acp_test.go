//go:build e2e

package app

// An agent (ACP) as a backup model, and one that fails handing over (X:
// @0x0000001b), against a real Go server and an agent process that speaks
// ACP on stdio.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// fallbackACPAgent is the agent: what it does is in the file it is given,
// read again at every request, and each prompt goes to that file + ".log".
const fallbackACPAgent = `
const fs = require('fs');
const file = process.argv[2];
const mode = () => fs.readFileSync(file, 'utf8').trim();
const out = (m) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\n');
if (mode() === 'exit') { console.error('fake agent: cannot run here'); process.exit(3); }
let buf = '', n = 0;
process.stdin.on('end', () => process.exit(0));
process.stdin.on('data', (d) => {
  buf += d;
  for (let i; (i = buf.indexOf('\n')) >= 0; ) {
    const line = buf.slice(0, i); buf = buf.slice(i + 1);
    if (!line.trim()) continue;
    const { id, method, params } = JSON.parse(line);
    if (id === undefined || !method) continue;
    const ok = (result) => out({ id, result });
    const fail = (code, message, details) => out({ id, error: { code, message, data: details && { details } } });
    if (method === 'initialize') ok({ protocolVersion: 1, agentCapabilities: {}, authMethods: [] });
    else if (method === 'session/new') mode() === 'auth' ? fail(-32000, 'Authentication required') : ok({ sessionId: 's' + process.pid + '-' + ++n });
    else if (method === 'session/prompt') {
      fs.appendFileSync(file + '.log', JSON.stringify(params.prompt) + '\n');
      const say = (text) => out({ method: 'session/update', params: { sessionId: params.sessionId, update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
      switch (mode()) {
        case 'internal': fail(-32603, 'Internal error', 'the agent fell over'); break;
        case 'limit': say('Half a reply'); fail(-32603, 'Internal error', "You've hit your session limit · resets 3pm"); break;
        case 'crash': process.exit(4); break;
        default: say('Answered by the agent.'); ok({ stopReason: 'end_turn' });
      }
    } else ok({});
  }
});
`

func TestE2EFallbackACP(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	if os.Getenv("E2E_SERVER") != "go" {
		t.Skip("E2E_SERVER=go only")
	}
	if resp, err := http.Get(base + "/api/plugins"); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), "br-sample") {
			t.Skip("the sample plugins send every turn to Node: run it without testdata/plugins")
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node to run the agent")
	}
	dir := t.TempDir()
	script, state := filepath.Join(dir, "agent.cjs"), filepath.Join(dir, "mode")
	mode := func(m string) {
		t.Helper()
		if err := os.WriteFile(state, []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mode("ok")
	if err := os.WriteFile(script, []byte(fallbackACPAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	calls := map[string]int{}
	var lastBody string
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Stream {
			mu.Lock()
			calls[req.Model]++
			lastBody = string(raw)
			mu.Unlock()
		}
		if req.Model == "fba-main" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
			return
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"fba-next","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"fba-next","choices":[{"index":0,"delta":{"role":"assistant","content":"Answered by the backup."},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"fba-next","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`+"\n\ndata: [DONE]\n\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	for _, p := range []map[string]any{
		{"id": "fba", "name": "Fba", "type": "custom", "apiKey": "x", "baseURL": srv.URL + "/v1",
			"enabled": true, "models": []string{"fba-main", "fba-next"}, "apiFormat": "openai-chat"},
		{"id": "fbagent", "name": "Fake agent", "type": "acp", "enabled": true, "models": []string{"agent-one"},
			"acpCommand": node, "acpArgs": []string{script, state}},
		{"id": "fbgone", "name": "Gone agent", "type": "acp", "enabled": true, "models": []string{"agent-gone"},
			"acpCommand": filepath.Join(dir, "no-such-agent")},
	} {
		body, _ := json.Marshal(p)
		resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			t.Fatalf("%s: %d %s", p["id"], resp.StatusCode, b)
		}
	}
	c := api.NewClient(base)
	set := func(model string, backups ...string) {
		t.Helper()
		if err := c.UpdateSettings(ctx, map[string]any{
			"chat":       map[string]any{"defaultModel": model, "fallbackModels": backups, "showTokenUsage": true},
			"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	set("fba:fba-main", "fbagent:agent-one")
	defer set("fba:fba-main")

	e := &y2Env{t: t, base: base, p: &pump{ch: make(chan func(), 4096)}}
	e.a = New()
	e.a.post = e.p.post
	e.tt = ui.NewTester(e.a.View, 1280, 800)
	e.tt.SetScale(2)
	e.a.Connect(base)
	defer e.a.Close()
	e.until("connect", 20*time.Second, func() bool {
		return e.a.connected && e.a.threadsReady && len(e.a.models) > 0 && e.a.defaultModel == "fba:fba-main"
	})

	shown := func(s string) (n int) {
		for _, x := range e.tt.Texts() {
			if strings.Contains(x, s) {
				n++
			}
		}
		return n
	}
	// ask sends text and waits for the n-th reply that says answer.
	ask := func(text, answer string, n int) error {
		t.Helper()
		mu.Lock()
		clear(calls)
		mu.Unlock()
		start := time.Now()
		e.a.send(text)
		var failed string
		e.until("answer to "+text, 2*time.Minute, func() bool {
			if ts := e.a.states[e.a.current]; ts != nil && ts.lastError != "" {
				failed = ts.lastError
				return true
			}
			return shown(answer) >= n && !e.a.generating[e.a.current]
		})
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%s: %v, calls %v, error %q", text, time.Since(start).Round(time.Millisecond), calls, failed)
		if failed != "" {
			return fmt.Errorf("%s: %s", text, failed)
		}
		return nil
	}
	fresh := func(model string) {
		t.Helper()
		e.a.newChat()
		e.until("model "+model, 20*time.Second, func() bool { return e.a.defaultModel == model })
		e.settle()
	}

	// A model whose key is refused, on to the agent; and again in the same
	// conversation, which keeps its own model and tries it first.
	if err := ask("Agent, please answer", "Answered by the agent.", 1); err != nil {
		t.Error(err)
	} else if err := ask("And once more", "Answered by the agent.", 2); err != nil {
		t.Error(err)
	}
	e.settle()
	e.both("fallback-acp-answered")
	if th, err := c.Thread(ctx, e.a.current); err != nil || th.Model != "fba:fba-main" {
		t.Errorf("the agent took over the conversation: %+v %v", th, err)
	}
	mu.Lock()
	if calls["fba-main"] != 1 {
		t.Errorf("the conversation's own model was not tried first: %v", calls)
	}
	mu.Unlock()
	log, _ := os.ReadFile(state + ".log")
	if !strings.Contains(string(log), "Agent, please answer") || !strings.Contains(string(log), "And once more") {
		t.Errorf("the agent was asked: %s", log)
	}

	// An agent that fails, on to a model.
	set("fbagent:agent-one", "fba:fba-next")
	for _, m := range []string{"auth", "internal", "limit", "crash", "exit"} {
		mode(m)
		fresh("fbagent:agent-one")
		if err := ask("The agent fails: "+m, "Answered by the backup.", 1); err != nil {
			t.Error(err)
			continue
		}
		if n := shown("Half a reply"); n != 0 {
			t.Errorf("%s: the agent's half reply is still there", m)
		}
		mu.Lock()
		if !strings.Contains(lastBody, "The agent fails: "+m) {
			t.Errorf("%s: the backup was asked %.400s", m, lastBody)
		}
		hasTools := strings.Contains(lastBody, `"tools"`)
		mu.Unlock()
		if !hasTools {
			t.Errorf("%s: the backup got no tools", m)
		}
	}
	set("fbgone:agent-gone", "fba:fba-next")
	fresh("fbgone:agent-gone")
	if err := ask("The agent is not installed", "Answered by the backup.", 1); err != nil {
		t.Error(err)
	}

	// The next message goes to the agent again, which works now.
	mode("ok")
	set("fbagent:agent-one", "fba:fba-next")
	fresh("fbagent:agent-one")
	if err := ask("The agent works", "Answered by the agent.", 1); err != nil {
		t.Error(err)
	}
	mu.Lock()
	if len(calls) != 0 {
		t.Errorf("a working agent, and a model was called: %v", calls)
	}
	mu.Unlock()

	// It runs out, the backup answers, and it comes back: the agent, whose
	// session is kept, is told what was said meanwhile.
	mode("limit")
	if err := ask("Remember the word marmalade", "Answered by the backup.", 1); err != nil {
		t.Error(err)
	}
	mode("ok")
	if err := ask("Which word was it", "Answered by the agent.", 2); err != nil {
		t.Error(err)
	}
	log, _ = os.ReadFile(state + ".log")
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	last := lines[len(lines)-1]
	for _, s := range []string{"Remember the word marmalade", "Answered by the backup.", "Which word was it"} {
		if !strings.Contains(last, s) {
			t.Errorf("the agent came back without %q: %.1500s", s, last)
		}
	}
	t.Logf("the agent came back to: %.1500s", last)
}
