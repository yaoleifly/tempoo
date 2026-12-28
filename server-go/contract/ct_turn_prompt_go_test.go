//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(turnprompt): the head of the system prompt and the dynamic
// context reach the turn's request (Go's turnprompt.Bridge in go mode,
// assembleBasePrompt over Node's own facts in node mode).
func TestTurnBasePrompt(t *testing.T) {
	c := newClient(t)
	ctSandboxHome(t, c)
	tag := uniq("ct-prompt")
	dir := t.TempDir()
	for _, d := range []string{"outputs", "work", "tmp"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w := ctWorkspace(t, c, dir)
	ctPatchSettingsUndo(t, c, map[string]any{"chat": map[string]any{"infographicEnabled": true}})

	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }, mockllm.Reply{Text: "done " + tag})
	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": w["id"]})["id"])

	ws := wsDial(t, "/ws/threads")
	mark := ws.mark()
	before := time.Now()
	ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
		"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": "hi " + tag}}},
	}})
	evs := turnEvents(t, ws, mark, tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}
	var body string
	for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
		reqs := llm.RequestsOf(k)
		for i := range reqs {
			if reqs[i].Stream && strings.Contains(reqs[i].LastUserText(), tag) {
				body = string(reqs[i].Body)
			}
		}
	}
	unq := strings.NewReplacer(`\n`, "\n", `\"`, `"`, `<`, "<", `>`, ">", `&`, "&").Replace(body)
	for _, want := range []string{
		"You are Alma — not an assistant",
		"WORKING DIRECTORY - Your working directory for this conversation is: " + dir + ".",
		"OUTPUTS CONVENTION",
		"SKILLS FIRST",
		"<notification_protocol>",
		"⚠️ SETUP NEEDED",
		"INFOGRAPHIC VISUALIZATION",
		"LIVE CODING MUSIC",
		"READ-ONLY AUTHORITY",
		"<reminder>Authoritative Local DateTime: " + before.Format("2006-01-02"),
		"EMOTION SYSTEM",
	} {
		if !strings.Contains(unq, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if t.Failed() {
		t.Logf("request: %.6000s", unq)
	}
}

// go-bridge(turnguide): today's time-clue references and the Artifacts-mode
// guidance reach the turn's request (Go's turnprompt.Guide in go mode,
// buildTurnGuide's own reading in node mode).
func TestTurnGuide(t *testing.T) {
	c := newClient(t)
	ctSandboxHome(t, c)
	tag := uniq("ct-guide")
	dir := t.TempDir()
	w := ctWorkspace(t, c, dir)
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }, mockllm.Reply{Text: "done " + tag})
	ws := wsDial(t, "/ws/threads")

	today := time.Now().Format("2006-01-02")
	tid := refThread(t, c, ws, model, tag+": let's review the launch plan on "+today+" at 15:00.", map[string]any{"workspaceId": w["id"], "enableArtifacts": true})
	if th := c.get("/api/threads/" + esc(tid)).Want(200).Obj(); th["enableArtifacts"] != true {
		c.put("/api/threads/"+esc(tid), map[string]any{"enableArtifacts": true}).Want(200)
	}
	span := time.Now().Add(-24*time.Hour).Format("2006-01-02") + ".." + time.Now().Add(48*time.Hour).Format("2006-01-02") + "~UTC"
	eventually(t, 15*time.Second, "the message's time clues", func() bool {
		cl, _ := c.get("/api/refs/time-clues?rangeId=" + esc(span)).Want(200).Obj()["clues"].([]any)
		return len(cl) > 0
	})

	turnEvents(t, ws, generate(t, ws, tid, model, "again "+tag), tid)
	var body string
	for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
		for _, r := range llm.RequestsOf(k) {
			if r.Stream && strings.Contains(r.LastUserText(), "again "+tag) {
				body = string(r.Body)
			}
		}
	}
	plain := strings.NewReplacer(`\n`, "\n", `\"`, `"`, `<`, "<", `>`, ">", `&`, "&")
	unq := plain.Replace(body)
	for _, want := range []string{
		"TODAY'S TIME-CLUE REFERENCES (temporary, not this user's current message): [",
		"More candidates: resolve date " + today + " in ",
		"## Artifacts Mode - Workspace-Based Development",
		// The artifact workspace enabling artifacts gives the thread.
		"**Workspace Path:** `/",
	} {
		if !strings.Contains(unq, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if t.Failed() {
		t.Logf("request: %.3000s", unq)
	}

	// The clues are said again only once they changed (postmortem 613): over the
	// whole conversation the third turn sends, no two blocks are the same.
	turnEvents(t, ws, generate(t, ws, tid, model, "third "+tag), tid)
	body = ""
	for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
		for _, r := range llm.RequestsOf(k) {
			if r.Stream && strings.Contains(r.LastUserText(), "third "+tag) {
				body = string(r.Body)
			}
		}
	}
	unq = plain.Replace(body)
	seen := map[string]bool{}
	for _, part := range strings.Split(unq, "<time_clues>\n")[1:] {
		block, _, _ := strings.Cut(part, "\n</time_clues>")
		if seen[block] {
			t.Errorf("the conversation says the same clues twice: %.600s", block)
		}
		seen[block] = true
	}
	if n := strings.Count(unq, "TODAY'S TIME-CLUE REFERENCES (temporary"); n == 0 || n != len(seen) {
		t.Errorf("the clues are in the third request %d times, in %d different blocks", n, len(seen))
	}
}
