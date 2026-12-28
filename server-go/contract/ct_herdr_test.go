//go:build contract

package contract

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// herdr (the coding-agent multiplexer) is not running in the sandbox: no
// socket at ~/.config/herdr/herdr.sock. These tests pin the offline and
// validation contracts and the state the server keeps itself (mutes, the
// Live Activity token, uploads). Nothing here starts an agent.

var herdrErrShape = obj{"error": obj{"code": "string", "message": "string"}}

func herdrErr(t *testing.T, what string, r *ctResp, code string) {
	t.Helper()
	m := r.Obj()
	assertShape(t, what, m, herdrErrShape)
	if dig(m, "error", "code") != code {
		t.Fatalf("%s: error code %v, want %s", what, dig(m, "error", "code"), code)
	}
}

// herdrRaw sends a raw body (the upload route takes bytes, not JSON).
func herdrRaw(t *testing.T, method, path, contentType string, body []byte) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, ctBase+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func herdrJSON(t *testing.T, body string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not JSON: %q", body)
	}
	return v
}

func TestCtHerdrInfoOffline(t *testing.T) {
	c := newClient(t)
	// route: GET /api/herdr/info
	info := c.get("/api/herdr/info").Want(200).Obj()
	assertShape(t, "info", info, obj{"online": false, "host": "string", "offline_reason": "string", "herdr_error": "string"})

	// route: GET /api/herdr/workspaces
	herdrErr(t, "workspaces offline", c.get("/api/herdr/workspaces").Want(502), "herdr_unavailable")
}

func TestCtHerdrMutes(t *testing.T) {
	c := newClient(t)
	// route: GET /api/herdr/mutes
	assertShape(t, "mutes", c.get("/api/herdr/mutes").Want(200).Obj(), obj{"workspaces": arr{"string"}, "tabs": arr{"string"}})

	// route: PUT /api/herdr/mutes
	for _, bad := range []any{map[string]any{}, map[string]any{"workspace": ""}, map[string]any{"tab": 3}} {
		r := c.put("/api/herdr/mutes", bad).Want(400).Obj()
		assertShape(t, "mutes bad", r, obj{"error": obj{"code": "bad_request", "message": "workspace or tab is required"}})
	}
	has := func(list any, v string) bool {
		for _, x := range list.([]any) {
			if x == v {
				return true
			}
		}
		return false
	}
	ws, tab := uniq("ws"), uniq("tab")
	t.Cleanup(func() {
		c.put("/api/herdr/mutes", map[string]any{"workspace": ws, "muted": false})
		c.put("/api/herdr/mutes", map[string]any{"tab": tab, "muted": false})
	})
	// muted defaults to true.
	got := c.put("/api/herdr/mutes", map[string]any{"workspace": ws}).Want(200).Obj()
	assertShape(t, "mute workspace", got, obj{"workspaces": arr{"string"}, "tabs": arr{"string"}})
	if !has(got["workspaces"], ws) {
		t.Fatalf("muted workspace missing: %v", got)
	}
	// A tab wins over a workspace in the same request.
	got = c.put("/api/herdr/mutes", map[string]any{"tab": tab, "workspace": uniq("other")}).Want(200).Obj()
	if !has(got["tabs"], tab) || len(got["workspaces"].([]any)) != len(c.get("/api/herdr/mutes").Obj()["workspaces"].([]any)) {
		t.Fatalf("mute tab: %v", got)
	}
	list := c.get("/api/herdr/mutes").Want(200).Obj()
	if !has(list["workspaces"], ws) || !has(list["tabs"], tab) {
		t.Fatalf("GET mutes after PUT: %v", list)
	}
	// Muting twice keeps one entry.
	got = c.put("/api/herdr/mutes", map[string]any{"workspace": ws, "muted": true}).Want(200).Obj()
	n := 0
	for _, x := range got["workspaces"].([]any) {
		if x == ws {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("workspace muted twice is listed %d times", n)
	}
	got = c.put("/api/herdr/mutes", map[string]any{"workspace": ws, "muted": false}).Want(200).Obj()
	if has(got["workspaces"], ws) {
		t.Fatalf("unmuted workspace still listed: %v", got)
	}
	got = c.put("/api/herdr/mutes", map[string]any{"tab": tab, "muted": false}).Want(200).Obj()
	if has(got["tabs"], tab) {
		t.Fatalf("unmuted tab still listed: %v", got)
	}
}

func TestCtHerdrPins(t *testing.T) {
	c := newClient(t)
	// route: GET /api/herdr/pins
	before := c.get("/api/herdr/pins").Want(200).Obj()
	assertShape(t, "pins", before, obj{"tabs": arr{"string"}, "workspaces": arr{"string"}})
	t.Cleanup(func() { c.put("/api/herdr/pins", map[string]any{"tabs": before["tabs"], "workspaces": before["workspaces"]}) })

	// route: PUT /api/herdr/pins
	for _, bad := range []any{map[string]any{}, map[string]any{"tab": ""}, map[string]any{"tab": 3}, map[string]any{"tabs": "t"}, map[string]any{"workspace": ""}, map[string]any{"workspace": 3}, map[string]any{"workspaces": "w"}} {
		r := c.put("/api/herdr/pins", bad).Want(400).Obj()
		assertShape(t, "pins bad", r, obj{"error": obj{"code": "bad_request", "message": "tab, tabs, workspace, or workspaces is required"}})
	}
	list := func(o map[string]any) string {
		b, _ := json.Marshal(o["tabs"])
		return string(b)
	}
	wsList := func(o map[string]any) string {
		b, _ := json.Marshal(o["workspaces"])
		return string(b)
	}
	a, b := uniq("tab"), uniq("tab")
	wa, wb := uniq("ws"), uniq("ws")
	if got := list(c.put("/api/herdr/pins", map[string]any{"tabs": []any{}, "workspaces": []any{}}).Want(200).Obj()); got != `[]` {
		t.Fatalf("cleared: %s", got)
	}
	// Each socket hears the list when it connects and whenever it changes.
	w := wsDial(t, "/ws/herdr?client=desktop")
	w.waitFor(0, 5*time.Second, "pins on connect", isType("pins"))
	mark := w.mark()
	c.put("/api/herdr/pins", map[string]any{"tab": b}).Want(200)
	// Pinned last; pinned again keeps its place; only false unpins.
	c.put("/api/herdr/pins", map[string]any{"tab": a, "pinned": true}).Want(200)
	if got := list(c.put("/api/herdr/pins", map[string]any{"tab": b, "pinned": 0}).Want(200).Obj()); got != `["`+b+`","`+a+`"]` {
		t.Fatalf("pinned: %s", got)
	}
	m := w.waitFor(mark, 5*time.Second, "pins broadcast", func(m map[string]any) bool {
		return m["type"] == "pins" && list(m) == `["`+b+`","`+a+`"]`
	})
	assertShape(t, "pins message", m, obj{"type": "pins", "tabs": arr{"string"}, "workspaces": arr{"string"}})
	if got := list(c.get("/api/herdr/pins").Want(200).Obj()); got != `["`+b+`","`+a+`"]` {
		t.Fatalf("GET after PUT: %s", got)
	}
	if got := list(c.put("/api/herdr/pins", map[string]any{"tab": b, "pinned": false}).Want(200).Obj()); got != `["`+a+`"]` {
		t.Fatalf("unpinned: %s", got)
	}
	// The whole list: strings only, each once.
	if got := list(c.put("/api/herdr/pins", map[string]any{"tabs": []any{b, 1, a, b, ""}}).Want(200).Obj()); got != `["`+b+`","`+a+`"]` {
		t.Fatalf("replaced: %s", got)
	}
	// Workspace pins round-trip and broadcast alongside tabs.
	markWs := w.mark()
	c.put("/api/herdr/pins", map[string]any{"workspace": wb}).Want(200)
	if got := wsList(c.put("/api/herdr/pins", map[string]any{"workspace": wa, "pinned": true}).Want(200).Obj()); got != `["`+wb+`","`+wa+`"]` {
		t.Fatalf("pinned ws: %s", got)
	}
	mw := w.waitFor(markWs, 5*time.Second, "workspace pins broadcast", func(m map[string]any) bool {
		return m["type"] == "pins" && wsList(m) == `["`+wb+`","`+wa+`"]`
	})
	assertShape(t, "pins ws message", mw, obj{"type": "pins", "tabs": arr{"string"}, "workspaces": arr{"string"}})
	if got := wsList(c.put("/api/herdr/pins", map[string]any{"workspace": wb, "pinned": false}).Want(200).Obj()); got != `["`+wa+`"]` {
		t.Fatalf("unpinned ws: %s", got)
	}
	if got := wsList(c.put("/api/herdr/pins", map[string]any{"workspaces": []any{wb, 1, wa, wb, ""}}).Want(200).Obj()); got != `["`+wb+`","`+wa+`"]` {
		t.Fatalf("replaced ws: %s", got)
	}
}

func TestCtHerdrLater(t *testing.T) {
	c := newClient(t)
	// route: GET /api/herdr/later
	before := c.get("/api/herdr/later").Want(200).Obj()
	if _, ok := before["tabs"].(map[string]any); !ok {
		t.Fatalf("later tabs not object: %v", before)
	}
	t.Cleanup(func() { c.put("/api/herdr/later", map[string]any{"tabs": before["tabs"]}) })

	// route: PUT /api/herdr/later
	for _, bad := range []any{map[string]any{}, map[string]any{"tab": ""}, map[string]any{"tabs": []any{}}, map[string]any{"tab": "t1", "until": "bad"}} {
		c.put("/api/herdr/later", bad).Want(400)
	}
	a, b := uniq("tab"), uniq("tab")
	u1 := time.Now().Add(2 * time.Hour).UnixMilli()
	u2 := time.Now().Add(4 * time.Hour).UnixMilli()

	w := wsDial(t, "/ws/herdr?client=desktop")
	w.waitFor(0, 5*time.Second, "later on connect", isType("later"))
	mark := w.mark()
	c.put("/api/herdr/later", map[string]any{"tab": a, "until": u1}).Want(200)
	c.put("/api/herdr/later", map[string]any{"tab": b, "until": u2}).Want(200)
	w.waitFor(mark, 5*time.Second, "later broadcast", func(m map[string]any) bool {
		tabs, _ := m["tabs"].(map[string]any)
		return m["type"] == "later" && tabs[a] == float64(u1) && tabs[b] == float64(u2)
	})
	got := c.get("/api/herdr/later").Want(200).Obj()
	tabs, _ := got["tabs"].(map[string]any)
	if tabs[a] != float64(u1) || tabs[b] != float64(u2) {
		t.Fatalf("GET after PUT: %v", got)
	}
	// Cancel a.
	c.put("/api/herdr/later", map[string]any{"tab": a, "until": nil}).Want(200)
	got = c.get("/api/herdr/later").Want(200).Obj()
	tabs, _ = got["tabs"].(map[string]any)
	if _, hasA := tabs[a]; hasA || tabs[b] != float64(u2) {
		t.Fatalf("after cancel: %v", got)
	}
	// Replace whole map.
	c.put("/api/herdr/later", map[string]any{"tabs": map[string]any{}}).Want(200)
	got = c.get("/api/herdr/later").Want(200).Obj()
	tabs, _ = got["tabs"].(map[string]any)
	if len(tabs) != 0 {
		t.Fatalf("after clear: %v", got)
	}
}

func TestCtHerdrLiveActivity(t *testing.T) {
	c := newClient(t)
	// route: PUT /api/herdr/live-activity
	for _, tok := range []any{nil, "", "abc", strings.Repeat("g", 64), strings.Repeat("a", 63), strings.Repeat("a", 201)} {
		r := c.put("/api/herdr/live-activity", map[string]any{"token": tok}).Want(400).Obj()
		assertShape(t, "live-activity bad", r, obj{"error": obj{"code": "bad_request", "message": "token is required"}})
	}
	// Upper case is accepted (lowered); nothing is pushed while unpaired.
	tok := strings.Repeat("AB", 32)
	assertShape(t, "live-activity", c.put("/api/herdr/live-activity", map[string]any{"token": tok, "environment": "development"}).Want(200).Obj(), obj{"ok": true})
	// route: DELETE /api/herdr/live-activity
	assertShape(t, "live-activity delete", c.del("/api/herdr/live-activity?token="+strings.ToLower(tok)).Want(200).Obj(), obj{"ok": true})
	// Without a token: all of them; never an error.
	assertShape(t, "live-activity delete all", c.del("/api/herdr/live-activity").Want(200).Obj(), obj{"ok": true})
}

func TestCtHerdrRPC(t *testing.T) {
	c := newClient(t)
	// route: POST /api/herdr/rpc
	for _, bad := range []any{map[string]any{}, map[string]any{"method": ""}, map[string]any{"method": 1}} {
		r := c.post("/api/herdr/rpc", bad).Want(400).Obj()
		assertShape(t, "rpc bad", r, obj{"error": obj{"code": "bad_request", "message": "expected {method, params}"}})
	}
	for _, m := range []string{"pane.kill", "server.stop", "agent.wait", "workspace.LIST"} {
		r := c.post("/api/herdr/rpc", map[string]any{"method": m}).Want(403).Obj()
		assertShape(t, "rpc forbidden "+m, r, obj{"error": obj{"code": "forbidden", "message": m + " is not available from the phone"}})
	}
	// Allowed methods reach herdr, which is not there.
	for _, m := range []string{"ping", "workspace.list", "pane.get", "pane.send_text"} {
		herdrErr(t, "rpc offline "+m, c.post("/api/herdr/rpc", map[string]any{"method": m, "params": map[string]any{}}).Want(502), "herdr_unavailable")
	}
}

func TestCtHerdrTaskAnswerRestart(t *testing.T) {
	c := newClient(t)
	// route: POST /api/herdr/task
	r := c.post("/api/herdr/task", map[string]any{"text": "x", "agent": "gemini"}).Want(400).Obj()
	assertShape(t, "task bad agent", r, obj{"error": obj{"code": "bad_request", "message": "agent is claude, codex, pi, omp, amp, opencode, devin or agy"}})
	for _, body := range []any{map[string]any{"text": "hello"}, map[string]any{"text": "hello", "agent": "codex", "workspace": "w"}, map[string]any{}} {
		herdrErr(t, "task offline", c.post("/api/herdr/task", body).Want(502), "herdr_unavailable")
	}

	// route: POST /api/herdr/answer
	for _, bad := range []any{map[string]any{}, map[string]any{"pane": "  "}} {
		r := c.post("/api/herdr/answer", bad).Want(400).Obj()
		assertShape(t, "answer bad", r, obj{"error": obj{"code": "bad_request", "message": "expected {pane, option?, text?, submit?}"}})
	}
	herdrErr(t, "answer offline", c.post("/api/herdr/answer", map[string]any{"pane": "p1", "option": 1}).Want(502), "herdr_unavailable")

	// route: POST /api/herdr/restart-agent
	r = c.post("/api/herdr/restart-agent", map[string]any{"pane": "p1"}).Want(400).Obj()
	assertShape(t, "restart bad", r, obj{"error": obj{"code": "bad_request", "message": "expected {pane_id, then_prompt?}"}})
	herdrErr(t, "restart offline", c.post("/api/herdr/restart-agent", map[string]any{"pane_id": uniq("p")}).Want(502), "herdr_unavailable")
}

func TestCtHerdrFollow(t *testing.T) {
	c := newClient(t)
	// route: POST /api/herdr/follow
	r := c.post("/api/herdr/follow", map[string]any{"thread_id": "x"}).Want(400).Obj()
	assertShape(t, "follow no pane", r, obj{"error": obj{"code": "bad_request", "message": "expected {pane, task?, stop?, thread_id}"}})
	assertShape(t, "follow stop", c.post("/api/herdr/follow", map[string]any{"pane": "p1", "stop": true}).Want(200).Obj(), obj{"ok": true, "followed": false})
	// Refusals answer 200 with an error object.
	herdrErr(t, "follow no thread", c.post("/api/herdr/follow", map[string]any{"pane": "p1"}).Want(200), "missing_thread")
	other := str(ctThread(t, c, nil)["id"])
	r = c.post("/api/herdr/follow", map[string]any{"pane": "p1", "thread_id": other, "task": "t"}).Want(200).Obj()
	assertShape(t, "follow not personal", r, obj{"error": obj{"code": "not_followed", "message": "only the personal agent's conversations follow herdr chats (this is " + other + ")"}})

	// From the personal agent's main conversation it would follow, but needs a task and a pane herdr knows.
	main := ctPersonalMain(t, c)
	r = c.post("/api/herdr/follow", map[string]any{"pane": "p1", "thread_id": main}).Want(400).Obj()
	assertShape(t, "follow no task", r, obj{"error": obj{"code": "bad_request", "message": "say what the chat is doing and what done means"}})
	r = c.post("/api/herdr/follow", map[string]any{"pane": "p1", "thread_id": main, "task": "fix the build; done when CI is green"}).Want(200).Obj()
	assertShape(t, "follow unknown pane", r, obj{"error": obj{"code": "pane_not_found", "message": "no chat p1; see alma herdr chats"}})
}

func TestCtHerdrTranscripts(t *testing.T) {
	c := newClient(t)
	pane := uniq("pane")
	// route: GET /api/herdr/chat
	r := c.get("/api/herdr/chat?pane=" + url.QueryEscape(pane)).Want(200).Obj()
	assertShape(t, "chat", r, obj{"error": obj{"code": "pane_not_found", "message": "no chat transcript for this pane"}})
	assertShape(t, "chat no pane", c.get("/api/herdr/chat").Want(200).Obj(), obj{"error": obj{"code": "pane_not_found"}})
	// route: GET /api/herdr/subagent
	r = c.get("/api/herdr/subagent?pane=" + url.QueryEscape(pane) + "&tool=t1").Want(200).Obj()
	assertShape(t, "subagent", r, obj{"error": obj{"code": "pane_not_found", "message": "no chat transcript for this pane"}})

	// route: GET /api/herdr/commands
	for _, a := range []string{"", "gemini", "CLAUDE"} {
		ctEmpty(t, "commands "+a, c.get("/api/herdr/commands?agent=" + a).Want(200).Obj()["commands"])
	}
	// A known agent lists the sandbox's own commands (none are set up there).
	for _, a := range []string{"claude", "codex", "pi"} {
		assertShape(t, "commands "+a, c.get("/api/herdr/commands?agent="+a+"&pane="+pane).Want(200).Obj(), obj{"commands": "array"})
	}

	// route: GET /api/herdr/files
	// route: GET /api/herdr/files/content
	// route: GET /api/herdr/files/binary
	for _, p := range []string{"/api/herdr/files", "/api/herdr/files/content", "/api/herdr/files/binary"} {
		r := c.get(p + "?pane=" + url.QueryEscape(pane) + "&path=README.md").Want(404).Obj()
		assertShape(t, p, r, obj{"error": "no folder for this pane"})
	}

	// route: GET /api/herdr/image/:name
	for _, n := range []string{"abc.png", "..%2F..%2Fetc%2Fpasswd", uniq("img") + ".jpg"} {
		c.get("/api/herdr/image/" + n).Want(404)
	}
}

func TestCtHerdrUploadAndFile(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")

	// route: POST /api/herdr/upload
	st, body, _ := herdrRaw(t, "POST", "/api/herdr/upload", "application/octet-stream", png)
	if st != 415 || body != "unsupported image type" {
		t.Fatalf("upload of an unknown type without a name: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload", "image/png", nil)
	if st != 400 || body != "empty upload" {
		t.Fatalf("empty upload: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload", "image/png", png)
	if st != 200 {
		t.Fatalf("upload png: %d %s", st, body)
	}
	up := herdrJSON(t, body)
	assertShape(t, "upload png", up, obj{"path": "string"})
	pngPath := str(dig(up, "path"))
	if !strings.HasSuffix(pngPath, ".png") || !strings.Contains(pngPath, "/uploads/") {
		t.Fatalf("uploaded png path %q", pngPath)
	}

	// A named file of any type keeps its (sanitized) name, in a folder of its own.
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?name="+url.QueryEscape("../..//.secret<1>.txt"), "text/plain", []byte("hello"))
	if st != 200 {
		t.Fatalf("named upload: %d %s", st, body)
	}
	named := str(dig(herdrJSON(t, body), "path"))
	if !strings.HasSuffix(named, "/secret_1_.txt") {
		t.Fatalf("named upload path %q, want …/secret_1_.txt", named)
	}

	// In parts.
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload=abcdefgh&offset=0", "", []byte("a"))
	if st != 400 || body != "a file in parts needs a name" {
		t.Fatalf("parts without a name: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload=short&offset=0&name=v.mov", "", []byte("a"))
	if st != 400 || body != `{"error":"bad upload id"}` {
		t.Fatalf("parts with a bad id: %d %q", st, body)
	}
	id := strings.ReplaceAll(uniq("ctup"), "_", "-")
	if len(id) > 64 {
		id = id[:64]
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=-1&name=v.mov", "", []byte("a"))
	if st != 400 || body != `{"error":"bad offset"}` {
		t.Fatalf("parts with a bad offset: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=3&name=v.mov", "", []byte("a"))
	if st != 409 || body != `{"error":"unknown upload"}` {
		t.Fatalf("a later part of an unknown upload: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=0&name=v.mov", "", []byte("abc"))
	if st != 200 || body != `{"received":3}` {
		t.Fatalf("first part: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=2&name=v.mov", "", []byte("x"))
	if st != 409 || body != `{"error":"expected offset 3"}` {
		t.Fatalf("a part at the wrong offset: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=3&name=v.mov", "", []byte("de"))
	if st != 200 || body != `{"received":5}` {
		t.Fatalf("second part: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=5&name=v.mov&done=1", "", []byte("f"))
	if st != 200 {
		t.Fatalf("last part: %d %q", st, body)
	}
	if p := str(dig(herdrJSON(t, body), "path")); !strings.HasSuffix(p, "/v.mov") {
		t.Fatalf("assembled upload path %q", p)
	}
	// The parts are gone once assembled.
	st, body, _ = herdrRaw(t, "POST", "/api/herdr/upload?upload="+id+"&offset=6&name=v.mov", "", []byte("g"))
	if st != 409 {
		t.Fatalf("a part after done: %d %q", st, body)
	}

	// route: GET /api/herdr/file
	st, body, _ = herdrRaw(t, "GET", "/api/herdr/file?path=relative.png", "", nil)
	if st != 400 || body != "absolute path required" {
		t.Fatalf("file relative: %d %q", st, body)
	}
	st, body, _ = herdrRaw(t, "GET", "/api/herdr/file?path="+url.QueryEscape(named), "", nil)
	if st != 403 || body != "only images are served" {
		t.Fatalf("file not an image: %d %q", st, body)
	}
	st, _, _ = herdrRaw(t, "GET", "/api/herdr/file?path="+url.QueryEscape("~/"+uniq("missing")+".png"), "", nil)
	if st != 404 {
		t.Fatalf("file missing: %d", st)
	}
	st, body, _ = herdrRaw(t, "GET", "/api/herdr/file?path=/etc/../etc/hosts.png", "", nil)
	if st != 404 {
		t.Fatalf("file outside home: %d %q", st, body)
	}
	st, body, hdr := herdrRaw(t, "GET", "/api/herdr/file?path="+url.QueryEscape(pngPath), "", nil)
	if strings.Contains(pngPath, "/Library/") {
		// The app's data folder is under ~/Library on macOS, which is not a place agents keep images.
		if st != 403 || body != "not a place agents keep images" {
			t.Fatalf("file under ~/Library: %d %q", st, body)
		}
	} else {
		if st != 200 || body != string(png) {
			t.Fatalf("file round trip: %d (%d bytes)", st, len(body))
		}
		if hdr.Get("Content-Type") != "image/png" || hdr.Get("Cache-Control") != "private, max-age=60" {
			t.Fatalf("file headers: %v", hdr)
		}
	}
}

// The PRs agents' folders are on: none while herdr is offline (no panes),
// and a merge needs a pane and a PR number, and a pane the server knows.
func TestCtHerdrPRs(t *testing.T) {
	c := newClient(t)
	// route: GET /api/herdr/prs
	got := c.get("/api/herdr/prs").Want(200).Obj()
	if m, ok := got["prs"].(map[string]any); !ok || len(m) != 0 {
		t.Fatalf("prs offline: %v", got)
	}

	// route: POST /api/herdr/pr/merge
	for _, bad := range []any{map[string]any{}, map[string]any{"pane": "p"}, map[string]any{"pane": "p", "number": 0}, map[string]any{"pane": 1, "number": 2}, map[string]any{"pane": "p", "number": 1.5}, map[string]any{"pane": "p", "number": -3}, map[string]any{"pane": "p", "number": "1"}, map[string]any{"pane": nil, "number": 1}} {
		r := c.post("/api/herdr/pr/merge", bad).Want(400).Obj()
		assertShape(t, "merge bad", r, obj{"error": obj{"code": "bad_request", "message": "pane and number are required"}})
	}
	r := c.post("/api/herdr/pr/merge", map[string]any{"pane": uniq("pane"), "number": 1}).Want(404).Obj()
	assertShape(t, "merge unknown pane", r, obj{"error": obj{"code": "not_found", "message": "no folder for this pane"}})
	r = c.post("/api/herdr/pr/merge", map[string]any{"pane": uniq("pane"), "number": 1e21}).Want(404).Obj()
	assertShape(t, "merge unknown pane, huge number", r, obj{"error": obj{"code": "not_found", "message": "no folder for this pane"}})
}
