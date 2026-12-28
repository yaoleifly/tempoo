package herdr

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

const b83Claude = `{"type":"user","uuid":"u1","timestamp":"2026-11-12T01:00:00.000Z","cwd":"/work","message":{"role":"user","content":"hello"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-12T01:00:01.000Z","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"hi there"},{"type":"tool_use","id":"toolu_1","name":"Agent","input":{"description":"look","subagent_type":"Explore","prompt":"p"}}]}}
{"type":"user","uuid":"u2","timestamp":"2026-11-12T01:00:02.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"done"}]}}
{"type":"assistant","uuid":"a2","timestamp":"2026-11-12T01:00:03.000Z","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}
`

const b83Sub = `{"type":"user","isSidechain":true,"uuid":"s1","timestamp":"2026-11-12T01:00:01.500Z","message":{"role":"user","content":"p"}}
{"type":"assistant","isSidechain":true,"uuid":"s2","timestamp":"2026-11-12T01:00:01.600Z","message":{"role":"assistant","content":[{"type":"text","text":"sub says"}]}}
`

func b83Setup(t *testing.T) (reg *router.Registry, file string, answer *[4]string, calls *int) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	config := filepath.Join(root, "claude")
	file = filepath.Join(config, "projects", "-work", "sess-1.jsonl")
	write(t, file, b83Claude)
	write(t, filepath.Join(config, "settings.json"), `{"env":{"ANTHROPIC_DEFAULT_OPUS_MODEL":"glm-4.6"}}`)
	write(t, filepath.Join(config, "projects", "-work", "sess-1", "subagents", "agent-x.jsonl"), b83Sub)
	write(t, filepath.Join(config, "projects", "-work", "sess-1", "subagents", "agent-x.meta.json"), `{"toolUseId":"toolu_1","agentType":"Explore","description":"look"}`)
	answer = &[4]string{file, "claude", "sess-1", ""}
	calls = new(int)
	found := true
	s := &Service{DataDir: root, Transcript: func(_ context.Context, pane string) (string, string, string, string, bool, error) {
		*calls++
		if pane == "gone" {
			return "", "", "", "", false, nil
		}
		if pane == "boom" {
			return "", "", "", "", false, errors.New("bridge down")
		}
		if pane != "p1" {
			return "", "", "", "pane_not_found", found, nil
		}
		return answer[0], answer[1], answer[2], answer[3], found, nil
	}}
	s.chat.models = &herdrtranscript.ModelReader{Alive: func(int) bool { return false }, Now: time.Now}
	reg = router.New("")
	s.Register(reg)
	return reg, file, answer, calls
}

func b83Get(t *testing.T, reg *router.Registry, target string) string {
	t.Helper()
	w := want(t, reg, "GET", target, "", "", 200)
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("%s: content type %q", target, ct)
	}
	return strings.TrimSpace(w.Body.String())
}

func b83Defers(t *testing.T, reg *router.Registry, target string) {
	t.Helper()
	if _, err := do(t, reg, "GET", target, "", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("%s: want ErrDefer, got %v", target, err)
	}
}

func TestB83NotRegisteredWithoutBridge(t *testing.T) {
	reg := router.New("")
	(&Service{DataDir: t.TempDir()}).Register(reg)
	for _, p := range []string{"/api/herdr/chat", "/api/herdr/subagent"} {
		if reg.Lookup(httptest.NewRequest("GET", p, nil)) != nil {
			t.Fatalf("%s registered without the bridge", p)
		}
	}
}

func TestB83ChatErrors(t *testing.T) {
	reg, _, answer, _ := b83Setup(t)
	const notFound = `{"error":{"code":"pane_not_found","message":"no chat transcript for this pane"}}`
	for _, target := range []string{"/api/herdr/chat?pane=zz", "/api/herdr/chat", "/api/herdr/subagent?pane=zz&tool=t", "/api/herdr/subagent"} {
		if got := b83Get(t, reg, target); got != notFound {
			t.Fatalf("%s: %s", target, got)
		}
	}
	answer[3] = "no_agent_session"
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1"); got != `{"error":{"code":"no_agent_session","message":"no chat transcript for this pane"}}` {
		t.Fatal(got)
	}
	answer[3] = ""
	if got := b83Get(t, reg, "/api/herdr/subagent?pane=p1&tool=toolu_nope"); got != `{"error":{"code":"subagent_not_found","message":"no transcript for this subagent"}}` {
		t.Fatal(got)
	}
	// Node's to answer: no herdr service, a bridge failure, odd queries, an
	// unknown format, a file that cannot be read (read_failed carries Node's
	// message).
	for _, target := range []string{
		"/api/herdr/chat?pane=gone", "/api/herdr/chat?pane=boom", "/api/herdr/subagent?pane=gone",
		"/api/herdr/chat?pane=p1&pane=p2", "/api/herdr/chat?pane[x]=1", "/api/herdr/chat?pane=%ff",
	} {
		b83Defers(t, reg, target)
	}
	answer[1] = "gemini"
	b83Defers(t, reg, "/api/herdr/chat?pane=p1")
	answer[1], answer[0] = "claude", filepath.Join(t.TempDir(), "missing.jsonl")
	b83Defers(t, reg, "/api/herdr/chat?pane=p1")
}

// expectChat is the chat answer built from the package's own pieces, as the
// route must assemble it.
func expectChat(t *testing.T, file string, page *herdrtranscript.Page, models bool) string {
	t.Helper()
	tr := &herdrtranscript.Transcript{Path: file}
	q, err := tr.PendingQueue()
	if err != nil {
		t.Fatal(err)
	}
	markEditable(q, nil)
	st, err := tr.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	var m any
	if models {
		mc, err := (&herdrtranscript.ModelReader{Alive: func(int) bool { return false }, Now: time.Now}).Get(file, "sess-1", st.Cwd)
		if err != nil || mc == nil {
			t.Fatalf("models: %v %v", mc, err)
		}
		m = mc.JS()
	}
	todos, err := tr.LatestTodos()
	if err != nil {
		t.Fatal(err)
	}
	return jsonx.MarshalString(obj("session_id", "sess-1", "page", page.JS(), "queued", herdrtranscript.QueueJS(q), "todos", herdrtranscript.TodosJS(todos), "settings", st.JS(m), "home", home(), "file", file))
}

func TestB83Chat(t *testing.T) {
	reg, file, answer, _ := b83Setup(t)
	tr := &herdrtranscript.Transcript{Path: file}
	full, err := tr.ReadBefore(-1, 60)
	if err != nil {
		t.Fatal(err)
	}
	got := b83Get(t, reg, "/api/herdr/chat?pane=p1")
	if want := expectChat(t, file, full, true); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if !strings.Contains(got, `"models":{"aliases":{"opus":"glm-4.6"}`) || !strings.Contains(got, `"session_id":"sess-1"`) {
		t.Fatalf("models or session missing: %s", got)
	}
	// limit is clamped to 1..400; before is an offset.
	one, _ := tr.ReadBefore(-1, 1)
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1&limit=0"); got != expectChat(t, file, one, true) {
		t.Fatalf("limit=0: %s", got)
	}
	cut := int64(strings.Index(b83Claude, "\n") + 1)
	early, _ := tr.ReadBefore(cut, 60)
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1&before="+strconv.FormatInt(cut, 10)+"&since=0"); got != expectChat(t, file, early, true) {
		t.Fatalf("before: %s", got)
	}
	// since: all that came after it; one from beyond the file is the latest page.
	since, _ := tr.ReadSince(cut, 2000, 32<<20)
	if since == nil {
		t.Fatal("ReadSince gave no page")
	}
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1&since="+strconv.FormatInt(cut, 10)+"abc"); got != expectChat(t, file, since, true) {
		t.Fatalf("since: %s", got)
	}
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1&since=-5&before=nope"); got != expectChat(t, file, full, true) {
		t.Fatalf("NaN before: %s", got)
	}
	// Pi has no models and no subagents settled.
	pi := filepath.Join(t.TempDir(), "pi.jsonl")
	write(t, pi, `{"type":"session","id":"x","cwd":"/w","timestamp":"2026-11-12T01:00:00.000Z"}`+"\n")
	answer[0], answer[1] = pi, "pi"
	piTr := &herdrtranscript.Transcript{Path: pi, Format: "pi"}
	piPage, _ := piTr.ReadBefore(-1, 60)
	q, _ := piTr.PendingQueue()
	st, _ := piTr.AgentSettings()
	todos, _ := piTr.LatestTodos()
	want := jsonx.MarshalString(obj("session_id", "sess-1", "page", piPage.JS(), "queued", herdrtranscript.QueueJS(q), "todos", herdrtranscript.TodosJS(todos), "settings", st.JS(nil), "home", home(), "file", pi))
	if got := b83Get(t, reg, "/api/herdr/chat?pane=p1"); got != want || strings.Contains(got, `"models"`) {
		t.Fatalf("pi: %s\nwant %s", got, want)
	}
}

func TestB83Subagent(t *testing.T) {
	reg, file, _, _ := b83Setup(t)
	agent, err := herdrtranscript.FindClaudeSubagent(file, "toolu_1")
	if err != nil || agent == nil {
		t.Fatalf("find: %v %v", agent, err)
	}
	sub := &herdrtranscript.Transcript{Path: agent.File, Sidechain: true}
	page, _ := sub.ReadBefore(-1, 200)
	want := jsonx.MarshalString(obj("agent", agent.JS(), "page", page.JS()))
	got := b83Get(t, reg, "/api/herdr/subagent?pane=p1&tool=toolu_1")
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if !strings.HasPrefix(got, `{"agent":{"type":"Explore","description":"look","finished":`) || !strings.Contains(got, "sub says") {
		t.Fatalf("shape: %s", got)
	}
	one, _ := sub.ReadBefore(-1, 1)
	if got := b83Get(t, reg, "/api/herdr/subagent?pane=p1&tool=toolu_1&limit=-4"); got != jsonx.MarshalString(obj("agent", agent.JS(), "page", one.JS())) {
		t.Fatalf("limit: %s", got)
	}
}

func TestB83QueryNumbers(t *testing.T) {
	q := map[string]string{"limit": " 12px", "big": "1e400", "before": "99999999999999999999999"}
	if n := clampInt(q, "limit", 60, 1, 400); n != 12 {
		t.Fatalf("limit %d", n)
	}
	if n := clampInt(q, "missing", 60, 1, 400); n != 60 {
		t.Fatalf("missing %d", n)
	}
	if n := clampInt(map[string]string{"l": "9999"}, "l", 60, 1, 400); n != 400 {
		t.Fatalf("hi %d", n)
	}
	if b := beforeOf(q); b != 1<<62 {
		t.Fatalf("huge before %d", b)
	}
	if b := beforeOf(map[string]string{"before": "-7"}); b != -1 {
		t.Fatalf("negative before %d", b)
	}
	if b := beforeOf(map[string]string{"before": strings.Repeat("9", 400)}); b != -1 {
		t.Fatalf("infinite before %d", b)
	}
}
