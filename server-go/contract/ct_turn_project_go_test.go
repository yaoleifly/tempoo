//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(turnproject): a turn in a project with a card and a run
// configuration carries the <project_card> block (Go's
// workspaces.ServeTurnProject in go mode, renderProjectContext in node mode),
// and after it the AGENTS.md files on the way to its folder.
func TestTurnProject(t *testing.T) {
	c := newClient(t)
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	tag := uniq("ct-tproject")
	outer := ctTempDir(t)
	dir := filepath.Join(outer, "app")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for in, rule := range map[string]string{outer: "Outer rule ", dir: "App rule "} {
		if err := os.WriteFile(filepath.Join(in, "AGENTS.md"), []byte(rule+tag+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := ctWorkspace(t, c, dir)
	id, name := str(w["id"]), str(w["name"])
	p := "/api/workspaces/" + esc(id)
	c.put(p+"/project-card", map[string]any{
		"brief":  "Brief " + tag,
		"focus":  "Focus " + tag,
		"resume": []any{map[string]any{"uri": "alma://thread/ct-tp-gone", "label": "Start", "note": "here"}},
	}).Want(200)
	c.put(p+"/project-config", map[string]any{
		"preferredAgents":     []any{"codex"},
		"completionTemplates": []any{map[string]any{"name": "ship", "condition": "released"}},
	}).Want(200)
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }, mockllm.Reply{Text: "done " + tag})

	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": id})["id"])
	ws := wsDial(t, "/ws/threads")
	mark := ws.mark()
	text := "hello " + tag
	ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
		"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": text}}},
	}})
	evs := turnEvents(t, ws, mark, tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}
	var body string
	for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
		for _, r := range llm.RequestsOf(k) {
			if r.Stream && strings.Contains(r.LastUserText(), text) {
				body = string(r.Body)
			}
		}
	}
	body = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `<`, "<", `>`, ">", `&`, "&").Replace(body)
	want := strings.Join([]string{
		`<project_card project="` + name + `" uri="alma://project/` + id + `">`,
		"What this project is: Brief " + tag,
		"Current focus: Focus " + tag,
		"Resume from:",
		"- Start → alma://thread/ct-tp-gone (here)",
		`Resident collaborators (delegation PREFERENCE, not a mandate): "codex". When this turn needs delegation`,
	}, "\n")
	if !strings.Contains(body, want) {
		t.Fatalf("no project card block; prompt %.6000s", body)
	}
	for _, s := range []string{
		`Saved completion templates (enable one on request, never automatically): "ship".` + "\nCard updates: the confirmed card is the user's. To suggest changes run `alma project card propose " + id + " --focus",
		"Never present a proposal as applied.\n</project_card>\n<project_instructions>\n",
		"\n\n# " + filepath.Join(outer, "AGENTS.md") + "\n\nOuter rule " + tag + "\n\n# " + filepath.Join(dir, "AGENTS.md") + "\n\nApp rule " + tag + "\n</project_instructions>",
	} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %q", s)
		}
	}
}
