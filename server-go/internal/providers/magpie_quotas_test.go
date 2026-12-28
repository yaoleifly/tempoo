package providers

import (
	"io"
	"net/http"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const magpieCardsAnswer = `{"data":[
{"provider":"workbuddy","name":"WorkBuddy","kind":"subscription","user":"a@example.com","error":"signed out: a long story"},
{"provider":"claude","icon":"claude-color","name":"Claude Code","kind":"subscription","plan":"max","user":"b@example.com","alias":"Work","windows":[
 {"name":"5 hours","used":62.687105,"resetsAt":"2026-12-23T10:00:00Z","amount":3},
 {"name":"7 days · Fable","used":130}]},
{"provider":"agy","name":"Antigravity","asOf":"2026-12-19T00:56:46+08:00","windows":[
 {"name":"Gemini 4 Neon","used":10,"family":"Gemini","pool":"Gemini"},
 {"name":"7 days","used":20,"pool":"Gemini","aside":true},
 {"name":"Claude Opus 5.5","used":30,"family":"Claude","pool":"Claude & GPT"}]},
{"provider":"cursor","name":"Cursor","windows":[{"name":"On-demand","used":0,"display":"$0.00","unlimited":true},{"name":"Credits","text":"12 left"}]},
{"provider":"deepseek","name":"DeepSeek","kind":"balance","balance":"$75.00"}
]}`

func TestGatewayQuotas(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, magpieCardsAnswer) }
	r.insert(t, map[string]any{"id": "m1", "type": "custom", "apiKey": "sk-magpie-1,sk-magpie-2", "baseURL": r.url + "/v1/", "customHeaders": `{"X-Door":"open"}`})
	w, err := r.do(t, "GET", "/api/providers/m1/gateway-quotas", "")
	if err != nil || w.Code != 200 {
		t.Fatalf("%v %d %s", err, w.Code, w.Body)
	}
	want := `{"cards":[` +
		`{"name":"Claude Code","provider":"claude","icon":"claude-color","account":"Work","plan":"max","windows":[{"name":"5 hours","used":62.687105,"resetsAt":"2026-12-23T10:00:00Z"},{"name":"7 days · Fable","used":100}]},` +
		// the group's own window stands for its models; a group with none keeps them
		`{"name":"Antigravity","provider":"agy","asOf":"2026-12-19T00:56:46+08:00","windows":[{"name":"7 days","group":"Gemini","used":20},{"name":"Claude Opus 5.5","used":30}]},` +
		`{"name":"Cursor","provider":"cursor","windows":[{"name":"On-demand","used":0,"display":"$0.00","unlimited":true},{"name":"Credits","text":"12 left"}]},` +
		`{"name":"DeepSeek","provider":"deepseek","balance":"$75.00","windows":[]},` +
		// nothing to tell: last, by name alone, the error not repeated
		`{"name":"WorkBuddy","provider":"workbuddy","account":"a@example.com","windows":[]}]}`
	if got := w.Body.String(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	reqs := r.up.take()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].URL.Path != "/v1/magpie/quotas/cards" ||
		reqs[0].Header.Get("Authorization") != "Bearer sk-magpie-1" || reqs[0].Header.Get("X-Door") != "open" {
		t.Fatalf("asked %+v", reqs)
	}

	if w, err = r.do(t, "POST", "/api/providers/m1/gateway-quotas/refresh", ""); err != nil || w.Code != 200 || w.Body.String() != want {
		t.Fatalf("refresh: %v %d %s", err, w.Code, w.Body)
	}
	if reqs = r.up.take(); len(reqs) != 1 || reqs[0].Method != "POST" || reqs[0].URL.Path != "/v1/magpie/quotas/refresh" {
		t.Fatalf("refresh asked %+v", reqs)
	}
}

func TestGatewayQuotasReasons(t *testing.T) {
	r := newRig(t)
	r.insert(t, map[string]any{"id": "m1", "type": "openai", "apiKey": "sk-magpie-1", "baseURL": r.url})
	for _, c := range []struct {
		status       int
		body, reason string
	}{
		{404, "404 page not found", quotasTooOld},
		{401, `{}`, quotasRefused},
		{403, `{"error":{"code":"gateway_key_held"}}`, quotasRefused},
		{400, `{}`, quotasFailed},
		{200, `<html>`, quotasFailed},
		{200, `{"ok":true}`, quotasFailed},
	} {
		r.up.handle = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.status); io.WriteString(w, c.body) }
		w, err := r.do(t, "GET", "/api/providers/m1/gateway-quotas", "")
		if err != nil || w.Code != 200 || w.Body.String() != `{"cards":[],"reason":"`+c.reason+`"}` {
			t.Fatalf("%d %s: %v %d %s", c.status, c.body, err, w.Code, w.Body)
		}
	}

	// Another vendor's provider isn't asked, and neither is one not there.
	r.up.take()
	r.insert(t, map[string]any{"id": "x", "type": "openai", "apiKey": "sk-1", "baseURL": r.url})
	for id, code := range map[string]int{"x": 400, "none": 404, "plugin:p": 404} {
		if w, err := r.do(t, "GET", "/api/providers/"+id+"/gateway-quotas", ""); err != nil || w.Code != code {
			t.Fatalf("%s: %v %d", id, err, w.Code)
		}
	}
	if n := len(r.up.take()); n != 0 {
		t.Fatalf("asked %d times", n)
	}
}

func TestMagpieQuotasURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "http://127.0.0.1:3425/v1/magpie/quotas/cards",
		"http://127.0.0.1:3425/v1":       "http://127.0.0.1:3425/v1/magpie/quotas/cards",
		" http://10.0.0.2:3425/v1beta/ ": "http://10.0.0.2:3425/v1/magpie/quotas/cards",
		"https://host/magpie":            "https://host/magpie/v1/magpie/quotas/cards",
	} {
		if got := magpieQuotasURL(in, "cards"); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
	if magpieQuotaCards([]any{"x", jsonx.NewObject()}) == nil {
		t.Error("nil cards")
	}
}

// Two providers at one gateway are asked once; one that is off, not at all.
func TestMagpieQuotaCards(t *testing.T) {
	r := newRig(t)
	r.up.handle = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, magpieCardsAnswer) }
	r.insert(t, map[string]any{"id": "m1", "type": "custom", "apiKey": "sk-magpie-1", "baseURL": r.url + "/v1"})
	r.insert(t, map[string]any{"id": "m2", "type": "anthropic", "apiKey": "sk-magpie-1", "baseURL": r.url})
	r.insert(t, map[string]any{"id": "o1", "type": "openai", "apiKey": "sk-other", "baseURL": r.url + "/other/v1"})
	cards, ok := r.svc.MagpieQuotaCards(t.Context(), false)
	if !ok || len(cards) != 5 {
		t.Fatalf("ok %v, %d cards", ok, len(cards))
	}
	if reqs := r.up.take(); len(reqs) != 1 {
		t.Fatalf("asked %d times", len(reqs))
	}
	r.up.handle = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) }
	if cards, ok = r.svc.MagpieQuotaCards(t.Context(), true); ok || len(cards) != 0 {
		t.Fatalf("a gateway that fails: ok %v, %d cards", ok, len(cards))
	}
}
