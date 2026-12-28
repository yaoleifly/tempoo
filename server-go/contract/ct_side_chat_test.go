//go:build contract

package contract

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtSideChats: a side chat as the phones and the desktop make one, in the
// order they do: beside a chat (a branch marked with side) and beside an
// agent's session on another computer (a thread with sideChat). The record
// comes back in the list of its parent, the switch keeps the rest of the
// metadata, and a turn has only the tools its frame names.
func TestCtSideChats(t *testing.T) {
	if os.Getenv("ALMA_CT_SERVER") != "go" {
		t.Skip("GET /api/side-chats is the Go server's")
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := wsDial(t, "/ws/threads")
	ask := func(tid, text string, limits map[string]any) {
		t.Helper()
		data := map[string]any{"threadId": tid, "model": model, "tools": []string{"__auto__"}, "enabledMCPServerIds": []string{},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": text}}}}
		for k, v := range limits {
			data[k] = v
		}
		mark := ws.mark()
		ws.send(map[string]any{"type": "generate_response", "data": data})
		if evs := turnEvents(t, ws, mark, tid); indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%q did not complete; types %v", text, evTypes(evs))
		}
	}
	request := func(text string) *mockllm.Request {
		t.Helper()
		reqs := llm.RequestsOf(mockllm.KindChat)
		for i := range reqs {
			if reqs[i].Stream && strings.Contains(reqs[i].LastUserText(), text) {
				return &reqs[i]
			}
		}
		t.Fatalf("no request for %q (%d requests)", text, len(reqs))
		return nil
	}
	path := func(tid string) []any {
		t.Helper()
		p, _ := dig(c.get("/api/threads/"+esc(tid)).Want(200).Obj(), "metadata", "activePath").([]any)
		return p
	}
	beside := func(parent string) map[string]any {
		t.Helper()
		rows := c.get("/api/side-chats?parent=" + esc(parent)).Want(200).Arr()
		if len(rows) != 1 {
			t.Fatalf("side chats of %s: %v, want one", parent, rows)
		}
		return rows[0].(map[string]any)
	}

	c.get("/api/side-chats").Want(400)
	src := str(ctThread(t, c, map[string]any{"model": model})["id"])
	if rows := c.get("/api/side-chats?parent=" + esc(src)).Want(200).Arr(); len(rows) != 0 {
		t.Fatalf("a chat with none has %v", rows)
	}
	ask(src, "ct-side the main question", nil)
	main := path(src)

	// Beside a chat.
	side := str(c.post("/api/threads/"+esc(src)+"/branch", map[string]any{
		"targetMessageId": main[len(main)-1], "title": "ct side", "side": map[string]any{"run": false},
	}).Want(201).Obj()["id"])
	t.Cleanup(func() { c.del("/api/threads/" + esc(side)) })
	row := beside(src)
	if row["id"] != side || row["title"] != "ct side" || row["parent"] != src || row["base"] != float64(len(main)) || row["run"] != false || row["isGenerating"] != false {
		t.Fatalf("the row: %v", row)
	}
	if got := len(path(side)); got != len(main) {
		t.Fatalf("the side chat holds %d messages, its base says %d", got, len(main))
	}
	ask(side, "ct-side what is that", map[string]any{"readOnly": true, "tools": []string{"Read", "Grep", "Glob"}})
	for _, n := range request("ct-side what is that").ToolNames() {
		if slices.Contains([]string{"Bash", "Write", "Edit"}, n) {
			t.Errorf("a side chat that may not run commands was given %s", n)
		}
	}
	if got := path(src); len(got) != len(main) {
		t.Errorf("the main chat has %d messages after a side question, want %d", len(got), len(main))
	}
	c.put("/api/threads/"+esc(side), map[string]any{"skipUpdatedAt": true,
		"metadata": map[string]any{"side": map[string]any{"parent": src, "base": len(main), "run": true}}}).Want(200)
	if row := beside(src); row["run"] != true {
		t.Errorf("the switch did not stay: %v", row)
	}
	if got := len(path(side)); got != len(main)+2 {
		t.Errorf("the switch lost the path: %d messages, want %d", got, len(main)+2)
	}

	// Beside an agent's session whose files are on another computer.
	session := uniq("ct-session")
	parent := "agent:ct-host:" + session
	agent := str(ctThread(t, c, map[string]any{"model": model, "noProject": true, "side": map[string]any{"run": false},
		"sideChat": map[string]any{"host": "ct-host", "pane": "p1", "session": session, "agent": "Claude", "away": true}})["id"])
	row = beside(parent)
	if row["id"] != agent || row["parent"] != parent || row["base"] != float64(0) || row["run"] != false {
		t.Errorf("the agent's row: %v", row)
	}
	if dig(row, "sideChat", "away") != true || dig(row, "sideChat", "pane") != "p1" {
		t.Errorf("the session of the row: %v", row["sideChat"])
	}
	for _, v := range c.get("/api/threads").Want(200).Arr() {
		if dig(v, "id") == agent {
			t.Error("an agent's side chat is among the user's chats")
		}
	}
	ask(agent, "ct-side how far is it", map[string]any{"noTools": true, "tools": []string{}, "ephemeralContext": "ct-side-session: it renames the tabs"})
	req := request("ct-side how far is it")
	if names := req.ToolNames(); len(names) != 0 {
		t.Errorf("a session on another computer: the turn has tools %v", names)
	}
	if !strings.Contains(string(req.Body), "ct-side-session: it renames the tabs") {
		t.Error("the question went without the session")
	}
}
