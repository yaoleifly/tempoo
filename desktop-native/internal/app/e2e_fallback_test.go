//go:build e2e

package app

// Backup models (chat.fallbackModels, X: @0x0000001b) against a real Go
// server: the thread's model refuses every call, the next of the list
// answers the same message, and the thread keeps its own model.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestE2EFallbackModels(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	// The switch is server-go's own path. A turn Node runs has none: all of
	// them on the Node server, and those a plugin takes part in, as the
	// suite's sample plugins do in every one.
	if os.Getenv("E2E_SERVER") != "go" {
		t.Skip("E2E_SERVER=go only")
	}
	if resp, err := http.Get(base + "/api/plugins"); err == nil {
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		resp.Body.Close()
		if strings.Contains(b.String(), "br-sample") {
			t.Skip("the sample plugins send every turn to Node: run it without testdata/plugins")
		}
	}
	var mu sync.Mutex
	calls := map[string]int{} // streamed calls per model
	gate := make(chan struct{})
	status := http.StatusTooManyRequests
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[{"id":"fb-main","object":"model"},{"id":"fb-next","object":"model"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if req.Stream {
			calls[req.Model]++
		}
		code := status
		mu.Unlock()
		if req.Model == "fb-main" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			fmt.Fprint(w, `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota"}}`)
			return
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"fb-next","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
			return
		}
		mu.Lock()
		g := gate
		mu.Unlock()
		select { // the notice is up until the first word: hold it back for the shot
		case <-g:
		case <-time.After(90 * time.Second):
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"fb-next","choices":[{"index":0,"delta":{"role":"assistant","content":"Answered by the backup."},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"fb-next","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`+"\n\ndata: [DONE]\n\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	body, _ := json.Marshal(map[string]any{
		"id": "fb", "name": "Fb", "type": "custom", "apiKey": "x", "baseURL": srv.URL + "/v1",
		"enabled": true, "models": []string{"fb-main", "fb-next"}, "apiFormat": "openai-chat",
	})
	resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	c := api.NewClient(base)
	list := func(models ...string) {
		t.Helper()
		if err := c.UpdateSettings(ctx, map[string]any{
			"chat":       map[string]any{"defaultModel": "fb:fb-main", "fallbackModels": models, "showTokenUsage": true},
			"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	list("fb:gone", "fb:fb-next") // the first is not a model that is on
	defer list()

	e := &y2Env{t: t, base: base, p: &pump{ch: make(chan func(), 4096)}}
	e.a = New()
	e.a.post = e.p.post
	e.tt = ui.NewTester(e.a.View, 1280, 800)
	e.tt.SetScale(2)
	e.a.Connect(base)
	defer e.a.Close()
	e.until("connect", 20*time.Second, func() bool {
		return e.a.connected && e.a.threadsReady && len(e.a.models) > 0 && e.a.defaultModel == "fb:fb-main"
	})

	ask := func(text string) (notice string, took time.Duration) {
		t.Helper()
		mu.Lock()
		clear(calls)
		g := make(chan struct{})
		gate = g
		mu.Unlock()
		start := time.Now()
		e.a.send(text)
		seen := 0
		e.until("answer to "+text, 3*time.Minute, func() bool {
			for _, x := range e.tt.Texts() {
				if notice == "" && strings.Contains(x, "switching to") {
					notice = x
					e.both("fallback-switching")
					close(g)
				}
			}
			seen = 0
			for _, x := range e.tt.Texts() {
				if strings.Contains(x, "Answered by the backup.") {
					seen++
				}
			}
			return seen > 0 && !e.a.generating[e.a.current]
		})
		return notice, time.Since(start)
	}

	notice, took := ask("Which model answers?")
	mu.Lock()
	t.Logf("calls %v, notice %q, %v", calls, notice, took)
	main, next := calls["fb-main"], calls["fb-next"]
	mu.Unlock()
	if next != 1 || main < 1 || main > 12 {
		t.Fatalf("calls: main %d, backup %d", main, next)
	}
	if !strings.Contains(notice, "fb-next") {
		t.Fatalf("no notice of the switch: %q", notice)
	}
	e.settle()
	e.both("fallback-answered")
	ts := e.a.states[e.a.current]
	if ts.lastError != "" {
		t.Fatalf("an error is left: %q", ts.lastError)
	}
	th, err := c.Thread(ctx, e.a.current)
	if err != nil {
		t.Fatal(err)
	}
	if th.Model != "fb:fb-main" || ts.data.Model != "fb:fb-main" {
		t.Fatalf("the backup took over the conversation: %q, shown %q", th.Model, ts.data.Model)
	}
	if !e.hasPrefix("fb-next · ") {
		t.Fatalf("the reply does not say which model wrote it: %q", e.tt.Texts())
	}

	// A refused key: no use trying again, over to the backup at once.
	mu.Lock()
	status = http.StatusUnauthorized
	mu.Unlock()
	e.a.newChat()
	e.settle()
	_, took = ask("And with a refused key?")
	mu.Lock()
	t.Logf("401: calls %v, %v", calls, took)
	main, next = calls["fb-main"], calls["fb-next"]
	mu.Unlock()
	if main != 1 || next != 1 {
		t.Fatalf("401: main %d, backup %d", main, next)
	}

	// No list: the error ends the turn, as before.
	list()
	e.a.newChat()
	e.settle()
	mu.Lock()
	clear(calls)
	mu.Unlock()
	e.a.send("Nobody left to answer")
	e.until("error", 60*time.Second, func() bool {
		ts := e.a.states[e.a.current]
		return ts != nil && ts.lastError != ""
	})
	mu.Lock()
	defer mu.Unlock()
	if calls["fb-next"] != 0 {
		t.Fatalf("no list, and the other model was called: %v", calls)
	}
}
