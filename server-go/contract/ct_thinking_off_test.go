//go:build contract

package contract

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// Thinking set to Off reaches the gateway as Off for a model that thinks
// unless told not to (X: @wonderfulvvorld): leaving the field out made
// DeepSeek think at high effort on every step.
func TestCtThinkingOff(t *testing.T) {
	c := newClient(t)
	for _, tc := range []struct {
		name, typ, format, model string
		kind                     mockllm.Kind
		body                     string // what the request must hold
		refuse                   bool
		unmarked                 bool // the gateway doesn't say that the model thinks
	}{
		{"openai", "openai", "", "deepseek-v4.1-flash", mockllm.KindResponses, `"reasoning":{"effort":"none"}`, false, false},
		{"custom chat", "custom", "openai-chat", "deepseek-v4.1-flash", mockllm.KindChat, `"thinking":{"type":"disabled"}`, false, false},
		{"custom chat qwen", "custom", "openai-chat", "qwen3.8-plus", mockllm.KindChat, `"enable_thinking":false`, false, false},
		{"custom responses", "custom", "openai-responses", "glm-5.2", mockllm.KindResponses, `"reasoning":{"effort":"none"}`, false, false},
		{"refused", "custom", "openai-chat", "deepseek-v4.1-flash", mockllm.KindChat, `"thinking":{"type":"disabled"}`, true, false},
		{"openai unmarked", "openai", "", "deepseek-v4.1-flash", mockllm.KindResponses, `"reasoning":{"effort":"none"}`, false, true},
		{"custom chat unmarked", "custom", "openai-chat", "deepseek-v4.1-flash", mockllm.KindChat, `"thinking":{"type":"disabled"}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			llm := ctLLM(t)
			id := uniq("ct-off")
			body := map[string]any{
				"id": id, "name": "CT gateway", "type": tc.typ, "apiKey": "ct-key", "baseURL": llm.URL + "/v1",
				"enabled": true, "models": []string{tc.model},
			}
			if tc.format != "" {
				body["apiFormat"] = tc.format
			}
			c.post("/api/providers", body).Want(201)
			t.Cleanup(func() { c.del("/api/providers/" + esc(id)) })
			if !tc.unmarked {
				entry := map[string]any{"id": tc.model, "capabilityOverrides": map[string]any{"functionCalling": true, "reasoning": true}}
				c.put("/api/providers/"+esc(id)+"/models", map[string]any{"models": []string{tc.model}, "availableModels": []any{entry}}).Want(200)
			}

			tag := uniq("ct-think-off")
			said := func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }
			if tc.refuse {
				llm.Once(func(r *mockllm.Request) bool { return said(r) && strings.Contains(string(r.Body), tc.body) },
					mockllm.Reply{Status: http.StatusBadRequest, ErrorMessage: "This model only supports thinking mode."})
			}
			llm.On(said, mockllm.Reply{Text: "done"})
			tid := str(ctThread(t, c, map[string]any{"model": id + ":" + tc.model, "reasoningEffort": "off"})["id"])
			ws := wsDial(t, "/ws/threads")
			evs := turnEvents(t, ws, generate(t, ws, tid, id+":"+tc.model, tag), tid)
			if indexOf(evs, 0, isType("generation_completed")) < 0 {
				t.Fatalf("turn did not complete; types %v", evTypes(evs))
			}
			var sent []string
			for _, r := range llm.RequestsOf(tc.kind) {
				if said(&r) {
					sent = append(sent, string(r.Body))
				}
			}
			want := 1
			if tc.refuse {
				want = 2
			}
			if len(sent) != want || !strings.Contains(sent[0], tc.body) {
				t.Fatalf("%d requests, want %d with %s; first: %.600s", len(sent), want, tc.body, strings.Join(sent[:min(1, len(sent))], ""))
			}
			if tc.refuse && strings.Contains(sent[1], `"thinking"`) {
				t.Fatalf("the second request still switches thinking off")
			}
		})
	}
}
