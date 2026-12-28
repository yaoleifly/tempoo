//go:build contract

package contract

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// The memories writes the Go server serves (B9): exact bodies and key
// order, the metadata defaults and merge, re-embedding on PUT, archive
// restore, and the 500s when the embedding call fails.

var ctMemStamp = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z"`)

// ctMemRaw is a memory body with its id and timestamps masked.
func ctMemRaw(body []byte, id string) string {
	s := strings.ReplaceAll(string(body), `"`+id+`"`, `"ID"`)
	return ctMemStamp.ReplaceAllString(s, `"T"`)
}

// ctArchivedID is the id of the archive item holding content.
func ctArchivedID(archive map[string]any, content string) string {
	items, _ := archive["items"].([]any)
	for _, it := range items {
		if dig(it, "content") == content {
			return str(dig(it, "id"))
		}
	}
	return ""
}

func TestMemoriesWritesExact(t *testing.T) {
	c := newClient(t)
	llm, _ := ctMemoryEmbedder(t, c)
	th := str(ctThread(t, c, nil)["id"])
	content := uniq("ct exact")

	// route: POST /api/memories
	// The defaults come first, the caller's keys spread over them (integer
	// keys first, as in any JS object).
	r := c.post("/api/memories", json.RawMessage(`{"content":" `+content+` ","threadId":"`+th+`","messageId":"m-1","metadata":{"tags":["a"],"importance":0,"source":"chat","1":"x"}}`)).Want(201)
	id := str(r.Obj()["id"])
	t.Cleanup(func() { c.del("/api/memories/" + esc(id)) })
	want := `{"id":"ID","content":"` + content + `","metadata":{"1":"x","source":"chat","tags":["a"],"importance":0,"accessCount":0},"threadId":"` + th + `","messageId":"m-1","userId":null,"createdAt":"T","updatedAt":"T"}`
	if got := ctMemRaw(r.Body, id); got != want {
		t.Fatalf("created:\n got %s\nwant %s", got, want)
	}
	if got := ctMemRaw(c.get("/api/memories/"+esc(id)).Want(200).Body, id); got != want {
		t.Fatalf("read back:\n got %s\nwant %s", got, want)
	}

	// route: PUT /api/memories/:id
	// Blank content keeps the old text, which is embedded again; metadata
	// merges over the stored one.
	mark := len(llm.RequestsOf(mockllm.KindEmbeddings))
	r = c.put("/api/memories/"+esc(id), json.RawMessage(`{"content":"   ","metadata":{"importance":0.25,"extra":null}}`)).Want(200)
	want = `{"id":"ID","content":"` + content + `","metadata":{"1":"x","source":"chat","tags":["a"],"importance":0.25,"accessCount":0,"extra":null},"threadId":"` + th + `","messageId":"m-1","userId":null,"createdAt":"T","updatedAt":"T"}`
	if got := ctMemRaw(r.Body, id); got != want {
		t.Fatalf("updated:\n got %s\nwant %s", got, want)
	}
	if n := len(llm.RequestsOf(mockllm.KindEmbeddings)) - mark; n != 1 {
		t.Fatalf("PUT without new content made %d embedding requests, want 1", n)
	}
	r = c.put("/api/memories/"+esc(id), json.RawMessage(`{}`)).Want(200)
	if got := ctMemRaw(r.Body, id); got != want {
		t.Fatalf("empty PUT:\n got %s\nwant %s", got, want)
	}

	// route: DELETE /api/memories
	if got := string(c.del("/api/memories?threadId=" + uniq("ct-none")).Want(200).Body); got != `{"deleted":0}` {
		t.Fatalf("DELETE by an unknown thread = %s", got)
	}
	if got := string(c.del("/api/memories?threadId=" + esc(th)).Want(200).Body); got != `{"deleted":1}` {
		t.Fatalf("DELETE by thread = %s", got)
	}

	// route: DELETE /api/memories/:id
	r = c.del("/api/memories/" + esc(id)).Want(404)
	if got := string(r.Body); got != `{"error":"Memory not found"}` {
		t.Fatalf("DELETE gone = %s", got)
	}
}

func TestMemoriesRestoreExact(t *testing.T) {
	c := newClient(t)
	ctMemoryEmbedder(t, c)
	ctPatchSettingsUndo(t, c, map[string]any{"memory": map[string]any{"sleep": map[string]any{
		"llmEnabled": false, "similarityMergeThreshold": 1.5, "llmMergeLow": 1.5,
	}}})
	dup := uniq("ct restore duplicate")
	body := json.RawMessage(`{"content":"` + dup + `","messageId":"m-2","metadata":{"importance":0.7,"tags":["k"]}}`)
	for range 2 {
		id := str(c.post("/api/memories", body).Want(201).Obj()["id"])
		t.Cleanup(func() { c.del("/api/memories/" + esc(id)) })
	}
	run := c.post("/api/memories/sleep/run", map[string]any{}).Want(200).Obj()
	ar := c.get("/api/memories/archive?runId=" + esc(str(dig(run, "run", "id")))).Want(200).Obj()
	aid := ctArchivedID(ar, dup)
	if aid == "" {
		t.Fatalf("nothing archived: %v", ar)
	}

	// route: POST /api/memories/archive/:id/restore
	r := c.post("/api/memories/archive/"+esc(aid)+"/restore", map[string]any{}).Want(200)
	mid := str(dig(r.Obj(), "memory", "id"))
	t.Cleanup(func() { c.del("/api/memories/" + esc(mid)) })
	want := `{"success":true,"memory":{"id":"ID","content":"` + dup + `","metadata":{"source":"manual","tags":["k"],"importance":0.7,"accessCount":0,"restoredAt":"T"},"threadId":null,"messageId":"m-2","userId":null,"createdAt":"T","updatedAt":"T"},"mergedTarget":null}`
	if got := ctMemRaw(r.Body, mid); got != want {
		t.Fatalf("restore:\n got %s\nwant %s", got, want)
	}
	r = c.post("/api/memories/archive/"+esc(aid)+"/restore", map[string]any{}).Want(404)
	if got := string(r.Body); got != `{"error":"Archive entry not found"}` {
		t.Fatalf("second restore = %s", got)
	}
}

func TestMemoriesWriteEmbeddingFailures(t *testing.T) {
	c := newClient(t)
	ctMemoryEmbedder(t, c)
	ctPatchSettingsUndo(t, c, map[string]any{"memory": map[string]any{"sleep": map[string]any{
		"llmEnabled": false, "similarityMergeThreshold": 1.5, "llmMergeLow": 1.5,
	}}})
	dup := uniq("ct failing duplicate")
	var ids []string
	for range 2 {
		id := str(ctMemory(t, c, map[string]any{"content": dup})["id"])
		ids = append(ids, id)
	}
	run := c.post("/api/memories/sleep/run", map[string]any{}).Want(200).Obj()
	ar := c.get("/api/memories/archive?runId=" + esc(str(dig(run, "run", "id")))).Want(200).Obj()
	aid := ctArchivedID(ar, dup)
	live := ids[0]
	if c.get("/api/memories/"+esc(live)).Status != 200 {
		live = ids[1]
	}

	dead := uniq("ct-custom-dead")
	c.post("/api/providers", map[string]any{
		"id": dead, "name": "CT dead", "type": "custom", "apiKey": "ct-key", "apiFormat": "openai-chat",
		"baseURL": ctLoopbackURL(ctClosedPort(t)) + "/v1", "enabled": true, "models": []string{"mock-dead"},
	}).Want(201)
	t.Cleanup(func() { c.del("/api/providers/" + esc(dead)) })
	ctPatchSettingsUndo(t, c, map[string]any{
		"memory":  map[string]any{"embeddingModel": dead + ":mock-dead"},
		"network": map[string]any{"retryAttempts": 0.0},
	})

	// route: PUT /api/memories/:id
	r := c.put("/api/memories/"+esc(live), map[string]any{"content": "changed"}).Want(500)
	if e := str(r.Obj()["error"]); !strings.HasPrefix(e, "Failed to update memory: ") || len(r.Obj()) != 1 {
		t.Fatalf("PUT with a dead embedder = %s", r.Body)
	}
	if c.get("/api/memories/" + esc(live)).Want(200).Obj()["content"] != dup {
		t.Fatalf("a failed PUT changed the memory")
	}

	// route: POST /api/memories/archive/:id/restore
	if aid != "" {
		r = c.post("/api/memories/archive/"+esc(aid)+"/restore", map[string]any{}).Want(500)
		if e := str(r.Obj()["error"]); !strings.HasPrefix(e, "Failed to restore: ") || len(r.Obj()) != 1 {
			t.Fatalf("restore with a dead embedder = %s", r.Body)
		}
	}
}
