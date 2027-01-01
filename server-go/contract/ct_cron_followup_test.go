//go:build contract

package contract

import (
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// A routine's run stays out of the chat list until the person writes in it
// themselves, by a send or by steering the turn at work; then it is listed
// (metadata.cronFollowUp) and its own conversation is untouched. Both modes.
func TestCtCronFollowUpListed(t *testing.T) {
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	home := str(ctThread(t, c, map[string]any{"title": "ct-fu home"})["id"])
	run := func() string {
		id := str(ctThread(t, c, map[string]any{"title": "ct-fu run", "model": model})["id"])
		c.put("/api/threads/"+esc(id), map[string]any{"metadata": map[string]any{"isCron": true, "cronFor": home}, "skipUpdatedAt": true}).Want(200)
		return id
	}
	listed := func(id string) (map[string]any, bool) {
		list, _ := c.get("/api/threads").Want(200).JSON().([]any)
		for _, v := range list {
			if m, _ := v.(map[string]any); str(m["id"]) == id {
				meta, _ := m["metadata"].(map[string]any)
				return meta, true
			}
		}
		return nil, false
	}
	want := func(id string, on bool, when string) {
		t.Helper()
		meta, ok := listed(id)
		if ok != on {
			t.Fatalf("%s: listed %v, want %v", when, ok, on)
		}
		if on && (meta["cronFollowUp"] != true || meta["cronFor"] != home || meta["isCron"] != true) {
			t.Fatalf("%s: metadata %v", when, meta)
		}
	}
	ws := wsDial(t, "/ws/threads")
	llm.On(tfStream("ct-fu"), mockllm.Reply{Text: "ct-fu a slow answer that streams for a while", ChunkSize: 2, Delay: 60 * time.Millisecond})
	send := func(id, text, source string) int {
		d := map[string]any{"threadId": id, "model": model, "userMessage": tfUser(text), "enabledMCPServerIds": []any{}}
		if source != "" {
			d["source"] = source
		}
		return tfSend(ws, "generate_response", d)
	}

	a := run()
	want(a, false, "a fresh run")
	turnEvents(t, ws, send(a, "ct-fu its own prompt", "cron"), a)
	tfIdle(t, c, a)
	want(a, false, "after the routine's own prompt")
	turnEvents(t, ws, send(a, "ct-fu what about tomorrow?", ""), a)
	tfIdle(t, c, a)
	want(a, true, "after a message by hand")

	b := run()
	mark := send(b, "ct-fu its own prompt", "cron")
	ws.waitFor(mark, 20*time.Second, "the reply under way", func(m map[string]any) bool {
		return m["type"] == "message_added" && dig(m, "data", "threadId") == b && dig(m, "data", "message", "role") == "assistant"
	})
	want(b, false, "while the run works")
	smark := send(b, "ct-fu and the weekend?", "")
	ws.waitFor(smark, 10*time.Second, "steering row", func(m map[string]any) bool {
		return m["type"] == "message_added" && dig(m, "data", "threadId") == b && dig(m, "data", "metadata", "steering") == true
	})
	turnEvents(t, ws, mark, b)
	tfIdle(t, c, b)
	want(b, true, "after steering by hand")

	c.put("/api/threads/"+esc(b), map[string]any{"metadata": map[string]any{"archived": true}}).Want(200)
	if meta, _ := listed(b); meta["archived"] != true || meta["cronFollowUp"] != true {
		t.Fatalf("archived by hand: %v", meta)
	}
	if meta, ok := listed(home); !ok || meta["cronFollowUp"] != nil {
		t.Fatalf("the conversation it belongs to: %v %v", ok, meta)
	}
}
