package embeddings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]', available_models TEXT NOT NULL DEFAULT '[]', api_key TEXT NOT NULL, base_url TEXT, api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT, image_generation_mode TEXT, api_format TEXT, acp_command TEXT, acp_args TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT, acp_api_provider_id TEXT, acp_model_mapping TEXT, acp_env TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);`

func addProvider(t *testing.T, db *sql.DB, id, typ, key string, base any, enabled int, created string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO providers (id, name, type, api_key, base_url, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, id, typ, key, base, enabled, created, created); err != nil {
		t.Fatal(err)
	}
}

func setModel(t *testing.T, db *sql.DB, settings string) {
	t.Helper()
	if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, settings); err != nil {
		t.Fatal(err)
	}
}

func resolve(t *testing.T, db *sql.DB) string {
	t.Helper()
	p, err := Resolve(context.Background(), db)
	if err != nil {
		return "ERR " + err.Error()
	}
	if p == nil {
		return "nil"
	}
	return p.Type + "|" + p.APIKey + "|" + p.BaseURL + "|" + p.Model
}

func TestResolve(t *testing.T) {
	db := routetest.DB(t, schema)
	if got := resolve(t, db); got != "nil" {
		t.Fatal(got)
	}
	// A custom provider alone, with no model named for it: none.
	addProvider(t, db, "c1", "custom", "", "http://127.0.0.1:11434/v1", 1, "2026-01-01")
	if got := resolve(t, db); got != "nil" {
		t.Fatal(got)
	}
	setModel(t, db, `{"memory":{"embeddingModel":"c1:nomic"}}`)
	if got := resolve(t, db); got != "custom||http://127.0.0.1:11434/v1|nomic" {
		t.Fatal(got)
	}
	// Google beats custom; openrouter beats google; aihubmix beats both; openai beats all.
	addProvider(t, db, "g", "google", "gk", nil, 1, "2026-01-02")
	setModel(t, db, `{"memory":{"embeddingModel":"text-embedding-004"}}`)
	if got := resolve(t, db); got != "google|gk||text-embedding-004" {
		t.Fatal(got)
	}
	addProvider(t, db, "or", "openrouter", "ok", "", 1, "2026-01-03")
	if got := resolve(t, db); got != "openai|ok|https://openrouter.ai/api/v1|text-embedding-004" {
		t.Fatal(got)
	}
	addProvider(t, db, "ah", "aihubmix", "ak", "https://aihubmix.com/v1/", 1, "2026-01-04")
	if got := resolve(t, db); got != "openai|ak|https://api.inferera.com/v1|text-embedding-004" {
		t.Fatal(got)
	}
	addProvider(t, db, "oa-off", "openai", "x", nil, 0, "2026-01-06")
	addProvider(t, db, "oa", "openai", "sk", "ftp://x", 1, "2026-01-05")
	if got := resolve(t, db); got != "ERR "+ErrNode.Error() {
		// A scheme Go does not vouch for.
		t.Fatal(got)
	}
	if _, err := db.Exec(`UPDATE providers SET base_url = 'not a url' WHERE id = 'oa'`); err != nil {
		t.Fatal(err)
	}
	if got := resolve(t, db); got != "openai|sk||text-embedding-004" {
		t.Fatal(got)
	}
	// A configured provider wins when it has credentials.
	setModel(t, db, `{"memory":{"embeddingModel":"g:gemini-embedding-001"}}`)
	if got := resolve(t, db); got != "google|gk||gemini-embedding-001" {
		t.Fatal(got)
	}
	setModel(t, db, `{"memory":{"embeddingModel":"__local__:bge-small"}}`)
	if got := resolve(t, db); got != "local|||bge-small" {
		t.Fatal(got)
	}
	// Magpie runs OpenAI's models by its own names; one saved before its list
	// had them is that one, chosen or not (X: @OoopsHh).
	if _, err := db.Exec(`UPDATE providers SET available_models = '[{"id":"openai/text-embedding-3-small","capabilities":{"embedding":true}}]' WHERE id IN ('oa', 'c1')`); err != nil {
		t.Fatal(err)
	}
	setModel(t, db, `{"memory":{"embeddingModel":"c1:text-embedding-3-small"}}`)
	if got := resolve(t, db); got != "custom||http://127.0.0.1:11434/v1|openai/text-embedding-3-small" {
		t.Fatal(got)
	}
	setModel(t, db, `{"memory":{}}`)
	if got := resolve(t, db); got != "openai|sk||openai/text-embedding-3-small" {
		t.Fatal(got)
	}
	if _, err := db.Exec(`UPDATE providers SET available_models = '[]'`); err != nil {
		t.Fatal(err)
	}
	// Non-string model: defaults.
	setModel(t, db, `{"memory":{"embeddingModel":5}}`)
	if got := resolve(t, db); got != "openai|sk||text-embedding-3-small" {
		t.Fatal(got)
	}
}

func TestEmbedOpenAI(t *testing.T) {
	var gotAuth, gotBody, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if strings.Contains(gotBody, "fail") {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,-0,1e-7,2.5e+21]}]}`))
	}))
	defer srv.Close()
	db := routetest.DB(t, schema)
	dbf := func() *sql.DB { return db }
	p := &Provider{Type: "openai", APIKey: "sk", BaseURL: srv.URL + "/v1", Model: "m"}
	res, err := Embed(context.Background(), dbf, p, "héllo")
	if err != nil {
		t.Fatal(err)
	}
	if res.JSON != `[0.1,0,1e-7,2.5e+21]` || gotAuth != "Bearer sk" || gotPath != "/v1/embeddings" || gotBody != `{"input":"héllo","model":"m"}` {
		t.Fatal(res.JSON, gotAuth, gotPath, gotBody)
	}
	res, err = Embed(context.Background(), dbf, p, "fail")
	if err != nil || !res.Failed || res.Message != `Embedding API error: 401 - {"error":"bad key"}` {
		t.Fatal(err, res)
	}
	p.APIKey = ""
	if _, err := Embed(context.Background(), dbf, p, "x"); err != nil || gotAuth != "" {
		t.Fatal(err, gotAuth)
	}
	if _, err := Embed(context.Background(), dbf, &Provider{Type: "local", Model: "bge"}, "x"); err != ErrNode {
		t.Fatal(err)
	}
}

func TestEmbedGoogleAndOddAnswers(t *testing.T) {
	answer := `{"embedding":{"values":[1,2]}}`
	var gotURL, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.URL.String()
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	db := routetest.DB(t, schema)
	dbf := func() *sql.DB { return db }
	p := &Provider{Type: "google", APIKey: "gk", BaseURL: srv.URL, Model: "text-embedding-004"}
	res, err := Embed(context.Background(), dbf, p, "q")
	if err != nil || res.JSON != `[1,2]` || gotURL != "/models/text-embedding-004:embedContent?key=gk" ||
		gotBody != `{"model":"models/text-embedding-004","content":{"parts":[{"text":"q"}]}}` {
		t.Fatal(err, res, gotURL, gotBody)
	}
	for _, a := range []string{`{}`, `not json`, `{"embedding":{"values":["1"]}}`} {
		answer = a
		if _, err := Embed(context.Background(), dbf, p, "q"); err != ErrNode {
			t.Fatal(a, err)
		}
	}
}

func TestMemoryEmbedder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		_, _ = w.Write([]byte(`{"data":[{"embedding":[3,4,5]}]}`))
	}))
	defer srv.Close()
	db := routetest.DB(t, schema)
	nodeCalls := 0
	node := func(context.Context, *string) (*nodebridge.MemoryEmbedding, error) {
		nodeCalls++
		return &nodebridge.MemoryEmbedding{JSON: "[9]", Dims: 1}, nil
	}
	e := MemoryEmbedder(func() *sql.DB { return db }, node, nil)
	text := "hi"
	if m, _ := e(context.Background(), &text); !m.NoProvider {
		t.Fatal(m)
	}
	addProvider(t, db, "oa", "openai", "sk", srv.URL+"/v1", 1, "2026-01-01")
	if m, _ := e(context.Background(), nil); m.NoProvider || m.JSON != "" {
		t.Fatal(m)
	}
	if m, _ := e(context.Background(), &text); m.JSON != "[3,4,5]" || m.Dims != 3 || nodeCalls != 0 {
		t.Fatal(m, nodeCalls)
	}
	setModel(t, db, `{"memory":{"embeddingModel":"__local__:bge"}}`)
	if m, _ := e(context.Background(), &text); m.JSON != "[9]" || nodeCalls != 1 {
		t.Fatal(m, nodeCalls)
	}
	// No database yet: Node.
	e = MemoryEmbedder(func() *sql.DB { return nil }, node, nil)
	if m, _ := e(context.Background(), &text); m.JSON != "[9]" || nodeCalls != 2 {
		t.Fatal(m, nodeCalls)
	}
}

// G263: a local model Go can run is run in Go, its float32 vector
// written as JSON.stringify(Array.from(Float32Array)) writes it; a model
// it cannot run goes to Node.
func TestLocalInGo(t *testing.T) {
	db := routetest.DB(t, schema)
	nodeCalls := 0
	node := func(context.Context, *string) (*nodebridge.MemoryEmbedding, error) {
		nodeCalls++
		return &nodebridge.MemoryEmbedding{JSON: "[9]", Dims: 1}, nil
	}
	var asked []string
	run := func(_ context.Context, model, text string) ([]float32, error) {
		asked = append(asked, model+"|"+text)
		if model != "multilingual-e5-small" {
			return nil, errors.New("Node's")
		}
		return []float32{0.1, -0.25, 1}, nil
	}
	setModel(t, db, `{"memory":{"embeddingModel":"__local__:multilingual-e5-small"}}`)
	text := "hi"
	e := MemoryEmbedder(func() *sql.DB { return db }, node, run)
	if m, _ := e(context.Background(), nil); m.NoProvider || m.JSON != "" || len(asked) != 0 {
		t.Fatal(m, asked) // a probe embeds nothing
	}
	if m, _ := e(context.Background(), &text); m.JSON != "[0.10000000149011612,-0.25,1]" || m.Dims != 3 || nodeCalls != 0 {
		t.Fatal(m, nodeCalls)
	}
	via := EmbedVia(func() *sql.DB { return db }, node, run)
	if m, _ := via(context.Background(), &Provider{Type: "local", Model: "multilingual-e5-small"}, "x"); m.Dims != 3 || nodeCalls != 0 {
		t.Fatal(m, nodeCalls)
	}
	if m, _ := via(context.Background(), &Provider{Type: "local", Model: "bge-small-en-v1.5"}, "x"); m.JSON != "[9]" || nodeCalls != 1 {
		t.Fatal(m, nodeCalls)
	}
	setModel(t, db, `{"memory":{"embeddingModel":"__local__:bge"}}`)
	if m, _ := e(context.Background(), &text); m.JSON != "[9]" || nodeCalls != 2 {
		t.Fatal(m, nodeCalls)
	}
	if want := []string{"multilingual-e5-small|hi", "multilingual-e5-small|x", "bge-small-en-v1.5|x", "bge|hi"}; strings.Join(asked, ",") != strings.Join(want, ",") {
		t.Fatal(asked)
	}
	// A NaN (no finite vector) is not stored from Go.
	nan := func(context.Context, string, string) ([]float32, error) { return []float32{float32(math.NaN())}, nil }
	if m, _ := EmbedVia(func() *sql.DB { return db }, node, nan)(context.Background(), &Provider{Type: "local"}, "x"); m.JSON != "[9]" {
		t.Fatal(m)
	}
}
