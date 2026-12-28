package settings

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/wshub"
)

type fakeNode struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, r.URL.Path+" "+r.Header.Get(nodebridge.SecretHeader)+" "+string(b))
	f.mu.Unlock()
	w.WriteHeader(200)
}

func (f *fakeNode) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

type rig struct {
	svc  *Service
	db   *sql.DB
	node *fakeNode
	ch   *wshub.Channel
	ws   *httptest.Server
}

func newRig(t *testing.T, memories bool) *rig {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := `CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`
	if memories {
		schema += `CREATE TABLE memories (id TEXT PRIMARY KEY); CREATE TABLE memory_metadata (key TEXT PRIMARY KEY, value TEXT);`
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	node := &fakeNode{}
	ns := httptest.NewServer(node)
	t.Cleanup(ns.Close)
	ch := &wshub.Channel{Name: "settings"}
	svc := &Service{DB: func() *sql.DB { return db }, Bridge: nodebridge.New(func() string { return strings.TrimPrefix(ns.URL, "http://") }, "s3cret"), Channel: ch}
	ch.OnClientMessage = svc.OnClientMessage
	ws := httptest.NewServer(ch)
	t.Cleanup(ws.Close)
	return &rig{svc: svc, db: db, node: node, ch: ch, ws: ws}
}

func (r *rig) do(t *testing.T, h func(http.ResponseWriter, *http.Request, []byte, bool) error, method, body string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	b, over, _ := httpx.ReadBody(req, httpx.BodyLimit)
	w := httptest.NewRecorder()
	err := h(w, req, b, over)
	return w, err
}

func (r *rig) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.ws.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	// Wait until the hub has registered it.
	for i := 0; i < 100 && r.ch.Clients() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	return c
}

func readMsg(t *testing.T, c *websocket.Conn) *jsonx.Object {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, m, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return obj(t, string(m))
}

func TestGetPutResetFlow(t *testing.T) {
	r := newRig(t, false)
	c := r.dial(t)

	// No row: {} (and no memories table is fine while there is no row).
	w, err := r.do(t, r.svc.Get, "GET", "")
	if err != nil || w.Body.String() != `{}` {
		t.Fatalf("empty GET: %v %s", err, w.Body.String())
	}
	// No memories table: PUT defers to Node (its memoryService answers).
	if _, err := r.do(t, r.svc.Put, "PUT", `{"theme":"dark"}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("no memories table: %v", err)
	}
	if _, err := r.db.Exec(`CREATE TABLE memories (id TEXT PRIMARY KEY); CREATE TABLE memory_metadata (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}

	w, err = r.do(t, r.svc.Put, "PUT", `{"theme":"dark","network":{"timeout":1}}`)
	if err != nil || w.Code != 200 {
		t.Fatalf("PUT: %v %d %s", err, w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != `{"theme":"dark","network":{"timeout":5000},"needsEmbeddingRebuild":false}` {
		t.Fatalf("PUT body %s", got)
	}
	// Node heard of it before the clients did, with the secret.
	calls := r.node.take()
	if len(calls) != 1 || calls[0] != `/__alma_go/settings-written s3cret {"previous":{},"current":{"theme":"dark","network":{"timeout":5000}}}` {
		t.Fatalf("bridge calls %q", calls)
	}
	m := readMsg(t, c)
	if m.Val("type") != "settings_updated" || js(m.Val("data")) != `{"theme":"dark","network":{"timeout":5000}}` {
		t.Fatalf("broadcast %s", js(m))
	}

	w, _ = r.do(t, r.svc.Put, "PUT", `{"network":{"proxy":"x"}}`)
	if got := w.Body.String(); got != `{"theme":"dark","network":{"timeout":5000,"proxy":"x"},"needsEmbeddingRebuild":false}` {
		t.Fatalf("merge %s", got)
	}
	r.node.take()
	readMsg(t, c)

	w, _ = r.do(t, r.svc.Get, "GET", "")
	if got := w.Body.String(); got != `{"theme":"dark","network":{"timeout":5000,"proxy":"x"},"needsEmbeddingRebuild":false}` {
		t.Fatalf("GET %s", got)
	}

	// The image-only guard answers 400 and writes nothing.
	w, _ = r.do(t, r.svc.Put, "PUT", `{"chat":{"defaultModel":"openai:dall-e-3"}}`)
	if w.Code != 400 || len(r.node.take()) != 0 {
		t.Fatalf("image guard: %d %s", w.Code, w.Body.String())
	}

	w, _ = r.do(t, r.svc.Reset, "POST", "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("reset %d %s", w.Code, w.Body.String())
	}
	if calls := r.node.take(); len(calls) != 1 || !strings.HasSuffix(calls[0], `{"reset":true}`) {
		t.Fatalf("reset bridge %q", calls)
	}
	w, _ = r.do(t, r.svc.Reset, "POST", "")
	if w.Code != 404 || w.Body.String() != `{"error":"No settings found to reset"}` {
		t.Fatalf("second reset %d %s", w.Code, w.Body.String())
	}
}

func TestNeedsEmbeddingRebuild(t *testing.T) {
	r := newRig(t, true)
	if _, err := r.db.Exec(`INSERT INTO memories VALUES ('m1'); INSERT INTO memory_metadata VALUES ('embedding_model','text-embedding-3-small')`); err != nil {
		t.Fatal(err)
	}
	w, _ := r.do(t, r.svc.Put, "PUT", `{"memory":{"embeddingModel":"openai:text-embedding-3-large"}}`)
	if !strings.HasSuffix(w.Body.String(), `"needsEmbeddingRebuild":true}`) {
		t.Fatalf("%s", w.Body.String())
	}
	w, _ = r.do(t, r.svc.Get, "GET", "")
	if !strings.HasSuffix(w.Body.String(), `"needsEmbeddingRebuild":true}`) {
		t.Fatalf("%s", w.Body.String())
	}
	// A truthy non-string model is a TypeError in Node: defer.
	if _, err := r.do(t, r.svc.Put, "PUT", `{"memory":{"embeddingModel":1}}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("%v", err)
	}
}

func TestDefers(t *testing.T) {
	r := newRig(t, true)
	for _, body := range []string{``, `[1]`, `{"a":`, `null`} {
		if _, err := r.do(t, r.svc.Put, "PUT", body); !errors.Is(err, httpx.ErrDefer) {
			t.Errorf("%q: %v", body, err)
		}
	}
	if _, err := r.db.Exec(`INSERT INTO app_settings VALUES ('default','[1]','t','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.do(t, r.svc.Get, "GET", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Errorf("array row: %v", err)
	}
	r.svc.DB = func() *sql.DB { return nil }
	if _, err := r.do(t, r.svc.Get, "GET", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Errorf("no db: %v", err)
	}
}

// theme_preview goes to every other client, with a fresh timestamp, and
// nowhere else; other messages are dropped.
func TestThemePreviewRelay(t *testing.T) {
	r := newRig(t, true)
	a := r.dial(t)
	b := r.dial(t)
	for i := 0; i < 100 && r.ch.Clients() < 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	ctx := context.Background()
	_ = a.Write(ctx, websocket.MessageText, []byte(`{"type":"ignored"}`))
	_ = a.Write(ctx, websocket.MessageText, []byte(`not json`))
	_ = a.Write(ctx, websocket.MessageText, []byte(`{"type":"theme_preview","themeId":"x","timestamp":"old"}`))
	m := readMsg(t, b)
	if m.Val("type") != "theme_preview" || m.Val("themeId") != "x" || m.Val("timestamp") == "old" {
		t.Fatalf("%s", js(m))
	}
	if keys := m.Keys(); strings.Join(keys, ",") != "type,themeId,timestamp" {
		t.Fatalf("key order %v", keys)
	}
	rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if _, msg, err := a.Read(rctx); err == nil {
		t.Fatalf("the sender got %s", msg)
	}
}

// The first switch of embedding model, on memories never rebuilt, asks for a
// rebuild too: nothing had written down which model their vectors are from.
func TestFirstModelSwitchNeedsRebuild(t *testing.T) {
	const (
		small = `{"memory":{"embeddingModel":"__local__:multilingual-e5-small"}}`
		other = `{"memory":{"embeddingModel":"__local__:all-MiniLM-L6-v2"}}`
	)
	setup := func(t *testing.T, before string, vectors bool) *rig {
		r := newRig(t, true)
		if _, err := r.db.Exec(`CREATE TABLE memory_embeddings (memory_id TEXT PRIMARY KEY, embedding BLOB); INSERT INTO memories VALUES ('m1')`); err != nil {
			t.Fatal(err)
		}
		if _, err := r.do(t, r.svc.Put, "PUT", before); err != nil {
			t.Fatal(err)
		}
		if vectors {
			if _, err := r.db.Exec(`INSERT INTO memory_embeddings VALUES ('m1', x'00')`); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	needs := func(t *testing.T, r *rig, method, body string, want bool) {
		t.Helper()
		h := r.svc.Get
		if method == "PUT" {
			h = r.svc.Put
		}
		w, err := r.do(t, h, method, body)
		if err != nil || obj(t, w.Body.String()).Val("needsEmbeddingRebuild") != want {
			t.Fatalf("%s %s: want %v, got %v %s", method, body, want, err, w.Body.String())
		}
	}
	t.Run("switch", func(t *testing.T) {
		r := setup(t, small, true)
		needs(t, r, "PUT", `{"theme":"dark","memory":{"enabled":true}}`, false)
		needs(t, r, "PUT", other, true)
		needs(t, r, "GET", "", true) // still, when Settings opens again
		needs(t, r, "PUT", small, false)
		needs(t, r, "GET", "", false) // back to the model they are from
	})
	t.Run("from the default", func(t *testing.T) {
		r := setup(t, `{}`, true)
		needs(t, r, "PUT", small, true)
		needs(t, r, "PUT", `{"memory":{"embeddingModel":""}}`, false)
		needs(t, r, "GET", "", false) // the default again, named or not
	})
	t.Run("naming the default", func(t *testing.T) {
		needs(t, setup(t, `{}`, true), "PUT", `{"memory":{"embeddingModel":"openai:text-embedding-3-small"}}`, false)
	})
	t.Run("no vectors", func(t *testing.T) {
		r := setup(t, small, false)
		needs(t, r, "PUT", other, false)
		needs(t, r, "GET", "", false)
	})
}
