//go:build contract

package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// Every tool switched off is a plain chat: no tools in the request and a
// short system prompt that names none, so a small local model answers as it
// does on its own (X: @SatoshiSilk). turnprep.PlainChat / plainChat.ts.
func TestCtPlainChat(t *testing.T) {
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := wsDial(t, "/ws/threads")

	ask := func(tid, text string, extra map[string]any) (tools int, system string) {
		t.Helper()
		n := len(llm.Requests())
		d := map[string]any{"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": text}}}}
		for k, v := range extra {
			d[k] = v
		}
		mark := ws.mark()
		ws.send(map[string]any{"type": "generate_response", "data": d})
		turnEvents(t, ws, mark, tid)
		// The turn's own request is the streamed one with the text in it.
		for _, r := range llm.Requests()[n:] {
			var b struct {
				Stream   bool
				Tools    []any
				Messages []struct {
					Role    string
					Content any
				}
			}
			if json.Unmarshal([]byte(r.Body), &b) != nil || !b.Stream || !strings.Contains(string(r.Body), text) {
				continue
			}
			for _, m := range b.Messages {
				if s, ok := m.Content.(string); ok && m.Role == "system" {
					system += s
				}
			}
			return len(b.Tools), system
		}
		t.Fatalf("no request for %q", text)
		return 0, ""
	}
	plain := func(what string, tools int, system string) {
		t.Helper()
		if tools != 0 {
			t.Errorf("%s: %d tools sent, want none", what, tools)
		}
		if len(system) == 0 || len(system) > 8000 {
			t.Errorf("%s: the system prompt is %d bytes", what, len(system))
		}
		if !strings.Contains(system, "TOOLS OFF") {
			t.Errorf("%s: the prompt does not say the tools are off", what)
		}
		for _, w := range []string{"Bash", "alma cron", "<notification_protocol>", "Skill tool"} {
			if strings.Contains(system, w) {
				t.Errorf("%s: the prompt speaks of %q", what, w)
			}
		}
	}

	off := map[string]any{"tools": []string{}}
	tid := str(ctThread(t, c, nil)["id"])
	tools, system := ask(tid, uniq("plain-hello"), off)
	plain("tools off", tools, system)

	// Tools on again: the whole prompt and the tools are back.
	call := uniq("plain-tool")
	llm.Once(mockllm.MatchUserText(call), mockllm.Reply{ToolCalls: []mockllm.ToolCall{
		{ID: uniq("call"), Name: "Bash", Args: `{"command":"echo plain-ok","description":"contract test"}`}}})
	tools, system = ask(tid, call, map[string]any{"tools": []string{"__auto__"}})
	if tools == 0 || strings.Contains(system, "TOOLS OFF") {
		t.Errorf("tools on: %d tools, a plain prompt = %v", tools, strings.Contains(system, "TOOLS OFF"))
	}

	// Off after a tool ran in the chat: still none.
	tools, system = ask(tid, uniq("plain-after"), off)
	plain("tools off after a tool call", tools, system)
}
