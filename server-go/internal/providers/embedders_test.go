package providers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// magpieGateway answers as Magpie's gateway does: chat models at
// /v1/models (with the drawers when asked), the ones that embed only for
// ?kind=embedding.
func magpieGateway(embed func(w http.ResponseWriter)) func(w http.ResponseWriter, req *http.Request) {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path != "/v1/models" {
			w.WriteHeader(404)
			return
		}
		if req.URL.Query().Get("kind") == "embedding" {
			embed(w)
			return
		}
		w.Write([]byte(`{"data":[{"id":"codex/gpt-6.2-sol","magpie_label":"GPT-6.2 Sol","context_window":400000},` +
			`{"id":"openai/gpt-image-3","kind":"image","magpie_label":"GPT Image 3"}]}`))
	}
}

func embeddingRows(w http.ResponseWriter) {
	w.Write([]byte(`{"data":[{"id":"openai/gpt-image-3","kind":"image","magpie_label":"GPT Image 3"},` +
		`{"id":"openai/text-embedding-3-small","kind":"embedding","magpie_label":"text-embedding-3-small · OpenAI","context_window":8191},` +
		`{"id":"google/gemini-embedding-001","kind":"embedding","magpie_label":"Gemini Embedding · Google","native_endpoints":["/v1/embeddings"]}]}`))
}

func modelOf(t *testing.T, list, id string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(list))
	if err != nil {
		t.Fatal(err)
	}
	var found *jsonx.Object
	for _, e := range v.([]any) {
		if m, _ := jsonx.AsObject(e); m.Val("id") == id {
			if found != nil {
				t.Fatalf("%s is listed twice: %s", id, list)
			}
			found = m
		}
	}
	return found
}

func capsOf(t *testing.T, list, id string) *jsonx.Object {
	t.Helper()
	m := modelOf(t, list, id)
	if m == nil {
		t.Fatalf("%s is not listed: %s", id, list)
	}
	caps, _ := jsonx.AsObject(m.Val("capabilities"))
	if caps == nil {
		caps = jsonx.NewObject()
	}
	return caps
}

// Memory had no embedding model to pick through Magpie: a fetch asks for
// the ones it embeds with too, on Alma's own card, on an OpenAI provider at
// its address and on another computer's Magpie (X: @OoopsHh).
func TestFetchListsMagpieEmbedders(t *testing.T) {
	r := newRig(t)
	r.up.handle = magpieGateway(embeddingRows)
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/v1"})
	r.insert(t, map[string]any{"id": "oa", "type": "openai", "baseURL": r.url + "/v1", "apiKey": "sk-magpie-1"})
	r.insert(t, map[string]any{"id": "far", "type": "custom", "baseURL": r.url})
	for _, id := range []string{"magpie", "oa", "far"} {
		code, o := r.fetchModels(t, id)
		if code != 200 {
			t.Fatalf("%s: %d %s", id, code, jsonx.MarshalString(o))
		}
		got := r.stored(t, id)
		for _, m := range []string{"openai/text-embedding-3-small", "google/gemini-embedding-001"} {
			caps := capsOf(t, got, m)
			if caps.Val("embedding") != true || caps.Val("functionCalling") == true || caps.Val("imageOutput") == true {
				t.Errorf("%s: %s is stored as %s", id, m, jsonx.MarshalString(caps))
			}
			if modelOf(t, got, m).Val("apiFormat") != nil {
				t.Errorf("%s: %s has a chat format", id, m)
			}
		}
		if name := modelOf(t, got, "google/gemini-embedding-001").Val("name"); name != "Gemini Embedding · Google" {
			t.Errorf("%s: name %v", id, name)
		}
		if v := capsOf(t, got, "openai/text-embedding-3-small").Val("contextWindow"); v != 8191.0 {
			t.Errorf("%s: context window %v", id, v)
		}
		if caps := capsOf(t, got, "codex/gpt-6.2-sol"); caps.Val("embedding") != nil || caps.Val("functionCalling") != true {
			t.Errorf("%s: the chat model is stored as %s", id, jsonx.MarshalString(caps))
		}
		modelOf(t, got, "openai/gpt-image-3") // once
		// The answer the app reads next says so too, tools and all.
		w, err := r.do(t, "GET", "/api/providers/"+id+"/models", "")
		if err != nil {
			t.Fatal(err)
		}
		v, _ := jsonx.Parse(w.Body.Bytes())
		o, _ = jsonx.AsObject(v)
		if caps := capsOf(t, jsonx.MarshalString(o.Val("models")), "google/gemini-embedding-001"); caps.Val("embedding") != true || caps.Val("functionCalling") == true {
			t.Errorf("%s: served as %s", id, jsonx.MarshalString(caps))
		}
	}
}

// Nobody but Magpie is asked, and a Magpie that does not say leaves the
// models that embed as they were.
func TestFetchKeepsEmbeddersMagpieDoesNotName(t *testing.T) {
	known := `[{"id":"openai/text-embedding-3-small","name":"Small","capabilities":{"embedding":true}},` +
		`{"id":"google/gemini-embedding-001","name":"Gemini","capabilityOverrides":{"embedding":true}},` +
		`{"id":"openai/gone","name":"Gone"}]`
	for name, embed := range map[string]func(w http.ResponseWriter){
		"an error":       func(w http.ResponseWriter) { w.WriteHeader(502) },
		"not JSON":       func(w http.ResponseWriter) { w.Write([]byte("<html>")) },
		"none":           func(w http.ResponseWriter) { w.Write([]byte(`{"data":[]}`)) },
		"an older one's": func(w http.ResponseWriter) { w.Write([]byte(`{"data":[{"id":"codex/gpt-6.2-sol"}]}`)) },
	} {
		r := newRig(t)
		r.up.handle = magpieGateway(embed)
		r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/v1", "availableModels": known})
		if code, o := r.fetchModels(t, "magpie"); code != 200 {
			t.Fatalf("%s: %d %s", name, code, jsonx.MarshalString(o))
		}
		got := r.stored(t, "magpie")
		if capsOf(t, got, "openai/text-embedding-3-small").Val("embedding") != true {
			t.Errorf("%s: the gateway's word was lost: %s", name, got)
		}
		o, _ := jsonx.AsObject(modelOf(t, got, "google/gemini-embedding-001").Val("capabilityOverrides"))
		if o == nil || o.Val("embedding") != true {
			t.Errorf("%s: the user's word was lost: %s", name, got)
		}
		if modelOf(t, got, "openai/gone") != nil || modelOf(t, got, "codex/gpt-6.2-sol") == nil {
			t.Errorf("%s: chat models: %s", name, got)
		}
	}

	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) { w.Write([]byte(`{"data":[{"id":"m"}]}`)) }
	r.insert(t, map[string]any{"id": "lite", "type": "custom", "baseURL": r.url + "/v1"})
	r.fetchModels(t, "lite")
	if q := r.up.take(); len(q) != 1 {
		t.Errorf("another gateway was asked %d times", len(q))
	}
	// Its list failing keeps what was known of the stored ones.
	r.up.handle = func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(500) }
	r.insert(t, map[string]any{"id": "down", "type": "custom", "baseURL": r.url + "/v1", "availableModels": known})
	r.fetchModels(t, "down")
	if got := r.stored(t, "down"); capsOf(t, got, "openai/text-embedding-3-small").Val("embedding") != true || capsOf(t, got, "openai/gone").Val("embedding") != nil {
		t.Errorf("a list that failed: %s", got)
	}
}

// A list read before Alma asked for them gets the models Magpie embeds with
// by itself, once; the models then stay Magpie's and the user's to change.
func TestRefreshAddsMagpieEmbedders(t *testing.T) {
	r := newRig(t)
	embed := embeddingRows
	r.up.handle = magpieGateway(func(w http.ResponseWriter) { embed(w) })
	chat := `{"id":"codex/gpt-6.2-sol","name":"GPT-6.2 Sol","capabilities":{"contextWindow":400000}}`
	other := `{"id":"openai/text-embedding-3-large","name":"Large","capabilities":{"embedding":true}}`
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/v1",
		"availableModels": `[` + chat + `,{"id":"google/gemini-embedding-001","name":"Mine","isManual":true}]`})
	r.insert(t, map[string]any{"id": "far", "type": "custom", "baseURL": r.url + "/v1", "availableModels": `[` + chat + `]`})
	r.insert(t, map[string]any{"id": "written", "type": "openai", "apiKey": "sk-magpie-1", "baseURL": r.url + "/v1",
		"availableModels": `[` + chat + `,{"id":"openai/text-embedding-3-small","name":"Small","capabilityOverrides":{"embedding":true}}]`})
	r.insert(t, map[string]any{"id": "dropped", "type": "openai", "apiKey": "sk-magpie-1", "baseURL": r.url + "/v1",
		"availableModels": `[` + chat + `,` + other + `]`})
	g := &GatewayLimits{Service: r.svc}
	g.refresh(context.Background(), false)

	got := r.stored(t, "magpie")
	if m := modelOf(t, got, "google/gemini-embedding-001"); m == nil || m.Val("name") != "Mine" || m.Val("isManual") != true || capsOf(t, got, "google/gemini-embedding-001").Val("embedding") != true {
		t.Errorf("one added by hand: %s", got)
	}
	for _, id := range []string{"magpie", "far"} {
		got := r.stored(t, id)
		if caps := capsOf(t, got, "openai/text-embedding-3-small"); caps.Val("embedding") != true || caps.Val("contextWindow") != 8191.0 {
			t.Errorf("%s: %s", id, got)
		}
		// Its GPT model moves to Responses by the same list (gatewaylimits.go).
		if !strings.HasPrefix(got, `[`+strings.TrimSuffix(chat, "}")+`,"apiFormat":"openai-responses"}`) || modelOf(t, got, "openai/gpt-image-3") != nil {
			t.Errorf("%s: the other models changed: %s", id, got)
		}
	}
	if got := r.stored(t, "written"); modelOf(t, got, "google/gemini-embedding-001") != nil {
		t.Errorf("a list that has one was added to: %s", got)
	}
	if got := r.stored(t, "dropped"); modelOf(t, got, "openai/text-embedding-3-large") != nil {
		t.Errorf("one Magpie no longer embeds with stayed: %s", got)
	}

	// A second round has nothing to write, whatever Magpie answers.
	before := map[string]string{}
	for _, id := range []string{"magpie", "far", "written", "dropped"} {
		before[id] = r.stored(t, id)
	}
	g.refresh(context.Background(), false)
	embed = func(w http.ResponseWriter) { w.WriteHeader(502) }
	g.refresh(context.Background(), false)
	embed = func(w http.ResponseWriter) { w.Write([]byte(`{"data":[]}`)) }
	g.refresh(context.Background(), false)
	for id, was := range before {
		if got := r.stored(t, id); got != was {
			t.Errorf("%s changed again: %s, was %s", id, got, was)
		}
	}
}

// A name saved before the list had it is the listed model's (X: @OoopsHh).
func TestEmbedderOf(t *testing.T) {
	list, err := jsonx.Parse([]byte(`[null,{"id":"other/text-embedding-3-small"},` +
		`{"id":"openai/text-embedding-3-small","capabilities":{"embedding":true}},` +
		`{"id":"openai-2/text-embedding-3-small","capabilities":{"embedding":true}},` +
		`{"id":"text-embedding-3-large","capabilities":{"embedding":true}},{"id":"openai/text-embedding-3-large","capabilities":{"embedding":true}}]`))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"text-embedding-3-small":          "openai/text-embedding-3-small",
		"openai-2/text-embedding-3-small": "openai-2/text-embedding-3-small",
		"text-embedding-3-large":          "text-embedding-3-large",
		"embedding-3-small":               "embedding-3-small",
		"":                                "",
	} {
		if got := EmbedderOf(list, name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	if got := EmbedderOf(nil, "m"); got != "m" {
		t.Errorf("no list: %q", got)
	}
}
