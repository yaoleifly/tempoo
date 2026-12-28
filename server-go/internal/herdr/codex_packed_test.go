package herdr

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// Codex packs rollouts of some twelve days ago (rollout-….jsonl.zst): such a
// chat is found by what was said in it, opens to be read, and is known to be
// its account's.
func TestCodexPackedChat(t *testing.T) {
	const id = "5a6b7c8d-1111-4111-8111-0a0b0c0d0e0f"
	home, code, copies := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "copies")
	codex := filepath.Join(home, ".codex-work")
	day := filepath.Join(codex, "sessions", "2026", "12", "02")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	say := func(role, kind, text string) string {
		return js(obj("timestamp", "2026-12-02T10:00:00Z", "type", "response_item", "payload", obj("type", "message", "role", role, "content", []any{obj("type", kind, "text", text)})))
	}
	lines := []string{
		js(obj("timestamp", "2026-12-02T10:00:00Z", "type", "session_meta", "payload", obj("id", id, "cwd", code))),
		say("user", "input_text", "deploy the old way"),
		say("assistant", "output_text", "Deploy done the new way"),
		say("user", "input_text", "thanks"),
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(day, "rollout-2026-12-02T10-00-00-"+id+".jsonl.zst")
	if err := os.WriteFile(file, z.EncodeAll([]byte(strings.Join(lines, "\n")+"\n"), nil), 0o600); err != nil {
		t.Fatal(err)
	}

	if !(&AgentAccounts{}).holds("codex", codex, id) {
		t.Fatal("the account's folder doesn't hold the session")
	}

	clock, timers := newFakeClock(), &runtimeTimers{}
	r := NewRuntime(RuntimeOptions{
		DataDir:         t.TempDir(),
		Old:             &archiveBackend{fakeBackend: snapsClient(jobj(t, `{"workspaces":[],"tabs":[],"panes":[]}`))},
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(string) bool { return false }, Home: home, Clock: clock},
		Now:             func() float64 { return float64(time.Now().UnixMilli()) },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		CodexHomes:      func() []string { return []string{codex} },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Transcripts.o.CodexUnpackedDir = copies
	chat := r.Archive.Add(obj("agent", "codex", "session", id, "cwd", code))

	hits, cut := r.SearchArchive(context.Background(), []*jsonx.Object{chat}, "deploy")
	if cut || len(hits) != 1 || hits[0].Snippet != "Deploy done the new way" {
		t.Fatalf("%+v %v", hits, cut)
	}
	if _, err := os.Stat(copies); err == nil {
		t.Fatal("a search left a copy")
	}
	if hits, _ := r.SearchArchive(context.Background(), []*jsonx.Object{chat}, "nowhere"); len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}

	reg := router.New("")
	(&Service{DataDir: t.TempDir(), Hub: newHub().hub, Runtime: r}).Register(reg)
	got := routetest.Obj(t, reg, "GET", "/api/herdr/archive/chat?id="+url.QueryEscape(jsonx.ToString(chat.Val("id")))+"&limit=60", "", 200)
	if got.Val("error") != nil || got.Val("session_id") != id {
		t.Fatal(js(got))
	}
	items := asAnyList(objOf(got.Val("page")).Val("items"))
	if len(items) != 3 || !strings.Contains(js(items[1]), "Deploy done the new way") {
		t.Fatal(js(items))
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}
