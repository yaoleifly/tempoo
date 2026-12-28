package discordbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ownFake is Discord for the bot Go owns, on loopback: the REST routes and
// the gateway (an Upgrade request on the same server). Nothing leaves the
// machine: every request goes through rewrite.
type ownFake struct {
	t    *testing.T
	srv  *httptest.Server
	conn chan *websocket.Conn
	in   chan map[string]any

	mu   sync.Mutex
	hits []string
	seq  int
}

func newOwnFake(t *testing.T) *ownFake {
	f := &ownFake{t: t, conn: make(chan *websocket.Conn, 4), in: make(chan map[string]any, 64)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			f.conn <- c
			for {
				_, b, err := c.Read(context.Background())
				if err != nil {
					return
				}
				var m map[string]any
				json.Unmarshal(b, &m)
				f.in <- m
			}
		}
		route := strings.TrimPrefix(r.URL.Path, "/api/v10")
		f.mu.Lock()
		f.hits = append(f.hits, r.Method+" "+route)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case route == "/gateway/bot":
			fmt.Fprint(w, `{"url":"wss://gateway.invalid","shards":1,"session_start_limit":{"total":1000,"remaining":999,"reset_after":0,"max_concurrency":1}}`)
		case strings.HasPrefix(route, "/guilds/800/members/"):
			switch strings.TrimPrefix(route, "/guilds/800/members/") {
			case "901":
				fmt.Fprint(w, `{"user":{"id":"901","username":"owner"},"roles":[]}`)
			case "903":
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"message":"down","code":0}`)
			default:
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"Unknown Member","code":10007}`)
			}
		case r.Method == http.MethodGet && strings.Contains(route, "/messages/"):
			p := strings.Split(route, "/")
			fmt.Fprintf(w, `{"id":%q,"channel_id":%q,"guild_id":"800","content":"x","author":{"id":"901","username":"owner"},"attachments":[],"embeds":[],"mentions":[]}`, p[4], p[2])
		case r.Method == http.MethodPost && strings.HasSuffix(route, "/messages"):
			fmt.Fprint(w, `{"id":"950","channel_id":"700","content":"ok","author":{"id":"900","username":"ct_bot","bot":true},"attachments":[],"embeds":[],"mentions":[]}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *ownFake) accept() *websocket.Conn {
	f.t.Helper()
	select {
	case c := <-f.conn:
		return c
	case <-time.After(5 * time.Second):
		f.t.Fatal("the owned bot never connected")
	}
	return nil
}

func (f *ownFake) recvOp(op float64) map[string]any {
	f.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-f.in:
			if m["op"] == op {
				return m
			}
		case <-deadline:
			f.t.Fatalf("no op %v", op)
			return nil
		}
	}
}

func (f *ownFake) write(c *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	c.Write(context.Background(), websocket.MessageText, b)
}

func (f *ownFake) dispatch(c *websocket.Conn, typ string, d any) {
	f.mu.Lock()
	f.seq++
	s := f.seq
	f.mu.Unlock()
	f.write(c, map[string]any{"op": 0, "t": typ, "s": s, "d": d})
}

func (f *ownFake) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.hits
	f.hits = nil
	return h
}

type ownRewrite struct{ u *url.URL }

func (r ownRewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host, req.Host = r.u.Scheme, r.u.Host, ""
	return http.DefaultTransport.RoundTrip(req)
}

func guildMsg(id, authorID, content string, mention bool) map[string]any {
	m := map[string]any{
		"id": id, "channel_id": "700", "guild_id": "800", "content": content,
		"author":      map[string]any{"id": authorID, "username": "owner", "global_name": "Owner"},
		"member":      map[string]any{"roles": []any{}, "joined_at": "2026-01-01T00:00:00.000000+00:00"},
		"attachments": []any{}, "embeds": []any{}, "mentions": []any{}, "mention_roles": []any{}, "type": 0,
		"timestamp": "2026-01-01T00:00:00.000000+00:00",
	}
	if mention {
		m["mentions"] = []any{map[string]any{"id": "900", "username": "ct_bot", "bot": true}}
	}
	return m
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// G21b: with BotInGo the bridge's lifecycle, the gateway and the intake are
// Go's. The boot logs the bot in; a guild message that does not mention the
// bot (mention-only settings) goes to the group ledger and the skipped list
// (the heartbeat's group status), the bot's own message is ignored, and the
// headless bridge's bot calls (op 'bot') are answered here — none of it
// calls Node. A settings write that does not change the discord section
// leaves the bot alone; one that does restarts it.
func TestOwnedBotIntakeInGo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, e := range []string{"ALMA_NODE_DISCORD", EnvNodeThreads, EnvNodeLog, EnvNodeSignals, EnvNodeMedia, EnvNodeLedger, EnvNodeSend, EnvNodeInput, EnvNodeGateway, "ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(e, "")
	}
	if !BotInGo() {
		t.Fatal("BotInGo() false with no switch set")
	}
	t.Setenv(EnvNodeGateway, "1")
	if BotInGo() {
		t.Fatal("ALMA_NODE_DC_GATEWAY=1 must keep the bot in Node")
	}
	t.Setenv(EnvNodeGateway, "")

	f := newOwnFake(t)
	u, _ := url.Parse(f.srv.URL)
	rt := discord.New(discord.Config{HTTP: &http.Client{Transport: ownRewrite{u}}, Logf: t.Logf})
	t.Cleanup(rt.Close)
	node := &fakeRT{}
	var settingsMu sync.Mutex
	discordSettings := `{"enabled":true,"botToken":"t-own","ignoreNonMentionMessages":true}`
	s := New(Config{
		BotInGo: true, Discord: rt, RT: node.rt, Logf: t.Logf,
		StatePath: func() string { return filepath.Join(t.TempDir(), "discord-state.json") },
		Settings: func(context.Context) (*jsonx.Object, error) {
			settingsMu.Lock()
			defer settingsMu.Unlock()
			v, _ := jsonx.Parse([]byte(`{"discord":` + discordSettings + `}`))
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
	})
	t.Cleanup(s.Close)
	s.Boot()

	c := f.accept()
	f.write(c, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 41250}})
	id := f.recvOp(2)
	if d, _ := id["d"].(map[string]any); d["token"] != "t-own" {
		t.Fatalf("identify %v", id)
	}
	f.dispatch(c, "READY", map[string]any{"v": 10, "session_id": "s", "resume_gateway_url": "wss://gateway.invalid",
		"user": map[string]any{"id": "900", "username": "ct_bot", "bot": true}, "guilds": []any{map[string]any{"id": "800", "unavailable": true}}})
	f.dispatch(c, "GUILD_CREATE", map[string]any{"id": "800", "name": "G", "unavailable": false, "members": []any{}, "threads": []any{}, "roles": []any{},
		"channels": []any{map[string]any{"id": "700", "type": 0, "name": "general", "guild_id": "800", "permission_overwrites": []any{}}}})
	f.recvOp(3) // the presence: ready
	b := s.ownedBot()
	if b == nil || b.own.BotID() != "900" {
		t.Fatal("no owned bot after READY")
	}

	f.dispatch(c, "MESSAGE_CREATE", guildMsg("120", "901", "just chatting", false))
	f.dispatch(c, "MESSAGE_CREATE", guildMsg("121", "900", "my own words", false))
	status := func() *jsonx.Object {
		for _, g := range s.GroupStatus() {
			if o, ok := jsonx.AsObject(g); ok && o.Val("chatId") == "700" {
				return o
			}
		}
		return nil
	}
	waitUntil(t, "the skipped message", func() bool { g := status(); return g != nil && g.Val("skippedCount") == float64(1) })
	time.Sleep(100 * time.Millisecond)
	g := status()
	if rm, _ := g.Val("recentMessages").([]any); len(rm) != 1 {
		t.Fatalf("recentMessages %s", jsonx.MarshalString(g.Val("recentMessages")))
	}
	if g.Val("skippedCount") != float64(1) || g.Val("platform") != "discord" {
		t.Fatalf("status %s", jsonx.MarshalString(g))
	}
	s.ClearSkipped("700")
	if g := status(); g.Val("skippedCount") != float64(0) {
		t.Fatalf("after clear: %s", jsonx.MarshalString(g))
	}

	f.took()
	if v := b.botOp("getBotId", nil); v != "900" {
		t.Fatalf("getBotId %v", v)
	}
	if v := b.botOp("setReaction", []any{"700", "120", "👀"}); v != true {
		t.Fatalf("setReaction %v", v)
	}
	if v := b.botOp("sendMessageParts", []any{"700", "hello", nil}); jsonx.MarshalString(v) != `["950"]` {
		t.Fatalf("sendMessageParts %v", jsonx.MarshalString(v))
	}
	hits := strings.Join(f.took(), "\n")
	if !strings.Contains(hits, "PUT /channels/700/messages/120/reactions/") || !strings.Contains(hits, "POST /channels/700/messages") {
		t.Fatalf("REST hits:\n%s", hits)
	}
	if rm := b.ledger.recent("700", 20); len(rm) != 2 {
		t.Fatalf("the send's ledger line: %d lines", len(rm))
	}
	if calls := node.take(); len(calls) != 0 {
		t.Fatalf("Node was called: %v", calls)
	}

	// The same discord section: no restart.
	prev, _ := jsonx.Parse([]byte(`{"discord":` + discordSettings + `}`))
	po, _ := jsonx.AsObject(prev)
	s.SettingsWritten(po, po)
	time.Sleep(100 * time.Millisecond)
	if s.ownedBot() != b {
		t.Fatal("an unchanged discord section restarted the bot")
	}
	settingsMu.Lock()
	discordSettings = `{"enabled":true,"botToken":"t-own2"}`
	settingsMu.Unlock()
	next, _ := jsonx.Parse([]byte(`{"discord":` + discordSettings + `}`))
	no, _ := jsonx.AsObject(next)
	s.SettingsWritten(po, no)
	c2 := f.accept()
	f.write(c2, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 41250}})
	if d, _ := f.recvOp(2)["d"].(map[string]any); d["token"] != "t-own2" {
		t.Fatalf("restart identify %v", d)
	}
	if nb := s.ownedBot(); nb == nil || nb == b {
		t.Fatal("the bot was not replaced")
	}
}

func TestIDList(t *testing.T) {
	for in, want := range map[string]string{
		`["1","2"]`:  "1,2",
		`"[\"3\"]"`:  "3",
		`"not json"`: "",
		`[4,"5"]`:    "5",
		`null`:       "",
	} {
		v, _ := jsonx.Parse([]byte(in))
		var got []string
		for k := range idList(v) {
			got = append(got, k)
		}
		if strings.Join(sorted(got), ",") != want {
			t.Errorf("idList(%s) = %v, want %s", in, got, want)
		}
	}
}

func sorted(a []string) []string { sort.Strings(a); return a }
