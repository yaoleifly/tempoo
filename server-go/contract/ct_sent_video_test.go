//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestSentVideoDoesNotStopTools: an agent sent a long video earlier in the
// chat. A tool that runs in Node still runs, twice, and the model is told
// where the video is instead of being sent 53 MB of base64 (postmortem 604;
// Node takes requests of 50 MB at most).
func TestSentVideoDoesNotStopTools(t *testing.T) {
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		t.Skip("ALMA_CT_DATA unset: gallery_cache is unknown")
	}
	c := newClient(t)
	id := ctPluginID("ct-video")
	tool := "plugin--" + id + "--echo"
	ctInstallPlugin(t, c, id, map[string]any{"type": "tool", "permissions": []any{"tools:register"}},
		`export async function activate(context) {
  const d = context.tools.register('echo', { description: 'Echo the text',
    parameters: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    execute: async (p) => ({ echoed: p.text }) });
  return { dispose() { d.dispose(); } };
}
`)
	// An upload says where this server's files are.
	at := str(mcRaw(t, "POST", "/api/attachments/image", "image/png", mcPNG, nil).Want(200).Obj()["url"])
	at = at[:strings.LastIndex(at, "/")+1]
	cache := filepath.Join(data, "gallery_cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(cache, uniq("ct-video")+".mp4")
	if err := os.WriteFile(video, make([]byte, 40<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(video) })

	llm := ctLLM(t)
	model := b6Provider(t, c, "moonshot", llm.URL+"/v1", "mock-ct-video", nil)
	tid, tag := uniq("ct-video-thread"), uniq("ct-video-turn")
	msgs := []any{
		mcMsg(tid+"-u1", "", "user", mcText("make the video")),
		mcMsg(tid+"-a1", tid+"-u1", "assistant", mcText("Here it is."), map[string]any{
			"type": "file", "mediaType": "video/mp4", "filename": "render.mp4", "url": at + filepath.Base(video)}),
	}
	mcImportThread(t, c, map[string]any{"id": tid, "model": model, "messages": msgs})
	c.get("/api/threads/" + esc(tid)).Want(200)

	ask := func(id string) {
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag) && !r.HasToolResult(id)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: id, Name: tool, Args: `{"text":"probe ` + id + `"}`}}})
	}
	ask("call_v1")
	ask("call_v2")
	llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult("call_v2") }, mockllm.Reply{Text: "video done"})

	ws := wsDial(t, "/ws/threads")
	mark := ws.mark()
	ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid, "model": model, "tools": []any{tool},
		"userMessage": map[string]any{"role": "user", "parts": []any{mcText(tag)}},
	}})
	evs := turnEvents(t, ws, mark, tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}

	var last *mockllm.Request
	reqs := llm.RequestsOf(mockllm.KindChat)
	for i := range reqs {
		if reqs[i].Stream && reqs[i].HasToolResult("call_v2") {
			last = &reqs[i]
		}
	}
	if last == nil {
		t.Fatalf("no request with both tool results (%d requests)", len(reqs))
	}
	results := map[string]any{}
	b7ToolResults(last.JSON, results)
	for _, id := range []string{"call_v1", "call_v2"} {
		if got := string(mustJSON(results[id])); !strings.Contains(got, "probe "+id) || !strings.Contains(got, "echoed") {
			t.Errorf("%s = %.300s", id, got)
		}
	}
	sent := string(mustJSON(last.JSON))
	if len(sent) > 2<<20 {
		t.Errorf("the model was sent %d bytes", len(sent))
	}
	if !strings.Contains(sent, `[File sent to the user: \"render.mp4\" (video/mp4, 40.0 MB). A copy is at: `) {
		t.Errorf("the model isn't told of the video")
	}
}
