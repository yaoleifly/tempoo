package memories

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type retrieveEnv struct {
	db       *sql.DB
	reg      *router.Registry
	svc      *Service
	f        *fakeEmbed
	rewrites []string
	models   []string
}

func rsetup(t *testing.T) *retrieveEnv {
	e := &retrieveEnv{f: &fakeEmbed{}, reg: router.New("")}
	e.db = routetest.DB(t, writeSchema+`
ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER NOT NULL DEFAULT 0;
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
INSERT INTO chat_threads (id, is_incognito) VALUES ('inc', 1);`)
	e.svc = &Service{
		DB:    func() *sql.DB { return e.db },
		Ready: func(context.Context) (bool, error) { return true, nil },
		Embed: e.f.embed,
		Rewrite: func(ctx context.Context, q string) (string, error) {
			m, _ := ctx.Value(rewriteModelKey{}).(string)
			e.rewrites = append(e.rewrites, q)
			e.models = append(e.models, m)
			return "rw " + q, nil
		},
	}
	e.svc.Register(e.reg)
	return e
}

func (e *retrieveEnv) run(t *testing.T, body string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	e.svc.ServeRetrieval(w, httptest.NewRequest(http.MethodPost, RetrievalPath, strings.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	return strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
}

func (e *retrieveEnv) settings(t *testing.T, js string) {
	t.Helper()
	if _, err := e.db.Exec(`INSERT OR REPLACE INTO app_settings VALUES ('default', ?)`, js); err != nil {
		t.Fatal(err)
	}
}

const emptyResult = `{"type":"result","result":{"context":"","usedMemories":[]}}`

func TestRetrieve(t *testing.T) {
	dir := t.TempDir()
	old := peopleDir
	peopleDir = func() string { return dir }
	t.Cleanup(func() { peopleDir = old })
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("---\nname: A\ntelegram_id: \"11\"\ndiscord_id: 22\n---\nbody"), 0o600)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("---\ntelegram_id: 33\ndiscord_id: 44\n---"), 0o600)

	e := rsetup(t)
	// Incognito, or memory off: nothing, and no stages.
	if l := e.run(t, `{"message":"hi","threadId":"inc"}`); len(l) != 1 || l[0] != emptyResult {
		t.Fatalf("incognito: %v", l)
	}
	e.settings(t, `{"memory":{"autoRetrieve":false}}`)
	if l := e.run(t, `{"message":"hi","threadId":"t1"}`); len(l) != 1 || l[0] != emptyResult {
		t.Fatalf("off: %v", l)
	}
	// An MCP server as the memory source: Node asks it (Discord: xinmm).
	e.settings(t, `{"memory":{"source":"mcp","mcpServer":"magpie"}}`)
	if l := e.run(t, `{"message":"hi","threadId":"t1"}`); len(l) != 1 || !strings.Contains(l[0], `"type":"fallback"`) {
		t.Fatalf("mcp source: %v", l)
	}
	e.settings(t, `{"memory":{"maxRetrievedMemories":3,"similarityThreshold":0}}`)
	// No memories.
	l := e.run(t, `{"message":"qqqq","threadId":"t1","toolModel":"p:m"}`)
	want := []string{
		`{"type":"progress","stage":"retrieving","message":"Retrieving memories..."}`,
		`{"type":"progress","stage":"ready","message":"No memories found","retrievedMemories":[]}`,
		emptyResult,
	}
	if strings.Join(l, "\n") != strings.Join(want, "\n") {
		t.Fatalf("none:\n%s", strings.Join(l, "\n"))
	}
	// An empty store: no rewrite (a tool model call) and no embedding
	// before the reply (X: @Xezn_w).
	if len(e.rewrites) != 0 || strings.Join(e.f.calls, ",") != "<probe>" {
		t.Fatalf("empty store asked: rewrites %v embeds %v", e.rewrites, e.f.calls)
	}

	add := func(body, user string) string {
		id := routetest.Obj(t, e.reg, "POST", "/api/memories", body, 201).Val("id").(string)
		if user != "" {
			e.db.Exec(`UPDATE memories SET user_id=? WHERE id=?`, user, id)
		}
		return id
	}
	// "rw qqqq" is 7 characters: the 7-length memory scores 1.
	a := add(`{"content":"aaaaaaa","metadata":{"tags":["x","y"],"durability":"temporary"}}`, "telegram:11")
	b := add(`{"content":"bbbbbbbb"}`, "telegram:99")
	c := add(`{"content":"cccccc"}`, "")
	l = e.run(t, `{"message":"qqqq","threadId":"t1","userId":"discord:22","toolModel":"p:m"}`)
	if len(l) != 3 {
		t.Fatalf("found: %v", l)
	}
	if strings.Join(e.rewrites, ",") != "qqqq" || strings.Join(e.models, ",") != "p:m" {
		t.Fatalf("rewrites %v %v", e.rewrites, e.models)
	}
	if l[1] != `{"type":"progress","stage":"ready","message":"Memories retrieved","retrievedMemories":[{"id":"`+a+`","content":"aaaaaaa"},{"id":"`+c+`","content":"cccccc"}]}` {
		t.Fatalf("ready: %s", l[1])
	}
	for _, s := range []string{
		`## Relevant Memories\n`,
		`1. aaaaaaa [x, y] (temporary) [Memory saved-at: `,
		`2. cccccc [Memory saved-at: `,
		"`alma memory search",
		`"usedMemories":[{"id":"` + a + `"`,
	} {
		if !strings.Contains(l[2], s) {
			t.Fatalf("result lacks %q:\n%s", s, l[2])
		}
	}
	// Without a user, every user's memories.
	l = e.run(t, `{"message":"qqqq","threadId":"t1"}`)
	if !strings.Contains(l[1], `"id":"`+b+`"`) {
		t.Fatalf("no user: %s", l[1])
	}

	// A failed embedding: Node's "Memory retrieval failed", with the reason
	// the app shows (X: Xezn_w).
	e.settings(t, `{"memory":{"queryRewriting":false}}`)
	l = e.run(t, `{"message":"boom","threadId":"t1"}`)
	if len(l) != 3 || l[1] != `{"type":"progress","stage":"ready","message":"Memory retrieval failed","retrievedMemories":[],"error":"kaboom"}` || l[2] != emptyResult {
		t.Fatalf("failed: %v", l)
	}
	// An unusual vector, or a fractional limit: Node's.
	l = e.run(t, `{"message":"weird","threadId":"t1"}`)
	if !strings.HasPrefix(l[len(l)-1], `{"type":"fallback"`) {
		t.Fatalf("weird: %v", l)
	}
	e.settings(t, `{"memory":{"maxRetrievedMemories":2.5}}`)
	if l := e.run(t, `{"message":"x","threadId":"t1"}`); len(l) != 1 || !strings.HasPrefix(l[0], `{"type":"fallback"`) {
		t.Fatalf("fraction: %v", l)
	}
	// No embedding provider: no memories, and a note the app turns into a
	// setup hint instead of memory silently doing nothing (X: Xezn_w).
	e.settings(t, `{}`)
	e.f.noProvider = true
	if l := e.run(t, `{"message":"x","threadId":"t1"}`); len(l) != 2 ||
		l[0] != `{"type":"progress","stage":"ready","message":"No embedding model","retrievedMemories":[],"noEmbeddingModel":true}` || l[1] != emptyResult {
		t.Fatalf("no provider: %v", l)
	}
	// Memory off: no note.
	e.settings(t, `{"memory":{"enabled":false}}`)
	if l := e.run(t, `{"message":"x","threadId":"t1"}`); len(l) != 1 || l[0] != emptyResult {
		t.Fatalf("no provider, memory off: %v", l)
	}
}

// A rewrite past the budget does not hold the reply: the search goes on
// with the user's own words (X: @Xezn_w).
func TestRetrieveRewriteBudget(t *testing.T) {
	old := rewriteBudget
	rewriteBudget = 50 * time.Millisecond
	t.Cleanup(func() { rewriteBudget = old })
	e := rsetup(t)
	e.settings(t, `{"memory":{"maxRetrievedMemories":3,"similarityThreshold":0}}`)
	id := routetest.Obj(t, e.reg, "POST", "/api/memories", `{"content":"aaaa"}`, 201).Val("id").(string)
	e.svc.Rewrite = func(ctx context.Context, q string) (string, error) {
		select { // a tool model that answers in 10 s
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(10 * time.Second):
			return "too late", nil
		}
	}
	warm := make(chan struct{}, 1)
	e.svc.Warm = func(context.Context) { warm <- struct{}{} }
	start := time.Now()
	l := e.run(t, `{"message":"aaaa","threadId":"t1"}`)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("retrieval waited %s on the rewrite", d)
	}
	select { // the model is loaded while the rewrite runs
	case <-warm:
	case <-time.After(2 * time.Second):
		t.Fatal("the embedding model was not warmed")
	}
	if len(l) != 3 || !strings.Contains(l[1], `"id":"`+id+`"`) {
		t.Fatalf("budget: %v", l)
	}
	if last := e.f.calls[len(e.f.calls)-1]; last != "aaaa" {
		t.Fatalf("searched with %q, want the original words", last)
	}
}

func TestLinkedUserIDs(t *testing.T) {
	dir := t.TempDir()
	old := peopleDir
	peopleDir = func() string { return dir }
	t.Cleanup(func() { peopleDir = old })
	if got := linkedUserIDs("telegram:1"); strings.Join(got, ",") != "telegram:1" {
		t.Fatalf("%v", got)
	}
	os.WriteFile(filepath.Join(dir, "p.md"), []byte("---\ntelegram_id: 1\ndiscord_id: \"2\"\n---\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "q.md"), []byte("---\ntelegram_id: 5\n---\n"), 0o600)
	if got := linkedUserIDs("discord:2"); strings.Join(got, ",") != "telegram:1,discord:2" {
		t.Fatalf("%v", got)
	}
	if got := linkedUserIDs("telegram:5"); strings.Join(got, ",") != "telegram:5" {
		t.Fatalf("%v", got)
	}
}

func TestRetrievalChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_MEMORY_RETRIEVAL", "")
	if got := RetrievalChildEnv([]string{"A=1", RetrievalEnv + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+RetrievalEnv+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_MEMORY_RETRIEVAL", "1")
	if got := RetrievalChildEnv([]string{RetrievalEnv + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}
