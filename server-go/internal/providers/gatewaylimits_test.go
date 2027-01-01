package providers

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parseJSON(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// gateway-limits-refresh.test.ts's applyGatewayLimits cases.
func TestApplyGatewayLimits(t *testing.T) {
	stored := parseJSON(t, `[{"id":"a","name":"A","capabilities":{"contextWindow":128000,"maxOutputTokens":8192,"vision":true}},{"id":"b","name":"B"},{"id":"c","name":"C","capabilities":{"contextWindow":1000}}]`).([]any)
	items := parseJSON(t, `[{"id":"a","context_length":262144,"max_completion_tokens":32768},{"id":"b","max_input_tokens":200000,"max_output_tokens":0},{"id":"c","context_window":1000},{"id":"x","context_window":5}]`).([]any)
	got := applyGatewayLimits(stored, items, false, false)
	want := `[{"id":"a","name":"A","capabilities":{"contextWindow":262144,"maxOutputTokens":32768,"vision":true}},{"id":"b","name":"B","capabilities":{"contextWindow":200000}},{"id":"c","name":"C","capabilities":{"contextWindow":1000}}]`
	if jsonx.MarshalString(got) != want {
		t.Fatalf("got %s", jsonx.MarshalString(got))
	}
	// Unchanged: nil, so nothing is written.
	if applyGatewayLimits(got, items, false, false) != nil {
		t.Fatal("a second apply changed something")
	}
	if applyGatewayLimits(stored, parseJSON(t, `[{"id":"a"},{"id":"b","context_window":-1}]`).([]any), false, false) != nil {
		t.Fatal("limits without positive numbers changed something")
	}
}

// A model stored before service_tiers were read gets the Fast tier.
func TestApplyGatewayLimitsServiceTiers(t *testing.T) {
	stored := parseJSON(t, `[{"id":"codex/gpt-6.2-sol","name":"GPT-6.2 Sol","capabilities":{"contextWindow":272000,"reasoning":true}}]`).([]any)
	items := parseJSON(t, `[{"id":"codex/gpt-6.2-sol","context_window":272000,"service_tiers":[{"id":"priority","name":"Fast"}]}]`).([]any)
	got := applyGatewayLimits(stored, items, false, false)
	want := `[{"id":"codex/gpt-6.2-sol","name":"GPT-6.2 Sol","capabilities":{"contextWindow":272000,"reasoning":true,"serviceTiers":["priority"]}}]`
	if jsonx.MarshalString(got) != want {
		t.Fatalf("got %s", jsonx.MarshalString(got))
	}
	if applyGatewayLimits(got, items, false, false) != nil {
		t.Fatal("a second apply changed something")
	}
}

// A model stored before the gateway listed Persistent gets the gateway's
// current thinking levels (Discord: BakaFT); none listed leaves them alone.
func TestApplyGatewayLimitsReasoningLevels(t *testing.T) {
	stored := parseJSON(t, `[{"id":"auto/gpt-6.3-astra","name":"GPT-6.3 Astra","capabilities":{"contextWindow":1000000,"reasoning":true,"reasoningLevels":["low","medium","high","xhigh","max"]}}]`).([]any)
	items := parseJSON(t, `[{"id":"auto/gpt-6.3-astra","context_window":1000000,"reasoning_levels":["low","high","max","ultra","persistent"],"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"max"},{"effort":"ultra"},{"effort":"persistent"}]}]`).([]any)
	got := applyGatewayLimits(stored, items, false, false)
	want := `[{"id":"auto/gpt-6.3-astra","name":"GPT-6.3 Astra","capabilities":{"contextWindow":1000000,"reasoning":true,"reasoningLevels":["low","high","max","persistent"]}}]`
	if jsonx.MarshalString(got) != want {
		t.Fatalf("got %s", jsonx.MarshalString(got))
	}
	if applyGatewayLimits(got, items, false, false) != nil {
		t.Fatal("a second apply changed something")
	}
	if applyGatewayLimits(got, parseJSON(t, `[{"id":"auto/gpt-6.3-astra","context_window":1000000}]`).([]any), false, false) != nil {
		t.Fatal("a gateway listing no levels changed them")
	}
}

func TestGatewayModelsURLs(t *testing.T) {
	for _, c := range []struct {
		typ, base string
		want      []string
	}{
		{"openai", "https://gw.test/v1/", []string{"https://gw.test/v1/models"}},
		{"custom", "https://gw.test/v1", []string{"https://gw.test/v1/models"}},
		{"custom", "https://gw.test/api/v2beta", []string{"https://gw.test/api/v2beta/models"}},
		{"custom", " https://gw.test// ", []string{"https://gw.test/models", "https://gw.test/v1/models"}},
		{"openai", "https://gw.test", []string{"https://gw.test/models"}},
	} {
		if got := gatewayModelsURLs(c.typ, c.base); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %q: %v, want %v", c.typ, c.base, got, c.want)
		}
	}
}

func TestGatewayLimitsRefresh(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/gw/v1/models":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"m1","context_length":262144,"max_completion_tokens":65536,"native_endpoints":["/v1/responses"]}]}`))
		default:
			w.WriteHeader(404)
		}
	}
	models := `[{"id":"m1","name":"M1","capabilities":{"contextWindow":128000}}]`
	r.insert(t, map[string]any{"id": "gw", "type": "custom", "baseURL": r.url + "/gw", "availableModels": models, "customHeaders": `{"X-Team":"t1"}`, "apiKey": "sk-1"})
	r.insert(t, map[string]any{"id": "off", "type": "custom", "baseURL": r.url + "/gw", "availableModels": models, "enabled": 0})
	r.insert(t, map[string]any{"id": "anth", "type": "custom", "apiFormat": "anthropic", "baseURL": r.url + "/gw", "availableModels": models})
	r.insert(t, map[string]any{"id": "empty", "type": "openai", "baseURL": r.url + "/gw"})
	(&GatewayLimits{Service: r.svc}).Refresh(context.Background())

	reqs := r.up.take()
	var paths []string
	for _, q := range reqs {
		paths = append(paths, q.URL.Path)
		if q.Header.Get("Authorization") != "Bearer sk-1" || q.Header.Get("X-Team") != "t1" {
			t.Errorf("%s headers: %v", q.URL.Path, q.Header)
		}
	}
	// /models 404s, so the custom provider's /v1/models is tried next.
	if want := []string{"/gw/models", "/gw/v1/models"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("requests %v, want %v", paths, want)
	}
	read := func(id string) string {
		var s string
		if err := r.db.QueryRow(`select available_models from providers where id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got, want := read("gw"), `[{"id":"m1","name":"M1","capabilities":{"contextWindow":262144,"maxOutputTokens":65536},"apiFormat":"openai-responses"}]`; got != want {
		t.Fatalf("gw models %s, want %s", got, want)
	}
	for _, id := range []string{"off", "anth"} {
		if got := read(id); got != models {
			t.Fatalf("%s changed: %s", id, got)
		}
	}
}

// A custom gateway's models follow the API it passes through for them
// (X: @NotForPenny): Responses when native, dropped when no longer.
func TestApplyGatewayLimitsAPIFormat(t *testing.T) {
	stored := parseJSON(t, `[{"id":"r","name":"R","capabilities":{"contextWindow":1000}},{"id":"gone","apiFormat":"openai-responses","capabilities":{}},{"id":"a","apiFormat":"anthropic"},{"id":"c","capabilities":{"contextWindow":5}}]`).([]any)
	items := parseJSON(t, `[{"id":"r","native_endpoints":["/v1/responses"]},{"id":"gone","native_endpoints":["/v1/chat/completions"]},{"id":"a"},{"id":"c","context_window":9,"native_endpoints":["/v1/chat/completions","/v1/responses"]}]`).([]any)
	if applyGatewayLimits(stored, items[:3], false, false) != nil {
		t.Fatal("apiFormats=false changed an apiFormat")
	}
	got := applyGatewayLimits(stored, items, true, false)
	want := `[{"id":"r","name":"R","capabilities":{"contextWindow":1000},"apiFormat":"openai-responses"},{"id":"gone","capabilities":{}},{"id":"a","apiFormat":"anthropic"},{"id":"c","capabilities":{"contextWindow":9}}]`
	if jsonx.MarshalString(got) != want {
		t.Fatalf("got %s", jsonx.MarshalString(got))
	}
	if applyGatewayLimits(got, items, true, false) != nil {
		t.Fatal("a second apply changed something")
	}
}

func TestGatewayModelAPIFormat(t *testing.T) {
	for _, c := range []struct{ item, want string }{
		{`{"id":"gpt-5.5","native_endpoints":["/v1/responses"]}`, "openai-responses"},
		{`{"id":"openai/gpt-5.5","native_endpoints":["/v1/chat/completions","/v1/responses/"]}`, "openai-responses"},
		{`{"id":"o3","native_endpoints":["/v1/chat/completions","/v1/responses"]}`, "openai-responses"},
		{`{"id":"gpt-oss-120b","native_endpoints":["/v1/chat/completions","/v1/responses"]}`, ""},
		{`{"id":"deepseek-v4","native_endpoints":["/v1/chat/completions","/v1/responses"]}`, ""},
		{`{"id":"claude-opus-4-7","native_endpoints":["/v1/messages"]}`, ""},
		{`{"id":"auto/coding"}`, ""},
		{`{"id":"x","native_endpoints":"/v1/responses"}`, ""},
	} {
		o, _ := jsonx.AsObject(parseJSON(t, c.item))
		if got := GatewayModelAPIFormat(o, false); got != c.want {
			t.Errorf("%s: %q, want %q", c.item, got, c.want)
		}
	}
}

// Magpie tells no native_endpoints of a routing group, nor of anything to a
// caller with a gateway key: its GPT models go on Responses by name
// (X: @fuer9981).
func TestGatewayModelAPIFormatByName(t *testing.T) {
	for _, c := range []struct {
		item   string
		magpie bool
		want   string
	}{
		{`{"id":"auto/gpt-6.1-sol","magpie_label":"GPT-6.1 Sol · routing group"}`, false, "openai-responses"},
		{`{"id":"auto/gpt-6.1-sol","display_name":"GPT-6.1 Sol"}`, true, "openai-responses"},
		{`{"id":"openai/o3","kind":"chat"}`, true, "openai-responses"},
		{`{"id":"auto/coding","magpie_label":"Coding · routing group"}`, true, ""},
		{`{"id":"auto/deepseek-v4","magpie_label":"DeepSeek V4 · routing group"}`, true, ""},
		{`{"id":"auto/gpt-oss-120b","magpie_label":"gpt-oss · routing group"}`, true, ""},
		{`{"id":"openai/gpt-image-2","magpie_label":"GPT Image 2"}`, true, ""},
		{`{"id":"openai/gpt-5.5","kind":"image"}`, true, ""},
		{`{"id":"cursor/gpt-6.1-sol","magpie_label":"GPT-6.1 Sol","native_endpoints":["/v1/chat/completions"]}`, true, ""},
		{`{"id":"openai/gpt-6.1-sol"}`, false, ""},
	} {
		o, _ := jsonx.AsObject(parseJSON(t, c.item))
		if got := GatewayModelAPIFormat(o, c.magpie); got != c.want {
			t.Errorf("%s (magpie %v): %q, want %q", c.item, c.magpie, got, c.want)
		}
	}

	// A stored group moves over with the next refresh, and stays there.
	stored := parseJSON(t, `[{"id":"auto/gpt-6.1-sol","name":"G"}]`).([]any)
	items := parseJSON(t, `[{"id":"auto/gpt-6.1-sol"}]`).([]any)
	got := applyGatewayLimits(stored, items, true, true)
	if s := jsonx.MarshalString(got); s != `[{"id":"auto/gpt-6.1-sol","name":"G","apiFormat":"openai-responses"}]` {
		t.Fatalf("got %s", s)
	}
	if applyGatewayLimits(got, items, true, true) != nil {
		t.Fatal("a second apply changed something")
	}
}

func TestCustomAPIFormat(t *testing.T) {
	models := `[{"id":"r","apiFormat":"openai-responses"},{"id":"c"},{"id":"a","apiFormat":"anthropic"}]`
	for _, c := range []struct {
		format string
		isResp bool
		models any
		id     string
		want   string
	}{
		{"", false, models, "r", "openai-responses"},
		{"openai-chat", false, parseJSON(t, models), "r", "openai-responses"},
		{"", false, models, "c", "openai-chat"},
		{"", false, models, "a", "openai-chat"},
		{"", false, models, "missing", "openai-chat"},
		{"", true, models, "c", "openai-responses"},
		{"anthropic", false, models, "r", "anthropic"},
		{"", false, "not json", "r", "openai-chat"},
		{"", false, nil, "r", "openai-chat"},
	} {
		if got := CustomAPIFormat(c.format, c.isResp, c.models, c.id); got != c.want {
			t.Errorf("%q/%v/%s: %q, want %q", c.format, c.isResp, c.id, got, c.want)
		}
	}
}

// Magpie's provider follows Magpie's list: a model Magpie stopped listing
// leaves Alma's list too, one added by hand stays, and another gateway's
// models are left as they are (Discord: xiaoyumuxi).
func TestGatewayLimitsMagpieDropsGoneModels(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/gw/models":
			w.Write([]byte(`{"data":[{"id":"m1"}]}`))
		case "/none/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			w.WriteHeader(404)
		}
	}
	models := `[{"id":"m1","name":"M1"},{"id":"gone","name":"Gone"},{"id":"mine","name":"Mine","isManual":true}]`
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/gw", "availableModels": models})
	r.insert(t, map[string]any{"id": "other", "type": "custom", "baseURL": r.url + "/gw", "availableModels": models})
	r.insert(t, map[string]any{"id": "mp2", "type": "custom", "baseURL": r.url + "/none", "apiKey": "sk-magpie-x", "availableModels": models})
	(&GatewayLimits{Service: r.svc}).refresh(context.Background(), true)
	read := func(id string) string {
		var s string
		if err := r.db.QueryRow(`select available_models from providers where id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got, want := read("magpie"), `[{"id":"m1","name":"M1"},{"id":"mine","name":"Mine","isManual":true}]`; got != want {
		t.Fatalf("magpie models %s, want %s", got, want)
	}
	if got := read("other"); got != models {
		t.Fatalf("another gateway's models changed: %s", got)
	}
	if got := read("mp2"); got != models {
		t.Fatalf("an empty list dropped models: %s", got)
	}
	if reqs := r.up.take(); len(reqs) != 4 {
		t.Fatalf("magpieOnly fetched %d lists, want Magpie's two, chat and embedding", len(reqs))
	}
}

// A list Magpie answers while some of its providers are still starting is
// short, not empty: a model the user set something on keeps it (Discord:
// Blues, whose context window was back at its old size after a restart).
func TestGatewayLimitsShortMagpieListKeepsOwnSettings(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}
	kept := `{"id":"window","name":"Window","capabilityOverrides":{"contextWindow":400000}},` +
		`{"id":"options","name":"Options","providerOptions":{"a":{"b":1}}},` +
		`{"id":"headers","name":"Headers","customHeaders":{"x-a":"1"}},` +
		`{"id":"body","name":"Body","extraBody":{"a":1}},` +
		`{"id":"image","name":"Image","imageGenerationMode":"images"}`
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/gw",
		"availableModels": `[{"id":"m1","name":"M1"},` + kept + `,{"id":"plain","name":"Plain"},{"id":"empty","name":"Empty","capabilityOverrides":{},"extraBody":null}]`})
	(&GatewayLimits{Service: r.svc}).refresh(context.Background(), true)
	var got string
	if err := r.db.QueryRow(`select available_models from providers where id = 'magpie'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := `[{"id":"m1","name":"M1"},` + kept + `]`; got != want {
		t.Fatalf("magpie models %s, want %s", got, want)
	}
}

// Magpie with X-Magpie-Drawers lists a dual-mode chat+image model twice (chat
// first, kind: "image" second); keep the first item's limits and apiFormat.
func TestApplyGatewayLimitsKeepsFirstDuplicateID(t *testing.T) {
	stored := parseJSON(t, `[{"id":"dual","name":"Dual","apiFormat":"openai-responses","capabilities":{"contextWindow":100000}}]`).([]any)
	items := parseJSON(t, `[{"id":"dual","context_window":200000,"max_output_tokens":32000,"service_tiers":["priority"],"native_endpoints":["/v1/responses"]},{"id":"dual","kind":"image"}]`).([]any)
	got := applyGatewayLimits(stored, items, true, false)
	want := `[{"id":"dual","name":"Dual","apiFormat":"openai-responses","capabilities":{"contextWindow":200000,"maxOutputTokens":32000,"serviceTiers":["priority"]}}]`
	if jsonx.MarshalString(got) != want {
		t.Fatalf("got %s, want %s", jsonx.MarshalString(got), want)
	}
}

// Magpie periodic refresh sends X-Magpie-Drawers: 1 so image models returned
// only with that header are not stripped by dropGoneMagpieModels (Discord: xinmm).
func TestGatewayLimitsMagpieSendsDrawersHeader(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/mp/models":
			if req.Header.Get(MagpieDrawersHeader) == "1" {
				w.Write([]byte(`{"data":[{"id":"chat/m1","context_window":128000},{"id":"siliconflow/Qwen/Qwen-Image","kind":"image"}]}`))
			} else {
				w.Write([]byte(`{"data":[{"id":"chat/m1","context_window":128000}]}`))
			}
		case "/other/models":
			w.Write([]byte(`{"data":[{"id":"o1","context_window":64000}]}`))
		default:
			w.WriteHeader(404)
		}
	}
	magpieModels := `[{"id":"chat/m1","name":"M1","capabilities":{"contextWindow":128000}},{"id":"siliconflow/Qwen/Qwen-Image","name":"Qwen-Image","capabilities":{"imageGeneration":true}},{"id":"gone","name":"Gone"}]`
	otherModels := `[{"id":"o1","name":"O1","capabilities":{"contextWindow":64000}}]`
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/mp", "availableModels": magpieModels})
	r.insert(t, map[string]any{"id": "other", "type": "custom", "baseURL": r.url + "/other", "availableModels": otherModels})
	(&GatewayLimits{Service: r.svc}).Refresh(context.Background())

	reqs := r.up.take()
	var sawMagpie, sawOther bool
	for _, q := range reqs {
		switch q.URL.Path {
		case "/mp/models":
			sawMagpie = true
			if got := q.Header.Get(MagpieDrawersHeader); got != "1" {
				t.Fatalf("magpie %s header = %q, want 1", MagpieDrawersHeader, got)
			}
		case "/other/models":
			sawOther = true
			if got := q.Header.Get(MagpieDrawersHeader); got != "" {
				t.Fatalf("non-magpie %s header = %q, want empty", MagpieDrawersHeader, got)
			}
		}
	}
	if !sawMagpie || !sawOther {
		t.Fatalf("sawMagpie=%v sawOther=%v, want both", sawMagpie, sawOther)
	}
	var got string
	if err := r.db.QueryRow(`select available_models from providers where id = ?`, "magpie").Scan(&got); err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"chat/m1","name":"M1","capabilities":{"contextWindow":128000}},{"id":"siliconflow/Qwen/Qwen-Image","name":"Qwen-Image","capabilities":{"imageGeneration":true}}]`
	if got != want {
		t.Fatalf("magpie models = %s, want %s", got, want)
	}
}

// A Magpie provider added or written while Alma runs is read right away, so
// Fast (its list's service_tiers) is there from the first message, not at the
// next round (X: @T_t__biu). Any other provider waits for its round.
func TestGatewayLimitsReadAWrittenMagpieAtOnce(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"gpt-5.5","context_window":400000,"service_tiers":["priority"]}]}`))
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&GatewayLimits{Service: r.svc, First: time.Hour, Every: time.Hour, MagpieEvery: time.Hour, ChangedWait: 20 * time.Millisecond}).Run(ctx, nil)
	}()
	defer func() { cancel(); <-done }()

	models := `[{"id":"gpt-5.5","name":"GPT-5.5"}]`
	r.insert(t, map[string]any{"id": "other", "type": "custom", "baseURL": r.url + "/other", "availableModels": models})
	r.insert(t, map[string]any{"id": "magpie", "type": "custom", "baseURL": r.url + "/mp", "availableModels": models})
	for _, id := range []string{"other", "magpie"} {
		if w, err := r.do(t, "PUT", "/api/providers/"+id, `{"name":"Renamed"}`); err != nil || w.Code != 200 {
			t.Fatalf("write %s: %v %v", id, w, err)
		}
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(r.stored(t, "magpie"), `"serviceTiers":["priority"]`); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the written Magpie provider was not read: %s", r.stored(t, "magpie"))
		}
	}
	for _, q := range r.up.take() {
		if q.URL.Path != "/mp/models" {
			t.Errorf("%s was read too", q.URL.Path)
		}
	}
}
