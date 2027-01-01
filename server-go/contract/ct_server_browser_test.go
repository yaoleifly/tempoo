//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtServerBrowser: a server with no desktop app connected drives a
// Chromium of its own: `alma iab`'s routes work, a turn's Browser tools too,
// and one chat's page is not another's. Go mode; it needs a browser on the
// machine:
//
//	ALMA_SERVER_BROWSER=1 CT_RUN=TestCtServerBrowser sh scripts/contract.sh go
func TestCtServerBrowser(t *testing.T) {
	if os.Getenv("ALMA_SERVER_BROWSER") != "1" {
		t.Skip("needs ALMA_SERVER_BROWSER=1 on the server, and a browser")
	}
	c := newClient(t)
	iabNoHost(t, c)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		who := "nobody"
		if k, err := r.Cookie("who"); err == nil {
			who = k.Value
		}
		fmt.Fprintf(w, `<!doctype html><title>Shop</title><main><h1>Shop</h1><p>Signed in: %s</p>
<form action="/in"><input id="name" name="name"><button id="go">Sign in</button></form></main>`, who)
	})
	mux.HandleFunc("/in", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "who", Value: r.URL.Query().Get("name"), Path: "/"})
		http.Redirect(w, r, "/", http.StatusFound)
	})
	site := httptest.NewServer(mux)
	t.Cleanup(func() { site.CloseClientConnections(); site.Close() })

	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	wsID, _ := iabWorkspaceThread(t, c)
	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": wsID})["id"])
	ws := wsDial(t, "/ws/threads")

	steps := []mockllm.ToolCall{
		{ID: "call_sb_open", Name: "BrowserOpen", Args: `{"url":"` + site.URL + `"}`},
		{ID: "call_sb_type", Name: "BrowserType", Args: `{"selector":"#name","text":"ann"}`},
		{ID: "call_sb_click", Name: "BrowserClick", Args: `{"selector":"#go"}`},
		{ID: "call_sb_missing", Name: "BrowserClick", Args: `{"selector":"#nowhere"}`},
		{ID: "call_sb_read", Name: "BrowserRead", Args: `{}`},
	}
	mine := func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), "ct-sb") }
	var load []mockllm.ToolCall
	for _, s := range steps {
		if s.ID != "call_sb_missing" {
			load = append(load, mockllm.ToolCall{ID: "call_sbl_" + s.Name, Name: s.Name, Args: `{}`})
		}
	}
	// One step a request, as a model does it: the page has to answer first.
	prev := load[len(load)-1].ID
	llm.Once(func(r *mockllm.Request) bool { return mine(r) && !r.HasToolResult("call_sbl_BrowserRead") }, mockllm.Reply{ToolCalls: load})
	for _, s := range steps {
		before, id := prev, s.ID
		llm.Once(func(r *mockllm.Request) bool { return mine(r) && r.HasToolResult(before) && !r.HasToolResult(id) }, mockllm.Reply{ToolCalls: []mockllm.ToolCall{s}})
		prev = id
	}
	llm.On(func(r *mockllm.Request) bool { return mine(r) && r.HasToolResult("call_sb_read") }, mockllm.Reply{Text: "ct-sb done"})
	turnEvents(t, ws, generate(t, ws, tid, model, "ct-sb go"), tid)

	parts := map[string]string{}
	for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
		ps, _ := dig(m, "message", "parts").([]any)
		for _, p := range ps {
			if id := str(dig(p, "toolCallId")); strings.HasPrefix(id, "call_sb_") {
				b, _ := json.Marshal(dig(p, "output"))
				parts[id] = string(b) + str(dig(p, "errorText"))
				t.Logf("%s => %s", id, parts[id])
			}
		}
	}
	for id, want := range map[string]string{
		"call_sb_open":    `"title":"Shop"`,
		"call_sb_type":    `"success":true`,
		"call_sb_click":   `"success":true`,
		"call_sb_missing": `"success":false`,
		"call_sb_read":    "Signed in: ann",
	} {
		if !strings.Contains(parts[id], want) {
			t.Errorf("%s: %s, want %s", id, parts[id], want)
		}
	}

	// `alma iab` from the same chat finds the page the turn left open.
	post := func(op string, body map[string]any) map[string]any {
		t.Helper()
		return c.post("/api/iab/"+op, body).Want(200).Obj()
	}
	if got := post("eval", map[string]any{"code": "document.body.innerText", "thread": tid}); !strings.Contains(str(got["value"]), "Signed in: ann") {
		t.Errorf("the turn's page: %v", got)
	}
	// A page of another project; the sign-in is kept, as in any browser.
	other, _ := iabWorkspaceThread(t, c)
	if got := post("navigate", map[string]any{"url": site.URL + "/other", "workspace": other}); !strings.HasSuffix(str(got["url"]), "/other") {
		t.Errorf("navigate: %v", got)
	}
	if got := post("eval", map[string]any{"code": "location.pathname + document.body.innerText", "workspace": other}); !strings.HasPrefix(str(got["value"]), "/other") || !strings.Contains(str(got["value"]), "Signed in: ann") {
		t.Errorf("the other page: %v", got)
	}
	if got := post("eval", map[string]any{"code": "location.pathname", "workspace": wsID}); got["value"] != "/" {
		t.Errorf("the first page moved: %v", got)
	}

	// The app connects: its own browser answers from then on.
	h := iabHost(t, c, nil, 0)
	h.setReply(func(op string, _ map[string]any) (any, any, bool) {
		return 200, map[string]any{"success": true, "value": "the app"}, true
	})
	eventually(t, 5*time.Second, "the app's browser", func() bool {
		return c.post("/api/iab/eval", map[string]any{"code": "1", "workspace": wsID}).Obj()["value"] == "the app"
	})
}
