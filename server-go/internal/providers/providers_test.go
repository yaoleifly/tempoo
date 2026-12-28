package providers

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

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/modelcaps"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

// fakeCaps answers capability ops: forApi(Sync) → {"auto": "<type>:<id>"},
// withOverrides(Sync) → the auto capabilities with the user's on top and
// "merged": true.
type fakeCaps struct{}

func (fakeCaps) Run(_ context.Context, _ bool, ops []modelcaps.Op) ([]any, error) {
	var res []any
	for _, op := range ops {
		o := jsonx.NewObject()
		if strings.HasPrefix(op.Fn, "forApi") {
			o.Set("auto", op.ProviderType+":"+op.ModelID)
		} else {
			var opts any
			if op.Options != nil {
				opts = op.Options
			}
			if a, ok := jsonx.AsObject(propOf(opts, "autoCapabilities")); ok {
				o = a.Clone()
			}
			if u, ok := jsonx.AsObject(propOf(opts, "userCapabilities")); ok {
				for _, k := range u.Keys() {
					o.Set(k, u.Val(k))
				}
			}
			o.Set("merged", true)
		}
		res = append(res, o)
	}
	return res, nil
}

// fakeNode answers the bridge.
type fakeNode struct {
	mu      sync.Mutex
	written int
}

func (f *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	out := jsonx.NewObject()
	switch r.URL.Path {
	case "/__alma_go/plugin-providers", "/__alma_go/plugin-models":
		out.Set("data", []any{})
	case "/__alma_go/providers-written":
		f.mu.Lock()
		f.written++
		f.mu.Unlock()
	default:
		w.WriteHeader(404)
		return
	}
	w.Write(jsonx.Marshal(out))
}

// upstream is a provider API that records each request.
type upstream struct {
	mu     sync.Mutex
	reqs   []*http.Request
	handle func(w http.ResponseWriter, r *http.Request)
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.reqs = append(u.reqs, r.Clone(r.Context()))
	h := u.handle
	u.mu.Unlock()
	h(w, r)
}

func (u *upstream) take() []*http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	r := u.reqs
	u.reqs = nil
	return r
}

type rig struct {
	svc  *Service
	reg  *router.Registry
	db   *sql.DB
	node *fakeNode
	up   *upstream
	url  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cols := make([]string, len(columns))
	for i, c := range columns {
		cols[i] = c.name
		if c.key == "id" {
			cols[i] += " PRIMARY KEY"
		}
	}
	schema := `CREATE TABLE providers (` + strings.Join(cols, ", ") + `);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	node := &fakeNode{}
	ns := httptest.NewServer(node)
	t.Cleanup(ns.Close)
	up := &upstream{handle: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }}
	us := httptest.NewServer(up)
	t.Cleanup(us.Close)
	svc := &Service{DB: func() *sql.DB { return db }, Bridge: nodebridge.New(func() string { return strings.TrimPrefix(ns.URL, "http://") }, "s"), Caps: fakeCaps{}}
	reg := router.New("all")
	svc.Register(reg)
	svc.fetch.sleep = func(time.Duration) {}
	return &rig{svc: svc, reg: reg, db: db, node: node, up: up, url: us.URL}
}

// insert adds a provider row; vals maps column keys to driver values.
func (r *rig) insert(t *testing.T, vals map[string]any) {
	t.Helper()
	base := map[string]any{"name": "P", "models": "[]", "availableModels": "[]", "apiKey": "k", "enabled": 1, "createdAt": "2026-01-01T00:00:00.000Z", "updatedAt": "2026-01-01T00:00:00.000Z"}
	for k, v := range vals {
		base[k] = v
	}
	var names, marks []string
	var args []any
	for k, v := range base {
		names = append(names, `"`+columnByKey[k].name+`"`)
		marks = append(marks, "?")
		args = append(args, v)
	}
	if _, err := r.db.Exec(`insert into providers (`+strings.Join(names, ",")+`) values (`+strings.Join(marks, ",")+`)`, args...); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) do(t *testing.T, method, path, body string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rt := r.reg.Lookup(req)
	if rt == nil {
		t.Fatalf("%s %s: no route", method, path)
	}
	b, over, _ := httpx.ReadBody(req, httpx.BodyLimit)
	w := httptest.NewRecorder()
	return w, rt.Handler(w, req, b, over)
}

func (r *rig) fetchModels(t *testing.T, id string) (int, *jsonx.Object) {
	t.Helper()
	w, err := r.do(t, "POST", "/api/providers/"+id+"/models/fetch", "")
	if err != nil {
		t.Fatalf("fetch %s: %v", id, err)
	}
	v, err := jsonx.Parse(w.Body.Bytes())
	if err != nil {
		t.Fatalf("fetch %s: %s", id, w.Body.String())
	}
	o, _ := jsonx.AsObject(v)
	return w.Code, o
}

func (r *rig) stored(t *testing.T, id string) string {
	t.Helper()
	var s string
	if err := r.db.QueryRow(`select available_models from providers where id = ?`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFetchAuthHeadersPerType(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.URL.Path, "/v1beta/") {
			w.Write([]byte(`{"models":[{"name":"models/gemini-x","displayName":"Gemini X","supportedGenerationMethods":["generateContent"]}]}`))
			return
		}
		w.Write([]byte(`{"data":[{"id":"m1","context_length":1000,"supported_reasoning_levels":["high","low"]},{"id":""},null,{"id":5}]}`))
	}
	r.insert(t, map[string]any{"id": "oa", "type": "openai", "baseURL": r.url + "/v1", "apiKey": "sk-oa"})
	r.insert(t, map[string]any{"id": "an", "type": "anthropic", "baseURL": r.url + "/v1", "apiKey": "sk-an"})
	r.insert(t, map[string]any{"id": "go", "type": "google", "baseURL": r.url + "/v1beta/", "apiKey": "g k"[:1]})
	r.insert(t, map[string]any{"id": "cu", "type": "custom", "baseURL": r.url + "/gw/", "apiKey": "sk-cu", "apiFormat": "anthropic", "customHeaders": `{"X-Extra":"1","Content-Type":"text/x"}`})

	code, o := r.fetchModels(t, "oa")
	if code != 200 || jsonx.MarshalString(o) != `{"data":["m1"],"models":[{"id":"m1","name":"m1","capabilities":{"auto":"openai:m1","reasoning":true,"reasoningLevels":["low","high"],"contextWindow":1000,"merged":true},"autoDetectedCapabilities":{"auto":"openai:m1","reasoning":true,"reasoningLevels":["low","high"],"contextWindow":1000}}]}` {
		t.Fatalf("openai: %d %s", code, jsonx.MarshalString(o))
	}
	q := r.up.take()
	if len(q) != 1 || q[0].URL.Path != "/v1/models" || q[0].Header.Get("Authorization") != "Bearer sk-oa" || q[0].Header.Get("Content-Type") != "application/json" {
		t.Fatalf("openai request: %+v", q)
	}
	// Loopback: no configured User-Agent, undici's own.
	if ua := q[0].Header.Get("User-Agent"); ua != "node" {
		t.Errorf("loopback User-Agent: %q", ua)
	}

	// anthropic: data.data?.map(m => m.id) meets null → TypeError → a
	// custom base URL gets an error Node phrases with V8's text: defer.
	if _, err := r.do(t, "POST", "/api/providers/an/models/fetch", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("anthropic with a null item: %v", err)
	}
	q = r.up.take()
	if len(q) != 1 || q[0].Header.Get("x-api-key") != "sk-an" || q[0].Header.Get("anthropic-version") != "2023-06-01" {
		t.Fatalf("anthropic request: %+v", q)
	}

	code, o = r.fetchModels(t, "go")
	if code != 200 || jsonx.MarshalString(o.Val("models")) != `[{"id":"gemini-x","name":"Gemini X","capabilities":{"auto":"google:gemini-x","streaming":true,"merged":true},"autoDetectedCapabilities":{"auto":"google:gemini-x","streaming":true}}]` {
		t.Fatalf("google: %d %s", code, jsonx.MarshalString(o))
	}
	q = r.up.take()
	if len(q) != 1 || q[0].URL.Path != "/v1beta/models" || q[0].URL.RawQuery != "key=g" || q[0].Header.Get("x-goog-api-key") != "g" {
		t.Fatalf("google request: %+v", q)
	}

	code, o = r.fetchModels(t, "cu")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["m1"]` {
		t.Fatalf("custom: %d %s", code, jsonx.MarshalString(o))
	}
	q = r.up.take()
	if len(q) != 1 || q[0].URL.Path != "/gw/models" || q[0].Header.Get("x-api-key") != "sk-cu" || q[0].Header.Get("Authorization") != "" ||
		q[0].Header.Get("X-Extra") != "1" || q[0].Header.Get("Content-Type") != "text/x" {
		t.Fatalf("custom request: %+v", q[0].Header)
	}
	if !strings.Contains(jsonx.MarshalString(o), `"auto":"anthropic:m1"`) {
		t.Errorf("custom anthropic-format capabilities: %s", jsonx.MarshalString(o))
	}
}

func TestFetchCustomFallsBackWithWarning(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(404) }
	r.insert(t, map[string]any{"id": "cu", "type": "custom", "baseURL": r.url + "/api", "availableModels": `[{"id":"man","name":"Manual","isManual":true,"capabilityOverrides":{"vision":true}},{"id":"old"},{"id":""}]`})
	code, o := r.fetchModels(t, "cu")
	want := `{"warning":"Could not list models from the provider (HTTP 404: Not Found). Showing previously stored models — add model names manually if the list is incomplete.","data":["man","old"],"models":[{"id":"man","name":"Manual","capabilities":{"auto":"custom:man","vision":true,"merged":true},"autoDetectedCapabilities":{"auto":"custom:man"}},{"id":"old","name":"old","capabilities":{"auto":"custom:old","merged":true},"autoDetectedCapabilities":{"auto":"custom:old"}}]}`
	if code != 200 || jsonx.MarshalString(o) != want {
		t.Fatalf("got %d %s", code, jsonx.MarshalString(o))
	}
	q := r.up.take()
	if len(q) != 2 || q[0].URL.Path != "/api/models" || q[1].URL.Path != "/api/v1/models" {
		t.Fatalf("candidates: %d", len(q))
	}
	// Re-fetched models keep the stored overrides.
	if got := r.stored(t, "cu"); got != `[{"id":"man","name":"Manual","capabilities":{"auto":"custom:man"},"capabilityOverrides":{"vision":true}},{"id":"old","name":"old","capabilities":{"auto":"custom:old"}}]` {
		t.Fatalf("stored: %s", got)
	}

	// A versioned base tries /models only.
	r.insert(t, map[string]any{"id": "cv", "type": "custom", "baseURL": r.url + "/v2beta"})
	code, o = r.fetchModels(t, "cv")
	if code != 200 || len(r.up.take()) != 1 || jsonx.MarshalString(o.Val("data")) != `[]` {
		t.Fatalf("versioned: %d %s", code, jsonx.MarshalString(o))
	}
	// No base URL.
	r.insert(t, map[string]any{"id": "cn", "type": "custom"})
	if code, o = r.fetchModels(t, "cn"); code != 400 || o.Val("error") != "Base URL is required for custom providers" {
		t.Fatalf("no base: %d %s", code, jsonx.MarshalString(o))
	}
}

// Magpie asked with X-Magpie-Drawers lists a model that both chats and
// draws twice under one id (a chat item, then a kind "image" one): it is
// stored once, the first item's (X: @iamforu_).
func TestFetchKeepsOneModelPerID(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Write([]byte(`{"data":[` +
			`{"id":"ai-studio/gemini-3.1-flash-image","display_name":"Nano Banana 2","context_length":65536,"modalities":{"input":["text","image"],"output":["text","image"]}},` +
			`{"id":"auto/gpt-6-sol","display_name":"GPT-6 Sol"},` +
			`{"id":"ai-studio/gemini-3.1-flash-image","display_name":"Nano Banana 2","kind":"image","modalities":{"input":["text","image"],"output":["image"]}}]}`))
	}
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/v1", "apiKey": "magpie-alma"})
	code, o := r.fetchModels(t, "magpie")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["ai-studio/gemini-3.1-flash-image","auto/gpt-6-sol"]` {
		t.Fatalf("fetch: %d %s", code, jsonx.MarshalString(o))
	}
	// and the ones it embeds with are asked for apart
	if q := r.up.take(); len(q) != 2 || q[0].Header.Get(MagpieDrawersHeader) != "1" || q[1].URL.RawQuery != "kind=embedding" {
		t.Fatalf("request: %+v", q)
	}
	got := r.stored(t, "magpie")
	if strings.Count(got, `"id":"ai-studio/gemini-3.1-flash-image"`) != 1 || !strings.Contains(got, `"contextWindow":65536`) || !strings.Contains(got, `"imageOutput":true`) {
		t.Fatalf("stored: %s", got)
	}
}

// Discord: xinmm — Magpie /v1/models returns magpie_label and display_name;
// fetching a custom/OpenAI gateway provider keeps the label as name instead of id.
func TestFetchCustomGatewayModelNames(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Write([]byte(`{"data":[` +
			`{"id":"siliconflow/Qwen/Qwen3.5-35B-A3B","display_name":"Qwen3.5 35B-A3B","magpie_label":"Qwen3.5 35B-A3B · SiliconFlow"},` +
			`{"id":"custom/model-a","name":"custom/model-a","display_name":"Model A"},` +
			`{"id":"custom/model-b","displayName":"Model B"},` +
			`{"id":"custom/model-c"}]}`))
	}
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/v1", "apiKey": "magpie-alma"})
	code, o := r.fetchModels(t, "magpie")
	if code != 200 {
		t.Fatalf("fetch: %d %s", code, jsonx.MarshalString(o))
	}
	models, _ := o.Val("models").([]any)
	got := map[string]string{}
	for _, e := range models {
		m, _ := jsonx.AsObject(e)
		id, _ := m.Val("id").(string)
		name, _ := m.Val("name").(string)
		got[id] = name
	}
	want := map[string]string{
		"siliconflow/Qwen/Qwen3.5-35B-A3B": "Qwen3.5 35B-A3B · SiliconFlow",
		"custom/model-a":                   "Model A",
		"custom/model-b":                   "Model B",
		"custom/model-c":                   "custom/model-c",
	}
	for id, wn := range want {
		if got[id] != wn {
			t.Errorf("model %q name = %q, want %q", id, got[id], wn)
		}
	}
}

func TestFetchStatusHandling(t *testing.T) {
	r := newRig(t)
	status := 401
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte("nope"))
	}
	r.insert(t, map[string]any{"id": "ms", "type": "moonshot", "baseURL": r.url})
	code, o := r.fetchModels(t, "ms")
	if code != 401 || jsonx.MarshalString(o) != `{"error":"Failed to fetch models: 401 Unauthorized","details":"nope"}` {
		t.Fatalf("moonshot: %d %s", code, jsonx.MarshalString(o))
	}

	// deepseek falls back after the retries (3 by default: 4 requests).
	status = 503
	r.up.take()
	r.insert(t, map[string]any{"id": "ds", "type": "deepseek", "baseURL": r.url})
	code, o = r.fetchModels(t, "ds")
	if code != 200 || jsonx.MarshalString(o.Val("data")) != `["deepseek-flash","deepseek-v4-pro"]` {
		t.Fatalf("deepseek: %d %s", code, jsonx.MarshalString(o))
	}
	if n := len(r.up.take()); n != 4 {
		t.Errorf("deepseek attempts: %d", n)
	}

	// zai's fallback names.
	r.insert(t, map[string]any{"id": "zai", "type": "zai-coding-plan", "baseURL": r.url})
	if _, o = r.fetchModels(t, "zai"); !strings.Contains(jsonx.MarshalString(o), `"name":"GLM 4.7"`) {
		t.Fatalf("zai: %s", jsonx.MarshalString(o))
	}

	// kimi: capabilities from the listing, no lookup.
	status = 200
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Write([]byte(`{"data":[{"id":"k2","display_name":"K2","supports_video_in":true,"context_length":null}]}`))
	}
	r.insert(t, map[string]any{"id": "ki", "type": "kimi-coding-plan", "baseURL": r.url})
	code, o = r.fetchModels(t, "ki")
	if code != 200 || jsonx.MarshalString(o.Val("models")) != `[{"id":"k2","name":"K2","capabilities":{"streaming":true,"functionCalling":true,"vision":true,"reasoning":false,"contextWindow":null,"merged":true},"autoDetectedCapabilities":{"streaming":true,"functionCalling":true,"vision":true,"reasoning":false,"contextWindow":null}}]` {
		t.Fatalf("kimi: %d %s", code, jsonx.MarshalString(o))
	}

	// volcengine marks seedream as image output.
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Write([]byte(`{"data":[{"id":"Doubao-SeeDream-4"}]}`))
	}
	r.insert(t, map[string]any{"id": "vo", "type": "volcengine", "baseURL": r.url})
	if _, o = r.fetchModels(t, "vo"); !strings.Contains(jsonx.MarshalString(o), `"imageOutput":true`) {
		t.Fatalf("volcengine: %s", jsonx.MarshalString(o))
	}

	// Unknown and Node-only types.
	r.insert(t, map[string]any{"id": "un", "type": "nope"})
	if code, o = r.fetchModels(t, "un"); code != 400 || o.Val("error") != "Unsupported provider type" {
		t.Fatalf("unknown: %d", code)
	}
	r.insert(t, map[string]any{"id": "ah", "type": "aihubmix"})
	if _, err := r.do(t, "POST", "/api/providers/ah/models/fetch", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("aihubmix: %v", err)
	}
	if code, _ = r.fetchModels(t, "missing"); code != 404 {
		t.Fatalf("missing: %d", code)
	}
}

func TestFetchConnectionError(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{"id": "oa", "type": "openai", "baseURL": "http://127.0.0.1:1/v1"})
	code, o := r.fetchModels(t, "oa")
	msg, _ := o.Val("error").(string)
	if code != 500 || !strings.HasPrefix(msg, "Failed to connect to provider: ") {
		t.Fatalf("openai: %d %s", code, jsonx.MarshalString(o))
	}
	r.insert(t, map[string]any{"id": "ol", "type": "ollama", "baseURL": "http://127.0.0.1:1/v1"})
	code, o = r.fetchModels(t, "ol")
	msg, _ = o.Val("error").(string)
	if code != 500 || !strings.HasPrefix(msg, "Failed to connect to Ollama. Make sure Ollama is running at http://127.0.0.1:1/v1: ") {
		t.Fatalf("ollama: %d %s", code, jsonx.MarshalString(o))
	}
	// openai without a base URL would call api.openai.com: not here.
}

func TestPutModelsKeepsStoredFields(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{"id": "p", "type": "custom", "availableModels": `[{"id":"a","apiFormat":"anthropic","extraBody":{"x":1},"capabilities":{"vision":true},"capabilityOverrides":{"tools":true}}]`})
	w, err := r.do(t, "PUT", "/api/providers/p/models", `{"models":["a",{"id":"b"},3],"availableModels":[{"id":"a","name":"A","capabilityOverrides":null},{"id":"b","isManual":true,"extraBody":null},null,{"id":""}]}`)
	if err != nil || w.Code != 200 {
		t.Fatalf("put: %v %d %s", err, w.Code, w.Body.String())
	}
	if got := r.stored(t, "p"); got != `[{"id":"a","name":"A","apiFormat":"anthropic","extraBody":{"x":1},"capabilities":{"vision":true}},{"id":"b","isManual":true,"extraBody":null}]` {
		t.Fatalf("stored: %s", got)
	}
	var models string
	r.db.QueryRow(`select models from providers where id = 'p'`).Scan(&models)
	if models != `["a","b"]` {
		t.Fatalf("models: %s", models)
	}
	w, _ = r.do(t, "PUT", "/api/providers/p/models", `{"models":"x"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Models array is required") {
		t.Fatalf("bad models: %d %s", w.Code, w.Body.String())
	}
	if r.node.written != 2 {
		t.Errorf("usage cache drops: %d", r.node.written)
	}
}

func TestIDsOfData(t *testing.T) {
	parse := func(s string) any { v, _ := jsonx.Parse([]byte(s)); return v }
	for _, c := range []struct {
		in   string
		want string
		err  string
	}{
		{`{"data":[{"id":"a"},{"id":"b"}]}`, `["a","b"]`, ""},
		{`{}`, `[]`, ""},
		{`"str"`, `[]`, ""},
		{`null`, "", "thrown"},
		{`{"data":"x"}`, "", "thrown"},
		{`{"data":[null]}`, "", "thrown"},
		{`{"data":[{"id":1}]}`, "", "defer"},
	} {
		ids, err := idsOfData(parse(c.in), "data")
		var th *thrown
		switch {
		case c.err == "thrown" && !errors.As(err, &th):
			t.Errorf("%s: %v", c.in, err)
		case c.err == "defer" && !errors.Is(err, httpx.ErrDefer):
			t.Errorf("%s: %v", c.in, err)
		case c.err == "":
			l := make([]any, len(ids))
			for i, s := range ids {
				l[i] = s
			}
			if err != nil || jsonx.MarshalString(l) != c.want {
				t.Errorf("%s: %v %v", c.in, ids, err)
			}
		}
	}
}

func TestReasoningHints(t *testing.T) {
	for id, want := range map[string]bool{"gpt-5.6": true, "openai/gpt-6-mini": true, "gpt-5.5": false, "gpt-50": true, "xgpt-6": false, "GPT-7": true} {
		if got := inferReasoningLevels(id) != nil; got != want {
			t.Errorf("%s: %v", id, got)
		}
	}
	base := jsonx.NewObject()
	base.Set("reasoning", false)
	item, _ := jsonx.AsObject(func() any {
		v, _ := jsonx.Parse([]byte(`{"reasoning_levels":[{"effort":"max"},"low","bogus"],"max_input_tokens":0,"max_context_length":9,"max_completion_tokens":5}`))
		return v
	}())
	if got := jsonx.MarshalString(applyGatewayModelHints(base, item, false)); got != `{"reasoning":true,"reasoningLevels":["low","max"],"contextWindow":9,"maxOutputTokens":5}` {
		t.Errorf("hints: %s", got)
	}
	astraItem, _ := jsonx.AsObject(func() any {
		v, _ := jsonx.Parse([]byte(`{"supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"},{"effort":"persistent"}]}`))
		return v
	}())
	if got := jsonx.MarshalString(applyGatewayModelHints(jsonx.NewObject(), astraItem, false)); got != `{"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max","persistent"]}` {
		t.Errorf("astra hints: %s", got)
	}
}

func TestTimeoutMessage(t *testing.T) {
	if got := timeoutMessage(30000); got != "Request timeout: no response headers within 30s (network.timeout — Settings → Network → Request Timeout, 5–120s)" {
		t.Error(got)
	}
}

func TestModelsExcludesMagpieImageDrawer(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{
		"id":     "magpie",
		"name":   "magpie",
		"type":   "custom",
		"models": `["custom/qwen4-max","custom/doubao-seedream-5.5"]`,
		"availableModels": `[` +
			`{"id":"custom/qwen4-max","name":"Qwen4 Max · 电信"},` +
			`{"id":"custom/doubao-seedream-5.5","name":"doubao-seedream-5.5 · 电信","capabilityOverrides":{"imageOutput":true}}` +
			`]`,
	})
	r.insert(t, map[string]any{
		"id":              "openai",
		"name":            "OpenAI",
		"type":            "openai",
		"models":          `["gpt-image-2"]`,
		"availableModels": `[{"id":"gpt-image-2","name":"GPT Image 2","capabilityOverrides":{"imageOutput":true}}]`,
	})
	rec, err := r.do(t, http.MethodGet, "/api/models", "")
	if err != nil {
		t.Fatalf("/api/models err=%v", err)
	}
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"custom/qwen4-max"`) {
		t.Fatalf("expected magpie chat model in /api/models: %s", body)
	}
	if strings.Contains(body, `"custom/doubao-seedream-5.5"`) {
		t.Fatalf("magpie image drawer leaked into /api/models: %s", body)
	}
	if !strings.Contains(body, `"gpt-image-2"`) {
		t.Fatalf("non-magpie image model should remain in /api/models: %s", body)
	}
}
