package turns

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/store"
)

// uaRelay is a proxy every request goes through, in a tunnel as Alma's fetch
// opens one for any address: it keeps the User-Agent each request inside
// arrives with, as the gateway would see it, and refuses the request.
type uaRelay struct {
	mu  sync.Mutex
	got []string
}

func (u *uaRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const refusal = `{"error":{"message":"stop"}}`
	if r.Method != http.MethodConnect {
		http.Error(w, refusal, http.StatusBadGateway)
		return
	}
	conn, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	req, err := http.ReadRequest(rw.Reader)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, req.Body)
	u.mu.Lock()
	u.got = append(u.got, req.Header.Get("User-Agent"))
	u.mu.Unlock()
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(refusal), refusal)
}

// A User-Agent the user set for a custom provider goes out as written in every
// API format: the SDK's own "ai-sdk/…" is not appended to it (weeme on
// Discord, whose gateway refuses requests carrying that).
func TestCustomProviderUserAgentIsSentAsWritten(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`create table if not exists "providers" ("id" text primary key, "name" text, "api_key" text, "base_url" text, "custom_headers" text, "use_max_completion_tokens" integer, "is_response_api" integer, "api_format" text, "available_models" text)`,
		`create table if not exists app_settings (id text primary key, settings_data text not null, created_at text, updated_at text)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	const set = "my-client/1.2.3 (external, cli)"
	const modelUA = `[{"id":"m","customHeaders":"{\"User-Agent\":\"model-client/9\"}"}]`
	prompt := provider.Prompt{{Role: provider.RoleUser, Content: []provider.Part{{Type: provider.PartText, Text: "hi"}}}}
	max := 5

	for _, c := range []struct {
		name, format, headers, models, network string
		maxCompletion, raw                     bool
		want                                   string // "" = the SDK's own
	}{
		{name: "chat", format: "openai-chat", headers: `{"User-Agent":"` + set + `"}`, want: set},
		{name: "chat, any case", format: "openai-chat", headers: `{"user-AGENT":"` + set + `"}`, want: set},
		{name: "chat, max_completion_tokens", format: "openai-chat", headers: `{"User-Agent":"` + set + `"}`, maxCompletion: true, want: set},
		{name: "responses", format: "openai-responses", headers: `{"User-Agent":"` + set + `"}`, want: set},
		{name: "anthropic", format: "anthropic", headers: `{"User-Agent":"` + set + `"}`, want: set},
		{name: "raw", format: "openai-chat", headers: `{"User-Agent":"` + set + `"}`, raw: true, want: set},
		{name: "the model's own wins", format: "openai-responses", headers: `{"User-Agent":"` + set + `"}`, models: modelUA, want: "model-client/9"},
		{name: "network setting", format: "openai-responses", network: "net-client/4", want: "net-client/4"},
		{name: "network setting, chat", format: "openai-chat", network: "net-client/4", want: "net-client/4"},
		{name: "network setting, anthropic", format: "anthropic", network: "net-client/4", want: "net-client/4"},
		{name: "blank is none", format: "openai-chat", headers: `{"User-Agent":"  "}`},
		{name: "none", format: "openai-responses"},
	} {
		t.Run(c.name, func(t *testing.T) {
			relay := &uaRelay{}
			srv := httptest.NewServer(relay)
			defer srv.Close()
			_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
			network := `{"network":{"proxy":{"enabled":true,"type":"http","host":"127.0.0.1","port":` + port + `},"userAgent":"` + c.network + `"}}`
			for _, q := range []string{`delete from "providers"`, `delete from app_settings`} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`insert into app_settings (id, settings_data) values ('default', ?)`, network); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`insert into "providers" ("id","name","api_key","base_url","custom_headers","use_max_completion_tokens","api_format","available_models") values (?,?,?,?,?,?,?,?)`,
				"p", "Relay", "sk", "http://relay.example.com/v1", c.headers, c.maxCompletion, c.format, c.models); err != nil {
				t.Fatal(err)
			}
			fetch := providers.LLMFetch(providers.LLMFetchOptions{DB: func() *sqlDB { return db }}) // what a turn sends through
			r := New(newFakeBridge(), func() *sqlDB { return db }, &fakeThreads{})
			p := &nodebridge.TurnPrepareResponse{ProviderID: "p", ModelID: "m", Provider: &nodebridge.TurnProvider{Type: "custom"}, CustomRaw: c.raw}
			m, err := r.dbModelWith(p, fetch, func(string, string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			_, _ = m.DoStream(context.Background(), provider.CallOptions{Prompt: prompt, MaxOutputTokens: &max})
			if len(relay.got) == 0 {
				t.Fatal("nothing was sent")
			}
			for _, ua := range relay.got {
				if c.want == "" {
					if !strings.Contains(ua, "ai-sdk/") {
						t.Errorf("User-Agent %q, want the SDK's own", ua)
					}
				} else if ua != c.want {
					t.Errorf("User-Agent %q, want %q", ua, c.want)
				}
			}
		})
	}
}
