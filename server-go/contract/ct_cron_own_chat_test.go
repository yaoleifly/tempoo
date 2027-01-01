//go:build contract

package contract

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// "One chat for all runs" in the desktop's task dialog makes a chat with
// nothing but a title and a main-mode job on it: each run posts there, and
// the next one reads what the last one said (X: @Yan021631454338).
func TestCtCronOwnChat(t *testing.T) {
	c := newClient(t)
	cronReady(t, c)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	marker := uniq("cron-own")
	llm.On(mockllm.MatchUserText(marker), mockllm.Reply{Text: "digest of " + marker})
	name := uniq("ct own chat")
	conv := str(c.post("/api/threads", map[string]any{"title": name}).Want(201).Obj()["id"])
	t.Cleanup(func() { c.del("/api/threads/" + esc(conv)) })
	j := ctCronJob(t, c, map[string]any{
		"name": name, "scheduleType": "every", "schedule": "1h", "executionMode": "main",
		"payload": map[string]any{"agentTurn": "write " + marker, "threadId": conv, "model": model},
	})
	id := esc(str(j["id"]))
	texts := func() []string {
		var out []string
		for _, m := range c.get("/api/threads/" + esc(conv) + "/messages").Want(200).Arr() {
			out = append(out, assistantText(m))
		}
		return out
	}
	for n := 1; n <= 2; n++ {
		c.post("/api/cron/jobs/"+id+"/run", map[string]any{}).Want(200)
		eventually(t, 60*time.Second, "the run's result in the chat", func() bool { return len(texts()) == n })
	}
	if got := texts(); got[0] != "digest of "+marker || got[1] != got[0] {
		t.Fatalf("the chat after two runs: %q", got)
	}
	// The second run is told where the conversation so far is saved.
	file := ""
	for _, r := range llm.Requests() {
		if b := string(r.Body); strings.Contains(b, "write "+marker) {
			if m := g10bSnap.FindString(b); m != "" {
				file = m
			}
		}
	}
	saved, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(saved), "digest of "+marker) {
		t.Fatalf("the second run cannot read the first one's result: %q %v", file, err)
	}
}
