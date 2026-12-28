package memories

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// A tool model the account may not use: the chat's own model extracts, the
// failure is told once and shown until it is over; and with no model
// answering, the turn is not marked (Discord: Freedom).
func TestExtractionSaysItFails(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	t.Setenv("ALMA_PLUGINS_DIR", t.TempDir())
	toolmodel.SetPluginsEmpty(func() bool { return true })
	t.Cleanup(func() { toolmodel.SetPluginsEmpty(nil) })
	db := routetest.DB(t, g322Schema+`
ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER;
ALTER TABLE chat_threads ADD COLUMN model TEXT;
ALTER TABLE chat_threads ADD COLUMN updated_at TEXT;
CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, metadata TEXT);
CREATE TABLE channel_mappings (thread_id TEXT, platform TEXT, external_user_id TEXT, external_chat_id TEXT, is_active INTEGER, attached INTEGER);`)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	llm := mockllm.New()
	t.Cleanup(llm.Close)
	exec(`INSERT INTO providers (id, name, type, api_key, base_url, created_at, updated_at) VALUES ('p1', 'P', 'custom', 'k', ?, 'c', 'u')`, llm.URL+"/v1")
	exec(`INSERT OR REPLACE INTO chat_threads (id, model) VALUES ('t1', 'p1:chat')`)
	exec(`INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"memory":{"toolModel":"p1:tool"}}')`)
	tool := func(r *mockllm.Request) bool { return r.Model == "tool" }
	chat := func(r *mockllm.Request) bool { return r.Model == "chat" }
	refused := mockllm.Reply{Status: 403, ErrorMessage: "no access to tool"}

	dbf := func() *sql.DB { return db }
	s := wordsService(db, &fakeEmbed{noProvider: true})
	s.Gen = &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf}}
	reg := router.New("")
	s.Register(reg)
	var told []*jsonx.Object
	s.Failing = func(f *jsonx.Object) { told = append(told, f) }
	turn := func() *jsonx.Object {
		t.Helper()
		part := func(text string) []any {
			o := jsonx.NewObject()
			o.Set("type", "text")
			o.Set("text", text)
			return []any{o}
		}
		patch, err := s.AfterTurn(context.Background(), TurnMemory{ThreadID: "t1", MessageID: "a1", HostZone: "UTC", TimeSamples: []string{"4:05:06 AM", "3:04:05 PM"},
			Messages: func(context.Context, string) ([]TurnMessage, error) {
				return []TurnMessage{{Role: "user", Parts: part("I keep bees")}, {Role: "assistant", Parts: part("Nice")}}, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		return patch
	}
	shown := func() *jsonx.Object {
		t.Helper()
		o, _ := jsonx.AsObject(routetest.Obj(t, reg, "GET", "/api/memories/stats", "", 200).Val("extraction"))
		return o
	}
	text := func(o *jsonx.Object, k string) string { s, _ := o.Val(k).(string); return s }

	// The chat's model stands in, and the refusal is told at once, once.
	llm.On(tool, refused)
	llm.On(chat, mockllm.Reply{Text: "NO_MEMORY"})
	for range 2 {
		if patch := turn(); patch == nil || patch.Val("memoryExtracted") != true {
			t.Fatalf("the chat's model did not stand in: %v", patch)
		}
	}
	if len(told) != 1 || told[0] == nil || text(told[0], "stoodIn") != "p1:chat" {
		t.Fatalf("told %d times: %v", len(told), told)
	}
	f := shown()
	if f == nil || text(f, "model") != "p1:tool" || !strings.Contains(text(f, "error"), "403") || !strings.Contains(text(f, "error"), "no access to tool") || f.Val("inARow") != float64(2) {
		t.Fatalf("stats say %s", jsonx.MarshalString(f))
	}

	// Another tool model picked: the old one's failure is not shown.
	exec(`UPDATE app_settings SET settings_data = '{"memory":{"toolModel":"p1:other"}}'`)
	if f := shown(); f != nil {
		t.Fatalf("still shown: %s", jsonx.MarshalString(f))
	}
	exec(`UPDATE app_settings SET settings_data = '{"memory":{"toolModel":"p1:tool"}}'`)

	// Neither answers: the turn stays unmarked.
	llm.Reset()
	llm.On(tool, refused)
	llm.On(chat, refused)
	if patch := turn(); patch != nil {
		t.Fatalf("marked though nothing was read: %s", jsonx.MarshalString(patch))
	}
	if f := shown(); f == nil || f.Val("stoodIn") != nil || len(told) != 1 {
		t.Fatalf("stats say %s, told %d", jsonx.MarshalString(f), len(told))
	}

	// It works again: nothing to show, and the clients hear so.
	llm.Reset()
	llm.On(tool, mockllm.Reply{Text: "NO_MEMORY"})
	if patch := turn(); patch == nil {
		t.Fatal("not marked")
	}
	if f := shown(); f != nil || len(told) != 2 || told[1] != nil {
		t.Fatalf("stats say %v, told %v", f, told)
	}
}

func TestExtractFailedTellsPassingOnesLater(t *testing.T) {
	n := 0
	s := &Service{Failing: func(*jsonx.Object) { n++ }}
	busy := provider.NewAPICallError(provider.APICallError{Message: "slow down", StatusCode: 429}, nil)
	for i, want := range []int{0, 0, 1, 1} {
		if s.extractFailed("p:m", "p:m", "", busy); n != want {
			t.Fatalf("after %d: told %d, want %d", i+1, n, want)
		}
	}
	// Another model's streak is its own.
	if s.extractFailed("p:n", "p:n", "", busy); n != 1 {
		t.Fatalf("told %d", n)
	}
	if s.extractFailed("p:n", "p:n", "", errModelGone); n != 2 {
		t.Fatalf("told %d", n)
	}
	s.extractWorked()
	if s.extractWorked(); n != 3 {
		t.Fatalf("told %d", n)
	}
}

func TestExtractReason(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{provider.NewAPICallError(provider.APICallError{Message: "Forbidden", StatusCode: 403}, nil), "403 Forbidden"},
		{provider.NewAPICallError(provider.APICallError{Message: "error 403\n  no", StatusCode: 403}, nil), "error 403 no"},
		{errors.New(`Get "https://x.test/v1/m?key=secret": EOF`), `Get "https://x.test/v1/m": EOF`},
		{errors.New(strings.Repeat("字", 300)), strings.Repeat("字", 200) + "…"},
	} {
		if got := extractReason(c.err); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
