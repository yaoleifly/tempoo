package discordbridge

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ownedWith is Go's own bot with these discord settings, after READY and
// server 800 with channel 700.
func ownedWith(t *testing.T, settings string) (*ownFake, *websocket.Conn, *Bot) {
	t.Helper()
	f := newOwnFake(t)
	u, _ := url.Parse(f.srv.URL)
	rt := discord.New(discord.Config{HTTP: &http.Client{Transport: ownRewrite{u}}, Logf: t.Logf})
	t.Cleanup(rt.Close)
	s := New(Config{
		BotInGo: true, Discord: rt, RT: (&fakeRT{}).rt, Logf: t.Logf,
		StatePath: func() string { return filepath.Join(os.Getenv("HOME"), "discord-state.json") },
		Settings: func(context.Context) (*jsonx.Object, error) {
			v, _ := jsonx.Parse([]byte(`{"discord":` + settings + `}`))
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
	})
	t.Cleanup(s.Close)
	s.Boot()
	c := f.accept()
	f.write(c, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 41250}})
	f.recvOp(2)
	f.dispatch(c, "READY", map[string]any{"v": 10, "session_id": "s", "resume_gateway_url": "wss://gateway.invalid",
		"user": map[string]any{"id": "900", "username": "ct_bot", "bot": true}, "guilds": []any{map[string]any{"id": "800", "unavailable": true}}})
	f.dispatch(c, "GUILD_CREATE", map[string]any{"id": "800", "name": "G", "unavailable": false, "members": []any{}, "threads": []any{}, "roles": []any{},
		"channels": []any{map[string]any{"id": "700", "type": 0, "name": "general", "guild_id": "800", "permission_overwrites": []any{}}}})
	f.recvOp(3)
	b := s.ownedBot()
	if b == nil {
		t.Fatal("no owned bot after READY")
	}
	return f, c, b
}

// dmMsg answers message 119, which the bot reads only for a message it takes.
func dmMsg(id, channel, author string) map[string]any {
	m := guildMsg(id, author, "hi", false)
	delete(m, "guild_id")
	delete(m, "member")
	m["channel_id"] = channel
	m["message_reference"] = map[string]any{"message_id": "119", "channel_id": channel}
	return m
}

func (f *ownFake) saw(hit string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.hits, hit)
}

func TestDirectMessagesFollowTheLists(t *testing.T) {
	for name, settings := range map[string]string{
		"servers":  `{"enabled":true,"botToken":"t","allowedGuildIds":["800"]}`,
		"channels": `{"enabled":true,"botToken":"t","allowedChannelIds":["700"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			f, c, b := ownedWith(t, settings)

			f.dispatch(c, "MESSAGE_CREATE", dmMsg("121", "721", "902")) // in no listed server
			foreign := dmMsg("122", "722", "901")                       // a server the bot has not heard of
			foreign["guild_id"] = "801"
			f.dispatch(c, "MESSAGE_CREATE", foreign)
			f.dispatch(c, "MESSAGE_CREATE", dmMsg("123", "723", "901")) // a member
			waitUntil(t, "the member's message", func() bool { return f.saw("GET /channels/723/messages/119") })
			waitUntil(t, "the stranger's lookup", func() bool { _, known := b.dmKnown("902"); return known })
			time.Sleep(100 * time.Millisecond)
			if f.saw("GET /channels/721/messages/119") {
				t.Error("a stranger's direct message was taken")
			}
			if f.saw("GET /channels/722/messages/119") {
				t.Error("a message of an unlisted server was taken")
			}

			// Kept: the second question asks nobody.
			f.took()
			if !b.dmAllowed("901") || b.dmAllowed("902") {
				t.Error("the kept answers changed")
			}
			if h := f.took(); len(h) != 0 {
				t.Errorf("asked again: %v", h)
			}
			// No answer: refused, and asked again next time.
			if b.dmAllowed("903") {
				t.Error("allowed without an answer")
			}
			if _, known := b.dmKnown("903"); known {
				t.Error("an answer that did not come was kept")
			}
		})
	}
}

func TestDirectMessagesOwnerAndNoList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "alma")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "USER.md"), []byte("---\nname: O\ndiscord_id: \"905\"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, b := ownedWith(t, `{"enabled":true,"botToken":"t","allowedGuildIds":["800"]}`)
	if !b.dmAllowed("905") {
		t.Error("the owner's direct message was refused")
	}
	_, _, b = ownedWith(t, `{"enabled":true,"botToken":"t"}`)
	if !b.dmAllowed("902") {
		t.Error("with no list a direct message was refused")
	}
}
